package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func panelCore(t *testing.T) *core.Core {
	t.Helper()
	// Packs fetched from the Config tab wait in one table for the whole
	// process; a test's leftovers would show on the next test's tab.
	t.Cleanup(func() {
		pendingPacks.Lock()
		defer pendingPacks.Unlock()
		for n, p := range pendingPacks.plans {
			p.Discard()
			delete(pendingPacks.plans, n)
		}
	})
	// Keys pasted on the Config tab go to a store in memory, never the
	// keychain of the machine running the tests.
	t.Cleanup(secrets.UseForTest(&secrets.Memory{}))
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho 2.1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off"}
	getenv := func(k string) string { return env[k] }
	return &core.Core{Home: home, Getenv: getenv, Cwd: home, Now: time.Now,
		Harness:   harness.Env{Home: home, Path: bin, BinDir: bin, OS: runtime.GOOS, Getenv: func(string) string { return "" }},
		Installed: func(h string) bool { return h == "claude" }}
}

func TestPanelSource(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	s.discover = func(context.Context) harness.Report {
		return harness.Report{Harnesses: []harness.Info{
			{Name: "codex", Installed: false},
			{Name: "claude", Installed: true, Version: "2.1.0", Auth: harness.AuthOK, AuthChecked: harness.AuthByStatus, UpdateCommand: []string{"claude", "update"}},
			{Name: "grok", Installed: true, Auth: harness.AuthOK, AuthChecked: harness.AuthByFile},
		}}
	}
	ctx := context.Background()
	h, err := s.Harnesses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.Rows[0].Name != "claude" || h.Rows[0].SignIn != "signed in" || h.Rows[0].Routes != "plan" || h.Rows[0].Update != "claude update" || len(h.Rows[0].Models) == 0 {
		t.Errorf("claude row %+v", h.Rows[0])
	}
	// A login file that is merely there is not "signed in".
	if g := h.Rows[1]; g.Name != "grok" || g.SignIn != "login on disk" || g.Note == "" {
		t.Errorf("grok row %+v", g)
	}
	b, err := s.Benchmarks(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Rows) == 0 || b.Rows[0].Via[0].Harness != "claude" || b.Rows[0].Score == nil {
		t.Errorf("bench rows %+v", b.Rows)
	}
	for _, r := range b.Rows {
		if len(r.Via) == 0 {
			t.Errorf("a row with no route: %+v", r)
		}
		for _, v := range r.Via {
			if v.Harness != "claude" {
				t.Errorf("a model on a CLI that isn't installed: %+v", r)
			}
		}
	}
	if len(b.Routes) == 0 {
		t.Errorf("no effective scores: %s", b.Problems)
	}
	out := "solved"
	if _, err := runrec.Write(runrec.DirFor(c.Home, c.Getenv), runrec.Record{ID: "r-1", StartedAt: runrec.Stamp(time.Now().Add(-time.Hour)), Where: "here",
		Route: engine.Route{Harness: "claude", Model: "sonnet"}, DurationS: 90, Outcome: &out}); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Plans) != 1 || st.Plans[0].Plan != "Claude plan" || len(st.Runs) != 1 || st.Runs[0].Outcome != "solved" || st.Gateway != nil {
		t.Errorf("status %+v", st)
	}
	cv, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, r := range cv.Rows {
		keys = append(keys, r[0]+"="+r[1])
	}
	if got := strings.Join(keys, " "); !strings.Contains(got, "route.prefer=balanced") || !strings.Contains(got, "local.engines=off") || cv.Exists {
		t.Errorf("config rows %s", got)
	}
}

func TestStatusNeedsATerminal(t *testing.T) {
	var out, errb strings.Builder
	if code := statusCmd([]string{"--tab", "nope"}, &out, &errb); code != 2 {
		t.Errorf("bad tab: %d", code)
	}
}

