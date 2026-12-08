package localmodels

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFingerprint(t *testing.T) {
	img := "vllm/vllm-openai:v0.30.0"
	a := Recipe{Card: "c", Engine: "vllm", Model: "m", Weights: "w", Launch: Launch{Ctx: 65536, Image: &img,
		Args: []string{"--x"}, Env: map[string]string{"B": "2", "A": "1"}, Weights: json.RawMessage(`{"repo":"o/r","rev":"abc"}`)}}
	if !strings.HasPrefix(a.Fingerprint(), PrintV) {
		t.Fatalf("print %q has no version", a.Fingerprint())
	}
	// The catalog's raw parts written another way, and its notes and
	// proofs, don't change what runs.
	b := a
	b.Launch.Weights = json.RawMessage(`{ "rev": "abc",  "repo": "o/r" }`)
	b.Launch.Source, b.Launch.Setup, b.Launch.Install = "somewhere", "notes", "pip"
	b.Proof = []Proof{{On: "x"}}
	if a.Fingerprint() != b.Fingerprint() {
		t.Error("a re-encoded catalog changed the print")
	}
	for name, change := range map[string]func(*Recipe){
		"args":    func(r *Recipe) { r.Launch.Args = []string{"--y"} },
		"ctx":     func(r *Recipe) { r.Launch.Ctx = 32768 },
		"weights": func(r *Recipe) { r.Launch.Weights = json.RawMessage(`{"repo":"o/r","rev":"def"}`) },
		"env":     func(r *Recipe) { r.Launch.Env = map[string]string{"A": "1"} },
		"card":    func(r *Recipe) { r.Card = "d" },
	} {
		c := a
		change(&c)
		if c.Fingerprint() == a.Fingerprint() {
			t.Errorf("a change of %s kept the print", name)
		}
	}
}
