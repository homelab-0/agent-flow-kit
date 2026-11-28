package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
)

// instrCore is a machine with a current Claude Code, Codex and Gemini CLI
// installed, in a git repository with the given files.
func instrCore(t *testing.T, files map[string]string) (*core.Core, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c := panelCore(t)
	bin := c.Harness.BinDir
	for name, ver := range map[string]string{"claude": "2.1.332 (Claude Code)", "codex": "codex-cli 0.172.0", "gemini": "0.30.0"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho '"+ver+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(c.Home, "repos", "app")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git init: %v %s", err, out)
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Run from a subfolder: the repository's root is what counts.
	c.Cwd = filepath.Join(repo, "sub")
	return c, repo
}

func runInstr(t *testing.T, c *core.Core, stdin string, interactive bool, argv ...string) (rc int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	rc = instructionsRun(instrDeps{c: c, in: strings.NewReader(stdin), interactive: interactive}, argv, &o, &e)
	return rc, o.String(), e.String()
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstructionsStatusAndSync(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n"})
	rc, out, errOut := runInstr(t, c, "", false)
	if rc != 0 {
		t.Fatalf("rc %d %s", rc, errOut)
	}
	root, _ := filepath.EvalSymlinks(repo)
	for _, want := range []string{
		"Project: " + root + "\n", "Source:  AGENTS.md\n", "Files:   AGENTS.md (the source)\n",
		"claude  ok          reads AGENTS.md\n", "codex   ok          reads AGENTS.md\n",
		"gemini  ! missing   doesn't read AGENTS.md\n",
		"afk instructions sync writes the file gemini needs.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	// --json has the same, with a schema.
	rc, out, _ = runInstr(t, c, "", false, "status", "--json")
	var doc struct {
		Schema string `json:"schema"`
		instructions.Status
	}
	if err := json.Unmarshal([]byte(out), &doc); rc != 0 || err != nil || doc.Schema != "afk-instructions/1" || doc.Source != "AGENTS.md" || len(doc.Rows) != 3 {
		t.Fatalf("rc %d %v %s", rc, err, out)
	}

	// A dry run writes nothing.
	if rc, out, _ := runInstr(t, c, "", false, "sync", "--dry-run"); rc != 0 || !strings.Contains(out, "Would write GEMINI.md for gemini: a pointer to AGENTS.md.") {
		t.Fatalf("rc %d %s", rc, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "GEMINI.md")); err == nil {
		t.Fatal("a dry run wrote the file")
	}
	rc, out, errOut = runInstr(t, c, "", false, "sync")
	if rc != 0 || !strings.Contains(out, "Wrote GEMINI.md for gemini: a pointer to AGENTS.md.") || errOut != "" {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	if got := read(t, filepath.Join(repo, "GEMINI.md")); !strings.HasSuffix(got, "\n@AGENTS.md\n") {
		t.Errorf("GEMINI.md:\n%s", got)
	}
	// AFK's file stays out of commits.
	if ex := read(t, filepath.Join(repo, ".git", "info", "exclude")); !strings.Contains(ex, "\n/GEMINI.md\n") {
		t.Errorf("exclude:\n%s", ex)
	}
	if rc, out, _ := runInstr(t, c, "", false, "sync"); rc != 0 || !strings.Contains(out, "Nothing to write.") {
		t.Errorf("a second sync: rc %d %s", rc, out)
	}
	if _, out, _ := runInstr(t, c, "", false); !strings.Contains(out, "gemini  ok          reads GEMINI.md, AFK's pointer to AGENTS.md\n") || !strings.Contains(out, "GEMINI.md (AFK's)") {
		t.Errorf("status after sync:\n%s", out)
	}

	// instructions.commit takes it out of the exclude file again.
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "instructions.commit", "true", false); err != nil {
		t.Fatal(err)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if ex := read(t, filepath.Join(repo, ".git", "info", "exclude")); strings.Contains(ex, "/GEMINI.md") {
		t.Errorf("exclude with instructions.commit on:\n%s", ex)
	}
}

func TestInstructionsLinkAndAdoptAskFirst(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	_, out, _ := runInstr(t, c, "", false)
	for _, want := range []string{
		"claude  ! shadowed  reads CLAUDE.md, which doesn't include AGENTS.md\n",
		"afk instructions link CLAUDE.md adds a line to CLAUDE.md that includes AGENTS.md, for claude. afk instructions adopt CLAUDE.md makes it the source instead.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	claude := filepath.Join(repo, "CLAUDE.md")
	// Without a terminal and without -y nothing changes.
	if rc, _, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md"); rc != 1 || !strings.Contains(errOut, "pass -y") {
		t.Fatalf("rc %d %s", rc, errOut)
	}
	// A no leaves it too, and so does a dry run.
	if rc, out, _ := runInstr(t, c, "n\n", true, "link", "CLAUDE.md"); rc != 1 || !strings.Contains(out, "Go ahead? [y/N]") || !strings.Contains(out, "Nothing was changed.") {
		t.Fatalf("rc %d %s", rc, out)
	}
	if rc, out, _ := runInstr(t, c, "", false, "link", "CLAUDE.md", "--dry-run"); rc != 0 || !strings.Contains(out, "CLAUDE.md gets the line @AGENTS.md at its top.") {
		t.Fatalf("rc %d %s", rc, out)
	}
	if got := read(t, claude); got != "# Claude only\n" {
		t.Fatalf("CLAUDE.md changed without a yes: %q", got)
	}
	// Adopt refuses while AGENTS.md says something else.
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "-y"); rc != 1 || !strings.Contains(errOut, "adopt CLAUDE.md --replace") || !strings.Contains(errOut, "link CLAUDE.md") {
		t.Fatalf("rc %d %s", rc, errOut)
	}
	if read(t, filepath.Join(repo, "AGENTS.md")) != "# Rules\n" {
		t.Fatal("AGENTS.md changed")
	}
	// A yes links it, and Gemini gets its file in the same go.
	rc, out, _ := runInstr(t, c, "y\n", true, "link", "CLAUDE.md")
	if rc != 0 || !strings.Contains(out, "Wrote GEMINI.md for gemini") || !strings.Contains(out, "Done.") {
		t.Fatalf("rc %d %s", rc, out)
	}
	if got := read(t, claude); got != "@AGENTS.md\n\n# Claude only\n" {
		t.Errorf("CLAUDE.md: %q", got)
	}
	// A file you wrote is never listed in the exclude file.
	if ex := read(t, filepath.Join(repo, ".git", "info", "exclude")); strings.Contains(ex, "CLAUDE.md") {
		t.Errorf("exclude:\n%s", ex)
	}
	if _, out, _ := runInstr(t, c, "", false); !strings.Contains(out, "claude  ok          reads CLAUDE.md, which includes AGENTS.md\n") {
		t.Errorf("status after link:\n%s", out)
	}
	if rc, out, _ := runInstr(t, c, "", false, "link", "CLAUDE.md", "-y"); rc != 0 || !strings.Contains(out, "already includes") {
		t.Errorf("linking twice: rc %d %s", rc, out)
	}
}

func TestInstructionsAdopt(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	_, out, _ := runInstr(t, c, "", false)
	for _, want := range []string{
		"Source:  no AGENTS.md yet\n", "claude  ok          reads CLAUDE.md\n",
		"codex   ! missing   reads none of this project's instructions (CLAUDE.md)\n",
		"afk instructions adopt CLAUDE.md makes CLAUDE.md the source (AGENTS.md), for codex, gemini.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if rc, out, _ := runInstr(t, c, "", false, "sync"); rc != 0 || !strings.Contains(out, "no AGENTS.md yet") {
		t.Errorf("sync without a source: rc %d %s", rc, out)
	}
	rc, out, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "-y")
	if rc != 0 {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	for _, want := range []string{"AGENTS.md created from CLAUDE.md.", "CLAUDE.md becomes a pointer to AGENTS.md.", "Wrote GEMINI.md for gemini", "Done."} {
		if !strings.Contains(out, want) {
			t.Errorf("adopt lacks %q:\n%s", want, out)
		}
	}
	if read(t, filepath.Join(repo, "AGENTS.md")) != "# Rules\n" || !strings.HasSuffix(read(t, filepath.Join(repo, "CLAUDE.md")), "\n@AGENTS.md\n") {
		t.Error("the files after adopt are wrong")
	}
	_, out, _ = runInstr(t, c, "", false)
	if strings.Contains(out, "!") {
		t.Errorf("status after adopt still warns:\n%s", out)
	}
	// Wrong uses.
	for _, bad := range [][]string{{"adopt"}, {"adopt", "a", "b"}, {"link", "CLAUDE.md", "--replace"}, {"sync", "extra"}, {"status", "-y"}, {"frobnicate"}, {"sync", "--nope"}, {"status", "--repo", filepath.Join(repo, "nope")}} {
		if rc, _, errOut := runInstr(t, c, "", false, bad...); rc != 2 || errOut == "" {
			t.Errorf("afk instructions %v: rc %d %q", bad, rc, errOut)
		}
	}
	for _, bad := range [][]string{{"adopt", "README.md", "-y"}, {"adopt", "../x.md", "-y"}, {"adopt", "AGENTS.md", "-y"}, {"link", "NOPE.md", "-y"}} {
		if rc, _, errOut := runInstr(t, c, "", false, bad...); rc != 1 || errOut == "" {
			t.Errorf("afk instructions %v: rc %d %q", bad, rc, errOut)
		}
	}
}

func TestInstructionsOnTheConfigTab(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.md": "# Claude only\n"})
	s := newPanelSource(c, "")
	ctx := context.Background()
	view := func() (map[string]string, map[string]string) {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows, confirm := map[string]string{}, map[string]string{}
		for _, r := range v.Rows {
			rows[r[0]] = r[1]
			if e, ok := v.Edit[r[0]]; ok && e.Action != "" {
				confirm[r[0]] = e.Confirm
			}
		}
		return rows, confirm
	}
	rows, confirm := view()
	if rows["instructions.warn"] != "on" || rows["instructions.commit"] != "off" || !strings.HasPrefix(rows[instrProject], "AGENTS.md in ") {
		t.Errorf("rows: %v", rows)
	}
	if rows[instrCLI+"claude"] != "! reads CLAUDE.md, which doesn't include AGENTS.md" || rows[instrCLI+"codex"] != "reads AGENTS.md" {
		t.Errorf("CLI rows: %q %q", rows[instrCLI+"claude"], rows[instrCLI+"codex"])
	}
	// Each thing AFK can do is a row that says what it will change.
	link, adopt := instrLink+"CLAUDE.md)", instrAdopt+"CLAUDE.md)"
	if !strings.Contains(confirm[instrSync], "GEMINI.md for gemini") || !strings.Contains(confirm[link], "You wrote CLAUDE.md") {
		t.Fatalf("confirmations: %v", confirm)
	}
	// AGENTS.md says something else, and the Config tab never replaces
	// it: there is no adopt row, and a yes to one changes nothing.
	if c, ok := confirm[adopt]; ok {
		t.Fatalf("an adopt row that would replace AGENTS.md: %s", c)
	}
	if _, err := s.ConfigSet(ctx, adopt, "yes"); err == nil || read(t, filepath.Join(repo, "AGENTS.md")) != "# Rules\n" || read(t, filepath.Join(repo, "CLAUDE.md")) != "# Claude only\n" {
		t.Fatalf("adopt from the Config tab: %v", err)
	}
	if msg, err := s.ConfigSet(ctx, link, "yes"); err != nil || !strings.Contains(msg, "CLAUDE.md") || !strings.Contains(msg, "GEMINI.md") {
		t.Fatalf("%q %v", msg, err)
	}
	if read(t, filepath.Join(repo, "CLAUDE.md")) != "@AGENTS.md\n\n# Claude only\n" {
		t.Error("CLAUDE.md wasn't linked")
	}
	rows, confirm = view()
	if len(confirm) != 0 || rows[instrCLI+"claude"] != "reads CLAUDE.md, which includes AGENTS.md" {
		t.Errorf("after the link: rows %v, actions %v", rows, confirm)
	}
	for k, v := range map[string]string{"instructions.warn": "off", "instructions.commit": "on"} {
		if _, err := s.ConfigSet(ctx, k, v); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	if rows, _ := view(); rows["instructions.warn"] != "off" || rows["instructions.commit"] != "on" {
		t.Errorf("switches: %v", rows)
	}
}

// The pointer that takes the place of a file you wrote is yours to
// commit: it is never listed in the exclude file.
func TestAnAdoptedFileStaysVisibleToGit(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"CLAUDE.md": "# Rules\n"})
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "-y"); rc != 0 {
		t.Fatal(errOut)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	ex := read(t, filepath.Join(repo, ".git", "info", "exclude"))
	if strings.Contains(ex, "CLAUDE.md") || !strings.Contains(ex, "\n/GEMINI.md\n") {
		t.Errorf("exclude:\n%s", ex)
	}
}

// editWhileAsked changes a file when the question is read, then answers
// yes: the person looked at the file while "Go ahead? [y/N]" waited.
type editWhileAsked struct {
	path, text string
	done       bool
}

func (e *editWhileAsked) Read(p []byte) (int, error) {
	if !e.done {
		e.done = true
		_ = os.WriteFile(e.path, []byte(e.text), 0o644)
		return copy(p, "y\n"), nil
	}
	return 0, io.EOF
}

func TestAnEditMadeWhileAFKAsksIsKept(t *testing.T) {
	for _, argv := range [][]string{{"link", "CLAUDE.md"}, {"adopt", "CLAUDE.md"}} {
		files := map[string]string{"CLAUDE.md": "# Claude only\n"}
		if argv[0] == "link" {
			files["AGENTS.md"] = "# Rules\n"
		}
		c, repo := instrCore(t, files)
		claude := filepath.Join(repo, "CLAUDE.md")
		const edited = "# Claude only\nA NEW RULE I JUST ADDED\n"
		var o, e bytes.Buffer
		rc := instructionsRun(instrDeps{c: c, in: &editWhileAsked{path: claude, text: edited}, interactive: true}, argv, &o, &e)
		if rc != 1 || !strings.Contains(e.String(), "changed since AFK looked at it; nothing was written") {
			t.Errorf("%v: rc %d %q", argv, rc, e.String())
		}
		if got := read(t, claude); got != edited {
			t.Errorf("%v: the edit is gone: %q", argv, got)
		}
		if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); argv[0] == "adopt" && err == nil {
			t.Errorf("%v: AGENTS.md was written from the old text", argv)
		}
		// Asked again, it works from the file as it is now.
		if rc, _, errOut := runInstr(t, c, "", false, append(argv, "-y")...); rc != 0 {
			t.Errorf("%v again: %s", argv, errOut)
		}
		if got := read(t, claude) + read(t, filepath.Join(repo, "AGENTS.md")); !strings.Contains(got, "A NEW RULE I JUST ADDED") {
			t.Errorf("%v again: %q", argv, got)
		}
	}
}

// The Config tab's yes is a yes to what the row said, and to nothing
// else.
func TestTheConfigTabDoesOnlyWhatItShowed(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"CLAUDE.md": "# Claude only\n"})
	s := newPanelSource(c, "")
	ctx := context.Background()
	adopt := instrAdopt + "CLAUDE.md)"
	// Nothing was shown yet: nothing is done.
	if _, err := s.ConfigSet(ctx, adopt, "yes"); err == nil {
		t.Fatal("a row that was never shown ran")
	}
	v, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.Edit[adopt].Confirm, "AGENTS.md is created from CLAUDE.md") {
		t.Fatalf("confirm: %q", v.Edit[adopt].Confirm)
	}
	// Meanwhile (a git pull, an editor, another agent) AGENTS.md appears.
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# pulled from the team\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := s.ConfigSet(ctx, adopt, "yes"); err == nil {
		t.Errorf("adopt ran: %s", msg)
	}
	if got := read(t, filepath.Join(repo, "AGENTS.md")) + read(t, filepath.Join(repo, "CLAUDE.md")); got != "# pulled from the team\n# Claude only\n" {
		t.Fatalf("files changed: %q", got)
	}
	// The same for a file that changed after its row was drawn.
	if err := os.Remove(filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("# Claude only\nand more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, adopt, "yes"); err == nil || !strings.Contains(err.Error(), "changed since this row was shown") {
		t.Errorf("adopt of a changed file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); err == nil {
		t.Error("AGENTS.md was written")
	}
	// Shown again, it runs.
	if _, err := s.Config(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, adopt, "yes"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(repo, "AGENTS.md")); got != "# Claude only\nand more\n" {
		t.Errorf("AGENTS.md %q", got)
	}
}

func TestLinkLeavesALinkedFileAlone(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n"})
	shared := filepath.Join(c.Home, "dotfiles-CLAUDE.md")
	if err := os.WriteFile(shared, []byte("# my shared claude rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(repo, "CLAUDE.md")
	if err := os.Symlink(shared, claude); err != nil {
		t.Fatal(err)
	}
	rc, _, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md", "-y")
	if rc != 1 || !strings.Contains(errOut, "CLAUDE.md is a link to another file") {
		t.Errorf("rc %d %q", rc, errOut)
	}
	if fi, _ := os.Lstat(claude); fi.Mode()&os.ModeSymlink == 0 || read(t, shared) != "# my shared claude rules\n" {
		t.Error("the linked file changed")
	}
}

// Only AFK's own lines in .git/info/exclude are AFK's to take out.
func TestTheExcludeFileKeepsYourLines(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n"})
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude, []byte("# mine\n/GEMINI.md\n/notes.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if got := read(t, exclude); got != "# mine\n/GEMINI.md\n/notes.txt\n"+excludeMark+"\n/GEMINI.md\n" {
		t.Fatalf("exclude after sync:\n%s", got)
	}
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "instructions.commit", "true", false); err != nil {
		t.Fatal(err)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if got := read(t, exclude); got != "# mine\n/GEMINI.md\n/notes.txt\n"+excludeMark+"\n" {
		t.Errorf("exclude with instructions.commit on:\n%s", got)
	}
}

// A file of AFK's that someone edited is theirs, and comes off the list
// of files kept out of commits.
func TestAnEditedFileOfAFKsComesOffTheExcludeList(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n"})
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if !strings.Contains(read(t, exclude), "\n/GEMINI.md\n") {
		t.Fatal("GEMINI.md isn't listed")
	}
	gem := filepath.Join(repo, "GEMINI.md")
	if err := os.WriteFile(gem, []byte(read(t, gem)+"\n# my own Gemini rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, _ := runInstr(t, c, "", false)
	if !strings.Contains(out, "GEMINI.md (AFK's, edited since)") {
		t.Errorf("status:\n%s", out)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if got := read(t, exclude); strings.Contains(got, "/GEMINI.md") {
		t.Errorf("exclude:\n%s", got)
	}
}

func TestExcludeEdit(t *testing.T) {
	for _, c := range []struct {
		name, text string
		add, drop  []string
		want       string
	}{
		{"first line of AFK's", "", []string{"/a"}, nil, excludeMark + "\n/a\n"},
		{"added under the mark, not at the end", excludeMark + "\n/a\n\n# mine\n/b\n", []string{"/c"}, nil, excludeMark + "\n/a\n/c\n\n# mine\n/b\n"},
		{"only AFK's line goes", "/a\n" + excludeMark + "\n/a\n/b\n", nil, []string{"/a"}, "/a\n" + excludeMark + "\n/b\n"},
		{"a line below a blank is theirs", excludeMark + "\n/a\n\n/b\n", nil, []string{"/b"}, ""},
		{"no mark, nothing of AFK's", "/a\n", nil, []string{"/a"}, ""},
		{"the old mark counts", oldExcludeMark + "\n/a\n", []string{"/b"}, []string{"/a"}, oldExcludeMark + "\n/b\n"},
		{"already there", excludeMark + "\n/a\n", []string{"/a"}, nil, ""},
	} {
		got, changed := excludeEdit(c.text, c.add, c.drop)
		if want := c.want; (want == "") == changed || (changed && got != want) {
			t.Errorf("%s: changed %v\n%s", c.name, changed, got)
		}
	}
}

func TestStatusNamesPersonalAndOutOfDateFiles(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "CLAUDE.local.md": "mine\n"})
	_ = repo
	_, out, _ := runInstr(t, c, "", false)
	if !strings.Contains(out, "CLAUDE.local.md (yours, personal)") {
		t.Errorf("status:\n%s", out)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.local.md", "-y", "--replace"); rc != 1 || !strings.Contains(errOut, "personal file") {
		t.Errorf("adopt of a personal file: rc %d %q", rc, errOut)
	}
}