// The Usage tab's plan rows say what the CLI says about its sign-in (never
// "ok" by default), and show a failed run's mark as set aside, with no
// figure, until it is cleared.
func TestStatusSignInAndSetAside(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	s.discover = func(context.Context) harness.Report {
		return harness.Report{Harnesses: []harness.Info{
			{Name: "claude", Installed: true, Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByStatus},
		}}
	}
	signals := filepath.Join(c.Home, ".config", "afk", "pool-signals.json")
	if err := os.MkdirAll(filepath.Dir(signals), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := router.MarkPoolDegraded(signals, "anthropic-max", "429 rate limit", time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := st.Plans[0]
	if p.SignIn != "signed out" || !p.SetAside || p.FiveHour != nil || p.Week != nil ||
		!strings.Contains(p.Note, "rate-limit or quota error") || !strings.Contains(p.Note, "not a usage reading") {
		t.Fatalf("plan row %+v", p)
	}
	msg, err := s.ClearMarks(ctx)
	if err != nil || msg != "Cleared anthropic-max." {
		t.Fatalf("clear: %q %v", msg, err)
	}
	st, err = s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Plans[0].SetAside {
		t.Fatalf("still set aside after clearing: %+v", st.Plans[0])
	}
	if msg, _ := s.ClearMarks(ctx); msg != "No failed-run mark to clear." {
		t.Fatalf("second clear: %q", msg)
	}
}

func TestPlanLabelAddsOnlyAReportedTier(t *testing.T) {
	for _, c := range []struct{ pid, reported, want string }{
		{"xai-grok", "", "Grok plan"},
		{"anthropic-max", "", "Claude plan"},
		{"openai-plus", "pro", "ChatGPT plan · pro"},
		{"other", "team", "team"},
	} {
		if got := planLabel(c.pid, c.reported); got != c.want {
			t.Errorf("planLabel(%q, %q) = %q, want %q", c.pid, c.reported, got, c.want)
		}
	}
}

// The Config tab writes settings itself: a choice or a typed value goes
// to config.toml, and a bad value is refused without touching the file.
func TestConfigSetFromTheTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	v, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"route.prefer", "route.failover", "route.pacing", "permissions.default", "trust.repos", "bench.autosync"} {
		if _, ok := v.Edit[k]; !ok {
			t.Errorf("%s can't be changed from the tab", k)
		}
	}
	if _, ok := v.Edit["gateway"]; ok {
		t.Error("the gateway row has no form yet and must not claim one")
	}
	row := func(key string) string {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range v.Rows {
			if r[0] == key {
				return r[1]
			}
		}
		return ""
	}
	for _, r := range []string{"src/app/.git", "src/api/.git"} {
		if err := os.MkdirAll(filepath.Join(c.Home, r), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ key, value, want string }{
		{"route.prefer", "cheap", "cheap"},
		{"route.pacing", "on", "on"},
		{"route.pacing", "off", "off"},
		{"permissions.default", "edits", "edits"},
		{"trust.repos", "~/src/app, ~/src/api", "2 trusted"},
	} {
		msg, err := s.ConfigSet(ctx, c.key, c.value)
		if err != nil || !strings.Contains(msg, "saved") {
			t.Fatalf("%s = %s: %q %v", c.key, c.value, msg, err)
		}
		if got := row(c.key); got != c.want {
			t.Errorf("%s shows %q after saving %q, want %q", c.key, got, c.value, c.want)
		}
	}
	path := config.PathsFor(c.Home, c.Getenv).Config
	before, _ := os.ReadFile(path)
	if _, err := s.ConfigSet(ctx, "trust.repos", "relative/path"); err == nil {
		t.Error("a relative trusted folder was saved")
	}
	// The checks afk trust add makes: a folder that doesn't exist, or
	// holds no repository, is refused, and saved entries stay.
	if _, err := s.ConfigSet(ctx, "trust.repos", "~/src/app, /nonexistent/x"); err == nil {
		t.Error("a folder that doesn't exist was saved")
	}
	if _, err := s.ConfigSet(ctx, "trust.repos", "~/src/app, "+t.TempDir()); err == nil {
		t.Error("a folder with no repository was saved")
	}
	if _, err := s.ConfigSet(ctx, "no.such.key", "x"); err == nil {
		t.Error("an unknown key was saved")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused value changed the file")
	}
}

// The vendor usage lookup is one switch per CLI, off until it is turned
// on, and the warning is asked before it is.
func TestVendorUsageSwitchInTheConfigTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	rows := func() map[string]string {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, r := range v.Rows {
			m[r[0]] = r[1]
		}
		for _, k := range []string{"harness.claude.vendor_usage", "harness.grok.vendor_usage"} {
			e, ok := v.Edit[k]
			if !ok || len(e.Choices) != 2 || !strings.Contains(e.Confirm, "terms") || !strings.Contains(e.Confirm, "login") {
				t.Errorf("%s: a switch that asks with the warning before it turns on: %+v", k, e)
			}
		}
		return m
	}
	if r := rows(); r["harness.claude.vendor_usage"] != "off" || r["harness.grok.vendor_usage"] != "off" {
		t.Fatalf("the lookup must start off: %v", r)
	}
	// Local engines are a switch as well.
	if v, _ := s.Config(ctx); len(v.Edit["local.engines"].Choices) != 2 {
		t.Errorf("local.engines has no switch: %+v", v.Edit["local.engines"])
	}
	if _, err := s.ConfigSet(ctx, "local.engines", "auto"); err != nil {
		t.Errorf("local.engines = auto: %v", err)
	}
	if _, ok := rows()["harness.agy.vendor_usage"]; ok {
		t.Error("agy has no vendor lookup and must not show a switch")
	}
	if _, err := s.ConfigSet(ctx, "harness.claude.vendor_usage", "on"); err != nil {
		t.Fatal(err)
	}
	if r := rows(); r["harness.claude.vendor_usage"] != "on" || r["harness.grok.vendor_usage"] != "off" {
		t.Errorf("after turning Claude's on: %v", r)
	}
	st, err := c.LoadSettings("")
	if err != nil || !st.VendorUsage["claude"] || st.VendorUsage["grok"] {
		t.Errorf("settings = %v %v", st.VendorUsage, err)
	}
	for _, bad := range [][2]string{{"harness.claude.vendor_usage", "yes please"}, {"harness.agy.vendor_usage", "on"}} {
		if _, err := s.ConfigSet(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("%s = %s was saved", bad[0], bad[1])
		}
	}
	if _, err := s.ConfigSet(ctx, "harness.claude.vendor_usage", "off"); err != nil {
		t.Fatal(err)
	}
	if r := rows(); r["harness.claude.vendor_usage"] != "off" {
		t.Errorf("after turning it off: %v", r)
	}
}

