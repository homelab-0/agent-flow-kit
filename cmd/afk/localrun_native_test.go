//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
)

func TestLocalRunNative(t *testing.T) {
	f, c := setupRun(t)
	markPulled(t, f)
	snap := modelStore(f.e).SnapshotDir("org/model", "0123456789abcdef0123456789abcdef01234567")
	_ = os.MkdirAll(snap, 0o755)
	_ = os.WriteFile(filepath.Join(snap, "config.json"), []byte("{}"), 0o644)
	runLookPath = func(n string) (string, error) { return "/usr/bin/" + n, nil }
	// uv's steps make a venv with a vllm in it.
	inner := runRunner.Stream
	runRunner.Stream = func(ctx context.Context, w io.Writer, bin string, args ...string) error {
		if len(args) > 0 && args[0] == "venv" {
			dir := args[len(args)-1]
			_ = os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "bin", "vllm"), nil, 0o755)
		}
		return inner(ctx, w, bin, args...)
	}
	var gotArgv, gotEnv []string
	old := nativeStart
	nativeStart = func(argv, env []string, log string, extra ...*os.File) (int, string, error) {
		gotArgv, gotEnv = argv, env
		return localengine.StartDetached([]string{"sleep", "60"}, nil, log, extra...)
	}
	t.Cleanup(func() { nativeStart = old })
	t.Setenv("HF_TOKEN", "secret")

	out, errb, code := runLocal("run", "model-vllm", "--native", "--dry-run")
	if code != 0 || !strings.Contains(out, "natively") || !strings.Contains(out, "vllm==0.30.0 --torch-backend=auto") || !strings.Contains(out, "--host 127.0.0.1") || strings.Contains(out, "secret") {
		t.Fatalf("dry run %d %q %q", code, out, errb)
	}
	if c.called("venv") != nil {
		t.Fatal("a dry run installed vLLM")
	}
	if _, errb, code := runLocal("run", "model-vllm", "--native", "--runtime", "docker"); code != 2 || !strings.Contains(errb, "--runtime doesn't apply") {
		t.Errorf("--native --runtime: %d %q", code, errb)
	}
	out, errb, code = runLocal("run", "model-vllm", "--native", "-y")
	if code != 0 || !strings.Contains(out, "model-vllm is up at http://127.0.0.1:") {
		t.Fatalf("run %d %q %q", code, out, errb)
	}
	if c.called("venv") == nil || c.called("pip") == nil {
		t.Errorf("install steps %q", c.calls)
	}
	dir := localrun.VenvDir(config.DataDir(f.e.Home, f.e.Getenv), "0.30.0")
	if !localrun.VenvReady(dir) {
		t.Error("the venv isn't marked ready")
	}
	if len(gotArgv) < 3 || gotArgv[0] != localrun.VenvBin(dir) || gotArgv[1] != "serve" || gotArgv[2] != "org/model" || !slices.Contains(gotArgv, "127.0.0.1") {
		t.Errorf("argv %q", gotArgv)
	}
	if !slices.Contains(gotEnv, "HF_TOKEN=") || !slices.Contains(gotEnv, "HF_HUB_DISABLE_IMPLICIT_TOKEN=1") || !slices.Contains(gotEnv, "VLLM_HOST_IP=127.0.0.1") || !slices.Contains(gotEnv, "HF_HUB_OFFLINE=1") || !slices.Contains(gotEnv, "VIRTUAL_ENV="+dir) {
		t.Errorf("env %q", gotEnv)
	}
	if c.called("run") != nil {
		t.Error("a native run started a container")
	}
	// A second run is refused while the first runs.
	if _, errb, code := runLocal("run", "model-vllm", "--native", "-y"); code != 1 || !strings.Contains(errb, "already there (running)") {
		t.Errorf("second run %d %q", code, errb)
	}
	if out, _, _ := runLocal("ps"); !strings.Contains(out, "model-vllm") || !strings.Contains(out, "running") {
		t.Errorf("ps %q", out)
	}
	// The running server holds it: listed as in use, not ready.
	if out, _, code := runLocal("vllm"); code != 0 || !strings.Contains(out, "0.30.0") || !strings.Contains(out, "in use") {
		t.Errorf("vllm list %d %q", code, out)
	}
	if _, errb, code := runLocal("vllm", "rm", "0.30.0"); code != 1 || !strings.Contains(errb, "afk local stop model-vllm first") {
		t.Errorf("rm while running %d %q", code, errb)
	}
	if out, errb, code := runLocal("stop", "model-vllm"); code != 0 {
		t.Fatalf("stop %d %q %q", code, out, errb)
	}
	if len(localrun.Records(f.e.State)) != 0 {
		t.Error("the record stayed after stop")
	}
	// Installed once: the next run doesn't install again.
	c.calls = nil
	if _, errb, code := runLocal("run", "model-vllm", "--native", "-y", "--no-wait"); code != 0 || c.called("venv") != nil {
		t.Errorf("rerun %d %q %q", code, errb, c.calls)
	}
	// A server this state folder has no record of (another AFK state
	// folder's) still holds the environment.
	recs := localrun.Records(f.e.State)
	if len(recs) != 1 {
		t.Fatalf("records %v", recs)
	}
	_ = localrun.Forget(f.e.State, recs[0].Name)
	if _, errb, code := runLocal("vllm", "rm", "0.30.0"); code != 1 || !strings.Contains(errb, "still runs") {
		t.Errorf("rm while another folder's server runs %d %q", code, errb)
	}
	if _, err := localrun.StopRecord(context.Background(), localrun.Runner{}, recs[0]); err != nil {
		t.Fatal(err)
	}
	if out, _, code := runLocal("vllm"); code != 0 || !strings.Contains(out, "ready") || strings.Contains(out, "in use") {
		t.Errorf("vllm list after stop %d %q", code, out)
	}
	if out, _, code := runLocal("vllm", "rm", "0.30.0"); code != 0 || localrun.VenvReady(dir) {
		t.Errorf("rm %d %q", code, out)
	}
}

