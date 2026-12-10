package localengine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// Who holds a GPU: AFK's own servers, engines someone else started, and
// every other program. It is what tells a GPU AFK may load a model on
// from one a game, a desktop or another tool is using.

// Owner kinds.
const (
	OwnerAFK    = "afk"    // a server AFK started, or one of its workers
	OwnerEngine = "engine" // a model engine AFK didn't start
	OwnerOther  = "other"  // any other program
)

// Owner says whose a program on the GPU is, in words for a person.
type Owner struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// RunRef is a model server `afk local run` started: its native pid, or
// its container's ID.
type RunRef struct {
	Name        string
	PID         int
	ContainerID string
	// Left are workers that outlived the run's first process, each
	// checked to be the run's (localrun.NativeLeft).
	Left []int
}

// StartedServer is an engine's server AFK started that still runs.
type StartedServer struct {
	Name, Display string
	PID           int
}

// Started lists the engines' servers AFK started that still run.
func Started(e Env) []StartedServer {
	var out []StartedServer
	for _, m := range All() {
		if p, ok := readProc(e, m); ok {
			out = append(out, StartedServer{Name: m.Name, Display: m.Display, PID: p.PID})
		}
	}
	return out
}

// procRoot is where the system's process files are (tests replace it).
var procRoot = "/proc"

// enginePrograms are the program names of the engines AFK knows, and
// the word a person knows each by.
var enginePrograms = map[string]string{
	"ollama":       "Ollama",
	"llama-server": "llama.cpp",
	"llama":        "llama.cpp",
	"koboldcpp":    "KoboldCpp",
	"lemond":       "Lemonade",
	"strata":       "Strata",
	"llmster":      "LM Studio",
	"lm studio":    "LM Studio",
	"lm-studio":    "LM Studio",
	"lmstudio":     "LM Studio",
}

// engineWords are words in a Python program's command line that name
// an engine (vLLM, SGLang and MLX run as python).
var engineWords = []struct{ word, label string }{
	{"vllm", "vLLM"},
	{"sglang", "SGLang"},
	{"mlx_lm", "MLX"},
	{"llama_cpp", "llama.cpp"},
}

// Owners says whose each program in ps is: a server AFK started (or a
// worker it spawned, or a process in a container AFK runs), another
// engine, or any other program. started and runs are AFK's records.
func Owners(goos string, started []StartedServer, runs []RunRef, ps []hw.GPUProc) []Owner {
	out := make([]Owner, len(ps))
	for i, p := range ps {
		out[i] = owner(goos, started, runs, p)
	}
	return out
}

func owner(goos string, started []StartedServer, runs []RunRef, p hw.GPUProc) Owner {
	if goos == "linux" {
		// A worker that outlived its leader is no longer under it, but
		// keeps its process group and session: AFK starts each server
		// as the leader of its own.
		chain := ancestors(p.PID)
		pgrp, sid := groups(p.PID)
		ours := func(pid int) bool { return containsPID(chain, pid) || pid == pgrp || pid == sid }
		for _, s := range started {
			if ours(s.PID) {
				return Owner{OwnerAFK, s.Display + ", started by AFK"}
			}
		}
		for _, r := range runs {
			if (r.PID > 0 && ours(r.PID)) || containsPID(r.Left, p.PID) {
				return Owner{OwnerAFK, r.Name + ", run by AFK"}
			}
		}
		if cg := readProcFile(p.PID, "cgroup"); cg != "" {
			for _, r := range runs {
				if len(r.ContainerID) >= 12 && strings.Contains(cg, r.ContainerID) {
					return Owner{OwnerAFK, r.Name + ", run by AFK in a container"}
				}
			}
		}
	} else {
		for _, s := range started {
			if s.PID == p.PID {
				return Owner{OwnerAFK, s.Display + ", started by AFK"}
			}
		}
		for _, r := range runs {
			if r.PID > 0 && r.PID == p.PID {
				return Owner{OwnerAFK, r.Name + ", run by AFK"}
			}
		}
	}
	if label := engineOf(goos, p); label != "" {
		return Owner{OwnerEngine, label + ", not started by AFK"}
	}
	label := "another program"
	if p.Kind == "graphics" || p.Kind == "compute+graphics" {
		label += " (graphics)"
	}
	return Owner{OwnerOther, label}
}

