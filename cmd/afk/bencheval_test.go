package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bench"
	"github.com/homelab-0/agent-flow-kit/internal/benchtrial"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

func TestEvalLocalTransport(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect/v1/messages" {
			http.Redirect(w, r, "/v1/messages", http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path != "/v1/messages" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "local" {
			t.Error("unexpected request")
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"thinking","text":"excluded"},{"type":"text","text":"[3]"}]}`))
	}))
	defer s.Close()
	r := engine.Route{LaunchClass: "claude-local", Model: "test", EngineURL: s.URL}
	a, err := localQuestion(t.Context(), r, "fixed question")
	if err != nil || a != "[3]" {
		t.Fatal(a, err)
	}
	for _, u := range []string{s.URL + "/redirect", s.URL + "?secret=1", s.URL + "#fragment", "https://somewhere.invalid"} {
		r.EngineURL = u
		if _, err := localQuestion(t.Context(), r, "test"); err == nil {
			t.Fatal("unsafe destination")
		}
	}
}

func TestEvalFreeOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	c := panelCore(t)
	c.Installed = func(h string) bool { return h == "opencode" }
	const model = "opencode/big-pickle"
	catalog := bench.CatalogPath(c.Home, c.Getenv)
	price := func(cost string) {
		if err := (modelprice.Snapshot{Checked: time.Now().Add(-time.Second), Models: map[string]string{model: cost}}).Save(catalog); err != nil {
			t.Fatal(err)
		}
	}
	price("free")
	log := filepath.Join(c.Home, "starts")
	t.Setenv("BENCH_SENTINEL", "must not pass through")
	c.Accounts = func(context.Context, string) (harness.Account, bool) {
		return harness.Account{ModelsKnown: true, Models: []string{model}}, true
	}
	stub := `#!/bin/sh
[ -z "$BENCH_SENTINEL" ] && [ "$1" = --standalone ] && [ -n "$OPENCODE_CONFIG_CONTENT" ] || exit 2
if [ "$2" = models ]; then
if [ -f "` + log + `.flip" ]; then mv "` + log + `.flip" "` + catalog + `.prices"; fi
echo opencode/big-pickle; exit 0; fi
[ "$2" = run ] && [ "$5" = -m ] && [ "$6" = opencode/big-pickle ] || exit 3
echo ran >> "` + log + `"
echo '{"type":"text","part":{"type":"text","text":"[0,1,2,4,4,5]"}}'
`
	if err := os.WriteFile(filepath.Join(c.Harness.BinDir, "opencode"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	call := func(model string, run bool) (int, string) {
		args := []string{"--json", "--free", model}
		if run {
			args = append(args, "--run")
		}
		var buf bytes.Buffer
		rc := benchEval(c, args, &buf, &buf)
		return rc, buf.String()
	}
	if rc, msg := call(model, false); rc != 0 || !strings.Contains(msg, `"preview":true`) || !strings.Contains(msg, benchtrial.Schema) {
		t.Fatal(msg)
	}
	if rc, _ := call("other/paid", true); rc == 0 {
		t.Fatal("allowed paid pin")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("preview spent a turn")
	}
	rc, msg := call(model, true)
	var result benchtrial.Report
	if rc != 0 || json.Unmarshal([]byte(msg), &result) != nil || result.Schema != benchtrial.Schema || result.Passed != 1 || len(result.Results) != 5 {
		t.Fatal(msg)
	}
	os.Remove(log)
	price("metered")
	if err := os.Rename(catalog+".prices", log+".flip"); err != nil {
		t.Fatal(err)
	}
	price("free")
	if rc, msg := call(model, true); rc == 0 || !strings.Contains(msg, "zero price") {
		t.Fatal(msg)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("ran after price changed during discovery")
	}
	price("free")
	flipped := false
	c.Accounts = func(context.Context, string) (harness.Account, bool) {
		if _, err := os.Stat(log); err == nil && !flipped {
			flipped = true
			price("metered")
		}
		return harness.Account{ModelsKnown: true, Models: []string{model}}, true
	}
	if rc, msg := call(model, true); rc == 0 {
		t.Fatal(msg)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "ran") != 1 || !flipped {
		t.Fatalf("started after price change: %q", b)
	}
	last := benchtrial.Latest(statedir.Dir(c.Home, c.Getenv), model, "free", "")
	if last == nil || last.Passed != 1 {
		t.Fatal("lost previous result")
	}
}

func TestEvalDirectWithoutCLIRespectsRules(t *testing.T) {
	c := panelCore(t)
	c.Live = true
	c.Installed = func(string) bool { return false }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"1"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"demo:8b"}]}`))
		case "/api/show":
			_, _ = w.Write([]byte(`{"capabilities":["completion","tools"]}`))
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := filepath.Join(c.Home, "config.toml")
	if err := os.WriteFile(cfg, []byte("[local]\nengines=\"off\"\nurls=[\""+srv.URL+"\"]\nbusy_gate=\"off\"\nstart_on_route=\"off\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c.Getenv = func(k string) string {
		if k == "AFK_CONFIG" {
			return cfg
		}
		return ""
	}
	preview := func() error { _, err := c.EvaluationRoute(t.Context(), "demo:8b", "local", srv.URL); return err }
	if err := preview(); err != nil {
		t.Fatal(err)
	}
	v, err := newPanelSource(c, c.Cwd).benchmarkInventory(t.Context(), "coding", false)
	if err != nil || len(v.Rows) != 1 || v.Rows[0].Harness != "direct" {
		t.Fatalf("%+v %v", v, err)
	}
	if rc, _, msg := runRules(t, c, "add", "skip local", "--never", "local"); rc != 0 {
		t.Fatal(msg)
	}
	if err := preview(); err == nil {
		t.Fatal("direct trial bypassed local rule")
	}
}