// The system's toolkit is CUDA_HOME, never the nvcc vLLM's own
// dependencies put in its venv.
func TestFindCUDASkipsVenv(t *testing.T) {
	venv := t.TempDir()
	sys := t.TempDir()
	for _, d := range []string{venv, sys} {
		if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "bin", "nvcc"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := runLookPath
	t.Cleanup(func() { runLookPath = old })
	t.Setenv("CUDA_PATH", "")
	runLookPath = func(string) (string, error) { return filepath.Join(venv, "bin", "nvcc"), nil }
	t.Setenv("CUDA_HOME", sys)
	if got := findCUDA(venv); got != sys {
		t.Errorf("venv nvcc first on PATH: %q", got)
	}
	runLookPath = func(string) (string, error) { return filepath.Join(sys, "bin", "nvcc"), nil }
	t.Setenv("CUDA_HOME", "")
	if got := findCUDA(venv); got != sys {
		t.Errorf("system nvcc on PATH: %q", got)
	}
	t.Setenv("CUDA_HOME", venv)
	runLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if got := findCUDA(venv); got != "" && got != "/usr/local/cuda" && got != "/opt/cuda" {
		t.Errorf("only the venv's: %q", got)
	}
}

func TestPathFirstOnce(t *testing.T) {
	sep := string(os.PathListSeparator)
	got := pathFirst(filepath.Clean("/opt/cuda/bin"), strings.Join([]string{"/venv/bin", "/opt/cuda/bin/", "/usr/bin"}, sep))
	if want := strings.Join([]string{filepath.Clean("/opt/cuda/bin"), "/venv/bin", "/usr/bin"}, sep); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPathFirstThroughALink(t *testing.T) {
	sep := string(os.PathListSeparator)
	d := t.TempDir()
	real := filepath.Join(d, "cuda-12", "bin")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d, "cuda-12"), filepath.Join(d, "cuda")); err != nil {
		t.Skip(err)
	}
	got := pathFirst(real, strings.Join([]string{"/usr/bin", filepath.Join(d, "cuda", "bin")}, sep))
	if want := strings.Join([]string{real, "/usr/bin"}, sep); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
