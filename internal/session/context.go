package session

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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

// codexFiles are the session files found so far, by sessions folder and
// thread.
var codexFiles sync.Map

// codexMaxLine is the longest line of a Codex session file read; a longer
// one (a huge tool output) is skipped, and reading carries on after it.
const codexMaxLine = 16 << 20

// CodexContext reads Codex's own session file for a thread: the context
// its latest request used, the window Codex reported, and how many times
// it compacted the conversation. Codex's --json output has neither
// figure (its turn usage is the thread's running total), so its session
// file is the only place they are. Only the usage lines are read; the
// prompts and answers in the file are skipped. The sessions folder is
// AFK_CODEX_SESSIONS_DIR, else $CODEX_HOME/sessions, else
// ~/.codex/sessions under home, as for Codex's usage readings.
func CodexContext(home string, getenv func(string) string, thread string) (*Context, int, error) {
	if !ValidID(thread) || strings.ContainsAny(thread, `/\`) {
		return nil, 0, errors.New("not a codex thread id")
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	dir := filepath.Join(home, ".codex", "sessions")
	if d := getenv("AFK_CODEX_SESSIONS_DIR"); d != "" {
		dir = d
	} else if h := getenv("CODEX_HOME"); h != "" {
		dir = filepath.Join(h, "sessions")
	}
	// A thread's file stays where it is, so it is looked for once: the
	// sessions folder grows with every Codex run.
	key := dir + "\x00" + thread
	var f *os.File
	err := os.ErrNotExist
	if p, ok := codexFiles.Load(key); ok {
		f, err = os.Open(p.(string))
	}
	if err != nil {
		p, err := codexSessionFile(dir, thread)
		if err != nil {
			return nil, 0, err
		}
		if f, err = os.Open(p); err != nil {
			return nil, 0, err
		}
		codexFiles.Store(key, p)
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var ctx *Context
	compactions := 0
	var line []byte
	tooLong := false
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				// What was read may not be the latest: say nothing.
				return nil, compactions, err
			}
			break
		}
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > codexMaxLine {
				tooLong, line = true, line[:0]
			}
		}
		if isPrefix {
			continue
		}
		if !tooLong {
			if c, compacted := codexLine(line); compacted {
				compactions++
				ctx = nil // the preceding usage no longer describes this session
			} else if c != nil {
				ctx = c
			}
		}
		line, tooLong = line[:0], false
	}
	return ctx, compactions, nil
}

// codexLine reads one line of a Codex session file: a usage reading, or a
// compaction. Most lines are messages, read for nothing.
func codexLine(b []byte) (*Context, bool) {
	isCount := bytes.Contains(b, []byte(`"token_count"`))
	if !isCount && !bytes.Contains(b, []byte(`"compacted"`)) {
		return nil, false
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
		return nil, false
	}
	if ln.Type == "compacted" {
		return nil, true
	}
	if ln.Payload.Type == "token_count" && ln.Payload.Info != nil && ln.Payload.Info.Last != nil {
		l := ln.Payload.Info.Last
		return &Context{Used: l.Input + l.Output, Window: ln.Payload.Info.Window, Source: SourceCodexSession}, false
	}
	return nil, false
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
