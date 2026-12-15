package main

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestNoToolsReportedOnCompletedTurns(t *testing.T) {
	const read = `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","id":"r","input":{"file_path":"report.go"}}]}}` + "\n"
	const shell = `{"type":"item.completed","item":{"type":"command_execution","id":"a","command":"cat report.go","exit_code":0,"status":"completed"}}` + "\n"
	for _, tc := range []struct {
		name, cli, reply string
		want             bool
	}{
		{"text", "claude", said("claude", "A claim about report.go"), true},
		{"codex text", "codex", said("codex", "I read the file"), true},
		{"read", "claude", read + said("claude", "A claim about report.go"), false},
		{"shell", "codex", shell + said("codex", "A claim about report.go"), false},
		{"plain", "grok", "A plain answer", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, stubs, _ := hereWith(t, "")
			stubs.installed[tc.cli] = true
			flags := engine.RouteFlags{Harness: tc.cli}
			if tc.cli == "grok" {
				flags.Model = "grok-5"
			}
			stubs.answer = func(string, []string) (string, int) { return tc.reply, 0 }
			ran, _, _, out := h.send(t, "Explain report.go", flags, nil)
			if ran == nil || len(stubs.ran) != 1 || strings.Contains(out, "no tools reported") != tc.want {
				t.Fatalf("unexpected receipt: %s", out)
			}
		})
	}
}
