package localrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Running vLLM recipes natively. A recipe made for vLLM's own image
// (vllm/vllm-openai:vX.Y.Z) can also run without a container: AFK keeps a
// Python environment per vLLM version (uv venv, uv pip install
// vllm==X.Y.Z), so the recipe runs the vLLM release it was tested with,
// and starts the recipe's own `vllm serve` arguments there, with the
// container's paths turned into the files on this machine.

// Native is the Runtime name of a recipe AFK runs without a container.
const Native = "native"

var vllmImageRE = regexp.MustCompile(`^(?:docker\.io/)?vllm/vllm-openai:v(\d+\.\d+\.\d+(?:\.post\d+)?)@sha256:[0-9a-f]{64}$`)

// VLLMVersion is the vLLM release a vllm/vllm-openai image pinned by tag
// and digest carries.
func VLLMVersion(image string) (string, bool) {
	m := vllmImageRE.FindStringSubmatch(image)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// NativeVersion is the vLLM release s runs natively, or why it can't.
func (s Spec) NativeVersion() (string, error) {
	v, ok := VLLMVersion(s.Image)
	if !ok {
		return "", fmt.Errorf("only recipes in vLLM's own image (vllm/vllm-openai at a release tag) run natively; this one uses %s", s.Image)
	}
	if len(s.Entrypoint) != 1 || s.Entrypoint[0] != "vllm" || len(s.Args) == 0 || s.Args[0] != "serve" {
		return "", errors.New("its command isn't `vllm serve`, so AFK can't run it outside its image")
	}
	return v, nil
}

// VenvDir is where AFK keeps the Python environment for vLLM version v,
// under AFK's data folder.
func VenvDir(data, v string) string { return filepath.Join(data, "vllm", v) }

// VenvBin is the vllm program in a venv.
func VenvBin(dir string) string { return filepath.Join(dir, "bin", "vllm") }

// venvDone marks a venv whose install finished.
const venvDone = ".afk-complete"

// VenvReady says the venv at dir finished installing.
func VenvReady(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, venvDone))
	if err != nil {
		return false
	}
	_, err = os.Stat(VenvBin(dir))
	return err == nil
}

// MarkVenvReady records that the venv at dir finished installing.
func MarkVenvReady(dir string) error {
	return os.WriteFile(filepath.Join(dir, venvDone), []byte("vllm\n"), 0o644)
}

// VenvSteps are the commands that make the venv for vLLM v at dir: uv's
// managed Python 3.12, then the vLLM release with the PyTorch build uv
// picks for this machine's driver, as vLLM's install guide says.
func VenvSteps(uv, dir, v string) [][]string {
	return [][]string{
		{uv, "venv", "--python", "3.12", "--seed", "--managed-python", dir},
		{uv, "pip", "install", "--python", filepath.Join(dir, "bin", "python"), "vllm==" + v, "--torch-backend=auto"},
	}
}

// Venvs are the vLLM versions AFK has environments for, and whether each
// finished installing.
func Venvs(data string) map[string]bool {
	out := map[string]bool{}
	es, _ := os.ReadDir(filepath.Join(data, "vllm"))
	for _, e := range es {
		if e.IsDir() {
			out[e.Name()] = VenvReady(filepath.Join(data, "vllm", e.Name()))
		}
	}
	return out
}

// NativePlan is how a recipe runs outside its image: the command, its
// environment, and the links that make the run's own view of its files.
type NativePlan struct {
	Argv []string `json:"command"`
	Env  []string `json:"env"`
	// Root is the run's folder (under AFK's state): the recipe's files are
	// written there, and Links put each weight file or repo folder a
	// container run would mount at the same path under it, so vLLM sees
	// what the container would see and nothing more of the cache.
	Root  string  `json:"root"`
	Links []Mount `json:"links,omitempty"`
	// Notes are what runs differently outside the container.
	Notes []string `json:"notes,omitempty"`
}

// nativeRefused are vLLM options that open a listener beyond loopback,
// read files or code the container would have kept apart, or read a
// config file AFK doesn't check, so a native run of a recipe that uses
// one is refused.
var nativeRefused = map[string]string{
	"--uds":                                  "serves on a Unix socket",
	"--headless":                             "runs without the API server",
	"--data-parallel-address":                "listens for other data-parallel ranks",
	"--data-parallel-rpc-port":               "listens for other data-parallel ranks",
	"--kv-events-config":                     "publishes KV events on a port of its own",
	"--kv-transfer-config":                   "transfers KV cache over the network",
	"--allowed-local-media-path":             "lets requests read files from this machine",
	"--allowed-media-domains":                "fetches media from the network",
	"--config":                               "reads a config file AFK doesn't check",
	"--enable-lora":                          "loads adapters at run time",
	"--lora-modules":                         "loads adapters from paths",
	"--download-dir":                         "downloads into a folder of its own",
	"--nnodes":                               "runs across machines",
	"--node-rank":                            "runs across machines",
	"--master-addr":                          "runs across machines",
	"--master-port":                          "listens for other nodes",
	"--data-parallel-multi-port-external-lb": "serves on ports of its own",
	"--otlp-traces-endpoint":                 "sends traces over the network",
	"--distributed-executor-backend":         "", // checked by value below
	"--data-parallel-backend":                "", // checked by value below
}

