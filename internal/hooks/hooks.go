// Package hooks runs your own commands when something happens in AFK: a
// run ends, a plan reaches a limit, a conversation moves to another CLI.
// The hooks come from config.toml's [[hook]] (package config), never from
// a project's files.
//
// A hook is an argument list, run without a shell. The event is passed
// as JSON on its stdin, and placeholders such as {cli} in its arguments
// are filled in. It has Timeout to finish, its failure never fails a
// run, and what it prints goes to hooks.log in AFK's state directory.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// Schema is the version of the event on a hook's stdin.
const Schema = "afk-hook-event/1"

// Timeout is how long a hook may run before it is stopped.
const Timeout = 10 * time.Second

// timeout is Timeout (tests shorten it).
var timeout = Timeout

// LogFile is the hooks' log, in AFK's state directory.
const LogFile = "hooks.log"

// maxLog is how big the log may grow before it is moved to LogFile+".1".
const maxLog = 1 << 20

// maxOutput is how much of what one hook prints is kept in the log.
const maxOutput = 4 << 10

// Event is what happened, as a hook's stdin gets it. Only the fields
// that apply to the event are set. A prompt's text is never in it.
type Event struct {
	Schema string `json:"schema"`
	Event  string `json:"event"`
	At     string `json:"at"`
	// Text is a line about the event for a person, the same AFK would
	// show: "claude / opus finished in 2m 5s".
	Text string `json:"text"`
	// Where is the kind of run: here (in AFK), print (afk -p), open (a
	// CLI opened for you), serve, race, second, switch.
	Where string `json:"where,omitempty"`
	CLI   string `json:"cli,omitempty"`
	Model string `json:"model,omitempty"`
	Pool  string `json:"pool,omitempty"`
	Task  string `json:"task,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Dir   string `json:"dir,omitempty"`
	// Exit and Outcome are how a run ended: ok, failed or stopped.
	Exit      *int   `json:"exit,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	DurationS *int64 `json:"duration_s,omitempty"`
	// Error is a failed run's error, at most 600 bytes.
	Error string `json:"error,omitempty"`
	// Tried are the CLI/model pairs a run tried, in order.
	Tried []string `json:"tried,omitempty"`
	// Alert is the limit alert of a limit.alert.
	Alert *Alert `json:"alert,omitempty"`
	// From is the route a conversation.switch moved off.
	From *Route `json:"from,omitempty"`
	// Test marks an event afk hooks test made up to try your hooks.
	Test bool `json:"test,omitempty"`
}

// Alert is one plan limit alert.
type Alert struct {
	ID        string `json:"id"`
	Pool      string `json:"pool"`
	Kind      string `json:"kind"`
	Window    string `json:"window,omitempty"`
	Level     string `json:"level"`
	Threshold int    `json:"threshold,omitempty"`
	ResetsAt  string `json:"resets_at,omitempty"`
}

// Route is a CLI and model.
type Route struct {
	CLI   string `json:"cli"`
	Model string `json:"model,omitempty"`
}

// fields are the placeholder values of an event.
func (e Event) fields() map[string]string {
	m := map[string]string{"event": e.Event, "text": e.Text, "cli": e.CLI, "model": e.Model, "pool": e.Pool, "task": e.Task,
		"mode": e.Mode, "where": e.Where, "outcome": e.Outcome, "dir": e.Dir}
	if e.Exit != nil {
		m["exit"] = strconv.Itoa(*e.Exit)
	}
	if e.DurationS != nil {
		m["duration"] = Duration(*e.DurationS)
	}
	return m
}