// Josh's report: adding a gateway only took an address, and a gateway
// such as LiteLLM needs a key to route. The add row takes the address and
// where its key is in one line (any reference form, a name optional), and
// writes both together; a key itself is refused and nothing is written.
func TestGatewayAddWithKey(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	path := config.PathsFor(c.Home, c.Getenv).Config
	load := func() map[string]config.Gateway {
		t.Helper()
		f, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return f.Config.Gateway
	}
	for _, tc := range []struct {
		in   string
		want config.Gateway
	}{
		{"https://litellm.example.org env:LITELLM_KEY", config.Gateway{URL: "https://litellm.example.org", Key: "env:LITELLM_KEY"}},
		{"work https://gw.example:4000 op://Private/gateway/credential", config.Gateway{URL: "https://gw.example:4000", Key: "op://Private/gateway/credential"}},
		{"https://litellm.example.org:4000 file:~/.config/gw  key", config.Gateway{URL: "https://litellm.example.org:4000", Key: "file:~/.config/gw  key"}},
		{"http://192.168.1.20:4000 cmd:pass show gateway", config.Gateway{URL: "http://192.168.1.20:4000", Key: "cmd:pass show gateway"}},
		{"https://open.example keychain:afk-gateway", config.Gateway{URL: "https://open.example", Key: "keychain:afk-gateway"}},
	} {
		in, want := tc.in, tc.want
		msg, next, err := s.ConfigSetNext(ctx, gatewayNew, in)
		if err != nil || next != "" || !strings.Contains(msg, "with its key from "+want.Key) {
			t.Errorf("%q: %q %q %v", in, msg, next, err)
		}
		found := false
		for _, g := range load() {
			if g.URL == want.URL && g.Key == want.Key {
				found = true
			}
		}
		if !found {
			t.Errorf("%q not saved: %v", in, load())
		}
	}
	gws := load()
	for _, n := range []string{"litellm", "litellm-2", "work", "gateway", "open"} {
		if _, ok := gws[n]; !ok {
			t.Errorf("no gateway %s: %v", n, gws)
		}
	}
	// Without a key: saved, and the key row is next.
	msg, next, err := s.ConfigSetNext(ctx, gatewayNew, "https://plain.example")
	if err != nil || next != "gateway.plain.key" || !strings.Contains(msg, "paste its key") {
		t.Errorf("no key: %q %q %v", msg, next, err)
	}
	// A key itself: refused without repeating it, and nothing written.
	before, _ := os.ReadFile(path)
	for _, bad := range []string{"https://new.example sk-live 0123456789", "https://new.example env:", "op://vault/item", "https://u:pw@new.example env:GW_KEY", "ftp://u:pw@new.example", "sk-live-nothing-else", "sk-0123abcd https://new.example", "a1b2c3d4e5f6a7b8c9d0e1 https://new.example"} {
		_, _, err := s.ConfigSetNext(ctx, gatewayNew, bad)
		if err == nil || strings.Contains(err.Error(), "sk-") || strings.Contains(err.Error(), "a1b2") {
			t.Errorf("%q: %v", bad, err)
		}
		if !errors.Is(err, tui.ErrClearInput) && !errors.Is(err, config.ErrNotReference) {
			t.Errorf("%q: the panel would show it again: %v", bad, err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused add reached the file")
	}
	// A key itself after the address goes to AFK's secret store; the
	// gateway gets its reference, and the message never repeats it.
	msg, next, err = s.ConfigSetNext(ctx, gatewayNew, "https://new.example sk-live-0123456789")
	if err != nil || next != "" || strings.Contains(msg, "sk-live") || !strings.Contains(msg, "afk:gateway.new") {
		t.Errorf("a pasted key: %q %q %v", msg, next, err)
	}
	if g := load()["new"]; g.Key != "afk:gateway.new" {
		t.Errorf("saved key reference: %q", g.Key)
	}
	if v, err := secrets.Default().Get(ctx, "gateway.new"); err != nil || v != "sk-live-0123456789" {
		t.Errorf("stored: %q %v", v, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "sk-live") {
		t.Error("the key reached config.toml")
	}
	// The rows show what was saved after a reload.
	v, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, r := range v.Rows {
		rows[r[0]] = r[1]
	}
	if rows["gateway.work.key"] != "op://Private/gateway/credential" || rows["gateway.litellm.url"] != "litellm.example.org" {
		t.Errorf("rows: %v", rows)
	}
	// A key already stored under the name (afk secret set gateway.kept)
	// isn't replaced or deleted by an add of that name.
	_ = secrets.Default().Set(ctx, "gateway.kept", "earlier-value")
	if _, _, err := s.ConfigSetNext(ctx, gatewayNew, "kept https://kept.example sk-live-0123456789"); err == nil || !errors.Is(err, tui.ErrClearInput) {
		t.Errorf("name clash: %v", err)
	}
	if v, _ := secrets.Default().Get(ctx, "gateway.kept"); v != "earlier-value" {
		t.Errorf("an add replaced a stored key: %q", v)
	}
	// A keychain that can't be read refuses the add; it is never taken
	// as "nothing stored".
	defer secrets.UseForTest(&secrets.Memory{Err: errors.New("bus gone")})()
	if _, _, err := s.ConfigSetNext(ctx, gatewayNew, "broken https://broken.example sk-live-0123456789"); err == nil || strings.Contains(err.Error(), "sk-live") {
		t.Errorf("lookup failure: %v", err)
	}
	if _, ok := load()["broken"]; ok {
		t.Error("a gateway was saved after its key couldn't be stored")
	}
}

// A gateway is added, filled in and removed from the Config tab; the key
// row takes a reference and refuses a key itself.
func TestGatewayFromTheConfigTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	rows := func() map[string]string {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range v.Rows {
			out[r[0]] = r[1]
		}
		return out
	}
	if _, ok := rows()[gatewayNew]; !ok {
		t.Fatal("no row to add a gateway")
	}
	for _, bad := range []string{"", "work", "Work https://gw.example", "work gw.example:4000", "work https://user:pw@gw.example"} {
		if _, err := s.ConfigSet(ctx, gatewayNew, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	msg, err := s.ConfigSet(ctx, gatewayNew, "work https://gw.example:4000")
	if err != nil || !strings.Contains(msg, "paste its key") {
		t.Fatalf("%q %v", msg, err)
	}
	if _, err := s.ConfigSet(ctx, gatewayNew, "work https://other.example"); err == nil {
		t.Error("a second gateway with the same name was accepted")
	}
	r := rows()
	if r["gateway.work.url"] != "gw.example:4000" || r["gateway.work.key"] != "not set" || r["gateway"] != "work · gw.example:4000" {
		t.Errorf("rows after adding: %v", r)
	}
	path := config.PathsFor(c.Home, c.Getenv).Config
	// A key pasted into the key row is stored, and the row holds only its
	// reference.
	msg, err = s.ConfigSet(ctx, "gateway.work.key", "sk-live-123456")
	if err != nil || strings.Contains(msg, "sk-live") || !strings.Contains(msg, "afk:gateway.work") {
		t.Fatalf("a pasted key: %q %v", msg, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "sk-live") {
		t.Error("the key reached config.toml")
	}
	if r := rows(); r["gateway.work.key"] != "afk:gateway.work" {
		t.Errorf("key row: %q", r["gateway.work.key"])
	}
	if v, _ := secrets.Default().Get(ctx, "gateway.work"); v != "sk-live-123456" {
		t.Errorf("stored %q", v)
	}
	if v, _ := s.Config(ctx); !v.Edit["gateway.work.key"].Secret || v.Edit["gateway.work.key"].Value != "" {
		t.Error("the key row isn't a masked row that starts empty")
	}
	for k, val := range map[string]string{"gateway.work.key": "env:WORK_KEY", "gateway.work.engine": "vllm", "gateway.work.default": "on"} {
		if _, err := s.ConfigSet(ctx, k, val); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	if r := rows(); r["gateway.work.key"] != "env:WORK_KEY" || r["gateway.work.engine"] != "vllm" || r["gateway.work.default"] != "on" {
		t.Errorf("rows after editing: %v", r)
	}
	v, _ := s.Config(ctx)
	if v.Edit["gateway.work.url"].Remove != "gateway.work" {
		t.Error("a gateway row doesn't say what x removes")
	}
	if _, err := s.ConfigRemove(ctx, "route"); err == nil {
		t.Error("a section that isn't a gateway was removed")
	}
	// A paste with spaces in it isn't one key: refused, nothing stored.
	if _, err := s.ConfigSet(ctx, "gateway.work.key", "OPENAI_API_KEY= sk-live-777"); err == nil || !errors.Is(err, tui.ErrClearInput) || strings.Contains(err.Error(), "sk-live") {
		t.Errorf("a paste with spaces: %v", err)
	}
	// A taken name with a key on the add row: refused without the line
	// coming back to the screen.
	if _, _, err := s.ConfigSetNext(ctx, gatewayNew, "work https://gw2.example sk-live-888"); err == nil || !errors.Is(err, tui.ErrClearInput) {
		t.Errorf("taken name: %v", err)
	}
	if v, _ := secrets.Default().Get(ctx, "gateway.work"); v != "sk-live-123456" {
		t.Errorf("a refused add changed the stored key: %q", v)
	}
	// Removing a gateway whose key another setting still uses keeps it.
	if _, err := s.ConfigSet(ctx, gatewayNew, "other https://other.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "gateway.other.key", "afk:gateway.work", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, "gateway.work.key", "afk:gateway.work"); err != nil {
		t.Fatal(err)
	}
	if msg, err := s.ConfigRemove(ctx, "gateway.work"); err != nil || !strings.Contains(msg, "still uses it") {
		t.Errorf("shared key: %q %v", msg, err)
	}
	if v, _ := secrets.Default().Get(ctx, "gateway.work"); v != "sk-live-123456" {
		t.Errorf("a key still in use was deleted: %q", v)
	}
	if _, err := s.ConfigRemove(ctx, "gateway.other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, gatewayNew, "work https://gw.example:4000"); err != nil {
		t.Fatal(err)
	}
	// Removing a gateway whose key AFK stored deletes the key too.
	if _, err := s.ConfigSet(ctx, "gateway.work.key", "sk-live-654321"); err != nil {
		t.Fatal(err)
	}
	if msg, err := s.ConfigRemove(ctx, "gateway.work"); err != nil || !strings.Contains(msg, "removed") || !strings.Contains(msg, "secret store") {
		t.Fatalf("%q %v", msg, err)
	}
	if _, err := secrets.Default().Get(ctx, "gateway.work"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("the stored key outlived its gateway: %v", err)
	}
	if r := rows(); r["gateway.work.url"] != "" || r["gateway"] != "none" {
		t.Errorf("rows after removing: %v", r)
	}
	// A key stored under the gateway's name that the index never listed,
	// and whose row was since changed to another reference, still goes.
	if _, err := s.ConfigSet(ctx, gatewayNew, "work https://gw.example:4000 env:WORK_KEY"); err != nil {
		t.Fatal(err)
	}
	_ = secrets.Default().Set(ctx, "gateway.work", "unlisted-value")
	if msg, err := s.ConfigRemove(ctx, "gateway.work"); err != nil || !strings.Contains(msg, "secret store") {
		t.Errorf("unlisted key: %q %v", msg, err)
	}
	if _, err := secrets.Default().Get(ctx, "gateway.work"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("an unlisted key outlived its gateway: %v", err)
	}
	// A keychain that can't be reached is reported with the retry, even
	// when the row pointed elsewhere.
	if _, err := s.ConfigSet(ctx, gatewayNew, "work https://gw.example:4000 env:WORK_KEY"); err != nil {
		t.Fatal(err)
	}
	restore := secrets.UseForTest(&secrets.Memory{Err: errors.New("bus gone")})
	msg, err = s.ConfigRemove(ctx, "gateway.work")
	restore()
	if err != nil || !strings.Contains(msg, "afk secret rm gateway.work") {
		t.Errorf("unreachable keychain: %q %v", msg, err)
	}
	// A taken name with only an address and a reference comes back to
	// fix.
	if _, err := s.ConfigSet(ctx, gatewayNew, "kept https://kept.example env:K"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ConfigSetNext(ctx, gatewayNew, "kept https://kept2.example env:K"); err == nil || errors.Is(err, tui.ErrClearInput) {
		t.Errorf("taken name, no key: %v", err)
	}
}

func TestPaceText(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	out := "2026-11-30T14:00:00Z"
	for _, c := range []struct {
		pc    *router.Pacing
		want  string
		leans bool
	}{
		{nil, "", false},
		{&router.Pacing{UnusedAtResetPct: f(40), Adjustment: 1.2}, "~40% may go unused, so AFK leans to it", true},
		{&router.Pacing{UnusedAtResetPct: f(40)}, "~40% may go unused", false},
		{&router.Pacing{UnusedAtResetPct: f(2)}, "on track", false},
		{&router.Pacing{RunsOutAt: &out}, "may run out ", false},
	} {
		got, leans := paceText(c.pc, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC), true)
		if !strings.HasPrefix(got, c.want) || (c.want == "" && got != "") || leans != c.leans {
			t.Errorf("paceText(%+v) = %q, %v; want %q, %v", c.pc, got, leans, c.want, c.leans)
		}
	}
	// route.pacing off: the projection is still shown, but nothing leans.
	if got, leans := paceText(&router.Pacing{UnusedAtResetPct: f(40), Adjustment: 1.2}, time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC), false); got != "~40% may go unused" || leans {
		t.Errorf("pacing off: %q, %v", got, leans)
	}
}

// A run-out time that has passed is not named: the Usage tab keeps a
// reading for a while, and "may run out 14:00" at 14:10 is wrong.
func TestPaceTextNamesNoTimeThatHasPassed(t *testing.T) {
	out := "2026-11-30T14:00:00Z"
	pc := &router.Pacing{RunsOutAt: &out, RunsOut: true}
	for _, at := range []string{"2026-11-30T14:00:00Z", "2026-11-30T14:10:00Z"} {
		now, _ := time.Parse(time.RFC3339, at)
		if got, _ := paceText(pc, now, true); got != "was heading to run out before the reset" {
			t.Errorf("at %s: %q", at, got)
		}
	}
}

func TestBenchSources(t *testing.T) {
	cat := &router.Catalog{SyncReceipt: map[string]any{"lmarena_agent": "live_synced", "lmarena_webdev": "offline", "synced_at": "2026-11-28T10:00:00Z"}}
	st := core.Settings{Learn: true, BenchSources: map[string]bool{"modelsdev": false}}
	src := benchSources(cat, st)
	by := map[string]tui.BenchSource{}
	for _, s := range src {
		by[s.Name] = s
	}
	if s := by["LMArena"]; !s.On || !strings.Contains(s.Status, "agent read, webdev offline, text never synced, coding never synced") {
		t.Errorf("lmarena %+v", s)
	}
	if by["models.dev"].On || !by["Your runs"].On {
		t.Errorf("sources %+v", src)
	}
	if s := by["SWE-bench Verified"]; !s.On || s.Key != "bench.sources.swebench.enabled" || s.Weight != "1" || s.UsedFor != "complex, standard, review" {
		t.Errorf("swebench %+v", s)
	}
	if s := by["Artificial Analysis"]; s.On || s.Status != "off" {
		t.Errorf("artificial analysis is off until you turn it on: %+v", s)
	}
	// A weight set for one task shows per task.
	st.BenchWeights = map[string]map[string]float64{"coding_review": {"swebench": 2}}
	st.BenchCustom = map[string]config.BenchCustom{"my-evals": {URL: "https://example.com/b.json", Tasks: []string{"research"}}}
	by = map[string]tui.BenchSource{}
	for _, s := range benchSources(cat, st) {
		by[s.Name] = s
	}
	if s := by["SWE-bench Verified"]; s.Weight != "complex 1, standard 1, review 2" {
		t.Errorf("per-task weight %q", s.Weight)
	}
	if s := by["my-evals"]; !s.Own || s.Where != "https://example.com/b.json" || s.Key != "bench.custom.my-evals.enabled" || !s.On {
		t.Errorf("own source %+v", s)
	}
}

// The five alert settings are rows of the Config tab, each one changed
// there and written to config.toml.
func TestAlertSettingsFromTheTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	row := func(key string) string {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := v.Edit[key]; !ok {
			t.Errorf("%s can't be changed from the tab", key)
		}
		for _, r := range v.Rows {
			if r[0] == key {
				return r[1]
			}
		}
		t.Errorf("no %s row", key)
		return ""
	}
	for key, want := range map[string]string{
		"alerts.at": "80, 95 % used", "alerts.pace": "on", "alerts.unused": "25 % or more", "alerts.unused_within": "6h", "alerts.desktop": "off",
	} {
		if got := row(key); got != want {
			t.Errorf("%s shows %q by default, want %q", key, got, want)
		}
	}
	for _, c := range []struct{ key, value, want string }{
		{"alerts.at", "70, 90%", "70, 90 % used"},
		{"alerts.at", "off", "off"},
		{"alerts.pace", "off", "off"},
		{"alerts.unused", "40%", "40 % or more"},
		{"alerts.unused", "off", "off"},
		{"alerts.unused_within", "1d", "1d"},
		{"alerts.desktop", "on", "on"},
	} {
		if msg, err := s.ConfigSet(ctx, c.key, c.value); err != nil || !strings.Contains(msg, "saved") {
			t.Fatalf("%s = %s: %q %v", c.key, c.value, msg, err)
		}
		if got := row(c.key); got != c.want {
			t.Errorf("%s shows %q after saving %q, want %q", c.key, got, c.value, c.want)
		}
	}
	for _, bad := range [][2]string{{"alerts.at", "120"}, {"alerts.at", "lots"}, {"alerts.unused", "150"}, {"alerts.unused_within", "soon"}, {"alerts.unused_within", "9d"}} {
		if _, err := s.ConfigSet(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("%s = %s was saved", bad[0], bad[1])
		}
	}
}

// Hooks are added, changed and removed from the Config tab.
func TestHooksFromTheConfigTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	if _, err := s.ConfigSet(ctx, hookNew, `run.end notify-send AFK "{text}"`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, hookNew, "run.end"); err == nil {
		t.Error("a hook without a program was added")
	}
	v, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, r := range v.Rows {
		rows[r[0]] = r[1]
	}
	if rows["hook.1.on"] != "run.end" || rows["hook.1.run"] != `notify-send AFK {text}` || v.Edit["hook.1.on"].Remove != "hook.1" {
		t.Fatalf("%q %q %+v", rows["hook.1.on"], rows["hook.1.run"], v.Edit["hook.1.on"])
	}
	if _, err := s.ConfigSet(ctx, "hook.1.on", "run.failed"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, "hook.1.run", "{cli} x"); err == nil {
		t.Error("a placeholder was taken as the program")
	}
	if msg, err := s.ConfigRemove(ctx, "hook.1"); err != nil || !strings.Contains(msg, "removed") {
		t.Fatalf("%q %v", msg, err)
	}
	if st, _ := c.LoadSettings(""); len(st.Hooks) != 0 {
		t.Fatalf("%+v", st.Hooks)
	}
}

func TestScoreSources(t *testing.T) {
	b := router.Benchmark{Name: "First #2 (80) + Second #4 (65)", Parts: []engine.BenchPart{
		{Name: "First", Weight: 1}, {Name: "Second", Weight: 2}, {Name: "Off", Weight: 0},
	}}
	if got := strings.Join(scoreSources(b), ","); got != "First,Second" {
		t.Fatal(got)
	}
	if got := strings.Join(scoreSources(router.Benchmark{Name: "Arena Coding #3 (1543 Elo)"}), ","); got != "Arena Coding" {
		t.Fatal(got)
	}
}
