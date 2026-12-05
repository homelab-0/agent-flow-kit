package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func sampleReport() harness.Report {
	return harness.Report{Schema: harness.Schema, OS: "linux", Harnesses: []harness.Info{
		{Name: "claude", Installed: true, Healthy: true, Version: "2.1.0", Auth: harness.AuthOK,
			InstallMethod: "npm", Package: "@anthropic-ai/claude-code", Efforts: []string{"low", "max"}},
		{Name: "grok", Installed: true, Healthy: false, Problem: "--version failed: boom", Auth: harness.AuthSignedOut,
			Login: "grok login", InstallMethod: "self-managed", Efforts: []string{}},
		{Name: "gemini", Auth: harness.AuthNotInstalled, Efforts: []string{}},
	}}
}

func TestRenderHarnessesPlain(t *testing.T) {
	out := renderHarnesses(sampleReport(), false, false, true)
	for _, want := range []string{
		"2 of 3 supported CLIs installed",
		"claude  2.1.0    authenticated  npm (@anthropic-ai/claude-code)  low..max",
		"grok    n/e      signed_out     self-managed",
		"grok: --version failed: boom",
		"grok: not signed in; sign in with: grok login",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "gemini") {
		t.Error("an uninstalled CLI is listed without --all")
	}
	if strings.Contains(out, "\x1b[") {
		t.Error("colour codes without colour")
	}
	if !strings.Contains(renderHarnesses(sampleReport(), true, false, true), "gemini") {
		t.Error("--all leaves out the uninstalled CLI")
	}
}

// A CLI on another program's login says so in the table.
func TestRenderHarnessesVia(t *testing.T) {
	r := sampleReport()
	r.Harnesses[0].AuthVia = "gh"
	if out := renderHarnesses(r, false, false, true); !strings.Contains(out, "authenticated via gh") {
		t.Errorf("no via in\n%s", out)
	}
}

func TestHarnessCmdRejectsUnknownArgs(t *testing.T) {
	var out, errb bytes.Buffer
	if code := harnessCmd([]string{"--bogus"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), `unknown argument "--bogus"`) {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	out.Reset()
	if code := harnessCmd([]string{"--help"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Usage: afk harness") {
		t.Fatalf("help: %d %q", code, out.String())
	}
}

func TestRenderHarnessesAPIKey(t *testing.T) {
	r := sampleReport()
	r.Harnesses[0].APIKey = "ANTHROPIC_API_KEY is set"
	out := renderHarnesses(r, false, false, true)
	for _, want := range []string{
		"claude  2.1.0    API key",
		"claude: runs on an API key, billed per token (ANTHROPIC_API_KEY is set)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "authenticated") {
		t.Errorf("a CLI on an API key is shown as authenticated:\n%s", out)
	}
}

// Each harness subcommand takes --help.
func TestHarnessSubcommandHelp(t *testing.T) {
	for _, v := range []string{"update", "login", "add", "remove", "doctor"} {
		var out, errs strings.Builder
		if code := harnessCmd([]string{v, "--help"}, &out, &errs); code != 0 || !strings.Contains(out.String(), "afk harness") {
			t.Errorf("%s --help: %d %s %s", v, code, out.String(), errs.String())
		}
	}
}

// A CLI with no login file where AFK looks, and no status command to ask,
// reads "no login on disk" as on the control panel, not "signed_out".
func TestHarnessTableNoLoginOnDisk(t *testing.T) {
	r := harness.Report{Schema: harness.Schema, OS: "linux", Harnesses: []harness.Info{
		{Name: "qwen", Installed: true, Healthy: true, Version: "0.29.4", Auth: harness.AuthSignedOut,
			Login: "qwen", InstallMethod: "npm", Efforts: []string{}},
	}}
	out := renderHarnesses(r, false, false, true)
	for _, want := range []string{"no login on disk", "qwen: no login where AFK looks"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "signed_out") || strings.Contains(out, "not signed in") {
		t.Errorf("says signed out without the CLI's word:\n%s", out)
	}
}
