package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
)

// A browser signed in to the web UI changes the everyday settings and
// nothing past them: costly settings, the web UI's own, and anything that
// runs code stay with the TUI, and every change needs the page's token and
// its own origin.
func TestTheWebUIChangesOnlyWhatItMay(t *testing.T) {
	home := shortTemp(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "s"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "c"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "r"))
	t.Setenv("AFK_CONFIG", "") // a developer's own config stays out of it
	paths := config.PathsFor(home, os.Getenv)
	// web.listen takes no port 0: pick a free port (another process could
	// take it before the host binds it, which fails the test loudly).
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	for k, v := range map[string]string{"host.usage_every": "off", "web.enabled": "true", "web.listen": addr} {
		if _, err := config.SetKey(paths, k, v, false); err != nil {
			t.Fatal(k, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	logs := &lockedBuffer{}
	done := make(chan int, 1)
	go func() { done <- hostRun(ctx, logs) }()
	// However the test ends, the host stops before its folder goes.
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the host didn't stop")
		}
	})
	var st hostState
	for i := 0; i < 200; i++ {
		var ok bool
		if st, ok = readHostState(paths); ok && st.Web != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Web == "" {
		t.Fatalf("no web UI: %+v\n%s", st, logs.String())
	}
	sock := host.NewClient(st.Socket, "tui")
	var link map[string]string
	if err := sock.Call(ctx, http.MethodPost, "/v1/afk/web/link", nil, &link); err != nil || !strings.Contains(link["url"], "/signin?t=") {
		t.Fatalf("%v %v", link, err)
	}
	jar, _ := cookiejar.New(nil)
	br := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := br.Get(link["url"])
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	base := "http://" + st.Web
	var sess struct {
		SignedIn bool   `json:"signed_in"`
		CSRF     string `json:"csrf"`
	}
	getJSON(t, br, base+"/v1/afk/web/session", &sess)
	if !sess.SignedIn || sess.CSRF == "" {
		t.Fatalf("not signed in: %+v", sess)
	}
	send := func(method, path, body string, csrf bool) (int, string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		if csrf {
			req.Header.Set("X-AFK-CSRF", sess.CSRF)
		}
		res, err := br.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	if code, _ := send(http.MethodPost, "/v1/afk/config/route.prefer", `{"value":"cheap"}`, false); code != http.StatusForbidden {
		t.Errorf("a change without the page's token: %d", code)
	}
	if code, b := send(http.MethodPost, "/v1/afk/config/route.prefer", `{"value":"cheap"}`, true); code != http.StatusOK {
		t.Errorf("route.prefer: %d %s", code, b)
	}
	if s, err := core.New().LoadSettings(""); err != nil || s.Prefer != "cheap" {
		t.Errorf("route.prefer wasn't saved: %q %v", s.Prefer, err)
	}
	if code, _ := send(http.MethodPost, "/v1/afk/config/route.prefer", `{"value":"most"}`, true); code != http.StatusBadRequest {
		t.Errorf("a value that isn't a choice: %d", code)
	}
	for _, key := range []string{"route.allow_metered", "route.zero_spend", "web.control", "web.enabled", "host.serve"} {
		if code, b := send(http.MethodPost, "/v1/afk/config/"+key, `{"value":"on"}`, true); code != http.StatusForbidden && code != http.StatusNotFound {
			t.Errorf("%s changed from the web: %d %s", key, code, b)
		}
	}
	// Switching an MCP server or a skill on runs its code again: not here.
	for _, op := range []string{"mcp/enable", "skills/enable", "mcp/test", "mcp/add"} {
		if code, _ := send(http.MethodPost, "/v1/afk/"+op, `{"name":"x","cli":"claude"}`, true); code != http.StatusNotFound {
			t.Errorf("%s from the web: %d", op, code)
		}
	}
	// The socket's own routes aren't on the web listener.
	if code, _ := send(http.MethodPost, "/v1/afk/web/link", `{}`, true); code != http.StatusNotFound {
		t.Errorf("a sign-in link from the web: %d", code)
	}
	// A rule: added, its fields set, removed.
	if code, b := send(http.MethodPost, "/v1/afk/rules", `{"name":"reviews stay local"}`, true); code != http.StatusOK {
		t.Fatalf("rule add: %d %s", code, b)
	}
	if code, b := send(http.MethodPost, "/v1/afk/config/route.rule.reviews%20stay%20local.task", `{"value":"review"}`, true); code != http.StatusOK {
		t.Errorf("rule task: %d %s", code, b)
	}
	var rules struct {
		Rules []config.Rule `json:"rules"`
	}
	getJSON(t, br, base+"/v1/afk/rules", &rules)
	if len(rules.Rules) != 1 || rules.Rules[0].Name != "reviews stay local" || len(rules.Rules[0].Task) != 1 || rules.Rules[0].Task[0] != "review" {
		t.Errorf("rules %+v", rules.Rules)
	}
	if code, b := send(http.MethodDelete, "/v1/afk/rules/reviews%20stay%20local", ``, true); code != http.StatusOK {
		t.Errorf("rule remove: %d %s", code, b)
	}
	var rep struct {
		Schema string `json:"schema"`
		Report report `json:"report"`
	}
	getJSON(t, br, base+"/v1/afk/report", &rep)
	if rep.Schema != "afk-web-report/1" || rep.Report.Schema != "afk-report/1" {
		t.Errorf("report %+v", rep)
	}
	var audit struct {
		Entries []host.Entry `json:"entries"`
	}
	if err := sock.Call(ctx, http.MethodGet, "/v1/afk/audit?limit=50", nil, &audit); err != nil {
		t.Fatal(err)
	}
	web := 0
	for _, e := range audit.Entries {
		if e.Who == "web" && e.Action == "config.set" && e.Target == "route.prefer" && e.OK {
			web++
		}
	}
	if web != 1 {
		t.Errorf("the audit log has %d saved route.prefer changes from the web: %+v", web, audit.Entries)
	}

	// Local models: what the sources that are on list. The registry is
	// off until the page turns it on, and nothing is downloaded until
	// the page asks.
	testRegistry(t)
	var lm struct {
		Schema string `json:"schema"`
		View   struct {
			Sources *localsources.View `json:"sources"`
			Token   string             `json:"huggingface_token"`
		} `json:"view"`
	}
	getJSON(t, br, base+"/v1/afk/local/models", &lm)
	if v := lm.View.Sources; lm.Schema != "afk-local-models-view/2" || v == nil || len(v.Catalogs) != 0 || v.HuggingFace == nil || !v.HuggingFace.NotRead || v.Installed == nil || !strings.HasPrefix(lm.View.Token, "none") {
		t.Errorf("before anything is read: %+v", lm)
	}
	if code, b := send(http.MethodPost, "/v1/afk/local/sources/registry/on", `{}`, true); code != http.StatusOK || !strings.Contains(b, "Local AI registry is on") {
		t.Errorf("registry on: %d %s", code, b)
	}
	if code, b := send(http.MethodPost, "/v1/afk/local/sources/nope/on", `{}`, true); code != http.StatusBadRequest {
		t.Errorf("an unknown source: %d %s", code, b)
	}
	lm.View.Sources = nil
	getJSON(t, br, base+"/v1/afk/local/models", &lm)
	if v := lm.View.Sources; v == nil || len(v.Catalogs) != 1 || !v.Catalogs[0].NotDownloaded {
		t.Errorf("on, before a download: %+v", lm.View.Sources)
	}
	if code, b := send(http.MethodPost, "/v1/afk/local/catalog/update", `{}`, true); code != http.StatusOK || !strings.Contains(b, "Read Hugging Face's list: 2 repos.") || !strings.Contains(b, "Downloaded the Local AI registry's catalog: 1 cards, 2 recipes.") {
		t.Errorf("catalog update: %d %s", code, b)
	}
	lm.View.Sources = nil
	getJSON(t, br, base+"/v1/afk/local/models", &lm)
	if v := lm.View.Sources; v == nil || len(v.Catalogs) != 1 || v.Catalogs[0].Report == nil || len(v.Catalogs[0].Report.Groups) != 1 || v.Catalogs[0].Report.Groups[0].Card != "rtx-5090-32gb" || len(v.HuggingFace.Repos) != 2 {
		t.Errorf("after a download: %+v", lm.View.Sources)
	}
	// A Hugging Face search, and one repo's quantizations checked here.
	fakeSearchHF(t)
	var ls struct {
		Schema string             `json:"schema"`
		View   localsearch.Report `json:"view"`
	}
	getJSON(t, br, base+"/v1/afk/local/search?q=Qwen%2FQwen3-8B-GGUF&ctx=32K", &ls)
	if ls.Schema != "afk-local-search-view/1" || ls.View.Repo == nil || len(ls.View.Repo.Quants) != 3 || ls.View.Repo.TargetCtx != 32768 {
		t.Errorf("search: %+v", ls)
	}
	getJSON(t, br, base+"/v1/afk/local/search?q=qwen3", &ls)
	if len(ls.View.Repos) != 2 {
		t.Errorf("search words: %+v", ls.View)
	}
	for _, q := range []string{"", "?q=", "?q=x&ctx=big", "?q=two+words&rev=main"} {
		resp, err := br.Get(base + "/v1/afk/local/search" + q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("search %q: %d", q, resp.StatusCode)
		}
	}
	// A gated repo and a missing one are answers about the repo (403,
	// 404), not Hugging Face failing (502).
	for q, want := range map[string]int{"meta%2Fgated-GGUF": http.StatusForbidden, "nobody%2Fnothing-GGUF": http.StatusNotFound} {
		resp, err := br.Get(base + "/v1/afk/local/search?q=" + q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("search %s: %d, want %d", q, resp.StatusCode, want)
		}
	}
	// The engines, read when asked; a system service isn't started from here.
	fe := setupEngines(t, ollamaPacman(), llamaMissing())
	fe.infos[0].Running = false
	var le struct {
		Schema string `json:"schema"`
		View   struct {
			Engines []engineText `json:"engines"`
		} `json:"view"`
	}
	getJSON(t, br, base+"/v1/afk/local/engines", &le)
	if le.Schema != "afk-local-engines-view/1" || len(le.View.Engines) != 2 || !le.View.Engines[0].SystemService || le.View.Engines[1].Installed {
		t.Errorf("engines: %+v", le)
	}
	if code, b := send(http.MethodPost, "/v1/afk/local/engines/nope/stop", `{}`, true); code != http.StatusNotFound {
		t.Errorf("unknown engine: %d %s", code, b)
	}
	// Starting a server runs a program: that is the start-runs level.
	if code, b := send(http.MethodPost, "/v1/afk/local/engines/llama.cpp/start", `{}`, true); code != http.StatusForbidden || !strings.Contains(b, "manage+start-runs") {
		t.Errorf("start at manage: %d %s", code, b)
	}
	// A container AFK started is listed, and stopping it is a manage step.
	fc := &fakeContainers{running: map[string]bool{"afk-m": true}}
	oldRunner := runRunner
	runRunner = fc.runner()
	t.Cleanup(func() { runRunner = oldRunner })
	if err := localrun.Save(fe.e.State, localrun.Record{Recipe: "m", Name: "afk-m", Runtime: localrun.Runtime{Name: "docker", Path: "docker"}, Port: 18000}); err != nil {
		t.Fatal(err)
	}
	var lr struct {
		View struct {
			Runs []localrun.Record `json:"runs"`
		} `json:"view"`
	}
	getJSON(t, br, base+"/v1/afk/local/engines", &lr)
	if len(lr.View.Runs) != 1 || lr.View.Runs[0].Status != "running" {
		t.Errorf("runs: %+v", lr.View.Runs)
	}
	if code, b := send(http.MethodPost, "/v1/afk/local/runs/afk-m/stop", `{}`, true); code != http.StatusOK || !strings.Contains(b, "Stopped and removed afk-m") || fc.running["afk-m"] {
		t.Errorf("stop run: %d %s", code, b)
	}
	if code, _ := send(http.MethodPost, "/v1/afk/local/runs/afk-m/stop", `{}`, true); code != http.StatusNotFound {
		t.Errorf("stop again: %d", code)
	}

	// Turned off, the host makes no more links for it.
	if _, err := config.SetKey(paths, "web.enabled", "false", false); err != nil {
		t.Fatal(err)
	}
	if err := sock.Call(ctx, http.MethodPost, "/v1/afk/web/link", nil, &link); err == nil {
		t.Errorf("a link with the web UI off: %v", link)
	}

}

// lockedBuffer is a log the host writes while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func getJSON(t *testing.T, c *http.Client, url string, v any) {
	t.Helper()
	res, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("%s: %d %s", url, res.StatusCode, b)
	}
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}