// nativeEnvOK are the environment names a recipe may set for a native
// run: vLLM's, CUDA's, NCCL's and PyTorch's tuning knobs and Hugging
// Face's. Anything else (LD_PRELOAD, PYTHONPATH, PATH, HOME, ...) would
// change what runs on this machine, so it is refused.
var nativeEnvOK = regexp.MustCompile(`^(VLLM_|CUDA_|NCCL_|TORCH_|PYTORCH_|HF_|OMP_|TOKENIZERS_|TRITON_|SAFETENSORS_|FLASHINFER_|NVIDIA_)[A-Z0-9_]*$`)

var nativeEnvRefused = map[string]bool{
	"VLLM_ALLOW_RUNTIME_LORA_UPDATING": true, // adapters from any path, by request
	"VLLM_HOST_IP":                     true, // AFK sets it to loopback
	"VLLM_PORT":                        true,
	"HF_TOKEN_PATH":                    true,
	"HF_HUB_CACHE":                     true, // AFK's view of the cache
	"HF_HOME":                          true,
	"HUGGINGFACE_HUB_CACHE":            true,
	"HF_ENDPOINT":                      true,
}

var absPathRE = regexp.MustCompile(`(?:^|[\s="':,])(/[^\s"',]*)`)

// NativePlanFor is how s runs outside its image with bin (a venv's vllm),
// serving on 127.0.0.1:hostPort. hub is AFK's Hugging Face cache;
// snapshot finds a pulled weight set's files; filesDir is where runs keep
// their files. Every container path the recipe gives must be one a
// container run mounts; anything else is refused, since outside the
// container it would be a path on this machine.
func (s Spec) NativePlanFor(bin string, hostPort int, hub string, snapshot func(repo, rev string) string, filesDir string) (NativePlan, error) {
	var p NativePlan
	if _, err := s.NativeVersion(); err != nil {
		return p, err
	}
	p.Root = filepath.Join(filesDir, s.Name)
	// What a container run mounts, file by file for a plain folder (the
	// same check: every weight file is here and inside its repo).
	mounts, err := s.mounts(snapshot)
	if err != nil {
		return p, err
	}
	under := func(at string) string { return filepath.Join(p.Root, filepath.FromSlash(strings.TrimPrefix(at, "/"))) }
	var known []string // container paths that exist in the run's view
	// One place takes one source, as in a container run: the same file
	// twice (two sets sharing a folder) links once, two different
	// sources for one place stop the run.
	seen := map[string]string{}
	for _, f := range s.Files {
		if f.At == "/" || path.Clean(f.At) != f.At {
			return p, fmt.Errorf("its config file goes to %s, which a native run can't put in a folder of its own", f.At)
		}
		seen[f.At] = "\x00file"
	}
	for _, m := range mounts {
		at := path.Clean(m.At)
		if at == "/" {
			return p, errors.New("it mounts something at /, which a native run can't put in a folder of its own")
		}
		if o, ok := seen[at]; ok {
			if o != m.Host {
				return p, fmt.Errorf("two different things go to %s in the container", m.At)
			}
			continue
		}
		seen[at] = m.Host
		p.Links = append(p.Links, Mount{Host: m.Host, At: under(m.At), RO: true})
		known = append(known, at)
	}
	// A link inside another link's place would be made through it, into
	// the cache it points at; a container stacks mounts, a folder can't.
	for at := range seen {
		for other, host := range seen {
			if host != "\x00file" && strings.HasPrefix(at, other+"/") {
				return p, fmt.Errorf("%s is inside %s, which a native run links whole; AFK runs it only in its container", at, other)
			}
		}
	}
	hubRoot := ""
	for _, w := range s.Weights {
		m, err := mountFor(w, hub)
		if err != nil {
			return p, err
		}
		if m.At == "" {
			continue
		}
		if path.Clean(w.At) == "/" {
			return p, errors.New("its weights go at /, which a native run can't put in a folder of its own")
		}
		known = append(known, path.Clean(w.At))
		if layoutOf(w) == "hub" {
			hubAt := path.Dir(m.At)
			// vLLM looks repos up in one cache; two would leave one out.
			if hubRoot != "" && hubRoot != hubAt {
				return p, fmt.Errorf("its weights use two Hugging Face caches (%s and %s), and vLLM reads only one outside the container", hubRoot, hubAt)
			}
			if hubRoot == "" {
				p.Env = append(p.Env, "HF_HUB_CACHE="+under(hubAt), "HF_HOME="+under(path.Dir(hubAt)))
			}
			hubRoot = hubAt
			known = append(known, hubAt)
		}
	}
	for _, f := range s.Files {
		known = append(known, f.At)
	}
	inView := func(abs string) bool {
		for _, k := range known {
			if abs == k || strings.HasPrefix(abs, strings.TrimSuffix(k, "/")+"/") {
				return true
			}
		}
		return false
	}
	// Every absolute path is one the container would have had, and
	// becomes the same path in the run's view.
	rewrite := func(what, v string) (string, error) {
		for _, m := range absPathRE.FindAllStringSubmatch(v, -1) {
			if path.Clean(m[1]) != strings.TrimSuffix(m[1], "/") && m[1] != "/" {
				return "", fmt.Errorf("%s names %s, which isn't a plain path", what, m[1])
			}
			if !inView(path.Clean(m[1])) {
				return "", fmt.Errorf("%s names %s, a path in its container that AFK doesn't provide; outside the container it would be a path on this machine", what, m[1])
			}
		}
		return rewritePaths(v, known, under), nil
	}
	p.Argv = []string{bin}
	args := s.Args
	for i := 0; i < len(args); i++ {
		a := args[i]
		_, val, eq := strings.Cut(a, "=")
		// vLLM reads --a_b as --a-b, and argparse takes a prefix of an
		// option for the option: the policy goes by the name it reads.
		name := optName(a)
		if strings.HasPrefix(a, "-") {
			for _, full := range []string{"--host", "--port"} {
				if name != full && len(name) > 3 && strings.HasPrefix(full, name) {
					return p, fmt.Errorf("its argument %s is short for %s, which AFK sets itself", name, full)
				}
			}
			for full := range nativeRefused {
				if name != full && len(name) > 3 && strings.HasPrefix(full, name) {
					return p, fmt.Errorf("its argument %s may be read as %s, which AFK runs only in its container", name, full)
				}
			}
			if why, bad := nativeRefused[name]; bad {
				if why == "" {
					v := val
					if !eq && i+1 < len(args) {
						v = args[i+1]
					}
					if v == "ray" {
						return p, errors.New("it uses Ray, whose services listen beyond this machine")
					}
				} else {
					return p, fmt.Errorf("it uses %s, which %s; AFK runs it only in its container", name, why)
				}
			}
			if name == "--trust-remote-code" {
				p.Notes = append(p.Notes, "--trust-remote-code runs the model repo's own Python as you, with no container around it")
			}
		}
		if name == "--host" || name == "--port" {
			if !eq {
				i++
			}
			continue
		}
		r, err := rewrite("its argument "+a, a)
		if err != nil {
			return p, err
		}
		p.Argv = append(p.Argv, r)
	}
	// Last, so nothing before them wins.
	p.Argv = append(p.Argv, "--host", "127.0.0.1", "--port", strconv.Itoa(hostPort))
	for _, kv := range s.SortedEnv() {
		k, v, _ := strings.Cut(kv, "=")
		if !nativeEnvOK.MatchString(k) || nativeEnvRefused[k] {
			return p, fmt.Errorf("it sets %s, which outside its container would change what runs on this machine", k)
		}
		r, err := rewrite("its "+k, v)
		if err != nil {
			return p, err
		}
		p.Env = append(p.Env, k+"="+r)
	}
	// After the recipe's: the weights are here, and every helper vLLM
	// starts talks over loopback only.
	p.Env = append(p.Env, "HF_HUB_OFFLINE=1", "VLLM_HOST_IP=127.0.0.1", "MASTER_ADDR=127.0.0.1", "NCCL_SOCKET_IFNAME=lo", "GLOO_SOCKET_IFNAME=lo")
	if len(s.Flags) > 0 || s.Shm != "" {
		p.Notes = append(p.Notes, "the recipe's container settings (shm size, ulimits and the like) don't apply outside it")
	}
	return p, nil
}