// Duration is a run's length for a person: 45s, 2m 5s, 1h 3m.
func Duration(secs int64) string {
	switch {
	case secs < 60:
		return fmt.Sprintf("%ds", max(secs, 0))
	case secs < 3600:
		return fmt.Sprintf("%dm %ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%dh %dm", secs/3600, secs%3600/60)
}

// Args are a hook's arguments with the event's placeholders filled in.
// The program, the first, is never changed.
func Args(run []string, e Event) []string {
	f := e.fields()
	out := make([]string, len(run))
	for i, a := range run {
		if i == 0 {
			out[i] = a
			continue
		}
		out[i] = placeholder.ReplaceAllStringFunc(a, func(m string) string {
			name := m[1 : len(m)-1]
			if v, ok := f[name]; ok {
				return oneLine(v)
			}
			if slices.Contains(config.HookFields, name) {
				return "" // a field this event has no value for
			}
			return m
		})
	}
	return out
}

var placeholder = config.HookPlaceholder

// oneLine keeps a value on one line, without control characters.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// Runner runs the hooks of one config.
type Runner struct {
	Hooks []config.Hook
	// StateDir is where hooks.log goes ("" keeps no log).
	StateDir string
	// Env is the environment a hook starts with (nil: AFK's own).
	Env []string
	// Now is the clock (tests).
	Now func() time.Time
	// Start replaces running the command (tests). It gets the arguments
	// and the event as JSON, and returns what the hook printed and how
	// it ended.
	Start func(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
}

// running is every hook started and not yet finished, so AFK can wait
// for them before it exits.
var running sync.WaitGroup

// ExitWait is how long AFK waits at exit for the hooks still running:
// past a hook's own Timeout and the second its output is given.
const ExitWait = Timeout + 3*time.Second

// Wait waits for the hooks still running, at most d.
func Wait(d time.Duration) {
	done := make(chan struct{})
	go func() { running.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// Fire starts each hook for e.Event and returns without waiting for
// them. A nil runner does nothing.
func (r *Runner) Fire(e Event) {
	if r == nil {
		return
	}
	var match []config.Hook
	for _, h := range r.Hooks {
		if h.On == e.Event && h.Problem() == "" {
			match = append(match, h)
		}
	}
	if len(match) == 0 {
		return
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	e.Schema = Schema
	if e.At == "" {
		e.At = now().UTC().Format(time.RFC3339)
	}
	stdin, err := json.Marshal(e)
	if err != nil {
		return
	}
	stdin = append(stdin, '\n')
	for _, h := range match {
		argv := Args(h.Run, e)
		running.Add(1)
		go func() {
			defer running.Done()
			start := now()
			out, err := r.run(argv, stdin)
			r.log(start, e.Event, argv, out, err, now().Sub(start))
		}()
	}
}

// Test runs each hook for e.Event and waits for it, for afk hooks test.
// It returns one result per hook.
func (r *Runner) Test(e Event) []Result {
	var out []Result
	e.Schema = Schema
	if e.At == "" {
		e.At = time.Now().UTC().Format(time.RFC3339)
	}
	stdin, _ := json.Marshal(e)
	stdin = append(stdin, '\n')
	for _, h := range r.Hooks {
		if h.On != e.Event || h.Problem() != "" {
			continue
		}
		argv := Args(h.Run, e)
		start := time.Now()
		b, err := r.run(argv, stdin)
		took := time.Since(start)
		r.log(start, e.Event, argv, b, err, took)
		res := Result{Argv: argv, Output: string(b), Took: took}
		if err != nil {
			res.Err = err.Error()
		}
		out = append(out, res)
	}
	return out
}

// Result is how one hook ran.
type Result struct {
	Argv   []string
	Output string
	Err    string
	Took   time.Duration
}

func (r *Runner) run(argv []string, stdin []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if r.Start != nil {
		return r.Start(ctx, argv, stdin)
	}
	// Output goes to a pipe of AFK's own, an *os.File, so the wait ends
	// when the hook does, whatever it left holding the pipe. The first
	// maxOutput bytes are kept and the rest is read and dropped.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = pw, pw
	cmd.Env = r.Env
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	detach(cmd)
	err = cmd.Start()
	pw.Close()
	var kept bytes.Buffer
	cut := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 32<<10)
		for {
			n, rerr := pr.Read(buf)
			room := maxOutput - kept.Len()
			kept.Write(buf[:min(n, max(room, 0))])
			if n > room {
				cut = true
			}
			if rerr != nil {
				return
			}
		}
	}()
	if err == nil {
		err = cmd.Wait()
		late := ctx.Err() == context.DeadlineExceeded
		// What it left running in the background goes with it.
		reap(cmd)
		if late {
			err = fmt.Errorf("stopped after %s", timeout)
		}
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		// Something outside the hook's group still holds the pipe.
	}
	pr.Close()
	<-done
	b := kept.Bytes()
	if cut {
		b = append(b, "\n[cut]"...)
	}
	return b, err
}

var logMu sync.Mutex

// log writes one hook's run to hooks.log: a line saying how it went, then
// what it printed, indented.
func (r *Runner) log(at time.Time, event string, argv []string, out []byte, err error, took time.Duration) {
	if r.StateDir == "" {
		return
	}
	logMu.Lock()
	defer logMu.Unlock()
	path := filepath.Join(r.StateDir, LogFile)
	if os.MkdirAll(r.StateDir, 0o700) != nil {
		return
	}
	if info, e := os.Stat(path); e == nil && info.Size() > maxLog {
		_ = os.Rename(path, path+".1")
	}
	var b strings.Builder
	how := "ok"
	if err != nil {
		how = oneLine(err.Error())
	}
	fmt.Fprintf(&b, "%s %s %s: %s (%s)\n", at.UTC().Format(time.RFC3339), event, oneLine(config.JoinArgs(argv)), how, took.Round(time.Millisecond))
	for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if l != "" {
			b.WriteString("    " + oneLine(l) + "\n")
		}
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if e != nil {
		return
	}
	_, _ = f.WriteString(b.String())
	_ = f.Close()
}
