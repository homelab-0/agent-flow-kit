package session

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Context is how full a session's context window is, as the CLI reported
// it: never an estimate. Used is the tokens of the latest model request
// and its reply, which is what the window holds after the turn. Window is
// the window's size, 0 when the CLI didn't report one.
type Context struct {
	Used   int `json:"used"`
	Window int `json:"window,omitempty"`
	// Source says where the figures came from, in a few words.
	Source string `json:"source"`
}

// Percent is how full the window is, and false when the CLI reported no
// window to measure against.
func (c *Context) Percent() (int, bool) {
	if c == nil || c.Window <= 0 {
		return 0, false
	}
	p := (c.Used*100 + c.Window/2) / c.Window
	if p > 100 {
		p = 100
	}
	return p, true
}

// Sources of the figures, as Context.Source names them.
const (
	SourceClaudeStream = "claude stream"
	SourceCodexSession = "codex session file"
)

// codexMaxLine is the longest line of a Codex session file read; a longer
// one (a huge tool output) is skipped.
const codexMaxLine = 16 << 20

// CodexContext reads Codex's own session file for a thread: the context
// its latest request used, the window Codex reported, and how many times
// it compacted the conversation. Codex's --json output has neither
// figure (its turn usage is the thread's running total), so its session
// file is the only place they are. Only the usage lines are read; the
// prompts and answers in the file are skipped. home is the user's home
// folder; CODEX_HOME, when getenv gives it, wins over ~/.codex.
func CodexContext(home string, getenv func(string) string, thread string) (*Context, int, error) {
	if !ValidID(thread) || strings.ContainsAny(thread, `/\`) {
		return nil, 0, errors.New("not a codex thread id")
	}
	root := filepath.Join(home, ".codex")
	if getenv != nil {
		if h := getenv("CODEX_HOME"); h != "" {
			root = h
		}
	}
	path, err := codexSessionFile(filepath.Join(root, "sessions"), thread)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), codexMaxLine)
	var ctx *Context
	compactions := 0
	for sc.Scan() {
		b := sc.Bytes()
		// Cheap tests first: most lines are messages, read for nothing.
		isCount := strings.Contains(string(b), `"token_count"`)
		isCompact := strings.Contains(string(b), `"compacted"`)
		if !isCount && !isCompact {
			continue
		}
		var ln struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
				Info *struct {
					Last *struct {
						Input  int `json:"input_tokens"`
						Output int `json:"output_tokens"`
					} `json:"last_token_usage"`
					Window int `json:"model_context_window"`
				} `json:"info"`
			} `json:"payload"`
		}
		if !read(b, &ln) {
			continue
		}
		switch {
		case ln.Type == "compacted":
			compactions++
		case ln.Payload.Type == "token_count" && ln.Payload.Info != nil && ln.Payload.Info.Last != nil:
			l := ln.Payload.Info.Last
			ctx = &Context{Used: l.Input + l.Output, Window: ln.Payload.Info.Window, Source: SourceCodexSession}
		}
	}
	if err := sc.Err(); err != nil && ctx == nil {
		return nil, compactions, err
	}
	return ctx, compactions, nil
}

// codexSessionFile finds the rollout file Codex keeps for a thread:
// sessions/YYYY/MM/DD/rollout-<time>-<thread>.jsonl, newest day first.
func codexSessionFile(dir, thread string) (string, error) {
	suffix := "-" + thread + ".jsonl"
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), suffix) {
			found = append(found, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", fs.ErrNotExist
	}
	sort.Strings(found)
	return found[len(found)-1], nil
}