// MakeView writes the run's view: its folder made afresh, the recipe's
// files in it, and a link at each place a container run would mount.
func (s Spec) MakeView(p NativePlan) error {
	if err := os.RemoveAll(p.Root); err != nil {
		return err
	}
	if err := s.WriteFiles(filepath.Dir(p.Root)); err != nil {
		return err
	}
	for _, l := range p.Links {
		if err := os.MkdirAll(filepath.Dir(l.At), 0o700); err != nil {
			return err
		}
		if err := os.Symlink(l.Host, l.At); err != nil {
			return err
		}
	}
	return nil
}

// replacePath replaces the container path at with host wherever it
// stands as a whole path (alone, or followed by / or the end of a
// quoted value) in a.
func replacePath(a, at, host string) string {
	return rewritePaths(a, []string{at}, func(string) string { return host })
}

// rewritePaths puts host(k) for each container path k in known wherever
// k stands as a whole path in a, in one pass over a: what one
// replacement puts in is never matched again, and the longest path wins
// where several start at one place.
func rewritePaths(a string, known []string, host func(string) string) string {
	ks := make([]string, 0, len(known))
	for _, k := range known {
		if k != "" && k != "/" {
			ks = append(ks, k)
		}
	}
	sort.SliceStable(ks, func(i, j int) bool { return len(ks[i]) > len(ks[j]) })
	var b strings.Builder
	for i := 0; i < len(a); {
		if i == 0 || pathStart(a[i-1]) {
			hit := ""
			for _, k := range ks {
				end := i + len(k)
				if strings.HasPrefix(a[i:], k) && (end == len(a) || a[end] == '/' || pathEnd(a[end])) {
					hit = k
					break
				}
			}
			if hit != "" {
				b.WriteString(host(hit))
				i += len(hit)
				continue
			}
		}
		b.WriteByte(a[i])
		i++
	}
	return b.String()
}