// engineOf names the engine a program belongs to; "" when it isn't one
// AFK knows. On Linux the outermost engine among its parents wins: a
// llama-server that Ollama (or Lemonade, or LM Studio) runs a model in
// is that engine's.
func engineOf(goos string, p hw.GPUProc) string {
	if goos == "linux" {
		chain := ancestors(p.PID)
		for i := len(chain) - 1; i >= 1; i-- {
			comm := strings.TrimSpace(readProcFile(chain[i], "comm"))
			if l := engineNamed(goos, hw.GPUProc{PID: chain[i], Name: comm}); l != "" {
				return l
			}
		}
	}
	return engineNamed(goos, p)
}

// engineNamed names the engine a program is by its own name or (on
// Linux) its command line.
func engineNamed(goos string, p hw.GPUProc) string {
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(p.Name), ".exe"))
	if l, ok := enginePrograms[name]; ok {
		return l
	}
	if l := engineWord(name); l != "" {
		return l
	}
	if goos != "linux" {
		return ""
	}
	return engineInvoked(strings.Split(strings.ToLower(readProcFile(p.PID, "cmdline")), "\x00"))
}

// engineInvoked names the engine a command line runs: its program, or
// for a Python program the module (-m) or script it runs. Words in other
// arguments (a script named run-vllm-and-game.sh passed to bash) don't
// count.
func engineInvoked(args []string) string {
	if len(args) == 0 || args[0] == "" {
		return ""
	}
	prog := filepath.Base(args[0])
	if l, ok := enginePrograms[prog]; ok {
		return l
	}
	target := prog
	if strings.HasPrefix(prog, "python") {
		target = ""
		for i := 1; i < len(args); i++ {
			a := args[i]
			if a == "-m" && i+1 < len(args) {
				target = args[i+1]
				break
			}
			if a != "" && !strings.HasPrefix(a, "-") {
				target = filepath.Base(a)
				break
			}
		}
	}
	return engineWord(target)
}

// engineWord names the engine a program or module name starts with: the
// word itself, or the word then ".", "_", "-" or ":" (vllm.entrypoints,
// sglang_router, VLLM::EngineCore). A word elsewhere in the name (a
// script run-vllm-test.sh, whose comm is run-vllm-test.s) doesn't count.
func engineWord(name string) string {
	for _, w := range engineWords {
		if name == w.word {
			return w.label
		}
		if rest, ok := strings.CutPrefix(name, w.word); ok && strings.ContainsRune(".-_:", rune(rest[0])) {
			return w.label
		}
	}
	return ""
}

func readProcFile(pid int, name string) string {
	if pid <= 0 {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), name))
	if err != nil {
		return ""
	}
	// A command line can be long; the start says what program it is.
	if len(b) > 4096 {
		b = b[:4096]
	}
	return string(b)
}

// ancestors is pid and its parents, nearest first, up to 32 of them.
func ancestors(pid int) []int {
	var out []int
	for i := 0; i < 32 && pid > 1; i++ {
		out = append(out, pid)
		pid = parentPID(pid)
	}
	return out
}

// statFields are /proc/<pid>/stat's fields after the command, which is
// in parentheses and may hold spaces: state, ppid, pgrp, session, ...
func statFields(pid int) []string {
	s := readProcFile(pid, "stat")
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return nil
	}
	return strings.Fields(s[i+1:])
}

// parentPID reads a process's parent.
func parentPID(pid int) int {
	f := statFields(pid)
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

// groups reads a process's group and session (0 when unread). Group 1
// or session 1 is init's and says nothing.
func groups(pid int) (pgrp, sid int) {
	f := statFields(pid)
	if len(f) < 4 {
		return 0, 0
	}
	pgrp, _ = strconv.Atoi(f[2])
	sid, _ = strconv.Atoi(f[3])
	if pgrp <= 1 {
		pgrp = 0
	}
	if sid <= 1 {
		sid = 0
	}
	return pgrp, sid
}

func containsPID(ps []int, pid int) bool {
	for _, p := range ps {
		if p == pid {
			return true
		}
	}
	return false
}
