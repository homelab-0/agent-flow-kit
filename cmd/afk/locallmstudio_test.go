package main

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

func lmStudioRunning() localengine.Info {
	return localengine.Info{Name: "lmstudio", Display: "LM Studio", Engine: "lmstudio", Installed: true, Bin: "lms",
		Path: "/home/u/.lmstudio/bin/lms", Launch: "/home/u/.lmstudio/bin/lms", Version: "0.0.47", Method: "script",
		MethodText: "llmster (LM Studio's install script)", Port: 1234, URL: "http://127.0.0.1:1234", Running: true,
		Store: "/home/u/.lmstudio/models", Models: []string{"qwen/qwen3-8b"}}
}

func TestResolveLMStudio(t *testing.T) {
	for arg, eng := range map[string]string{"lmstudio:qwen/qwen3-8b": "", "qwen/qwen3-8b": "lmstudio", "qwen3-8b@q4_k_m": "lmstudio", "https://huggingface.co/Qwen/Qwen3-8B-GGUF": "lmstudio"} {
		got, err := resolvePullTarget(arg, eng, nil)
		if err != nil || got.Engine != "lmstudio" || strings.HasPrefix(got.Model, "lmstudio:") {
			t.Errorf("%s --engine %q: %+v %v", arg, eng, got, err)
		}
	}
	if _, err := resolvePullTarget("lmstudio:x", "ollama", nil); err == nil {
		t.Error("lmstudio: with --engine ollama passed")
	}
	for _, bad := range []string{"--evil", "a b", "x;rm -rf ~", "a/b/c", "http://huggingface.co/a/b", "https://evil.example/a/b", "a@b@c", ""} {
		if _, err := resolvePullTarget(bad, "lmstudio", nil); err == nil {
			t.Errorf("%q passed as a model name", bad)
		}
	}
}

func TestLocalPullLMStudio(t *testing.T) {
	setupPull(t, lmStudioRunning())
	var got []string
	autos := []bool{}
	old := lmsGet
	lmsGet = func(_ context.Context, lms, model string, auto bool, out io.Writer) error {
		got = append(got, lms, model)
		autos = append(autos, auto)
		_, _ = io.WriteString(out, "Downloading 5 GB...\n")
		return nil
	}
	t.Cleanup(func() { lmsGet = old })
	out, errb, code := runLocal("pull", "lmstudio:qwen/qwen3-8b", "--dry-run")
	if code != 0 || !strings.Contains(out, "lms get qwen/qwen3-8b") || !strings.Contains(out, "asks too") || !strings.Contains(out, "/home/u/.lmstudio/models") || strings.Contains(out, "load it once") || len(got) != 0 {
		t.Fatalf("dry run %d %q %q", code, out, errb)
	}
	out, errb, code = runLocal("pull", "qwen/qwen3-8b", "--engine", "lmstudio", "-y")
	if code != 0 || len(autos) != 1 || !autos[0] || strings.Join(got, " ") != "/home/u/.lmstudio/bin/lms qwen/qwen3-8b" || !strings.Contains(errb, "Downloading 5 GB") || !strings.Contains(out, "Downloaded qwen/qwen3-8b into LM Studio") {
		t.Fatalf("pull %d %q %q %v", code, out, errb, got)
	}
	if _, errb, code := runLocal("load", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "lms load --estimate-only") {
		t.Errorf("load %d %q", code, errb)
	}
	if _, errb, code := runLocal("rm", "lmstudio:qwen/qwen3-8b", "-y"); code != 1 || !strings.Contains(errb, "My Models") {
		t.Errorf("rm %d %q", code, errb)
	}
}

func TestDescribeLMStudio(t *testing.T) {
	in := lmStudioRunning()
	if d := describeEngine(in); d.CanStop {
		t.Error("a server AFK didn't start can be stopped")
	}
	in.Started = true
	if d := describeEngine(in); !d.CanStop {
		t.Error("a server AFK started can't be stopped")
	}
}

// LM Studio's server needn't run to pull (lms get starts its daemon);
// load says why not before anything else.
func TestLocalPullLMStudioServerDown(t *testing.T) {
	in := lmStudioRunning()
	in.Running = false
	setupPull(t, in)
	old := lmsGet
	lmsGet = func(context.Context, string, string, bool, io.Writer) error { return nil }
	t.Cleanup(func() { lmsGet = old })
	if out, errb, code := runLocal("pull", "lmstudio:qwen/qwen3-8b", "-y"); code != 0 {
		t.Fatalf("pull %d %q %q", code, out, errb)
	}
	if _, errb, code := runLocal("load", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "estimate-only") {
		t.Errorf("load %d %q", code, errb)
	}
}

func TestTailBuf(t *testing.T) {
	var b tailBuf
	_, _ = io.WriteString(&b, strings.Repeat("x", 3000)+"\nError: no model found \x1b[31mfor x\r\n")
	if got := b.last(); got != "Error: no model found [31mfor x" {
		t.Errorf("%q", got)
	}
}

func TestRemoveLMStudioRefused(t *testing.T) {
	man, _ := localengine.Lookup("lmstudio")
	in := lmStudioRunning()
	in.ByAFK, in.Method = true, "winget"
	if s := engineRemoveLeftToYou(man, in); !strings.Contains(s, "holds your LM Studio settings") || !strings.Contains(s, "/home/u/.lmstudio") {
		t.Errorf("%q", s)
	}
}
