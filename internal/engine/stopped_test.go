package engine

import "testing"

func TestModelStateTextStopped(t *testing.T) {
	s := 42.0
	r := Route{EngineState: "stopped", ModelState: "cold"}
	if got := r.ModelStateText(); got != "stopped · AFK starts it first" {
		t.Errorf("got %q", got)
	}
	r.LoadSeconds = &s
	if got := r.ModelStateText(); got != "stopped · AFK starts it first · ready in about 42 s" {
		t.Errorf("got %q", got)
	}
}
