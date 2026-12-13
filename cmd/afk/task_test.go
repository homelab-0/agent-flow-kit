package main

import (
	"bytes"
	"encoding/json"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"strings"
	"testing"
)

func TestTaskSwitchAndFollow(t *testing.T) {
	h, _, _ := hereWith(t, "")
	first := h.began(t, "claude")
	_, second, _, _ := h.send(t, "private followup", engine.RouteFlags{}, first)
	hd, _, _ := h.switchNow(t, "codex", second)
	if hd == nil {
		t.Fatal("no switch")
	}
	h.handoff = hd
	ran, next, _, _ := h.send(t, "private continuation", engine.RouteFlags{}, nil)
	if ran == nil || next == nil || ran.rec.Previous != second.last || ran.rec.Task != first.first {
		t.Fatal("missing switch link")
	}
	final, _, _, _ := h.send(t, "carry on", engine.RouteFlags{}, next)
	if final == nil || final.rec.Previous != ran.rec.ID {
		t.Fatal("missing followup")
	}
	var out, errOut bytes.Buffer
	if runsCmd([]string{"task", final.rec.ID, "--json"}, &out, &errOut) != 0 {
		t.Fatal(errOut.String())
	}
	var trace taskHistory
	if err := json.Unmarshal(out.Bytes(), &trace); err != nil || len(trace.Turns) != 4 || trace.Task != first.first {
		t.Fatal(out.String())
	}
	for i, want := range []string{"start", "turn", "switch", "turn"} {
		if trace.Turns[i].Via != want {
			t.Fatal(out.String())
		}
	}
	if strings.Contains(out.String(), hd.Path) || strings.Contains(out.String(), "private") || strings.Contains(out.String(), next.session) {
		t.Fatal("history leaked private data")
	}
	out.Reset()
	if runsCmd([]string{"task", second.last}, &out, &errOut) != 0 || !strings.Contains(out.String(), first.first) || strings.Contains(out.String(), "codex") {
		t.Fatalf("wrong trace: %s / %s", out.String(), errOut.String())
	}
	fresh, _, _, _ := h.send(t, "fresh", engine.RouteFlags{Harness: "claude"}, nil)
	if fresh == nil || fresh.rec.Task != fresh.rec.ID || fresh.rec.Previous != "" {
		t.Fatal("unrelated task joined")
	}
}

func TestTaskInvalidHistory(t *testing.T) {
	dir := t.TempDir()
	for _, rec := range []runrec.Record{
		{ID: "r-a", Task: "r-root", Previous: "r-b"},
		{ID: "r-b", Task: "r-root", Previous: "r-a"},
		{ID: "r-c", Task: "r-c"},
		{ID: "r-d", Task: "r-root", Previous: "r-c"},
		{ID: "r-e", Task: "r-root", Previous: "r-missing"},
		{ID: "r-f"},
	} {
		if _, err := runrec.Write(dir, rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"r-a", "r-d", "r-e", "r-f", "r-../a"} {
		if _, err := traceTask(dir, id); err == nil {
			t.Fatalf("accepted %s", id)
		}
	}
}
