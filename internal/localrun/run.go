package localrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Runtime is the container program AFK drives: docker or podman.
type Runtime struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Runner runs the container program. Out is the program's output; Stream
// runs it with its output going to w (an image pull's progress).
type Runner struct {
	Out    func(ctx context.Context, bin string, args ...string) ([]byte, error)
	Stream func(ctx context.Context, w io.Writer, bin string, args ...string) error
	// OutEnv is Out with extra variables (KEY=value) given to the program
	// alone, never to AFK's own environment. Nil falls back to Out.
	OutEnv func(ctx context.Context, env []string, bin string, args ...string) ([]byte, error)
}

// OutWith runs bin like Out, with env added to the program's environment.
func (r Runner) OutWith(ctx context.Context, env []string, bin string, args ...string) ([]byte, error) {
	if r.OutEnv != nil {
		return r.OutEnv(ctx, env, bin, args...)
	}
	return r.Out(ctx, bin, args...)
}

func runOut(ctx context.Context, env []string, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return out, fmt.Errorf("%s %s: %s", filepath.Base(bin), args[0], lastLine(msg))
		}
		return out, fmt.Errorf("%s %s: %v", filepath.Base(bin), args[0], err)
	}
	return out, nil
}

// OS runs programs for real.
var OS = Runner{
	Out: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		return runOut(ctx, nil, bin, args...)
	},
	OutEnv: runOut,
	Stream: func(ctx context.Context, w io.Writer, bin string, args ...string) error {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Stdout, cmd.Stderr = w, w
		return cmd.Run()
	},
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// FindRuntime picks the container program: the one named, else docker
// if its daemon answers, else podman. lookPath is exec.LookPath.
func FindRuntime(ctx context.Context, r Runner, want string, lookPath func(string) (string, error)) (Runtime, error) {
	names := []string{"docker", "podman"}
	if want != "" {
		if want != "docker" && want != "podman" {
			return Runtime{}, fmt.Errorf("--runtime is docker or podman, not %q", want)
		}
		names = []string{want}
	}
	var why []string
	for _, n := range names {
		p, err := lookPath(n)
		if err != nil {
			why = append(why, n+" isn't installed")
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err = r.Out(cctx, p, "info", "--format", "{{.ServerVersion}}")
		if n == "podman" && err != nil {
			_, err = r.Out(cctx, p, "info", "--format", "{{.Version.Version}}")
		}
		if err == nil {
			if where := remoteEndpoint(cctx, r, n, p); where != "" {
				err = fmt.Errorf("it talks to %s, not this machine, and AFK runs recipes only where it can see the GPU and the weights (unset DOCKER_HOST or CONTAINER_HOST, or switch to a local context)", where)
				cancel()
				why = append(why, fmt.Sprintf("%s: %v", n, err))
				continue
			}
		}
		cancel()
		if err != nil {
			why = append(why, fmt.Sprintf("%s doesn't answer (%v)", n, err))
			continue
		}
		return Runtime{Name: n, Path: p}, nil
	}
	return Runtime{}, fmt.Errorf("no container program to run it: %s", strings.Join(why, "; "))
}

// Argv is the run command for s on rt, publishing the server on
// 127.0.0.1:hostPort. snapshot is where a pinned weight set's files are
// (AFK's hub snapshot); filesDir is where the recipe's files are written.
func (s Spec) Argv(rt Runtime, hostPort int, snapshot func(repo, rev string) string, filesDir string) ([]string, error) {
	a := []string{"run", "--detach", "--name", s.Name,
		"--label", "afk.recipe=" + s.Recipe, "--label", "afk.port=" + strconv.Itoa(hostPort),
		"--publish", fmt.Sprintf("127.0.0.1:%d:%d", hostPort, s.Port)}
	if s.GPU {
		if rt.Name == "podman" {
			a = append(a, "--device", "nvidia.com/gpu=all")
		} else {
			a = append(a, "--gpus", "all")
		}
	}
	if s.Shm != "" {
		a = append(a, "--shm-size", s.Shm)
	}
	a = append(a, s.Flags...)
	for _, e := range s.SortedEnv() {
		a = append(a, "--env", e)
	}
	sort.Strings(s.TokenEnv)
	for _, k := range s.TokenEnv {
		a = append(a, "--env", k) // its value comes from the container program's environment (set for this start only)
	}
	mounts, err := s.mounts(snapshot)
	if err != nil {
		return nil, err
	}
	for _, f := range s.Files {
		mounts = append(mounts, Mount{Host: filepath.Join(filesDir, s.Name, filepath.FromSlash(strings.TrimPrefix(f.At, "/"))), At: f.At, RO: true})
	}
	// One place in the container takes one source: the same mount twice
	// goes once, two different sources for one place stop the run.
	seen := map[string]Mount{}
	var uniq []Mount
	for _, m := range mounts {
		if o, ok := seen[m.At]; ok {
			if o != m {
				return nil, fmt.Errorf("two different things go to %s in the container", m.At)
			}
			continue
		}
		seen[m.At] = m
		uniq = append(uniq, m)
	}
	for _, m := range uniq {
		v := m.Host + ":" + m.At
		if m.RO {
			v += ":ro"
		}
		a = append(a, "--volume", v)
	}
	if len(s.Entrypoint) > 0 {
		a = append(a, "--entrypoint", s.Entrypoint[0])
	}
	a = append(a, s.Image)
	if len(s.Entrypoint) > 1 {
		a = append(a, s.Entrypoint[1:]...)
	}
	return append(a, s.Args...), nil
}

// mounts are the weight mounts: hub mounts as they are, dir-layout ones
// file by file from the snapshot, each file's blob behind its link.
func (s Spec) mounts(snapshot func(repo, rev string) string) ([]Mount, error) {
	var out []Mount
	for _, m := range s.Mounts {
		if m.Host != "" {
			out = append(out, m)
		}
	}
	for _, w := range s.Weights {
		m, err := mountFor(w, "")
		if err != nil {
			return nil, err
		}
		if m.At == "" || layoutOf(w) == "hub" {
			continue
		}
		dir := snapshot(w.Repo, w.Revision)
		// The snapshot's files link into the repo's blobs; anything that
		// leads elsewhere isn't mounted.
		repoDir, _ := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(dir)))
		// A set that names its files mounts those, not the rest of the
		// snapshot (another recipe may have pulled more of the repo).
		want := map[string]bool{}
		for _, f := range w.Files {
			want[filepath.FromSlash(f)] = true
		}
		var files []Mount
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(dir, p)
			if len(want) > 0 && !want[rel] {
				return nil
			}
			real, err := filepath.EvalSymlinks(p)
			if err != nil {
				return fmt.Errorf("%s in %s: %v", rel, w.Repo, err)
			}
			if repoDir == "" || !strings.HasPrefix(real, repoDir+string(filepath.Separator)) {
				return fmt.Errorf("%s in %s leads outside its cache folder (%s)", rel, w.Repo, real)
			}
			if strings.ContainsAny(real+rel, ":,") {
				return fmt.Errorf("%s in %s has a name a container mount can't carry", rel, w.Repo)
			}
			files = append(files, Mount{Host: real, At: path.Join(m.At, filepath.ToSlash(rel)), RO: true})
			return nil
		})
		if errors.Is(err, fs.ErrNotExist) || (err == nil && (len(files) == 0 || len(want) > 0 && len(files) < len(want))) {
			return nil, fmt.Errorf("the weights %s@%s aren't pulled; afk local pull %s downloads them", w.Repo, short(w.Revision), s.Recipe)
		}
		if err != nil {
			return nil, err
		}
		sort.Slice(files, func(i, j int) bool { return files[i].At < files[j].At })
		out = append(out, files...)
	}
	return out, nil
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// WriteFiles writes the recipe's files under filesDir, checked again.
func (s Spec) WriteFiles(filesDir string) error {
	for _, f := range s.Files {
		p := filepath.Join(filesDir, s.Name, filepath.FromSlash(strings.TrimPrefix(f.At, "/")))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(f.Text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Record is a container AFK started, kept in its state.
type Record struct {
	Recipe  string  `json:"recipe"`
	Name    string  `json:"name"`
	Runtime Runtime `json:"runtime"`
	Image   string  `json:"image"`
	// Print is the fingerprint of the recipe that was started: a key
	// can name another recipe once the catalogs that are on change.
	Print     string    `json:"recipe_print,omitempty"`
	ID        string    `json:"id"`
	Port      int       `json:"port"` // on 127.0.0.1
	Served    string    `json:"served,omitempty"`
	Ctx       int       `json:"ctx,omitempty"`
	StartedAt time.Time `json:"started_at"`
	// Again are the afk local run options that start it the same way
	// again (its port among them), for AFK to start it when a route
	// picks it after AFK stopped it for being idle.
	Again []string `json:"again,omitempty"`
	// Keep says you started it with --keep: AFK never stops it for
	// being idle.
	Keep bool `json:"keep,omitempty"`
	// Sleep says it runs vLLM in sleep mode (local.vllm_sleep): once
	// idle AFK puts it to sleep rather than stopping it, and wakes it for
	// the next run.
	Sleep bool `json:"sleep,omitempty"`
	// SleptAt is when AFK put it to sleep for being idle; zero once it
	// woke it, and for a server put to sleep some other way, which AFK
	// leaves alone.
	SleptAt time.Time `json:"slept_at,omitzero"`
	// WakeNeed is the GPU memory, in bytes, putting it to sleep freed
	// (nvidia-smi's reads before and after), which waking takes back; 0
	// when not read.
	WakeNeed int64 `json:"wake_need,omitempty"`
	// Status is what the container program says now (filled by List).
	Status string `json:"status,omitempty"`
}

// NativeLeft are the workers of a native run whose first process is
// gone, each checked to be in its group and started after it (Linux;
// none elsewhere).
func NativeLeft(ref string) []int { return nativeLeft(ref) }

// URL is where the server answers.
func (r Record) URL() string { return "http://127.0.0.1:" + strconv.Itoa(r.Port) }

// Dir is where the records are.
func Dir(state string) string { return filepath.Join(state, "local-runs") }

// Save keeps r.
func Save(state string, r Record) error {
	if err := os.MkdirAll(Dir(state), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	return statefile.WriteFile(filepath.Join(Dir(state), r.Name+".json"), b)
}

// Forget drops r's record.
func Forget(state, name string) error {
	err := os.Remove(filepath.Join(Dir(state), name+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Records are the containers AFK started, as recorded.
func Records(state string) []Record {
	es, _ := os.ReadDir(Dir(state))
	var out []Record
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(Dir(state), e.Name()))
		if err != nil {
			continue
		}
		var r Record
		if json.Unmarshal(b, &r) == nil && r.Name != "" {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Status is what the container program says about name: running,
// exited, created... "gone" when it has no such container, and
// "unknown" when it can't say (its daemon is down, say).
func Status(ctx context.Context, r Runner, rt Runtime, name string) string {
	if rt.Name == Native {
		alive, err := nativeCheck(name)
		switch {
		case err != nil:
			return "unknown"
		case alive:
			return "running"
		case len(nativeLeft(name)) > 0:
			return "exited" // its workers are still there
		}
		return "gone"
	}
	// A daemon that hangs doesn't hold up a wait, ps or a page.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := r.Out(ctx, rt.Path, "inspect", "--format", "{{.State.Status}}", name)
	if err != nil {
		if m := strings.ToLower(err.Error()); strings.Contains(m, "no such") || strings.Contains(m, "no container") {
			return "gone"
		}
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// Stale says a container in this state is over and may be removed
// to start afresh.
func Stale(status string) bool {
	return status == "exited" || status == "created" || status == "dead" || status == "gone"
}

// Logs are the last n lines the container wrote.
func Logs(ctx context.Context, r Runner, rt Runtime, name string, n int) string {
	out, _ := r.Out(ctx, rt.Path, "logs", "--tail", strconv.Itoa(n), name)
	return strings.TrimRight(string(out), "\n")
}

// Remove stops and removes the container.
func Remove(ctx context.Context, r Runner, rt Runtime, name string) error {
	if rt.Name == Native {
		return stopNative(ctx, name)
	}
	_, err := r.Out(ctx, rt.Path, "rm", "--force", name)
	return err
}

// RemoveStopped removes the container ref only if it isn't running: a
// container that another AFK (another state folder, say) started under
// the same name since it was seen stopped is left alone.
func RemoveStopped(ctx context.Context, r Runner, rt Runtime, ref string) error {
	if rt.Name == Native {
		return nil // a native run that stopped leaves nothing behind
	}
	_, err := r.Out(ctx, rt.Path, "rm", ref)
	return err
}

// FreePort is port if nothing listens on 127.0.0.1:port, else a free one.
func FreePort(port int) (int, error) {
	if port > 0 {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = l.Close()
			return port, nil
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Ready waits until the server at url answers GET /v1/models, the
// container stops, or ctx ends. tick is called every poll with the time
// spent.
func Ready(ctx context.Context, c *http.Client, url string, alive func() (bool, string), tick func(time.Duration)) error {
	start := time.Now()
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/v1/models", nil)
		if resp, err := c.Do(req); err == nil {
			// A body cut off halfway is a server still starting.
			_, rerr := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && rerr == nil {
				return nil
			}
		}
		if ok, why := alive(); !ok {
			return fmt.Errorf("its server stopped (%s)", why)
		}
		if tick != nil {
			tick(time.Since(start))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// GPUUser is a process holding GPU memory.
type GPUUser struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	MiB  int    `json:"mib"`
}

// GPUUsers are the processes holding NVIDIA GPU memory, as nvidia-smi
// says (none when it can't be read).
func GPUUsers(ctx context.Context, r Runner, lookPath func(string) (string, error)) []GPUUser {
	p, err := lookPath("nvidia-smi")
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := r.Out(cctx, p, "--query-compute-apps=pid,process_name,used_memory", "--format=csv,noheader,nounits")
	if err != nil {
		return nil
	}
	var us []GPUUser
	for _, line := range strings.Split(string(out), "\n") {
		// The process name can be a whole command line, commas and all:
		// the pid is before the first comma, the memory after the last.
		i, j := strings.IndexByte(line, ','), strings.LastIndexByte(line, ',')
		if i < 0 || j <= i {
			continue
		}
		pid, err1 := strconv.Atoi(strings.TrimSpace(line[:i]))
		mib, err2 := strconv.Atoi(strings.TrimSpace(line[j+1:]))
		if err1 != nil || err2 != nil {
			continue
		}
		us = append(us, GPUUser{PID: pid, Name: processName(line[i+1 : j]), MiB: mib})
	}
	return us
}

// processName is the program of a command line, without its folder or
// its arguments.
func processName(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if f := strings.Fields(cmd); len(f) > 0 {
		cmd = f[0]
	}
	return filepath.Base(cmd)
}

// ErrBusy is another afk local run or stop of the same container that is
// still going.
var ErrBusy = errors.New("another afk local run or stop of it is still going; try again when it's done")

// Claim takes the container name for one AFK process: a run holds it
// from its first look at the container until its server answers (or it
// gives up and cleans up), a stop while it removes. Another run or stop
// of the same name gets ErrBusy, so one never removes or forgets what
// the other just started. The system drops the claim when the process
// ends, however it ends.
func Claim(state, name string) (release func(), err error) {
	if err := os.MkdirAll(Dir(state), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(Dir(state), name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if !tryLock(f) {
		_ = f.Close()
		return nil, ErrBusy
	}
	return func() { unlock(f); _ = f.Close() }, nil
}

// remoteEndpoint is where runtime n sends its commands when that isn't
// this machine (a DOCKER_HOST or CONTAINER_HOST, or a docker context, on
// another host); empty when it is local or AFK can't tell. A socket, a
// named pipe, or tcp:// or ssh:// to this machine (Docker on WSL, a
// podman machine) count as local.
func remoteEndpoint(ctx context.Context, r Runner, n, p string) string {
	switch n {
	case "docker":
		if h := os.Getenv("DOCKER_HOST"); h != "" {
			if !LocalEndpoint(h) {
				return h
			}
			return ""
		}
		out, err := r.Out(ctx, p, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if h := strings.TrimSpace(string(out)); err == nil && !LocalEndpoint(h) {
			return h
		}
	case "podman":
		if h := os.Getenv("CONTAINER_HOST"); h != "" {
			if !LocalEndpoint(h) {
				return h
			}
			return ""
		}
		out, err := r.Out(ctx, p, "info", "--format", "{{.Host.ServiceIsRemote}}")
		if err != nil || strings.TrimSpace(string(out)) != "true" {
			return ""
		}
		// A podman machine also reads as remote; it is local when its
		// connection points at this machine.
		if uri := podmanConnection(ctx, r, p); uri != "" {
			if LocalEndpoint(uri) {
				return ""
			}
			return uri
		}
		return "a remote podman service"
	}
	return ""
}

// podmanConnection is the URI of the connection podman uses now: the one
// CONTAINER_CONNECTION names, else the default. Empty when unknown.
func podmanConnection(ctx context.Context, r Runner, p string) string {
	out, err := r.Out(ctx, p, "system", "connection", "list", "--format", "{{.Name}}\t{{.URI}}\t{{.Default}}")
	if err != nil {
		return ""
	}
	want := os.Getenv("CONTAINER_CONNECTION")
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 {
			continue
		}
		if (want != "" && f[0] == want) || (want == "" && f[2] == "true") {
			return f[1]
		}
	}
	return ""
}

// LocalEndpoint says a docker or podman address is on this machine.
func LocalEndpoint(h string) bool {
	if h == "" || strings.HasPrefix(h, "unix://") || strings.HasPrefix(h, "npipe://") {
		return true
	}
	u, err := url.Parse(h)
	if err != nil || (u.Scheme != "tcp" && u.Scheme != "ssh") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Ref is how the runtime finds r's container: by the ID it gave when it
// started, which a later container of the same name doesn't share.
func (r Record) Ref() string {
	if r.ID != "" {
		return r.ID
	}
	return r.Name
}

// StopRecord stops and removes r's container, within a minute. gone
// says it was already gone. The caller holds r's Claim and forgets the
// record after.
func StopRecord(ctx context.Context, run Runner, r Record) (gone bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if Status(ctx, run, r.Runtime, r.Ref()) == "gone" {
		return true, nil
	}
	if err := Remove(ctx, run, r.Runtime, r.Ref()); err != nil && Status(ctx, run, r.Runtime, r.Ref()) != "gone" {
		return false, err
	}
	return false, nil
}

// Statuses fills each record's Status at once, all within ten seconds:
// a runtime that hangs makes them "unknown" rather than holding up a
// page or a list.
func Statuses(ctx context.Context, run Runner, recs []Record) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	slots := make(chan struct{}, statusWorkers)
	for i := range recs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				recs[i].Status = "unknown"
				return
			}
			recs[i].Status = Status(ctx, run, recs[i].Runtime, recs[i].Ref())
		}(i)
	}
	wg.Wait()
}

// statusWorkers caps how many runtime inspections Statuses runs at once,
// so a long list of records doesn't start a process per row.
const statusWorkers = 4

// Find is the record of the container named name, read now (after a
// Claim, so a run that just finished is seen).
func Find(state, name string) (Record, bool) {
	for _, r := range Records(state) {
		if r.Name == name {
			return r, true
		}
	}
	return Record{}, false
}

// stopNative stops a native run: SIGTERM to its process group, then
// SIGKILL if it is still there after 30 seconds (or when ctx ends).
func stopNative(ctx context.Context, ref string) error {
	// Running, or not sure: a process AFK can't identify is neither
	// signalled nor forgotten.
	running := func() (bool, error) { return nativeCheck(ref) }
	alive, err := running()
	if err != nil {
		return err
	}
	if !alive {
		return reapLeft(ref)
	}
	if err := nativeSignal(ref, false); err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if alive, err := running(); !alive && err == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if alive, err := running(); alive || err != nil {
		if err := nativeSignal(ref, true); err != nil {
			return err
		}
		for i := 0; i < 20; i++ {
			if alive, err := running(); !alive && err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if alive, err := running(); err != nil {
			return err
		} else if alive {
			return errors.New("it is still running after SIGKILL")
		}
	}
	return reapLeft(ref)
}

// reapLeft kills what a run whose first process is gone left behind, and
// fails (so the record stays) while any of it is still there.
func reapLeft(ref string) error {
	if err := nativeReap(ref); err != nil {
		return err
	}
	for i := 0; i < 20 && len(nativeLeft(ref)) > 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if n := len(nativeLeft(ref)); n > 0 {
		return fmt.Errorf("%d of its processes are still there after SIGKILL", n)
	}
	return nil
}
