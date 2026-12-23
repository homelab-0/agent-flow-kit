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
		"afk instructions link CLAUDE.md adds a line to CLAUDE.md that includes AGENTS.md, for claude. afk instructions adopt CLAUDE.md --replace makes it the source instead, in place of what AGENTS.md says now.\n",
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
	// A yes links it: the one line it showed, and no other file. What
	// sync would write is said, and left to sync.
	rc, out, _ := runInstr(t, c, "y\n", true, "link", "CLAUDE.md")
	if rc != 0 || !strings.Contains(out, "Done.") || !strings.Contains(out, "afk instructions sync writes the file gemini needs.") {
		t.Fatalf("rc %d %s", rc, out)
	}
	if got := read(t, claude); got != "@AGENTS.md\n\n# Claude only\n" {
		t.Errorf("CLAUDE.md: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "GEMINI.md")); err == nil {
		t.Error("link wrote GEMINI.md, which it never showed")
	}
	if rc, out, _ := runInstr(t, c, "", false, "sync"); rc != 0 || !strings.Contains(out, "Wrote GEMINI.md for gemini: a pointer to AGENTS.md.") {
		t.Fatalf("sync: rc %d %s", rc, out)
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
	for _, want := range []string{"AGENTS.md is created from CLAUDE.md.", "CLAUDE.md becomes a pointer to AGENTS.md.", "GEMINI.md is written for gemini: a pointer to AGENTS.md.", "Done."} {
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
	token := map[string]string{}
	view := func() (map[string]string, map[string]string) {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows, confirm := map[string]string{}, map[string]string{}
		for _, r := range v.Rows {
			rows[r[0]] = r[1]
			if e, ok := v.Edit[r[0]]; ok && e.Action != "" && strings.HasPrefix(r[0], "instructions") {
				confirm[r[0]], token[r[0]] = e.Confirm, e.Token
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
	if !strings.Contains(confirm[instrSync], "GEMINI.md is written for gemini") || !strings.Contains(confirm[link], "You wrote CLAUDE.md") || token[link] == "" || token[instrSync] == "" {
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
	// A bare yes names no question, and does nothing.
	if _, err := s.ConfigSet(ctx, link, "yes"); err == nil {
		t.Fatal("a yes that names no question ran")
	}
	if msg, err := s.ConfigSet(ctx, link, token[link]); err != nil || msg != "wrote CLAUDE.md" {
		t.Fatalf("%q %v", msg, err)
	}
	if read(t, filepath.Join(repo, "CLAUDE.md")) != "@AGENTS.md\n\n# Claude only\n" {
		t.Error("CLAUDE.md wasn't linked")
	}
	// The link wrote what it showed. Gemini's file is the sync row's.
	_, confirm = view()
	if _, ok := confirm[instrSync]; !ok || len(confirm) != 1 {
		t.Fatalf("after the link: actions %v", confirm)
	}
	if msg, err := s.ConfigSet(ctx, instrSync, token[instrSync]); err != nil || msg != "wrote GEMINI.md" {
		t.Fatalf("%q %v", msg, err)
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
	// The question names every file a yes writes.
	asked := v.Edit[adopt]
	for _, want := range []string{"AGENTS.md is created from CLAUDE.md", "CLAUDE.md becomes a pointer to AGENTS.md", "GEMINI.md is written for gemini"} {
		if !strings.Contains(asked.Confirm, want) {
			t.Fatalf("confirm lacks %q: %q", want, asked.Confirm)
		}
	}
	// Meanwhile (a git pull, an editor, another agent) AGENTS.md appears.
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# pulled from the team\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := s.ConfigSet(ctx, adopt, asked.Token); err == nil {
		t.Errorf("adopt ran: %s", msg)
	}
	if got := read(t, filepath.Join(repo, "AGENTS.md")) + read(t, filepath.Join(repo, "CLAUDE.md")); got != "# pulled from the team\n# Claude only\n" {
		t.Fatalf("files changed: %q", got)
	}
	// The same for a file that changed after its row was drawn.
	if err := os.Remove(filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if v, err = s.Config(ctx); err != nil {
		t.Fatal(err)
	}
	asked = v.Edit[adopt]
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("# Claude only\nand more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The tab loads again while the question is still on screen (r, or
	// the reload after another setting was saved): the yes is still a yes
	// to the question that was asked, not to what the row says now.
	if v, err = s.Config(ctx); err != nil {
		t.Fatal(err)
	}
	if v.Edit[adopt].Token == asked.Token {
		t.Fatal("two different plans carry the same token")
	}
	if _, err := s.ConfigSet(ctx, adopt, asked.Token); err == nil || !strings.Contains(err.Error(), "changed since this row was shown") {
		t.Errorf("adopt of a changed file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); err == nil {
		t.Error("AGENTS.md was written")
	}
	// Asked again, it runs, and writes the files it named.
	if msg, err := s.ConfigSet(ctx, adopt, v.Edit[adopt].Token); err != nil || msg != "wrote AGENTS.md, CLAUDE.md, GEMINI.md" {
		t.Fatalf("%q %v", msg, err)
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
	if got := read(t, exclude); got != "# mine\n/GEMINI.md\n/notes.txt\n"+excludeMark+"\n/GEMINI.md\n"+excludeEnd+"\n" {
		t.Fatalf("exclude after sync:\n%s", got)
	}
	// A line someone adds at the end of the file, right under AFK's, is
	// theirs: it is outside AFK's two lines, and no sync takes it out.
	if err := os.WriteFile(exclude, []byte(read(t, exclude)+"/CLAUDE.local.md\n/CLAUDE.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CLAUDE.local.md", "CLAUDE.md"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("my own notes\n@AGENTS.md\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if got := read(t, exclude); !strings.HasSuffix(got, excludeEnd+"\n/CLAUDE.local.md\n/CLAUDE.md\n") {
		t.Fatalf("a line someone added is gone:\n%s", got)
	}
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "instructions.commit", "true", false); err != nil {
		t.Fatal(err)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatal(errOut)
	}
	if got := read(t, exclude); got != "# mine\n/GEMINI.md\n/notes.txt\n/CLAUDE.local.md\n/CLAUDE.md\n" {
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
	block := func(lines ...string) string {
		return excludeMark + "\n" + strings.Join(lines, "\n") + "\n" + excludeEnd + "\n"
	}
	for _, c := range []struct {
		name, text string
		add, drop  []string
		want       string // "" for no change
	}{
		{"first line of AFK's", "", []string{"/a"}, nil, block("/a")},
		{"added inside the block, not at the end", block("/a") + "\n# mine\n/b\n", []string{"/c"}, nil, block("/a", "/c") + "\n# mine\n/b\n"},
		{"only AFK's line goes", "/a\n" + block("/a", "/b"), nil, []string{"/a"}, "/a\n" + block("/b")},
		{"a line after the end line is theirs", block("/a") + "/b\n", nil, []string{"/b"}, ""},
		{"and is no reason not to add AFK's own", block("/a") + "/b\n", []string{"/b"}, nil, block("/a", "/b") + "/b\n"},
		{"the last of AFK's lines takes the block with it", "# mine\n/x\n" + block("/a") + "/b\n", nil, []string{"/a"}, "# mine\n/x\n/b\n"},
		{"no mark, nothing of AFK's", "/a\n", nil, []string{"/a"}, ""},
		{"already there", block("/a"), []string{"/a"}, nil, ""},
		{"a CRLF file keeps its line ends", strings.ReplaceAll(block("/a"), "\n", "\r\n"), []string{"/b"}, nil, strings.ReplaceAll(block("/a", "/b"), "\n", "\r\n")},
		// A block from before the end line: AFK's lines run from the
		// heading to the next blank line or comment, and the first change
		// closes the block.
		{"an open block is closed", excludeMark + "\n/a\n\n# mine\n/b\n", []string{"/c"}, nil, block("/a", "/c") + "\n# mine\n/b\n"},
		{"a line below a blank is theirs", excludeMark + "\n/a\n\n/b\n", nil, []string{"/b"}, ""},
		{"the old heading counts", oldExcludeMark + "\n/a\n", []string{"/b"}, []string{"/a"}, block("/b")},
		// 0.5.0 put every new line at the end of the file, wherever its
		// heading was: under the old heading such a line is AFK's.
		{"a line 0.5.0 wrote below someone's comment", oldExcludeMark + "\n/s/a/\n# mine\n/scratch/\n/s/b/\n", nil, []string{"/s/b/"}, block("/s/a/") + "# mine\n/scratch/\n"},
		{"and is not added a second time", oldExcludeMark + "\n/s/a/\n# mine\n/scratch/\n/s/b/\n", []string{"/s/b/"}, nil, ""},
		{"and moves into the block with the next change", oldExcludeMark + "\n/s/a/\n# mine\n/scratch/\n/s/b/\n", []string{"/s/b/", "/s/c/"}, nil, block("/s/a/", "/s/b/", "/s/c/") + "# mine\n/scratch/\n"},
	} {
		got, changed := excludeEdit(c.text, c.add, c.drop, true)
		if want := c.want; (want == "") == changed || (changed && got != want) {
			t.Errorf("%s: changed %v\n%q", c.name, changed, got)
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

// doWhileAsked runs a function when the question is read, then says yes.
type doWhileAsked struct {
	do   func()
	done bool
}

func (e *doWhileAsked) Read(p []byte) (int, error) {
	if !e.done {
		e.done = true
		e.do()
		return copy(p, "y\n"), nil
	}
	return 0, io.EOF
}

// adopt of a file that says what AGENTS.md says: AGENTS.md changes or
// goes (a git checkout, an editor) while "Go ahead?" waits. The yes
// writes nothing, so the file's text is still in a file.
func TestAdoptKeepsTheTextWhenTheSourceChangesWhileAsked(t *testing.T) {
	for name, then := range map[string]func(agents string){
		"rewritten": func(agents string) { _ = os.WriteFile(agents, []byte("# a branch with other rules\n"), 0o644) },
		"deleted":   func(agents string) { _ = os.Remove(agents) },
	} {
		c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\nrule one\n", "CLAUDE.md": "# Rules\nrule one\n"})
		agents, claude := filepath.Join(repo, "AGENTS.md"), filepath.Join(repo, "CLAUDE.md")
		var o, e bytes.Buffer
		rc := instructionsRun(instrDeps{c: c, in: &doWhileAsked{do: func() { then(agents) }}, interactive: true}, []string{"adopt", "CLAUDE.md"}, &o, &e)
		if !strings.Contains(o.String(), "AGENTS.md already says the same, and stays as it is.") {
			t.Errorf("%s: the plan doesn't name AGENTS.md:\n%s", name, o.String())
		}
		if rc != 1 || !strings.Contains(e.String(), "nothing was written") {
			t.Errorf("%s: rc %d, stderr %q", name, rc, e.String())
		}
		if got := read(t, claude); got != "# Rules\nrule one\n" {
			t.Errorf("%s: CLAUDE.md is now %q", name, got)
		}
		if _, err := os.Stat(filepath.Join(repo, "GEMINI.md")); err == nil {
			t.Errorf("%s: GEMINI.md was written", name)
		}
	}
}

// What "Go ahead?" was asked about is all a yes writes.
func TestAYesWritesOnlyWhatWasShown(t *testing.T) {
	for _, argv := range [][]string{{"adopt", "CLAUDE.md"}, {"link", "CLAUDE.md"}} {
		files := map[string]string{"CLAUDE.md": "# Rules\n"}
		if argv[0] == "link" {
			files["AGENTS.md"] = "# Shared\n"
		}
		c, repo := instrCore(t, files)
		var o, e bytes.Buffer
		if rc := instructionsRun(instrDeps{c: c, in: strings.NewReader("y\n"), interactive: true}, argv, &o, &e); rc != 0 {
			t.Fatal(e.String())
		}
		shown, _, _ := strings.Cut(o.String(), "Go ahead?")
		for _, name := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"} {
			before, was := files[name]
			now, err := os.ReadFile(filepath.Join(repo, name))
			if changed := (err == nil) != was || string(now) != before; changed && !strings.Contains(shown, name+" ") {
				t.Errorf("%v wrote %s; before the question AFK said only:\n%s", argv, name, shown)
			}
		}
	}
}

// A CLI no command of AFK's fixes is named with the reason, also where no
// table stands above the line.
func TestSyncSaysWhyNothingIsWrittenForACLI(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "docs.md": "# Claude only\n"})
	if err := os.Symlink("docs.md", filepath.Join(repo, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	rc, out, errOut := runInstr(t, c, "", false, "sync")
	if rc != 0 {
		t.Fatal(errOut)
	}
	want := "claude reads CLAUDE.md, which doesn't include AGENTS.md; CLAUDE.md is a link to another file, and AFK leaves links as they are. There is nothing for AFK to write here.\n"
	if !strings.Contains(out, want) || strings.Contains(out, "link CLAUDE.md") {
		t.Errorf("sync:\n%s", out)
	}
}

// AFK 0.5.0 had no instruction files: under its heading a /GEMINI.md line
// can only be the person's own. A sync must not take it out.
func TestExcludeKeepsYourLineUnderThe050Heading(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "GEMINI.md": "# my private Gemini notes\n"})
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	// What a 0.5.0 project-skills sync left, and below it the person's own
	// lines.
	before := oldExcludeMark + "\n/.claude/skills/review/\n\n# mine: my Gemini notes stay out of commits\n/GEMINI.md\n"
	if err := os.WriteFile(exclude, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		out, _ := exec.Command("git", "-C", repo, "status", "--porcelain", "--", "GEMINI.md").Output()
		return strings.TrimSpace(string(out))
	}
	if s := status(); s != "" {
		t.Fatalf("setup: git already sees GEMINI.md: %q", s)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	if got := read(t, exclude); got != before {
		t.Errorf("sync rewrote .git/info/exclude and took the person's own line out:\n--- before\n%s--- after\n%s", before, got)
	}
	if s := status(); s != "" {
		t.Errorf("the private file is now offered to git: %q", s)
	}
}

// A line 0.5.0 wrote at the end of the file stays AFK's after another
// change closed the block.
func TestA050SkillLineStaysAFKsAfterTheBlockIsClosed(t *testing.T) {
	text := oldExcludeMark + "\n/.claude/skills/a/\n# mine\n/scratch/\n/.claude/skills/b/\n"
	text, changed := excludeEdit(text, []string{"/.claude/skills/c/"}, nil, true)
	if !changed {
		t.Fatal("not changed")
	}
	// Now AFK removes its copy of skill b.
	got, _ := excludeEdit(text, nil, []string{"/.claude/skills/b/"}, true)
	if strings.Contains(got, "/.claude/skills/b/") {
		t.Errorf("AFK's own 0.5.0 line for a copy it removed stays in the file for good:\n%s", got)
	}
	if !strings.Contains(got, "# mine\n/scratch/\n") {
		t.Errorf("a line that isn't a skill copy's was taken:\n%s", got)
	}
	for line, want := range map[string]bool{"/.claude/skills/b/": true, "/.agents/skills/review/": true, "/.claude/skills/": false, "/.claude/skills/a/b/": false, "/.claude/skills/*/": false, "/scratch/": false, "/GEMINI.md": false} {
		if skillCopyPattern(line) != want {
			t.Errorf("%s: a skill copy's pattern is %v", line, !want)
		}
	}
}

// A project whose rules are in .github/copilot-instructions.md, with
// CLAUDE.md linked to it. AFK itself names the adopt.
func TestAdoptOfALinkedToFileLeavesClaudeItsRules(t *testing.T) {
	c, repo := instrCore(t, nil)
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".github", "copilot-instructions.md"), []byte("# The rules\nnever force-push\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".github/copilot-instructions.md", filepath.Join(repo, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	_, out, _ := runInstr(t, c, "", false)
	if !strings.Contains(out, "claude  ok") || !strings.Contains(out, "afk instructions adopt .github/copilot-instructions.md makes") {
		t.Fatalf("setup: status:\n%s", out)
	}
	rc, plan, errOut := runInstr(t, c, "", false, "adopt", ".github/copilot-instructions.md", "-y")
	if rc != 0 {
		t.Fatalf("adopt: rc %d %s", rc, errOut)
	}
	t.Logf("the plan a yes was given to:\n%s", plan)
	// What Claude Code reads now.
	if got := read(t, filepath.Join(repo, "CLAUDE.md")); !strings.Contains(got, "never force-push") && !strings.Contains(got, "@AGENTS.md") {
		t.Errorf("claude read the rules before the adopt; CLAUDE.md now reads as:\n%s", got)
	}
	_, out, _ = runInstr(t, c, "", false)
	if !strings.Contains(out, "claude  ok") {
		t.Errorf("status after the adopt:\n%s", out)
	}
	// And the fix the row names.
	if rc, out, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Errorf("afk instructions sync after the adopt: rc %d\n%s%s", rc, out, errOut)
	}
}

// From a subfolder, a path is the path the shell would resolve.
func TestAFileNamedFromASubfolder(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"CLAUDE.md": "# Rules\n"}) // c.Cwd is repo/sub
	rc, out, errOut := runInstr(t, c, "", false, "adopt", "../CLAUDE.md", "--dry-run")
	if rc != 0 {
		t.Errorf("adopt ../CLAUDE.md from %s: rc %d %s%s", filepath.Base(c.Cwd), rc, out, errOut)
	}
	if err := os.WriteFile(filepath.Join(repo, "sub", "CLAUDE.md"), []byte("# only for sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, out, errOut = runInstr(t, c, "", false, "adopt", "./CLAUDE.md", "--dry-run")
	if rc == 0 || !strings.Contains(errOut, "sub/CLAUDE.md") {
		t.Errorf("adopt ./CLAUDE.md from sub/ is about the root's CLAUDE.md, not the file named: rc %d\n%s%s", rc, out, errOut)
	}
	// A bare name that isn't in this folder is the one afk instructions
	// printed, from the root.
	if err := os.Remove(filepath.Join(repo, "sub", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "--dry-run"); rc != 0 || !strings.Contains(out, "AGENTS.md is created from CLAUDE.md") {
		t.Errorf("adopt CLAUDE.md from sub/: rc %d\n%s%s", rc, out, errOut)
	}
}

// AFK 0.5.0 wrote its lines at the end of .git/info/exclude, so a line
// someone adds with `echo /GEMINI.md >> .git/info/exclude` lands right
// under AFK's block, with no blank line between. 0.5.0 never listed an
// instruction file, so that line can only be the person's own. A sync
// leaves it in, and git still doesn't offer the private file.
func TestExcludeKeepsYourLineRightUnderThe050Lines(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Rules\n", "GEMINI.md": "# my private Gemini notes\n"})
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	before := oldExcludeMark + "\n/.claude/skills/review/\n/GEMINI.md\n"
	if err := os.WriteFile(exclude, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		out, _ := exec.Command("git", "-C", repo, "status", "--porcelain", "--", "GEMINI.md").Output()
		return strings.TrimSpace(string(out))
	}
	if s := status(); s != "" {
		t.Fatalf("setup: git already sees GEMINI.md: %q", s)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "sync"); rc != 0 {
		t.Fatalf("rc %d %s %s", rc, out, errOut)
	}
	if got := read(t, exclude); !strings.Contains(got, "/GEMINI.md") {
		t.Errorf("sync took the person's own /GEMINI.md line out of a 0.5.0 file:\n--- before\n%s--- after\n%s", before, got)
	}
	if s := status(); s != "" {
		t.Errorf("the private file is now offered to git: %q", s)
	}
}

// The same at the level of excludeEdit, for both names AFK writes.
func TestExcludeEditKeepsAnInstructionLineUnderTheOldHeading(t *testing.T) {
	for _, name := range []string{"/CLAUDE.md", "/GEMINI.md"} {
		text := oldExcludeMark + "\n/.claude/skills/review/\n" + name + "\n"
		got, changed := excludeEdit(text, nil, []string{name}, false)
		if changed || !strings.Contains(got, name) {
			t.Errorf("%s under the 0.5.0 heading, which 0.5.0 can't have written, was taken out:\n%q", name, got)
		}
	}
}

// The command afk instructions prints is "afk instructions link
// CLAUDE.md", and it means the project's CLAUDE.md from anywhere in the
// repository: also from a folder that has a CLAUDE.md of its own (a
// nested one, as Claude Code reads). That one is ./CLAUDE.md.
func TestTheCommandStatusPrintsWorksFromAFolderWithItsOwnFile(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "# Claude only\n"}) // c.Cwd is repo/sub
	if err := os.WriteFile(filepath.Join(repo, "sub", "CLAUDE.md"), []byte("# only for sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, out, _ := runInstr(t, c, "", false)
	if !strings.Contains(out, "afk instructions link CLAUDE.md adds a line to CLAUDE.md") {
		t.Fatalf("setup: status doesn't name the link:\n%s", out)
	}
	rc, out, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md", "--dry-run")
	if rc != 0 || !strings.Contains(out, "CLAUDE.md gets the line @AGENTS.md at its top") {
		t.Errorf("afk instructions link CLAUDE.md, as status printed it, from sub/: rc %d\n%s%s", rc, out, errOut)
	}
	// The folder's own file, named as a shell would: no CLI reads it as
	// the project's instructions, and the refusal names that file.
	rc, _, errOut = runInstr(t, c, "", false, "link", "./CLAUDE.md", "--dry-run")
	if rc == 0 || !strings.Contains(errOut, "sub/CLAUDE.md is not an instructions file") {
		t.Errorf("link ./CLAUDE.md from sub/: rc %d %s", rc, errOut)
	}
}

// An absolute path is a path to the file whichever way the project was
// reached: through a linked folder ($PWD/CLAUDE.md where the home folder
// or the checkout is a link) it works as a relative path from there does.
func TestAnAbsolutePathThroughALinkedFolder(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "# Claude only\n"})
	alias := filepath.Join(c.Home, "app-link")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skip(err)
	}
	c.Cwd = alias
	if rc, out, errOut := runInstr(t, c, "", false, "link", "./CLAUDE.md", "--dry-run"); rc != 0 {
		t.Fatalf("setup: the relative path is refused too: %d %s%s", rc, out, errOut)
	}
	rc, out, errOut := runInstr(t, c, "", false, "link", filepath.Join(alias, "CLAUDE.md"), "--dry-run")
	if rc != 0 {
		t.Errorf("link <absolute path through a link to the project>: rc %d\n%s%s", rc, out, errOut)
	}
	// One that leads out of the project is refused by its own name.
	out2 := filepath.Join(c.Home, "CLAUDE.md")
	if rc, _, errOut := runInstr(t, c, "", false, "link", out2, "--dry-run"); rc == 0 || !strings.Contains(errOut, "is not a file in this project") {
		t.Errorf("link %s: rc %d %s", out2, rc, errOut)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "link", "../CLAUDE.md", "--dry-run"); rc == 0 || !strings.Contains(errOut, "is not a file in this project") {
		t.Errorf("link ../CLAUDE.md from the root: rc %d %s", rc, errOut)
	}
}

// With --repo, a relative path is still taken from the folder the command
// runs in, so the path a shell completes is the file AFK takes. A name as
// afk instructions prints it is the project's file from there too.
func TestARelativePathWithRepoIsFromWhereYouAre(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "# Claude only\n"})
	c.Cwd = filepath.Dir(repo) // <home>/repos, outside the project
	// --repo is given in full: the process's own working folder is not the
	// test's.
	rc, out, errOut := runInstr(t, c, "", false, "link", "app/CLAUDE.md", "--repo", repo, "--dry-run")
	if rc != 0 {
		t.Errorf("from %s, link app/CLAUDE.md --repo %s: rc %d\n%s%s", c.Cwd, repo, rc, out, errOut)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md", "--repo", repo, "--dry-run"); rc != 0 {
		t.Errorf("from %s, link CLAUDE.md --repo %s: rc %d\n%s%s", c.Cwd, repo, rc, out, errOut)
	}
}

// With an AGENTS.md that is a link, adopt is refused (AFK leaves links as
// they are), so status doesn't offer it beside the link that does run.
func TestStatusOffersNoAdoptIntoALinkedSource(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"sub/rules.md": "# Team\n", "CLAUDE.md": "# Claude only\n"})
	if err := os.Symlink(filepath.Join("sub", "rules.md"), filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	_, out, _ := runInstr(t, c, "", false)
	if !strings.Contains(out, "afk instructions link CLAUDE.md adds a line to CLAUDE.md") || strings.Contains(out, "adopt CLAUDE.md") {
		t.Errorf("status:\n%s", out)
	}
	if rc, _, errOut := runInstr(t, c, "", false, "adopt", "CLAUDE.md", "--replace", "-y"); rc == 0 || !strings.Contains(errOut, "AGENTS.md is a link") {
		t.Errorf("adopt: rc %d %s", rc, errOut)
	}
	if rc, out, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md", "-y"); rc != 0 {
		t.Errorf("link: rc %d %s%s", rc, out, errOut)
	}
	if got := read(t, filepath.Join(repo, "sub", "rules.md")); got != "# Team\n" {
		t.Errorf("the linked source changed: %q", got)
	}
}
