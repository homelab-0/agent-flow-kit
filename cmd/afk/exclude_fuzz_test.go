package main

import (
	"math/rand"
	"strings"
	"testing"
)

func TestExcludeEditHoldsForRandomFiles(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	pool := []string{"/CLAUDE.md", "/GEMINI.md", "/.claude/skills/a/", "/.mcp.json", "*.log", "# mine", "", "/notes.txt", "!keep.log"}
	pats := []string{"/CLAUDE.md", "/GEMINI.md", "/.claude/skills/a/", "/.mcp.json"}
	seen := map[string]bool{}
	fail := func(key, f string, a ...any) {
		if !seen[key] {
			seen[key] = true
			t.Errorf(f, a...)
		}
	}
	for it := 0; it < 20000; it++ {
		var lines []string
		n := rng.Intn(8)
		markAt := -1
		if rng.Intn(4) != 0 {
			markAt = rng.Intn(n + 1)
		}
		mark := []string{excludeMark, oldExcludeMark}[rng.Intn(2)]
		endAt := -1
		for i := 0; i <= n; i++ {
			if i == markAt {
				lines = append(lines, mark)
				k := rng.Intn(3)
				for j := 0; j < k; j++ {
					lines = append(lines, pats[rng.Intn(len(pats))])
				}
				if rng.Intn(2) == 0 {
					lines = append(lines, excludeEnd)
					endAt = len(lines) - 1
				}
			}
			if i < n {
				lines = append(lines, pool[rng.Intn(len(pool))])
			}
		}
		nl := "\n"
		if rng.Intn(4) == 0 {
			nl = "\r\n"
		}
		text := ""
		if len(lines) > 0 {
			text = strings.Join(lines, nl) + nl
		}
		var add, drop []string
		for _, p := range pats {
			switch rng.Intn(4) {
			case 0:
				add = append(add, p)
			case 1:
				drop = append(drop, p)
			}
		}
		got, changed := excludeEdit(text, add, drop, true)
		if !changed {
			continue
		}
		// It settles: the same call again changes nothing.
		if again, ch := excludeEdit(got, add, drop, true); ch {
			fail("loop", "rewrites on every run:\n%q\nadd %v drop %v\n-> %q\n-> %q", text, add, drop, got, again)
		}
		if text != "" && nl == "\r\n" && strings.Contains(strings.ReplaceAll(got, "\r\n", ""), "\n") {
			fail("crlf", "CRLF lost: %q -> %q", text, got)
		}
		if strings.Count(got, excludeMark) > 1 || strings.Count(got, excludeEnd) > 1 || strings.Contains(got, oldExcludeMark) {
			fail("marks", "marks: %q -> %q", text, got)
		}
		// With a closed block, every line outside it is kept, in order.
		if endAt >= 0 {
			var outside []string
			in := false
			for _, l := range lines {
				switch {
				case l == mark:
					in = true
				case l == excludeEnd && in:
					in = false
				case !in:
					outside = append(outside, l)
				}
			}
			var after []string
			in = false
			for _, l := range strings.Split(strings.TrimRight(strings.ReplaceAll(got, "\r\n", "\n"), "\n"), "\n") {
				switch {
				case l == excludeMark:
					in = true
				case l == excludeEnd && in:
					in = false
				case !in:
					after = append(after, l)
				}
			}
			for len(outside) > 0 && outside[len(outside)-1] == "" {
				outside = outside[:len(outside)-1]
			}
			for len(after) > 0 && after[len(after)-1] == "" {
				after = after[:len(after)-1]
			}
			if strings.Join(outside, "|") != strings.Join(after, "|") {
				fail("outside", "a line outside a closed block changed:\n%q\nadd %v drop %v\n-> %q", text, add, drop, got)
			}
		}
	}
}

// excludeEdit with the instruction files' rule (strays off): a second run
// changes nothing, and a line that is neither in AFK's block nor a skill
// copy's pattern is never removed.
func TestExcludeEditForInstructionFilesHoldsForRandomFiles(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	pool := []string{"/CLAUDE.md", "/GEMINI.md", "/.claude/skills/a/", "/.mcp.json", "*.log", "# mine", "", "/notes.txt"}
	pats := []string{"/CLAUDE.md", "/GEMINI.md"}
	seen := map[string]bool{}
	fail := func(key, f string, a ...any) {
		if !seen[key] {
			seen[key] = true
			t.Errorf(f, a...)
		}
	}
	for it := 0; it < 20000; it++ {
		var lines []string
		n := rng.Intn(7)
		markAt := rng.Intn(n + 1)
		for i := 0; i <= n; i++ {
			if i == markAt {
				lines = append(lines, oldExcludeMark)
				// What 0.5.0 could write under it: skill copies and MCP files.
				for j := rng.Intn(3); j > 0; j-- {
					lines = append(lines, []string{"/.claude/skills/a/", "/.mcp.json"}[rng.Intn(2)])
				}
			}
			if i < n {
				lines = append(lines, pool[rng.Intn(len(pool))])
			}
		}
		text := strings.Join(lines, "\n") + "\n"
		var add, drop []string
		for _, p := range pats {
			switch rng.Intn(3) {
			case 0:
				add = append(add, p)
			case 1:
				drop = append(drop, p)
			}
		}
		got, changed := excludeEdit(text, add, drop, false)
		if !changed {
			continue
		}
		if again, ch := excludeEdit(got, add, drop, false); ch {
			fail("loop", "rewrites on every run:\n%q\nadd %v drop %v\n-> %q\n-> %q", text, add, drop, got, again)
		}
		// 0.5.0 never wrote an instruction file's line: every one in the
		// file is the person's, and none may go.
		for _, p := range pats {
			if strings.Count(text, p+"\n") > strings.Count(got, p+"\n") {
				fail("gone", "a %s line that 0.5.0 can't have written is gone:\n%q\nadd %v drop %v\n-> %q", p, text, add, drop, got)
			}
		}
	}
}
