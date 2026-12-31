package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func TestPilotCommand(t *testing.T) {
	if got := strings.Join(helpArgs([]string{"help", "pilot"}), " "); got != "pilot --help" {
		t.Error(got)
	}
	for flag, want := range map[string]int{"--help": 0, "--wrong": 2, "--yolo": 2} {
		if got := pilotCmd([]string{flag}, io.Discard, io.Discard); got != want {
			t.Errorf("%s returned %d", flag, got)
		}
	}
	if webLock(pilotOpenKey, "Routing", tui.ConfigEdit{}) == "" {
		t.Fatal("Pilot must only start from a local action")
	}
}

func TestPilotLocalActionsBlockedOnWeb(t *testing.T) {
	for _, key := range []string{tui.PilotTalkKey, tui.PilotVoiceKey, tui.PilotWriterKey, tui.PilotComposeKey} {
		if webLock(key, "Routing", tui.ConfigEdit{}) == "" {
			t.Errorf("%s available through host", key)
		}
	}
}

func TestPilotStopTestRequiresConsent(t *testing.T) {
	if webLock(tui.PilotStopTestKey, "Routing", tui.ConfigEdit{}) == "" {
		t.Fatal("shortcut test exposed to web")
	}
	if pilotCmd([]string{"stop-test", "--print"}, io.Discard, io.Discard) != 2 {
		t.Fatal("accepted browser flag")
	}
	for _, input := range []string{"", "\n", "yes\n", "test", "test please\n", "test\n"} {
		called := make(chan bool, 1)
		run := func(ctx context.Context, ready chan<- string) error {
			_, bounded := ctx.Deadline()
			called <- bounded
			ready <- "Ctrl+F12"
			return nil
		}
		var out strings.Builder
		err := pilotStopTest(strings.NewReader(input), &out, run)
		approved := input == "test\n"
		if err != nil || (len(called) > 0) != approved || strings.Contains(out.String(), "Stop received") != approved {
			t.Fatalf("input %q result %q %v", input, out.String(), err)
		}
		if approved && !<-called {
			t.Fatal("unbounded test")
		}
		if approved {
			prompt := strings.Index(out.String(), "Press Ctrl+F12")
			if prompt < 0 || prompt >= strings.Index(out.String(), "Stop received") {
				t.Fatal("missing or late shortcut prompt", out.String())
			}
		}
	}
	var out strings.Builder
	fail := func(context.Context, chan<- string) error { return context.Canceled }
	if err := pilotStopTest(strings.NewReader("test\n"), &out, fail); err == nil || strings.Contains(out.String(), "Stop received") {
		t.Fatal("false success", err)
	}
}

func TestPilotTask(t *testing.T) {
	rig, c := newStubCore(t)
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	var dir string
	run := c.Headless
	c.Headless = func(ctx context.Context, argv, env []string, cwd string) ([]byte, []byte, int) {
		dir = cwd
		if files, err := os.ReadDir(cwd); err != nil || len(files) != 0 || cwd == c.Cwd {
			t.Fatalf("not an empty scratch folder: %q %v %v", cwd, files, err)
		}
		flags := strings.Join(argv, " ")
		if !strings.Contains(flags, "--tools") && !strings.Contains(flags, "--disable") {
			t.Errorf("expected answer mode: %q", argv)
		}
		return run(ctx, argv, env, cwd)
	}
	offer, err := pilotReview(c)(t.Context(), "Explain the test", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rig.ran) != 0 || offer.Cost != "Plan" {
		t.Fatal(offer.Cost, rig.ran)
	}
	answer, err := offer.Run(t.Context())
	if err != nil || answer != "hello there" || len(rig.ran) != 1 {
		t.Fatal(answer, err, rig.ran)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("scratch directory retained")
	}
	records := runrec.Load(runrec.DirFor(c.Home, c.Getenv), time.Time{})
	if len(records) != 1 || records[0].Where != "pilot" || records[0].Session != "" || records[0].Title != "" {
		t.Fatal(records)
	}
	if _, err := pilotReview(c)(t.Context(), "hi", true); err == nil {
		t.Fatal("local fell back to remote")
	}
}

