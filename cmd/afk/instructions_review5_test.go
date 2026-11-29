package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// From sub/, a shell takes x/../CLAUDE.md as sub/CLAUDE.md. There is none,
// so the answer is that there is none: the root's CLAUDE.md is not what
// was named, and is left as it is.
func TestADotDotPathToAFileThatIsNotThereIsNotTheRootsFile(t *testing.T) {
	c, repo := instrCore(t, map[string]string{"AGENTS.md": "# Team\n", "CLAUDE.md": "# Claude only\n"})
	_ = os.MkdirAll(filepath.Join(repo, "sub", "x"), 0o755)
	c.Cwd = filepath.Join(repo, "sub")
	for _, arg := range []string{"x/../CLAUDE.md", "nothere/../CLAUDE.md", "x/./../CLAUDE.md"} {
		rc, out, errOut := runInstr(t, c, "", false, "link", arg, "-y")
		if got := read(t, filepath.Join(repo, "CLAUDE.md")); got != "# Claude only\n" {
			t.Fatalf("from sub/, link %s -y (rc %d) wrote the root's CLAUDE.md, and sub/CLAUDE.md is the file a shell means:\n%s%s", arg, rc, out, errOut)
		}
		if rc == 0 || !strings.Contains(errOut, "sub/CLAUDE.md") {
			t.Errorf("from sub/, link %s: rc %d, and the refusal doesn't name sub/CLAUDE.md:\n%s%s", arg, rc, out, errOut)
		}
	}
	// The name as AFK prints it is still the root's file from sub/.
	if rc, out, errOut := runInstr(t, c, "", false, "link", "CLAUDE.md", "-y"); rc != 0 || !strings.Contains(read(t, filepath.Join(repo, "CLAUDE.md")), "@AGENTS.md") {
		t.Errorf("from sub/, link CLAUDE.md: rc %d\n%s%s", rc, out, errOut)
	}
}

// .claude is a link to the project's own root, so the root is on the way
// to ./.claude/CLAUDE.md twice. The name kept is the one that was
// written, .claude/CLAUDE.md: that is the name the CLI opens.
func TestAPathThatPassesTheRootTwiceKeepsTheNameAsWritten(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(root, ".claude")); err != nil {
		t.Skip(err)
	}
	names := []string{"AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md"}
	for _, arg := range []string{"./.claude/CLAUDE.md", filepath.Join(root, ".claude", "CLAUDE.md")} {
		if got := filepath.ToSlash(fileArg(root, root, arg, names)); got != ".claude/CLAUDE.md" {
			t.Errorf("%s is taken as %q, want .claude/CLAUDE.md", arg, got)
		}
	}
}

// AFK's own line under the block it closed is still taken out when its
// file is no longer AFK's, old heading or new, and the person's line
// below the block stays.
func TestAFKsOwnInstructionLineStillGoes(t *testing.T) {
	for name, text := range map[string]string{
		"closed":           excludeMark + "\n/.claude/skills/review/\n/CLAUDE.md\n" + excludeEnd + "\n/CLAUDE.md\n",
		"new, not closed":  excludeMark + "\n/.claude/skills/review/\n/CLAUDE.md\n\n/GEMINI.md\n/CLAUDE.md\n",
		"closed, old head": oldExcludeMark + "\n/CLAUDE.md\n" + excludeEnd + "\n/CLAUDE.md\n",
		"closed, crlf":     excludeMark + "\r\n/CLAUDE.md\r\n" + excludeEnd + "\r\n/CLAUDE.md\r\n",
	} {
		for _, strays := range []bool{false, true} {
			got, changed := excludeEdit(text, nil, []string{"/CLAUDE.md"}, strays)
			if !changed || strings.Count(got, "/CLAUDE.md") != 1 {
				t.Errorf("%s (strays %v): %q -> %q (changed %v), want AFK's /CLAUDE.md gone and the person's kept", name, strays, text, got, changed)
			}
			if i, j := strings.Index(got, excludeEnd), strings.Index(got, "/CLAUDE.md"); i >= 0 && j < i {
				t.Errorf("%s (strays %v): the line left is the one inside AFK's block: %q", name, strays, got)
			}
		}
	}
	// A 0.5.0 file with the person's lines right under the heading, in
	// either order of first command.
	text := "*.log\n" + oldExcludeMark + "\n/CLAUDE.md\n/.claude/skills/review/\n/GEMINI.md\n\n# mine\n/.codex/skills/x/\n"
	for _, strays := range []bool{false, true} {
		got, _ := excludeEdit(text, []string{"/.claude/skills/b/"}, []string{"/CLAUDE.md", "/GEMINI.md"}, strays)
		got, _ = excludeEdit(got, nil, []string{"/CLAUDE.md", "/GEMINI.md"}, !strays)
		if !strings.Contains(got, "\n/CLAUDE.md\n") || !strings.Contains(got, "\n/GEMINI.md\n") || !strings.Contains(got, "/.claude/skills/review/\n") {
			t.Errorf("strays %v first: %q", strays, got)
		}
	}
}
