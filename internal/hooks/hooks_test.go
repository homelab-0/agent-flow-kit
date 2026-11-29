package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

func TestArgsFillsThePlaceholders(t *testing.T) {
	exit, secs := 0, int64(125)
	e := Event{Event: "run.end", CLI: "claude", Model: "opus", Exit: &exit, DurationS: &secs, Text: "line one\nline two"}
	got := Args([]string{"{cli}", "{cli} / {model}", "{exit} in {duration}", "{text}", "{unknown}", "{pool}"}, e)
	want := []string{"{cli}", "claude / opus", "0 in 2m 5s", "line one line two", "{unknown}", ""}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if got := Args([]string{"x", "[{exit}|{duration}]"}, Event{Event: "run.start"}); got[1] != "[|]" {
		t.Errorf("fields the event lacks: %q", got[1])
	}
}

func TestFireRunsTheMatchingHooksWithTheEventOnStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "got.json")
	r := &Runner{StateDir: dir, Hooks: []config.Hook{
		{On: "run.end", Run: []string{"sh", "-c", `cat > "$1"; echo printed "$2"`, "sh", out, "{cli}"}},
		{On: "run.start", Run: []string{"sh", "-c", "exit 9"}},
	}}
	r.Fire(Event{Event: "run.end", CLI: "codex", Text: "codex finished"})
	Wait(5 * time.Second)
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var e Event
	if err := json.Unmarshal(b, &e); err != nil || e.Schema != Schema || e.Event != "run.end" || e.CLI != "codex" || e.At == "" {
		t.Fatalf("%s %v", b, err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, LogFile))
	if !strings.Contains(string(log), "run.end sh -c") || !strings.Contains(string(log), ": ok (") || !strings.Contains(string(log), "    printed codex") {
		t.Errorf("log:\n%s", log)
	}
	if strings.Contains(string(log), "exit 9") {
		t.Errorf("a hook for another event ran:\n%s", log)
	}
}

func TestAHookThatTakesTooLongIsStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	timeout = 300 * time.Millisecond
	defer func() { timeout = Timeout }()
	dir := t.TempDir()
	r := &Runner{StateDir: dir, Hooks: []config.Hook{{On: "needs.you", Run: []string{"sh", "-c", "sleep 30 & sleep 30"}}}}
	start := time.Now()
	res := r.Test(Event{Event: "needs.you"})
	if len(res) != 1 || !strings.Contains(res[0].Err, "stopped after") || time.Since(start) > 5*time.Second {
		t.Fatalf("%+v after %s", res, time.Since(start))
	}
}

func TestAMissingProgramIsLoggedNotFatal(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{StateDir: dir, Hooks: []config.Hook{{On: "limit.alert", Run: []string{"afk-no-such-program-here"}}}}
	res := r.Test(Event{Event: "limit.alert", Text: "Claude plan at 80%"})
	if len(res) != 1 || res[0].Err == "" {
		t.Fatalf("%+v", res)
	}
	log, _ := os.ReadFile(filepath.Join(dir, LogFile))
	if !strings.Contains(string(log), "limit.alert afk-no-such-program-here") {
		t.Errorf("log:\n%s", log)
	}
}

func TestWhatAHookLeavesRunningIsStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	r := &Runner{Hooks: []config.Hook{{On: "run.end", Run: []string{"sh", "-c", `sleep 7777 & echo $! > "$1"; echo bye`, "sh", pidFile}}}}
	start := time.Now()
	res := r.Test(Event{Event: "run.end"})
	if len(res) != 1 || res[0].Err != "" || strings.TrimSpace(res[0].Output) != "bye" || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v after %s", res, time.Since(start))
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, err := os.FindProcess(pid); err != nil || p.Signal(syscall.Signal(0)) != nil {
			return
		}
		// Killed but not yet reaped (a container's init may never reap
		// it) is stopped too.
		if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
			if f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:])); len(f) > 0 && f[0] == "Z" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the background child %d is still running", pid)
}

func TestAChattyHookKeepsOnlyTheStartOfItsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	r := &Runner{Hooks: []config.Hook{{On: "run.end", Run: []string{"sh", "-c", "i=0; while [ $i -lt 2000 ]; do echo 0123456789; i=$((i+1)); done"}}}}
	res := r.Test(Event{Event: "run.end"})
	if len(res) != 1 || res[0].Err != "" || len(res[0].Output) > maxOutput+10 || !strings.HasSuffix(res[0].Output, "[cut]") {
		t.Fatalf("%d bytes, err %q", len(res[0].Output), res[0].Err)
	}
}