func TestPilotRouteChangeAndFailure(t *testing.T) {
	rig, c := newStubCore(t)
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	flags := engine.RouteFlags{Perm: "answer", NotYourPin: true}
	pick, _, err := c.PickRoute(t.Context(), flags, "hello")
	if err != nil {
		t.Fatal(err)
	}
	pick.Model = "changed"
	if _, err := pilotRun(t.Context(), c, flags, "hello", pick); err == nil || !strings.Contains(err.Error(), "route changed") || len(rig.ran) != 0 {
		t.Fatal(err, rig.ran)
	}
	offer, err := pilotReview(c)(t.Context(), "PLEASE-FAIL", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != 1 {
		t.Fatal("expected one failed attempt", err, rig.ran)
	}
}

func TestPilotCost(t *testing.T) {
	base := engine.Route{Harness: "claude", Model: "a", CostClass: "subscription"}
	for _, change := range []func(*engine.Route){
		func(r *engine.Route) { r.ExtraUsage = true },
		func(r *engine.Route) { r.MeteredByYou = true },
		func(r *engine.Route) { r.PoolQuotaSource = router.SourceAPIKey },
		func(r *engine.Route) { r.CostClass = "api-metered" },
		func(r *engine.Route) { r.CostClass = "" },
		func(r *engine.Route) {
			r.CostClass = "local"
			r.LaunchClass = "claude-local"
			r.EngineURL = "https://example.com"
		},
	} {
		r := base
		change(&r)
		if _, err := pilotDestination(r, false); err == nil {
			t.Fatal("accepted", r)
		}
	}
	if _, err := pilotDestination(base, true); err == nil {
		t.Fatal("remote route on local")
	}
	base.CostClass = "local"
	base.LaunchClass = "claude-local"
	base.EngineURL = "http://127.0.0.1:11434"
	if _, err := pilotDestination(base, true); err == nil {
		t.Fatal("unidentified engine offered as local")
	}
	base.Engine = "ollama"
	if _, err := pilotDestination(base, true); err != nil {
		t.Fatal(err)
	}
	base.LaunchClass = "claude-gateway"
	base.GatewayURL = "https://user:secret@example.org/private?key=private"
	base.CostClass = "free"
	base.GatewayIdentity = "gateway"
	if o, err := pilotDestination(base, false); err != nil || o.Destination != "Gateway · example.org" {
		t.Error(o.Destination, err)
	}
}

func TestPilotLocalEndpoint(t *testing.T) {
	one, two := stubLocalEndpoint(), stubLocalEndpoint()
	defer one.Close()
	defer two.Close()
	cfg := func(url string) string { return "[local]\nengines=\"off\"\nurls=[\"" + url + "\"]\n" }
	rig, c := newStubCore(t)
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	if err := os.MkdirAll(filepath.Join(c.Home, ".config", "afk"), 0700); err != nil {
		t.Fatal(err)
	}
	setConfig(t, c.Home, cfg(one.URL))
	c.Live = true
	review := pilotReview(c)
	offer, err := review(t.Context(), "explain a function", true)
	if err != nil || offer.Cost != "Local" {
		t.Fatal(offer.Cost, err)
	}
	if _, err := offer.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(rig.ran) != 1 || !slices.Contains(rig.envs[0], "ANTHROPIC_BASE_URL="+one.URL) || !slices.Contains(rig.envs[0], "ANTHROPIC_AUTH_TOKEN=local") {
		t.Fatal("unexpected local launch")
	}
	offer, err = review(t.Context(), "explain a function", true)
	if err != nil {
		t.Fatal(err)
	}
	setConfig(t, c.Home, cfg(two.URL))
	if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != 1 {
		t.Fatal("changed destination accepted", err)
	}
}

func TestPilotOllamaRemote(t *testing.T) {
	t.Run("native", func(t *testing.T) { testPilotOllamaRemote(t, false) })
	t.Run("version outage", func(t *testing.T) { testPilotOllamaRemote(t, true) })
}

func testPilotOllamaRemote(t *testing.T, outage bool) {
	// Only a loopback fixture is eligible. An ordinary-looking tag can
	// point to a cloud service, including after the review was shown.
	for _, when := range []string{"discovery", "after review", "before launch", "local"} {
		t.Run(when, func(t *testing.T) {
			var remote atomic.Bool
			var shows atomic.Int32
			remote.Store(when == "discovery")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/version":
					if outage {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					io.WriteString(w, `{"version":"0.15.0"}`)
				case "/v1/models":
					io.WriteString(w, `{"data":[{"id":"local-test","owned_by":"library"}]}`)
				case "/api/tags", "/api/ps":
					io.WriteString(w, `{"models":[{"name":"local-test"}]}`)
				case "/api/show":
					n := shows.Add(1)
					if remote.Load() || when == "before launch" && n >= 3 {
						io.WriteString(w, `{"capabilities":["completion","tools"],"remote_host":"https://example.invalid"}`)
					} else {
						io.WriteString(w, `{"capabilities":["completion","tools"]}`)
					}
				case "/v1/messages":
					w.WriteHeader(400)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			rig, c := newStubCore(t)
			c.Live = true
			c.Installed = func(h string) bool { return h == "claude" }
			if err := os.MkdirAll(filepath.Join(c.Home, ".config", "afk"), 0700); err != nil {
				t.Fatal(err)
			}
			setConfig(t, c.Home, "[route]\nzero_spend=true\n[local]\nengines=\"off\"\nurls=[\""+server.URL+"\"]\n")
			offer, err := pilotTaskReview(c, "quick")(t.Context(), "Draft a private note", false)
			if when == "discovery" {
				if err == nil || shows.Load() == 0 || len(rig.ran) != 0 {
					t.Fatal("remote tag was offered as local", offer, err)
				}
				return
			}
			if err != nil || offer.Cost != "Local" || offer.Model != "local-test" {
				t.Fatal("local control failed", offer, err)
			}
			remote.Store(when == "after review")
			_, err = offer.Run(t.Context())
			if when == "local" {
				if err != nil || len(rig.ran) != 1 {
					t.Fatal("stable local tag failed", err)
				}
			} else if err == nil || len(rig.ran) != 0 {
				t.Fatalf("remote tag received the prompt after %d probes", shows.Load())
			}
		})
	}
}

func TestPilotExcludesMeteredBeforeRanking(t *testing.T) {
	rig, c := newStubCore(t)
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	flags := engine.RouteFlags{Perm: "answer", NotYourPin: true}
	const task = "explain test failure"
	first, _, err := c.PickRoute(t.Context(), flags, task)
	if err != nil {
		t.Fatal(err)
	}
	key := map[string]string{"claude": "ANTHROPIC_API_KEY", "codex": "CODEX_API_KEY"}[first.Harness]
	if key == "" {
		t.Fatal(first.Harness)
	}
	original := c.Getenv
	c.Getenv = func(name string) string {
		switch name {
		case key:
			return "test"
		case "AFK_ROUTER_ALLOW_METERED_API":
			return "1"
		}
		return original(name)
	}
	offer, err := pilotReview(c)(t.Context(), task, false)
	if err != nil || offer.Harness == first.Harness || offer.Cost != "Plan" {
		t.Fatal(first.Harness, offer.Harness, offer.Cost, err)
	}
	if _, err := offer.Run(t.Context()); err != nil || len(rig.ran) != 1 {
		t.Fatal(err)
	}
	if c.Getenv("AFK_ROUTER_ALLOW_METERED_API") != "1" {
		t.Fatal("changed parent settings")
	}
}

func TestPilotRequiresVerifiedLogin(t *testing.T) {
	for _, h := range []string{"codex", "claude"} {
		t.Run(h, func(t *testing.T) {
			rig, c := newStubCore(t)
			c.Installed = func(name string) bool { return name == h }
			login := "chatgpt"
			c.CodexLogin = func(context.Context) string { return login }
			override := ""
			original := c.Getenv
			c.Getenv = func(name string) string {
				if name == override {
					return "private-proxy"
				}
				return original(name)
			}
			review := pilotReview(c)
			offer, err := review(t.Context(), "summarize a task", false)
			if err != nil || offer.Harness != h {
				t.Fatal(offer.Harness, err)
			}
			if h == "codex" {
				login = ""
			} else {
				override = "ANTHROPIC_BASE_URL"
			}
			if _, err := offer.Run(t.Context()); err == nil || len(rig.ran) != 0 {
				t.Fatal("unsafe launch", err)
			}
			if _, err := review(t.Context(), "summarize a task", false); err == nil || strings.Contains(err.Error(), "private-proxy") {
				t.Fatal("unsafe preview")
			}
			if h == "codex" {
				login = "apikey"
			} else {
				override = "ANTHROPIC_AUTH_TOKEN"
			}
			if _, err := review(t.Context(), "summarize a task", false); err == nil || len(rig.ran) != 0 {
				t.Fatal("metered preview")
			}
		})
	}
}

func TestPilotSkipsMultipleUnverifiedPlans(t *testing.T) {
	local := stubLocalEndpoint()
	defer local.Close()
	rig, c := newStubCore(t)
	if err := os.MkdirAll(filepath.Join(c.Home, ".config", "afk"), 0700); err != nil {
		t.Fatal(err)
	}
	setConfig(t, c.Home, "[local]\nengines=\"off\"\nurls=[\""+local.URL+"\"]\n")
	c.Live = true
	c.CodexLogin = func(context.Context) string { return "" }
	original := c.Getenv
	c.Getenv = func(name string) string {
		if name == "ANTHROPIC_BASE_URL" {
			return "https://example.invalid"
		}
		return original(name)
	}
	offer, err := pilotReview(c)(t.Context(), "explain a function", false)
	if err != nil || offer.Cost != "Local" || len(rig.ran) != 0 {
		t.Fatal(offer.Cost, err, rig.ran)
	}
	if _, err := offer.Run(t.Context()); err != nil || len(rig.ran) != 1 || !slices.Contains(rig.envs[0], "ANTHROPIC_BASE_URL="+local.URL) {
		t.Fatal("expected one approved local launch", err)
	}
}

func TestPilotInspectPicker(t *testing.T) {
	if webLock(tui.PilotInspectKey, "Routing", tui.ConfigEdit{}) == "" {
		t.Fatal("inspection exposed to web")
	}
	if pilotCmd([]string{"inspect", "--print"}, io.Discard, io.Discard) != 2 {
		t.Fatal("accepted browser flag")
	}
	list := desktop.Inventory{Partial: true, Windows: []desktop.Window{{PID: 1, App: "editor", Active: true}}}
	discover := func(context.Context) (desktop.Inventory, error) { return list, nil }
	for _, input := range []string{"", "\n", "1", "0\n", "2\n", "1junk\n", strings.Repeat("1", 33) + "\n"} {
		var out strings.Builder
		err := inspectPilot(t.Context(), strings.NewReader(input), &out, discover)
		cancelled := input == "" || input == "\n" || input == "1"
		if (err == nil) != cancelled || strings.Contains(out.String(), "Cancelled.") != cancelled {
			t.Errorf("%q %q %v", input, out.String(), err)
		}
		for _, hint := range []string{"Partial list", "editor", "active", "unconfirmed", "read-only"} {
			if !strings.Contains(out.String(), hint) {
				t.Errorf("missing %q", hint)
			}
		}
	}
	list = desktop.Inventory{ShortcutPortal: true}
	var out strings.Builder
	if err := inspectPilot(t.Context(), nil, &out, discover); err != nil || !strings.Contains(out.String(), "No visible windows") || !strings.Contains(out.String(), "advertised") {
		t.Fatal(out.String(), err)
	}
}

func TestPilotReviewLeavesOutVendorUsage(t *testing.T) {
	rig, parent := newStubCore(t)
	parent.CodexLogin = func(context.Context) string { return "chatgpt" }
	if err := os.MkdirAll(filepath.Join(parent.Home, ".config", "afk"), 0700); err != nil {
		t.Fatal(err)
	}
	setConfig(t, parent.Home, "[harness.claude]\nvendor_usage = true\n[harness.grok]\nvendor_usage = true\n")
	optedIn := func(c *core.Core) int {
		t.Helper()
		s, err := c.LoadSettings(c.Cwd)
		if err != nil {
			t.Fatal(err)
		}
		return len(s.VendorUsage)
	}
	if optedIn(parent) != 2 {
		t.Fatal("missing test opt-in")
	}
	var reviewed *core.Core
	run := func(_ context.Context, c *core.Core, _ engine.RouteFlags, _ string, _ engine.Route) (string, error) {
		reviewed = c
		return "done", nil
	}
	offer, err := pilotReviewWith(parent, "", run)(t.Context(), "Explain the test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := offer.Run(t.Context()); err != nil || reviewed == nil {
		t.Fatal("review did not reach the runner", err)
	}
	// Review and launch both work in a scratch folder made with In.
	if n := optedIn(reviewed); n != 0 {
		t.Errorf("the review kept %d vendor lookups", n)
	}
	if n := optedIn(reviewed.In(t.TempDir())); n != 0 {
		t.Errorf("the review's scratch folder kept %d vendor lookups", n)
	}
	if optedIn(parent) != 2 || optedIn(parent.In(t.TempDir())) != 2 {
		t.Error("the review changed the parent's settings")
	}
	if len(rig.ran) != 0 {
		t.Error("the review started a CLI", rig.ran)
	}
}

func TestPilotWindows(t *testing.T) {
	const line, want = "(Linux, Wayland, shows its terms)\nor the panel (Linux)\n", "(Windows, shows its terms)\nor the panel (Linux)\n"
	if got := pilotHelpOn("windows", line); got != want || pilotHelpOn("darwin", line) != line {
		t.Error(got)
	}
	for path, ok := range map[string]bool{"/bin/codex": true, `C:\x\codex.exe`: true, `C:\x\codex.cmd`: false, `C:\x\codex.BAT`: false} {
		// The prompt of the second goes to its input, where nothing reads it as a command.
		if err := pilotScriptCheck("codex", path); (err == nil) != ok || pilotScriptCheck("claude", path) != nil {
			t.Error(path, err)
		}
	}
}
