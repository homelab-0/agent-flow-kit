package core

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
)

type hookLog struct {
	mu  sync.Mutex
	evs []hooks.Event
}

func (l *hookLog) Fire(e hooks.Event) { l.mu.Lock(); l.evs = append(l.evs, e); l.mu.Unlock() }

func (l *hookLog) names() string {
	var out []string
	for _, e := range l.evs {
		out = append(out, e.Event)
	}
	return strings.Join(out, " ")
}

func TestPrintFiresTheRunHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	first := ""
	c, _, _ := printCore(t, func(argv []string) ([]byte, []byte, int) {
		h := filepath.Base(argv[0])
		if first == "" || h == first {
			first = h
			return []byte(`{"type":"result","is_error":true,"result":"429 rate limit exceeded"}`), nil, 1
		}
		return []byte(`{"type":"result","is_error":false,"result":"done"}` + "\n"), nil, 0
	})
	log := &hookLog{}
	c.Hooks = log
	res, err := c.Print(context.Background(), PrintRequest{Where: "print", Prompt: "fix the failing test"}, nil)
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if got := log.names(); got != "route.chosen run.start run.start run.end" {
		t.Fatalf("events %q", got)
	}
	end := log.evs[3]
	if end.Outcome != "ok" || end.Exit == nil || *end.Exit != 0 || end.CLI != res.Route.Harness || end.Where != "print" || len(end.Tried) != 2 || !strings.Contains(end.Text, "finished in") {
		t.Errorf("run.end %+v", end)
	}
	for _, e := range log.evs {
		if strings.Contains(e.Text, "fix the failing test") {
			t.Errorf("the prompt reached a hook: %+v", e)
		}
	}
}

func TestPrintFiresFailedAndNeedsYou(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, func([]string) ([]byte, []byte, int) { return nil, []byte("boom"), 3 })
	log := &hookLog{}
	c.Hooks = log
	if _, err := c.Print(context.Background(), PrintRequest{Where: "here", Prompt: "hi", Flags: engine.RouteFlags{Harness: "codex"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := log.names(); got != "route.chosen run.start run.end run.failed needs.you" {
		t.Fatalf("events %q", got)
	}
	if e := log.evs[3]; e.Outcome != "failed" || *e.Exit != 3 || e.Error != "boom" {
		t.Errorf("run.failed %+v", e)
	}
	// Nobody waits on a served call.
	log.evs = nil
	if _, err := c.Print(context.Background(), PrintRequest{Where: "serve", Prompt: "hi", Flags: engine.RouteFlags{Harness: "codex"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := log.names(); got != "route.chosen run.start run.end run.failed" {
		t.Fatalf("served events %q", got)
	}
}