// pathStart and pathEnd are the characters a path may follow or end
// at: those absPathRE takes for a boundary, so every path it checks is
// one rewritePaths can replace.
func pathStart(c byte) bool { return isSpace(c) || strings.IndexByte("=\"':,", c) >= 0 }
func pathEnd(c byte) bool   { return isSpace(c) || strings.IndexByte("\"',", c) >= 0 }
func isSpace(c byte) bool   { return strings.IndexByte(" \t\n\v\f\r", c) >= 0 }

// NativeRef is a native run's ID: its pid and the identity that tells it
// from a later process with that pid.
func NativeRef(pid int, ident string) string { return strconv.Itoa(pid) + " " + ident }

func parseNativeRef(ref string) (int, string, bool) {
	p, ident, ok := strings.Cut(ref, " ")
	pid, err := strconv.Atoi(p)
	if !ok || err != nil || pid <= 0 || ident == "" {
		return 0, "", false
	}
	return pid, ident, true
}

// LogFile is where a native run of the recipe called name writes.
func LogFile(state, name string) string { return filepath.Join(Dir(state), name+".log") }

// tailFile is the last n lines of a file ("" when unreadable).
func tailFile(p string, n int) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	// Only the last MiB: a log of a long run can be gigabytes.
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	off := int64(0)
	if st.Size() > 1<<20 {
		off = st.Size() - 1<<20
	}
	b, err := io.ReadAll(io.NewSectionReader(f, off, 1<<20))
	if err != nil && len(b) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// compileErrRE is a C/C++/CUDA compiler's error line.
var compileErrRE = regexp.MustCompile(`(?:#error\b|\berror: |\(\d+\): error\b)`)

// causeRE is a Python exception line: "ValueError: ...".
var causeRE = regexp.MustCompile(`^(?:[\w.]+\.)?(\w+(?:Error|Exception)): (.+)$`)

// NativeCause is the root error a failed native run of name logged: its
// last exception line that isn't vLLM's own "Engine core initialization
// failed" wrapper ("" when there is none).
//
// A kernel build that failed (FlashInfer's, say) logs the compiler's
// error long before Python's "Ninja build failed": the first such line
// is put in its place.
func NativeCause(state, name string) string {
	lines := strings.Split(tailFile(LogFile(state, name), 400), "\n")
	cause, compile := "", ""
	for _, l := range lines {
		// Drop the prefix vLLM's processes put on each line.
		if i := strings.Index(l, "] "); i >= 0 && strings.HasPrefix(l, "(") {
			l = l[i+2:]
		}
		l = strings.TrimSpace(l)
		if compile == "" && compileErrRE.MatchString(l) {
			compile = l
		}
		if m := causeRE.FindStringSubmatch(l); m != nil && !strings.Contains(l, "Engine core initialization failed") {
			cause = l
		}
	}
	if compile != "" && strings.Contains(cause, "build failed") {
		if i := strings.Index(cause, "build failed"); i >= 0 {
			cause = cause[:i+len("build failed")]
		}
		cause += "; the compiler said: " + compile
	}
	return cause
}

// NativeLogs are the last n lines a native run of name wrote.
func NativeLogs(state, name string, n int) string { return tailFile(LogFile(state, name), n) }

// ClaimVenv holds the venv for vLLM v while a run installs it or starts
// on it, or while afk local vllm rm deletes it: one at a time.
func ClaimVenv(data, v string) (release func(), err error) {
	dir := filepath.Join(data, "vllm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, v+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if !tryLock(f) {
		_ = f.Close()
		return nil, fmt.Errorf("another afk local run is installing or starting vLLM %s, or it is being removed; try again when that's done", v)
	}
	return func() { unlock(f); _ = f.Close() }, nil
}
