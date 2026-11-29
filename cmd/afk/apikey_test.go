package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// secretKey is a value no screen, list or document may show.
const secretKey = "sk-test-do-not-show-9431"

// keyedPanelCore is panelCore with ANTHROPIC_API_KEY set, or not, and the
// given config.toml.
func keyedPanelCore(t *testing.T, set bool, toml string) *core.Core {
	t.Helper()
	c := panelCore(t)
	base := c.Getenv
	c.Getenv = func(k string) string {
		if set && k == "ANTHROPIC_API_KEY" {
			return secretKey
		}
		return base(k)
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n"+toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return c
}

func signedInClaude(context.Context) harness.Report {
	return harness.Report{Harnesses: []harness.Info{
		{Name: "claude", Installed: true, Version: "2.1.0", Auth: harness.AuthOK, AuthChecked: harness.AuthByStatus},
	}}
}

// A CLI that runs on an API key says so wherever its sign-in and its
// plan's usage are shown, with what that means for routing, and never
// with the key.
func TestACLIOnAnAPIKeyOnTheTabs(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		toml, note, routes string
	}{
		{"", "AFK doesn't route to it while pay-per-token models are off", "pay-per-token"},
		{"[route]\nallow_metered = true\n", "AFK routes to it as a pay-per-token route", "pay-per-token"},
	} {
		s := newPanelSource(keyedPanelCore(t, true, tc.toml), "")
		s.discover = signedInClaude
		h, err := s.Harnesses(ctx)
		if err != nil {
			t.Fatal(err)
		}
		row := h.Rows[0]
		if row.Name != "claude" || row.SignIn != "API key" || row.Routes != tc.routes || row.Usage != "on an API key, pay-per-token" {
			t.Errorf("%q: the Harnesses row: %+v", tc.toml, row)
		}
		for _, want := range []string{"claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)", tc.note} {
			if !strings.Contains(row.Note, want) {
				t.Errorf("%q: the Harnesses note doesn't say %q: %q", tc.toml, want, row.Note)
			}
		}
		st, err := s.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p := st.Plans[0]
		if p.SignIn != "API key" || p.FiveHour != nil || p.Week != nil || !strings.Contains(p.Note, "ANTHROPIC_API_KEY is set") || !strings.Contains(p.Note, tc.note) {
			t.Errorf("%q: the plan row: %+v", tc.toml, p)
		}
		for _, v := range []any{h, st} {
			if b, _ := json.Marshal(v); strings.Contains(string(b), secretKey) {
				t.Errorf("%q: the key is in %T", tc.toml, v)
			}
		}
	}
	// With no key the same machine is on its plan.
	s := newPanelSource(keyedPanelCore(t, false, ""), "")
	s.discover = signedInClaude
	h, err := s.Harnesses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if row := h.Rows[0]; row.SignIn != "signed in" || row.Routes != "plan" || strings.Contains(row.Note+row.Usage, "API key") {
		t.Errorf("no key: %+v", row)
	}
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := st.Plans[0]; p.SignIn == "API key" || strings.Contains(p.Note, "API key") {
		t.Errorf("no key, the plan row: %+v", p)
	}
}

// afk harness scan and afk pools say it too.
func TestACLIOnAnAPIKeyInScanAndPools(t *testing.T) {
	ctx := context.Background()
	c := keyedPanelCore(t, true, "")
	rows, err := scan(ctx, c, signedInClaude(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].SignIn != "API key, pay-per-token (ANTHROPIC_API_KEY is set)" {
		t.Errorf("scan: %+v", rows)
	}
	if out := scanText(rows); !strings.Contains(out, "API key, pay-per-token (ANTHROPIC_API_KEY is set)") || strings.Contains(out, secretKey) {
		t.Errorf("scan text:\n%s", out)
	}
	r, _, err := c.Router(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	out := poolsText(r.Probe, time.Now(), time.UTC, true)
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "anthropic-max") {
			line = l
		}
	}
	if !strings.Contains(line, "on an API key, pay-per-token (ANTHROPIC_API_KEY is set)") || strings.Contains(out, secretKey) {
		t.Errorf("afk pools:\n%s", out)
	}
	if b, _ := json.Marshal(r.Probe); strings.Contains(string(b), secretKey) || !strings.Contains(string(b), `"api_key":{"claude":"ANTHROPIC_API_KEY is set"}`) {
		t.Errorf("the pools document: %s", b)
	}
	if got := usageText(router.Pool{QuotaSource: router.SourceAPIKey}); got != "on an API key, pay-per-token" {
		t.Errorf("usageText: %q", got)
	}
	// Without the key the plan's line says nothing of one.
	c = keyedPanelCore(t, false, "")
	r, _, err = c.Router(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if out := poolsText(r.Probe, time.Now(), time.UTC, true); strings.Contains(out, "API key") {
		t.Errorf("afk pools with no key:\n%s", out)
	}
	if len(r.Probe.APIKey) != 0 {
		t.Errorf("api_key with no key: %v", r.Probe.APIKey)
	}
}

// A figure the plan's CLI reported before is still the plan's own, so it
// stays. Beside it AFK says the CLI's runs are billed to a key.
func TestAPlanFigureStaysBesideTheAPIKey(t *testing.T) {
	ctx := context.Background()
	c, now := alertsCore(t, 40, map[string]string{"ANTHROPIC_API_KEY": secretKey})
	r, _, err := c.Router(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	out := poolsText(r.Probe, now, time.UTC, true)
	for _, want := range []string{"60% left, reported by claude at the last afk -p run", " · claude itself runs on an API key (ANTHROPIC_API_KEY is set)"} {
		if !strings.Contains(out, want) {
			t.Errorf("afk pools doesn't say %q:\n%s", want, out)
		}
	}
	s := newPanelSource(c, "")
	s.discover = signedInClaude
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := st.Plans[0]
	if p.SignIn != "API key" || p.Week == nil || *p.Week != 60 || !strings.HasPrefix(p.Note, "claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)") || !strings.Contains(p.Note, " · as claude reported it") {
		t.Errorf("the plan row: %+v", p)
	}
	var line, errb strings.Builder
	if rc := poolsList(c, []string{"--line"}, &line, &errb); rc != 0 || !strings.HasPrefix(line.String(), "claude 60% left") {
		t.Errorf("the status line: %q (%d, %s)", line.String(), rc, errb.String())
	}
	if strings.Contains(out+p.Note+line.String(), secretKey) {
		t.Error("the key is shown")
	}
	// With no figure the status line says what the CLI is on, not "?".
	line.Reset()
	if rc := poolsList(keyedPanelCore(t, true, ""), []string{"--line"}, &line, &errb); rc != 0 || line.String() != "claude API key\n" {
		t.Errorf("the status line with no figure: %q (%d, %s)", line.String(), rc, errb.String())
	}
	line.Reset()
	if rc := poolsList(keyedPanelCore(t, false, ""), []string{"--line"}, &line, &errb); rc != 0 || line.String() != "claude ?\n" {
		t.Errorf("the status line with no key: %q (%d, %s)", line.String(), rc, errb.String())
	}
}
