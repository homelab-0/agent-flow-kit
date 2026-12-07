package localrun

import (
	"errors"
	"fmt"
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

// NativeArgv is the command and the environment that run s outside its
// image with bin (a venv's vllm), serving on 127.0.0.1:hostPort. hub is
// AFK's Hugging Face cache; snapshot finds a pulled weight set's files;
// filesDir is where the recipe's files are written. The paths the recipe
// gives inside the container are replaced by the places they come from
// here, the same places a container run mounts.
func (s Spec) NativeArgv(bin string, hostPort int, hub string, snapshot func(repo, rev string) string, filesDir string) ([]string, []string, error) {
	if _, err := s.NativeVersion(); err != nil {
		return nil, nil, err
	}
	// The same check a container run makes: every weight file is here.
	if _, err := s.mounts(snapshot); err != nil {
		return nil, nil, err
	}
	var maps []Mount
	for _, w := range s.Weights {
		m, err := mountFor(w, hub)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case m.At == "":
		case layoutOf(w) == "hub":
			maps = append(maps, m)
			if hubAt := path.Dir(m.At); hubAt != "/" {
				maps = append(maps, Mount{At: hubAt, Host: hub})
				// The HF_HOME around it, when the cache here sits in one too.
				if home := path.Dir(hubAt); path.Base(hubAt) == "hub" && home != "/" && filepath.Base(hub) == "hub" {
					maps = append(maps, Mount{At: home, Host: filepath.Dir(hub)})
				}
			}
		default:
			maps = append(maps, Mount{At: m.At, Host: snapshot(w.Repo, w.Revision)})
		}
	}
	for _, f := range s.Files {
		maps = append(maps, Mount{At: f.At, Host: filepath.Join(filesDir, s.Name, filepath.FromSlash(strings.TrimPrefix(f.At, "/")))})
	}
	// The longest container path first, so /models/a/b goes before /models/a.
	sort.SliceStable(maps, func(i, j int) bool { return len(maps[i].At) > len(maps[j].At) })
	rewrite := func(a string) string {
		for _, m := range maps {
			a = replacePath(a, m.At, m.Host)
		}
		return a
	}
	argv := []string{bin}
	host, port := false, false
	args := s.Args
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, eq := strings.Cut(a, "=")
		switch name {
		case "--host":
			host = true
			argv = append(argv, "--host", "127.0.0.1")
			if !eq {
				i++
			}
			continue
		case "--port":
			port = true
			argv = append(argv, "--port", strconv.Itoa(hostPort))
			if !eq {
				i++
			}
			continue
		}
		argv = append(argv, rewrite(a))
	}
	if !host {
		argv = append(argv, "--host", "127.0.0.1")
	}
	if !port {
		argv = append(argv, "--port", strconv.Itoa(hostPort))
	}
	env := []string{"HF_HUB_CACHE=" + hub}
	for _, kv := range s.SortedEnv() {
		k, v, _ := strings.Cut(kv, "=")
		if k == "HF_HUB_CACHE" || k == "HUGGINGFACE_HUB_CACHE" {
			continue
		}
		env = append(env, k+"="+rewrite(v))
	}
	return argv, env, nil
}

// replacePath replaces the container path at with host wherever it
// stands as a whole path (alone, or followed by / or the end of a
// quoted value) in a.
func replacePath(a, at, host string) string {
	if at == "" || at == "/" {
		return a
	}
	var b strings.Builder
	for {
		i := strings.Index(a, at)
		if i < 0 {
			b.WriteString(a)
			return b.String()
		}
		end := i + len(at)
		startOK := i == 0 || strings.ContainsRune(" =\"':,", rune(a[i-1]))
		endOK := end == len(a) || strings.ContainsRune("/ \"',", rune(a[end]))
		b.WriteString(a[:i])
		if startOK && endOK {
			b.WriteString(host)
		} else {
			b.WriteString(at)
		}
		a = a[end:]
	}
}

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
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if len(b) > 1<<20 {
		b = b[len(b)-1<<20:]
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// NativeLogs are the last n lines a native run of name wrote.
func NativeLogs(state, name string, n int) string { return tailFile(LogFile(state, name), n) }
