package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestProjectLocalCheck(t *testing.T) {
	h, stubs, _, home := verifyFixture(t, `echo PRIVATE_LOG
test -e marker && test ! -e .git && test -z "$TEST_PRIVATE_KEY" && exit 0
exit 9`)
	for _, f := range []string{"go.mod", "marker"} {
		if err := os.WriteFile(f, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := inspectProject(true)
	if len(p.Suites) != 1 {
		t.Fatal(p)
	}
	s := p.Suites[0]
	if msg := h.checkProject(t.Context(), s); !strings.Contains(msg, "passed") || strings.Contains(msg, "PRIVATE_LOG") {
		t.Fatal(msg)
	}
	if err := os.Remove("marker"); err != nil {
		t.Fatal(err)
	}
	if msg := h.checkProject(t.Context(), s); !strings.Contains(msg, "exit 9") || strings.Contains(msg, "PRIVATE_LOG") {
		t.Fatal(msg)
	}
	if msg := h.checkProject(t.Context(), project.Suite{Preset: "go; echo unexpected"}); !strings.Contains(msg, "Project changed") {
		t.Fatal(msg)
	}
	if err := os.Remove("go.mod"); err != nil {
		t.Fatal(err)
	}
	if msg := h.checkProject(t.Context(), s); !strings.Contains(msg, "Project changed") {
		t.Fatal(msg)
	}
	setConfig(t, home, "[trust]\nrepos=[]\n")
	if msg := h.checkProject(t.Context(), s); !strings.Contains(msg, "Trusted folders") {
		t.Fatal(msg)
	}
	if len(stubs.ran) != 0 || h.last != nil {
		t.Fatal("started a turn")
	}
}

func TestProjectRequiresManifestInCopy(t *testing.T) {
	h, _, _, home := verifyFixture(t, "exit 0")
	for name, data := range map[string]string{".gitignore": "go.mod\n", "go.mod": "module example.org/test\n"} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("sub/test.go", nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	h.c.Cwd = filepath.Join(home, "repo", "sub")
	p := inspectProject(true)
	if !p.Above || len(p.Suites) != 1 {
		t.Fatal(p)
	}
	if msg := h.checkProject(t.Context(), p.Suites[0]); !strings.Contains(msg, "changed") {
		t.Fatal(msg)
	}
	if err := os.Remove("../.gitignore"); err != nil {
		t.Fatal(err)
	}
	if msg := h.checkProject(t.Context(), p.Suites[0]); !strings.Contains(msg, "passed") {
		t.Fatal(msg)
	}
}

func TestProjectAttachedCheckSkipsSubstitutedManifest(t *testing.T) {
	h, stubs, d, _ := verifyFixture(t, "exit 0")
	if err := os.WriteFile("go.mod", nil, 0600); err != nil {
		t.Fatal(err)
	}
	p := inspectProject(true)
	d.Discovered = &p.Suites[0]
	d.Verify.Fix = false
	stubs.answer = func(name string, _ []string) (string, int) {
		if err := os.Remove("go.mod"); err != nil {
			t.Error(err)
		}
		return said(name, "Done"), 0
	}
	var r *ranHere
	_, out := printed(t, func() { r, _, _ = h.run(d, nil) })
	if len(stubs.ran) != 1 || r == nil || r.rec.Evidence.Verdict != "drift" {
		t.Fatal(out)
	}
}

func TestProjectMemoryChatAndDrift(t *testing.T) {
	h, _, dec, _ := verifyFixture(t, "exit 0")
	_, _ = printed(t, func() {
		r, _, _ := h.run(dec, nil)
		if r == nil || r.rate("solved") != nil {
			t.Error("failed to rate chat")
		}
	})
	m := h.memory()
	if m == nil {
		t.Fatal("missing memory")
	}
	m.Trusted = true
	expect := func(want ...string) {
		t.Helper()
		v, err := m.Recall()
		if err != nil {
			t.Fatal(err)
		}
		s := strings.Join(v.Lines, " ")
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Fatalf("missing %q in %q", w, s)
			}
		}
	}
	expect("go passed", "1/1 rated solved", "No Git changes detected", "afk runs flight")
	if err := os.WriteFile("report.go", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("working files")
	m.Trusted = false
	expect("comparison unavailable")
}

func TestMemoryBindsInitialCheckout(t *testing.T) {
	h, _, _, _ := verifyFixture(t, "exit 0")
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "nested")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	h.c.Cwd = sub
	pending := h.beginMemory()
	if pending == nil {
		t.Fatal("missing memory")
	}
	if err := os.Mkdir(".git", 0700); err != nil {
		t.Fatal(err)
	}
	if err := h.remember(pending, runrec.Record{}); err == nil || h.memory().Hint() != "" {
		t.Fatal("recorded in new checkout")
	}
}
