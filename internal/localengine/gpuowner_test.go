package localengine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

func TestOwners(t *testing.T) {
	root := t.TempDir()
	old := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = old })
	w := func(pid, name, s string) {
		t.Helper()
		d := filepath.Join(root, pid)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 200 is llama-server AFK started; 201 its child. 300 a native vLLM
	// run's worker (parent 299). 400 a process in AFK's container. 500
	// the system's Ollama. 600 python running sglang by hand. 700 a game.
	w("200", "stat", "200 (llama-server) S 1 200")
	w("201", "stat", "201 (llama-server child) S 200 200")
	w("299", "stat", "299 (vllm) S 1 299")
	w("300", "stat", "300 (VLLM::Worker) S 299 299")
	w("400", "stat", "400 (python3) S 1 400")
	w("400", "cgroup", "0::/system.slice/docker-abcdef0123456789abcdef.scope\n")
	w("500", "stat", "500 (ollama) S 1 500")
	w("500", "comm", "ollama\n")
	// 510: the llama-server Ollama 0.40 runs a model in.
	w("510", "stat", "510 (llama-server) S 500 500")
	w("510", "comm", "llama-server\n")
	w("600", "stat", "600 (python3) S 1 600")
	w("600", "cmdline", "python3\x00-m\x00sglang.launch_server\x00--model\x00x")
	w("700", "stat", "700 (Game) S 1 700 700")
	w("320", "stat", "320 (VLLM::Worker) S 1 320 320")
	// 810: a game under a script whose name has "vllm" in it.
	w("800", "stat", "800 (bash) S 1 800 800")
	w("800", "comm", "bash\n")
	w("800", "cmdline", "bash\x00/home/u/run-vllm-and-game.sh")
	w("810", "stat", "810 (Game) S 800 800 800")
	// 830: a CUDA program under a #! script: the kernel sets the script's
	// comm to its file name (cut to 15 bytes), here run-vllm-test.s.
	w("820", "stat", "820 (run-vllm-test.s) S 1 820 820")
	w("820", "comm", "run-vllm-test.s\n")
	w("820", "cmdline", "/bin/sh\x00/tmp/run-vllm-test.sh")
	w("830", "stat", "830 (burn) S 820 820 820")
	w("830", "comm", "burn\n")
	// 840: a vLLM engine core someone started by hand.
	w("840", "stat", "840 (VLLM::EngineCor) S 1 840 840")
	// 310: a vLLM worker whose leader (299) is gone: reparented to init,
	// still in 299's group.
	w("310", "stat", "310 (VLLM::Worker) S 1 299 299")
	started := []StartedServer{{Name: "llama.cpp", Display: "llama.cpp", PID: 200}}
	runs := []RunRef{{Name: "qwen-vllm", PID: 299}, {Name: "lfm-sglang", ContainerID: "abcdef0123456789abcdef"}, {Name: "gone-leader", Left: []int{320}}}
	ps := []hw.GPUProc{{PID: 201, Name: "llama-server"}, {PID: 300, Name: "VLLM::Worker"}, {PID: 400, Name: "python3"}, {PID: 500, Name: "ollama"}, {PID: 600, Name: "python3"}, {PID: 700, Name: "Game", Kind: "graphics"}, {PID: 310, Name: "VLLM::Worker"}, {PID: 510, Name: "llama-server"}, {PID: 320, Name: "VLLM::Worker"}, {PID: 810, Name: "Game"}, {PID: 830, Name: "burn"}, {PID: 840, Name: "VLLM::EngineCor"}}
	got := Owners("linux", started, runs, ps)
	want := []Owner{
		{OwnerAFK, "llama.cpp, started by AFK"},
		{OwnerAFK, "qwen-vllm, run by AFK"},
		{OwnerAFK, "lfm-sglang, run by AFK in a container"},
		{OwnerEngine, "Ollama, not started by AFK"},
		{OwnerEngine, "SGLang, not started by AFK"},
		{OwnerOther, "another program (graphics)"},
		{OwnerAFK, "qwen-vllm, run by AFK"},
		{OwnerEngine, "Ollama, not started by AFK"},
		{OwnerAFK, "gone-leader, run by AFK"},
		{OwnerOther, "another program"},
		{OwnerOther, "another program"},
		{OwnerEngine, "vLLM, not started by AFK"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", ps[i].PID, got[i], want[i])
		}
	}
	for args, want := range map[string]string{
		"python3\x00-m\x00vllm.entrypoints.openai.api_server": "vLLM",
		"/venv/bin/python\x00/venv/bin/vllm\x00serve\x00m":    "vLLM",
		"python\x00-u\x00-m\x00sglang.launch_server":          "SGLang",
		"python3\x00train.py\x00--note\x00vllm":               "",
		"bash\x00run-vllm-and-game.sh":                        "",
		"/usr/lib/ollama/llama-server\x00--model\x00x":        "llama.cpp",
		"python3.12\x00-m\x00mlx_lm.server":                   "MLX",
	} {
		if got := engineInvoked(strings.Split(args, "\x00")); got != want {
			t.Errorf("%q: %q, want %q", args, got, want)
		}
	}
	// Elsewhere only exact pids and names count.
	got = Owners("darwin", started, runs, []hw.GPUProc{{PID: 200, Name: "x"}, {PID: 9, Name: "ollama"}, {PID: 10, Name: "Python"}})
	if got[0].Kind != OwnerAFK || got[1].Kind != OwnerEngine || got[2].Kind != OwnerOther || got[2].Label != "another program" {
		t.Errorf("darwin %+v", got)
	}
}
