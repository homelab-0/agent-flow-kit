package router

import (
	"context"
	"net/http"
	"testing"
)

// A server AFK stopped (or an engine AFK installed) routes as stopped,
// its models cold, unless an engine answers at its address after all.
func TestStoppedEngines(t *testing.T) {
	vl := fakeOpenAI(t, "vllm", true, "Qwen/Qwen3-8B")
	defer vl.Close()
	var gotFound []LocalEngine
	e := ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{vl.URL}, Stopped: func(found []LocalEngine) []LocalEngine {
		gotFound = found
		return []LocalEngine{
			{Engine: "vllm", URL: vl.URL + "/", Models: []string{"Qwen/Qwen3-8B"}}, // it answers
			{Engine: "sglang", URL: "http://127.0.0.1:30001", Models: []string{"lfm"}, Loaded: []string{"lfm"}},
			{Engine: "ollama", URL: "http://192.0.2.1:11434", Models: []string{"x"}}, // not this machine
			{Engine: "ollama", URL: "http://127.0.0.1:11435"},                        // no models
		}
	}}
	got, _, _, _ := probeLocal(context.Background(), e)
	if len(gotFound) != 1 || gotFound[0].Engine != "vllm" {
		t.Fatalf("found handed over = %+v", gotFound)
	}
	if len(got) != 2 {
		t.Fatalf("engines = %+v", got)
	}
	s := got[1]
	if s.Engine != "sglang" || s.State != "stopped" || !s.LoadedRead || len(s.Loaded) != 0 {
		t.Fatalf("stopped engine = %+v", s)
	}
	probe := &Probe{Local: got}
	r := &Router{Probe: probe}
	c := Candidate{Model: "lfm", engineURL: s.URL}
	if st, _ := r.modelState(probe, c); st != "cold" {
		t.Fatalf("state = %q", st)
	}
}

func TestSameLocalURL(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"http://127.0.0.1:11434", "http://localhost:11434/", true},
		{"http://[::1]:8000", "http://127.0.0.1:8000", true},
		{"http://127.0.0.1", "http://127.0.0.1:80", true},
		{"http://127.0.0.1:8000", "http://127.0.0.1:8001", false},
		{"https://127.0.0.1:8000", "http://127.0.0.1:8000", false},
		{"http://10.0.0.2:8000", "http://10.0.0.2:8000", false},
		{"http://127.0.0.2:8000", "http://127.0.0.1:8000", false},
	} {
		if got := SameLocalURL(c.a, c.b); got != c.want {
			t.Errorf("SameLocalURL(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// One engine however its loopback address is spelled; two prefixes on
// one port are two engines.
func TestCanonLocalURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:11434/":   "http://127.0.0.1:11434",
		"http://[::1]:11434":        "http://127.0.0.1:11434",
		"http://127.0.0.1:11434/a/": "http://127.0.0.1:11434/a",
		"http://127.0.0.1:11434/b":  "http://127.0.0.1:11434/b",
		"http://localhost/x":        "http://127.0.0.1:80/x",
	} {
		if got, ok := CanonLocalURL(in); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
}
