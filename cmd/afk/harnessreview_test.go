package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// An npm install npm gives no hash for takes out an older script record,
// so remove then offers npm and not the script's refusal.
func TestNPMAddWithoutAHashForgetsAScriptRecord(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"npm": true}
	f.yes = true
	f.answer["npm view"] = func([]string) ([]byte, int) { return []byte(`{"version":"2.1.0"}`), 0 }
	f.answer["npm install"] = func([]string) ([]byte, int) {
		cliStub(t, filepath.Join(f.bin, "claude"), "claude", "2.1.0")
		return nil, 0
	}
	o := f.ops()
	l := &config.Lock{Version: config.LockVersion}
	l.Put(config.Install{Name: "claude", Kind: "harness", Source: "script:https://claude.ai/install.sh", Integrity: "sha256-x", Harnesses: []string{"claude"}, InstalledAt: time.Now().UTC()})
	if err := config.WriteLock(o.lock, l); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := hrun(t, o, "add", "claude", "--method", "npm", "-y"); code != 0 {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	got, _ := config.ReadLock(o.lock)
	if e := lockEntry(got, "claude"); e != nil {
		t.Errorf("after an npm add, afk.lock still says %s", e.Source)
	}
	if _, _, errs := hrun(t, o, "remove", "claude", "-y"); strings.Contains(errs, "vendor's script") {
		t.Errorf("remove treats the npm install as a script install: %s", errs)
	}
}

// With nobody to ask, the hint for a script names --method script, since
// -y alone doesn't run one.
func TestNobodyToAskHintForAScript(t *testing.T) {
	f := scriptFake(t)
	f.yes = false
	o := f.ops()
	o.isTTY = false
	code, _, errs := hrun(t, o, "add", "claude")
	if code != 2 || !strings.Contains(errs, "run it again with -y --method script to go ahead") {
		t.Fatalf("%d %q", code, errs)
	}
}

// The script file is written whole and 0600, over an older one too.
func TestWriteScript(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.sh")
	if err := os.WriteFile(p, []byte("old and longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeScript(p, []byte("new")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	fi, _ := os.Stat(p)
	if string(b) != "new" || (fi.Mode().Perm() != 0o600 && os.PathSeparator == '/') {
		t.Errorf("%q %v", b, fi.Mode())
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("a temporary file is left: %v", ents)
	}
}

func TestRemoveHintWinGet(t *testing.T) {
	got := removeHint(harness.Info{InstallMethod: "winget", Package: "Anthropic.ClaudeCode"})
	if got != "it is installed with winget, so remove it with: winget uninstall --exact --id Anthropic.ClaudeCode" {
		t.Error(got)
	}
}

// An npm update that npm gives no hash for keeps AFK's own record, so AFK
// still owns the install and remove still works.
func TestNPMUpdateWithoutAHashKeepsTheRecord(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"npm": true}
	f.yes = true
	cliStub(t, filepath.Join(f.bin, "node_modules", "@google", "gemini-cli", "dist", "index.js"), "gemini", "0.70.0")
	if err := os.Symlink(filepath.Join(f.bin, "node_modules", "@google", "gemini-cli", "dist", "index.js"), filepath.Join(f.bin, "gemini")); err != nil {
		t.Fatal(err)
	}
	f.answer["npm view"] = func([]string) ([]byte, int) { return []byte(`{"version":"0.72.0"}`), 0 }
	f.answer["npm install"] = func([]string) ([]byte, int) { return nil, 0 }
	o := f.ops()
	l := &config.Lock{Version: config.LockVersion}
	l.Put(config.Install{Name: "gemini", Kind: "harness", Version: "0.70.0", Source: "npm:@google/gemini-cli@0.70.0",
		Integrity: "sha512-AAAA", Harnesses: []string{"gemini"}, InstalledAt: time.Now().UTC()})
	if err := config.WriteLock(o.lock, l); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := hrun(t, o, "update", "gemini", "-y"); code != 0 {
		t.Fatalf("update: %d %s %s", code, out, errs)
	}
	got, _ := config.ReadLock(o.lock)
	if lockEntry(got, "gemini") == nil {
		t.Fatal("the update without a hash dropped AFK's record of gemini")
	}
	if _, _, errs := hrun(t, o, "remove", "gemini", "-y"); strings.Contains(errs, "no record of gemini") {
		t.Errorf("remove: %s", errs)
	}
}
