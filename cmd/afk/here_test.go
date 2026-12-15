package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const (
	stubClaudeSession = "3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44"
	stubCodexSession  = "0199a213-81c0-7800-8aa1-bbab2a035a53"
)

// stubCLIs stands in for the CLIs: what each was run with is kept, and
// answer says what it printed.
type stubCLIs struct {
	ran    [][]string
	answer func(name string, argv []string) (string, int)
	// stop, when set, is asked before each answer whether the person
	// stops the turn while the CLI is at work.
	stop func(name string, argv []string) bool
	// prog is the program of the turn now running.
	prog *tea.Program
	// installed are the CLIs the router is told are here. grok has a
	// stub on disk and is left out until a test asks for it, so that no
	// unpinned task is routed to it.
	installed map[string]bool
}

func (s *stubCLIs) names() []string {
	var out []string
	for _, a := range s.ran {
		out = append(out, filepath.Base(a[0]))
	}
	return out
}

// last is what the last run was run with.
func (s *stubCLIs) last() []string { return s.ran[len(s.ran)-1] }

// said is a CLI's output for an answer, in its own stream format.
func said(name, text string) string {
	b, _ := json.Marshal(text)
	if name == "codex" {
		return `{"type":"thread.started","thread_id":"` + stubCodexSession + `"}` + "\n" +
			`{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":` + string(b) + `}}` + "\n" +
			`{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}` + "\n"
	}
	return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(b) + `}]}}` + "\n" +
		`{"type":"result","is_error":false,"result":` + string(b) + `,"session_id":"` + stubClaudeSession + `"}` + "\n"
}

// hereWith is a runner for turns inside AFK, in a git repository of its
// own, with claude, codex and grok installed as stubs. config is
// config.toml. The turn's program runs with no terminal.
func hereWith(t *testing.T, config string) (*here, *stubCLIs, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	repo := filepath.Join(home, "repo")
	for _, d := range []string{bin, repo, filepath.Join(home, ".config", "afk")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range []string{"claude", "codex", "grok"} {
		if err := os.WriteFile(filepath.Join(bin, h), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if config != "" {
		setConfig(t, home, config)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "report.go"), []byte("package report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "first")
	t.Chdir(repo)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("AFK_STATE_DIR", "")
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "signals.json"), "AFK_SKIP_BENCHMARK_AUTOSYNC": "1", "AFK_LOCAL_ENGINES": "off"}
	stubs := &stubCLIs{answer: func(name string, _ []string) (string, int) { return said(name, "from "+name), 0 }}
	stubs.installed = map[string]bool{"claude": true, "codex": true}
	c := &core.Core{
		Home: home, Getenv: func(k string) string { return env[k] }, Cwd: repo,
		Harness:   harness.Env{Home: home, Path: bin, BinDir: bin, OS: runtime.GOOS, Getenv: func(string) string { return "" }},
		Environ:   func() []string { return []string{"PATH=/usr/bin"} },
		Installed: func(name string) bool { return stubs.installed[name] },
		Now:       func() time.Time { return time.Unix(1764158400, 0) },
		Headless: func(ctx context.Context, argv, _ []string, _ string) ([]byte, []byte, int) {
			stubs.ran = append(stubs.ran, argv)
			name := filepath.Base(argv[0])
			if stubs.stop != nil && stubs.stop(name, argv) {
				stubs.prog.Send(tea.KeyPressMsg{Code: tea.KeyEscape})
				<-ctx.Done()
			}
			out, code := stubs.answer(name, argv)
			return []byte(out), nil, code
		},
	}
	h := &here{c: c, theme: tui.NewTheme(true), dark: true, width: 100,
		play: func(rm *tui.RunModel) error {
			stubs.prog = tea.NewProgram(rm, tea.WithInput(nil), tea.WithOutput(io.Discard))
			_, err := stubs.prog.Run()
			return err
		}}
	return h, stubs, home
}

// setConfig writes config.toml under home.
func setConfig(t *testing.T, home, config string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, ".config", "afk", "config.toml"), []byte("version = 1\n\n"+config), 0o644); err != nil {
		t.Fatal(err)
	}
}

// printed runs fn and returns what it printed to the transcript, as the
// terminal is sent it and as it reads.
func printed(t *testing.T, fn func()) (raw, plain string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldFwd := os.Stdout, lipgloss.Writer.Forward
	os.Stdout, lipgloss.Writer.Forward = w, w
	// Room for the one result, so the reader ends even when fn ends the
	// test and nobody takes it.
	got := make(chan string, 1)
	go func() {
		defer r.Close()
		var b bytes.Buffer
		_, _ = io.Copy(&b, r)
		got <- b.String()
	}()
	func() {
		defer func() {
			os.Stdout, lipgloss.Writer.Forward = oldOut, oldFwd
			w.Close()
		}()
		fn()
	}()
	raw = <-got
	return raw, ansi.Strip(raw)
}

// send runs a prompt here and returns what here.run returned and what it
// printed.
func (h *here) send(t *testing.T, prompt string, flags engine.RouteFlags, conv *conversation) (ran *ranHere, next *conversation, draft, out string) {
	t.Helper()
	_, out = printed(t, func() {
		ran, next, draft = h.run(tui.Decision{RunHere: true, Prompt: prompt, Flags: flags}, conv)
	})
	return ran, next, draft, out
}

// began starts a conversation with a CLI and returns it.
func (h *here) began(t *testing.T, name string) *conversation {
	t.Helper()
	ran, conv, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: name}, nil)
	if ran == nil || conv == nil || conv.route.Harness != name || conv.turns != 1 || conv.first != ran.rec.ID {
		t.Fatalf("no conversation with %s: %+v\n%s", name, conv, out)
	}
	return conv
}

func TestATaskRunHereBecomesAConversation(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	ran, next, draft, out := h.send(t, "now add a test", engine.RouteFlags{}, conv)
	if ran == nil || next == nil || next.turns != 2 || next.first != conv.first || draft != "" {
		t.Fatalf("follow-up: %+v %q\n%s", next, draft, out)
	}
	if a := stubs.last(); filepath.Base(a[0]) != "claude" || !slices.Contains(a, "--resume") || !slices.Contains(a, stubClaudeSession) {
		t.Errorf("the follow-up ran %q", a)
	}
	if !strings.Contains(out, "same conversation · turn 2") || !strings.Contains(out, "from claude") {
		t.Errorf("transcript:\n%s", out)
	}
	if ran.rec.Conversation != conv.first || ran.rec.Turn != 2 || ran.rec.Session != stubClaudeSession {
		t.Errorf("record %+v", ran.rec)
	}
}

// session.follow is read when the prompt is sent: the Config tab that
// switches it off is in the composer the prompt was typed in.
func TestFollowSwitchedOffAppliesToThePromptBeingSent(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	conv := h.began(t, "claude")
	setConfig(t, home, "[session]\nfollow = false\n")
	if follows(h.c, "") {
		t.Fatal("the setting was not read")
	}
	ran, next, _, out := h.send(t, "an unrelated task", engine.RouteFlags{Harness: "claude"}, conv)
	if ran == nil {
		t.Fatalf("no answer:\n%s", out)
	}
	if slices.Contains(stubs.last(), "--resume") || strings.Contains(out, "same conversation") {
		t.Errorf("session.follow is off and the prompt was sent into the conversation: %q\n%s", stubs.last()[1:], out)
	}
	// With follow off a run is on its own: no conversation comes back
	// for the next prompt, and the record is of none.
	if next != nil || ran.rec.Conversation != "" || ran.rec.Turn != 0 {
		t.Errorf("session.follow is off: the conversation kept is %+v, and the run was recorded as turn %d of %q", next, ran.rec.Turn, ran.rec.Conversation)
	}
}

// A model only another CLI serves, typed with /model in a conversation:
// the task goes to that CLI as a new conversation, and the conversation's
// own CLI is never run with a model it does not have.
func TestAModelOfAnotherCLIInAConversation(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	ran, next, _, out := h.send(t, "next", engine.RouteFlags{Model: "gpt-6.1-sol"}, conv)
	if ran == nil || ran.route.Harness != "codex" || ran.route.Model != "gpt-6.1-sol" {
		t.Fatalf("ran %+v\n%s", ran, out)
	}
	if got := stubs.names(); !slices.Equal(got, []string{"claude", "codex"}) || slices.Contains(stubs.last(), stubClaudeSession) {
		t.Errorf("ran %q", stubs.ran)
	}
	if next == nil || next.route.Harness != "codex" || next.session != stubCodexSession || next.turns != 1 || next.first != ran.rec.ID {
		t.Errorf("the conversation after it: %+v", next)
	}
	if strings.Contains(out, "same conversation") {
		t.Errorf("transcript:\n%s", out)
	}
	// A model the conversation's CLI serves stays in it.
	other := "sonnet"
	if conv.route.Model == other {
		other = "opus"
	}
	ran, next, _, out = h.send(t, "next", engine.RouteFlags{Model: other}, conv)
	if ran == nil || ran.route.Model != other || next == nil || next.turns != 2 || !slices.Contains(stubs.last(), "--resume") || !slices.Contains(stubs.last(), other) {
		t.Errorf("a model of the conversation's CLI: %+v %q\n%s", next, stubs.last(), out)
	}
}

// A follow-up that fails stays in its conversation: nothing else is tried,
// the prompt goes back in the input, and a failure the CLI reported itself
// (a limit, a dropped connection) is never read as the CLI refusing the
// continue command.
func TestAFollowUpThatFailsStaysOpen(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		for what, printed := range map[string]string{
			"an error result": `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"connection lost"}` + "\n",
			"a failed turn":   `{"type":"turn.failed","error":{"message":"stream disconnected before completion"}}` + "\n",
			"an error line":   `{"type":"error","message":"stream disconnected"}` + "\n",
			"a failure after its session": `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n" +
				`{"type":"thread.started","thread_id":"` + stubCodexSession + `"}` + "\n" +
				`{"type":"result","is_error":true,"result":"internal error"}` + "\n",
		} {
			if (name == "claude") != (what == "an error result") && what != "a failure after its session" {
				continue // the other CLI's line
			}
			h, stubs, _ := hereWith(t, "")
			conv := h.began(t, name)
			stubs.answer = func(string, []string) (string, int) { return printed, 1 }
			n := len(stubs.ran)
			ran, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv)
			if ran != nil || next != conv || draft != "next" {
				t.Errorf("%s, %s: ran %v, conversation kept %v, draft %q\n%s", name, what, ran != nil, next == conv, draft, out)
			}
			if len(stubs.ran) != n+1 || filepath.Base(stubs.last()[0]) != name {
				t.Errorf("%s, %s: ran %q", name, what, stubs.ran[n:])
			}
			if !strings.Contains(out, "the conversation is still open") || strings.Contains(out, "did not take the follow-up") {
				t.Errorf("%s, %s:\n%s", name, what, out)
			}
		}
	}
}

// A CLI that exits on the continue command with nothing at all (no event,
// no text, no session) may not know the command: how AFK carries on has
// only been read from its help, so that conversation is closed.
func TestAFollowUpRefusedOutrightClosesTheConversation(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		if core.ContinueChecked(name) {
			continue
		}
		h, stubs, _ := hereWith(t, "")
		conv := h.began(t, name)
		stubs.answer = func(string, []string) (string, int) { return "", 2 }
		ran, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv)
		if ran != nil || next != nil || draft != "next" || !strings.Contains(out, name+" did not take the follow-up") {
			t.Errorf("%s: conversation %+v, draft %q\n%s", name, next, draft, out)
		}
	}
}

// A follow-up is held to its conversation's CLI. When that CLI can't be
// planned for at all (it was removed, a rule doesn't allow it), nothing
// else takes the prompt, so the prompt goes back in the input and the
// person is told how to leave the conversation.
func TestAFollowUpThatCannotBeRoutedGivesThePromptBack(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	conv := h.began(t, "claude")
	// Claude Code is removed.
	if err := os.Remove(filepath.Join(home, "bin", "claude")); err != nil {
		t.Fatal(err)
	}
	n := len(stubs.ran)
	ran, next, draft, out := h.send(t, "a long prompt someone typed", engine.RouteFlags{}, conv)
	if ran != nil || next != conv || len(stubs.ran) != n {
		t.Fatalf("ran %v, conversation kept %v, runs %d\n%s", ran != nil, next == conv, len(stubs.ran)-n, out)
	}
	if draft != "a long prompt someone typed" || !strings.Contains(out, "claude is not installed") || !strings.Contains(out, "/new") {
		t.Errorf("draft %q\n%s", draft, out)
	}
	// A new task that can't be routed is not a follow-up: nothing to say
	// about a conversation.
	for _, name := range []string{"codex", "grok"} {
		if err := os.Remove(filepath.Join(home, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	_, _, draft, out = h.send(t, "x", engine.RouteFlags{}, nil)
	if draft != "x" || !strings.Contains(out, "back in the prompt") || strings.Contains(out, "conversation") {
		t.Errorf("draft %q\n%s", draft, out)
	}
}

// A follow-up AFK would not launch (here: a --pass flag it doesn't take)
// ran no CLI. It is not a refusal by the CLI, and the conversation stays.
func TestAFollowUpThatIsNotLaunchedStaysOpen(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	h.pass = []string{"--permission-mode", "plan"}
	n := len(stubs.ran)
	ran, next, draft, out := h.send(t, "next", engine.RouteFlags{}, conv)
	if ran != nil || next != conv || draft != "next" || len(stubs.ran) != n {
		t.Fatalf("ran %v, conversation kept %v, draft %q, runs %d\n%s", ran != nil, next == conv, draft, len(stubs.ran)-n, out)
	}
	if strings.Contains(out, "did not take the follow-up") || !strings.Contains(out, "the conversation is still open") {
		t.Errorf("transcript:\n%s", out)
	}
}

// A turn that is stopped after the CLI named its session is part of its
// conversation, so it has a run record like any other turn: the
// conversation's id is the id of a run that exists, and no turn number is
// left without a record.
func TestAStoppedTurnHasARecord(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	stubs.stop = func(string, []string) bool { return true }
	// What the CLI had printed when it was interrupted.
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n", 130
	}
	ran, conv, draft, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	if ran == nil || conv == nil || conv.session != stubClaudeSession || conv.turns != 1 || draft != "" {
		t.Fatalf("stopped first turn: ran %v conv %+v\n%s", ran != nil, conv, out)
	}
	if ran.rec.Exit != 130 || ran.rec.ID != conv.first || ran.rec.Conversation != conv.first || ran.rec.Turn != 1 || ran.rec.Session != stubClaudeSession || ran.route.Harness != "claude" {
		t.Errorf("its record: %+v", ran.rec)
	}
	if !strings.Contains(out, "stopped") || !strings.Contains(out, "the conversation is kept") || !strings.Contains(out, "exited 130") {
		t.Errorf("transcript:\n%s", out)
	}
	if ran.rec.Title != "add a flag" {
		t.Errorf("title %q", ran.rec.Title)
	}
	evs, err := runevents.Read(runevents.Dir(filepath.Join(home, ".local", "state", "afk")), ran.rec.ID, 0)
	if err != nil || len(evs) < 4 || evs[0].Where != "here" || !runevents.Over(evs) || evs[len(evs)-1].Status != runevents.Stopped {
		t.Errorf("events %+v %v", evs, err)
	}
	if !slices.ContainsFunc(evs, func(e runevents.Event) bool { return e.Kind == runevents.Session && e.SessionID == stubClaudeSession }) {
		t.Errorf("no session event: %+v", evs)
	}
	began := conv.first
	// A follow-up that answers, one that is stopped, one that answers.
	stubs.stop = nil
	stubs.answer = func(name string, _ []string) (string, int) { return said(name, "done"), 0 }
	_, conv, _, _ = h.send(t, "go on", engine.RouteFlags{}, conv)
	stubs.stop = func(string, []string) bool { return true }
	stubs.answer = func(string, []string) (string, int) { return "", 130 }
	ran, conv, _, out = h.send(t, "and more", engine.RouteFlags{}, conv)
	if ran == nil || conv == nil || conv.turns != 3 || conv.session != stubClaudeSession {
		t.Fatalf("stopped follow-up: ran %v conv %+v\n%s", ran != nil, conv, out)
	}
	stubs.stop = nil
	stubs.answer = func(name string, _ []string) (string, int) { return said(name, "done"), 0 }
	h.send(t, "and more", engine.RouteFlags{}, conv)

	ids, turns := map[string]bool{}, []int{}
	for _, rec := range runrec.Load(runrec.DirFor(home, nil), time.Time{}) {
		ids[rec.ID] = true
		if rec.Conversation == began {
			turns = append(turns, rec.Turn)
		}
	}
	slices.Sort(turns)
	if !ids[began] || !slices.Equal(turns, []int{1, 2, 3, 4}) {
		t.Errorf("conversation %s: a run with that id %v, turns recorded %v", began, ids[began], turns)
	}
	for _, a := range stubs.ran[1:] {
		if !slices.Contains(a, "--resume") || !slices.Contains(a, stubClaudeSession) {
			t.Errorf("a later turn ran %q", a)
		}
	}
}

// A turn stopped before the CLI named a session begins no conversation and
// leaves no record: there is nothing to carry on or to open.
func TestATurnStoppedBeforeItsSessionLeavesNothing(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	stubs.stop = func(string, []string) bool { return true }
	stubs.answer = func(string, []string) (string, int) { return "", 130 }
	ran, conv, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	if ran != nil || conv != nil || !strings.Contains(out, "stopped") {
		t.Errorf("ran %v conv %+v\n%s", ran != nil, conv, out)
	}
	if recs := runrec.Load(runrec.DirFor(home, nil), time.Time{}); len(recs) != 0 {
		t.Errorf("records: %+v", recs)
	}
	// No record, no events.
	if ids := runevents.Runs(runevents.Dir(filepath.Join(home, ".local", "state", "afk"))); len(ids) != 0 {
		t.Errorf("events kept for %v", ids)
	}
}

// When the turn's program can't start (no terminal to open), its work
// never runs. here.run says so and gives the prompt back; it does not wait
// for a turn that is not coming.
func TestATurnThatCannotBeShownDoesNotHang(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	h.play = func(*tui.RunModel) error { return errors.New("could not open a new TTY") }
	type result struct {
		ran   *ranHere
		conv  *conversation
		draft string
		out   string
	}
	// The transcript is taken here, not in the goroutine that may hang:
	// one left waiting must not keep the process's output for itself.
	var r result
	hung := false
	_, r.out = printed(t, func() {
		got := make(chan result, 1)
		go func() {
			var r result
			r.ran, r.conv, r.draft = h.run(tui.Decision{RunHere: true, Prompt: "add a flag", Flags: engine.RouteFlags{Harness: "claude"}}, nil)
			got <- r
		}()
		select {
		case r = <-got:
		case <-time.After(20 * time.Second):
			hung = true
		}
	})
	if hung {
		t.Fatal("here.run is still waiting for a turn whose program never started")
	}
	if r.ran != nil || r.conv != nil || r.draft != "add a flag" || len(stubs.ran) != 0 || !strings.Contains(r.out, "nothing was run") {
		t.Errorf("ran %v, draft %q, runs %d\n%s", r.ran != nil, r.draft, len(stubs.ran), r.out)
	}
}

// The state a conversation is left in, as the loop carries it from turn to
// turn.
func TestConversationStates(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	// fail is the CLI that fails; "first" is whichever is run first.
	fail := ""
	failed := func(name string) string {
		if name == "codex" {
			return `{"type":"thread.started","thread_id":"` + stubCodexSession + `"}` + "\n" + `{"type":"turn.failed","error":{"message":"internal error"}}` + "\n"
		}
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n" + `{"type":"result","is_error":true,"result":"internal error"}` + "\n"
	}
	stubs.answer = func(name string, _ []string) (string, int) {
		if fail == "first" {
			fail = name
		}
		if name == fail {
			return failed(name), 1
		}
		return said(name, "from "+name), 0
	}
	// A first turn that fails on its first route and is answered by
	// another CLI: the conversation is with the CLI that answered, on its
	// session. Whichever CLI the router picks first is the one that fails.
	fail = "first"
	ran, conv, _, out := h.send(t, "add a flag", engine.RouteFlags{}, nil)
	if ran == nil {
		t.Fatalf("no answer:\n%s", out)
	}
	other, session := map[string]string{"claude": "codex", "codex": "claude"}[fail], map[string]string{"claude": stubCodexSession, "codex": stubClaudeSession}[fail]
	if got := stubs.names(); len(got) != 2 || got[0] != fail || got[1] != other {
		t.Fatalf("%s failed, and the CLIs run were %v\n%s", fail, got, out)
	}
	if conv == nil || conv.route.Harness != other || conv.session != session || ran.route.Harness != other || ran.rec.Session != session {
		t.Errorf("after a failover from %s to %s: %+v, record on %s with session %q", fail, other, conv, ran.route.Harness, ran.rec.Session)
	}
	fail = ""
	conv = h.began(t, "claude")
	stubs.installed["grok"] = true
	// /harness with a CLI that can't carry on: answered there, and the
	// old conversation does not come back for the next prompt.
	ran, next, _, out := h.send(t, "elsewhere", engine.RouteFlags{Harness: "grok", Model: "grok-5"}, conv)
	if ran == nil {
		t.Fatalf("grok is not a route here:\n%s", out)
	}
	if next != nil || slices.Contains(stubs.last(), stubClaudeSession) {
		t.Errorf("after an answer from grok the conversation with claude is still open: %+v\n%s", next, out)
	}
	if !strings.Contains(out, "AFK can't carry on a conversation with grok yet") {
		t.Errorf("transcript:\n%s", out)
	}
	// The same, failing: the conversation with claude is still there.
	fail = "grok"
	ran, next, draft, out := h.send(t, "elsewhere", engine.RouteFlags{Harness: "grok", Model: "grok-5"}, conv)
	if ran != nil || next != conv || draft != "" {
		t.Errorf("a failed turn pinned elsewhere: ran %v, kept %v, draft %q\n%s", ran != nil, next == conv, draft, out)
	}
}

// What the CLI can be carried on with is the harness that ran it: a
// gateway or a local model runs on Claude Code, so the next prompt goes on
// with its session on that same route.
func TestNextConversation(t *testing.T) {
	claude := engine.Route{Harness: "claude", Model: "sonnet"}
	held := &conversation{route: claude, session: stubClaudeSession, first: "r-0001", turns: 2}
	for _, class := range []string{"claude-gateway", "claude-local", ""} {
		route := engine.Route{Harness: "claude", Model: "some-model", LaunchClass: class}
		res := oneshot.Result{OK: true, Route: route, Attempts: 1, Session: stubClaudeSession}
		next := nextConversation(nil, res, false, route, stubClaudeSession, "r-0002")
		if next == nil || next.route.Harness != "claude" || next.route.LaunchClass != class || next.route.Model != "some-model" || next.first != "r-0002" || next.turns != 1 {
			t.Errorf("%q: %+v", class, next)
		}
	}
	for name, c := range map[string]struct {
		conv    *conversation
		res     oneshot.Result
		stopped bool
		route   engine.Route
		sess    string
		want    func(*conversation) bool
	}{
		"a follow-up that answered": {held, oneshot.Result{OK: true, Continued: true, Route: claude.WithEffort("high")}, false, claude, "", func(n *conversation) bool {
			return n != held && n.turns == 3 && n.first == "r-0001" && n.session == stubClaudeSession && n.route.Effort == "high" && held.turns == 2
		}},
		"a follow-up that named a new session": {held, oneshot.Result{OK: true, Continued: true, Route: claude}, false, claude, "aaaa-bbbb-cccc", func(n *conversation) bool {
			return n.session == "aaaa-bbbb-cccc" && n.turns == 3
		}},
		"a follow-up that failed": {held, oneshot.Result{Continued: true}, false, claude, stubClaudeSession, func(n *conversation) bool { return n == held }},
		"a follow-up that was stopped": {held, oneshot.Result{Continued: true, Interrupted: true}, true, claude, "", func(n *conversation) bool {
			return n != held && n.turns == 3 && n.route.Model == "sonnet"
		}},
		"an answer from a CLI that can't carry on":       {held, oneshot.Result{OK: true, Route: engine.Route{Harness: "grok"}}, false, engine.Route{Harness: "grok"}, "", func(n *conversation) bool { return n == nil }},
		"an answer with no session named":                {held, oneshot.Result{OK: true, Route: claude}, false, claude, "", func(n *conversation) bool { return n == nil }},
		"an answer with a session no CLI could be given": {held, oneshot.Result{OK: true, Route: claude}, false, claude, "--help", func(n *conversation) bool { return n == nil }},
		"a new task that failed":                         {held, oneshot.Result{}, false, engine.Route{Harness: "codex"}, stubCodexSession, func(n *conversation) bool { return n == held }},
		"a new task stopped before any CLI":              {held, oneshot.Result{Interrupted: true}, true, engine.Route{}, "", func(n *conversation) bool { return n == held }},
		"a new task stopped after its session": {held, oneshot.Result{Interrupted: true}, true, engine.Route{Harness: "codex"}, stubCodexSession, func(n *conversation) bool {
			return n != held && n.route.Harness == "codex" && n.turns == 1 && n.first == "r-0009"
		}},
		"a first task that failed": {nil, oneshot.Result{}, false, claude, stubClaudeSession, func(n *conversation) bool { return n == nil }},
	} {
		if next := nextConversation(c.conv, c.res, c.stopped, c.route, c.sess, "r-0009"); !c.want(next) {
			t.Errorf("%s: %+v", name, next)
		}
	}
}

// What a CLI prints must not drive the terminal from the transcript: not
// from its answer, and not from the name or the command of a tool call.
func TestTheTranscriptOfATurnIsSafe(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Ba\u001b]0;pwned\u0007sh\u001b[2J","input":{"command":"echo \u001b[2J\u009b31m \u202egnp.exe"}}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"ans\u001b]52;c;AAAA\u0007wer\u001b[2J \u009b2J"}]}}
{"type":"result","is_error":false,"result":"ans\u001b]52;c;AAAA\u0007wer\u001b[2J \u009b2J","session_id":"` + stubClaudeSession + `"}
`, 0
	}
	var ran *ranHere
	raw, plain := printed(t, func() {
		ran, _, _ = h.run(tui.Decision{RunHere: true, Prompt: "x", Flags: engine.RouteFlags{Harness: "claude"}}, nil)
	})
	if ran == nil || !strings.Contains(plain, "ans") || !strings.Contains(plain, "wer") {
		t.Fatalf("no answer:\n%s", plain)
	}
	for _, bad := range []string{"\x1b]0;pwned", "\x1b]52", "\x1b[2J", "\u009b", "\x07", "\u202e"} {
		if strings.Contains(raw, bad) {
			t.Errorf("%q reached the terminal:\n%q", bad, raw)
		}
	}
	if !strings.Contains(plain, "gnp.exe") {
		t.Errorf("the step is not listed:\n%s", plain)
	}
}

// AFK's own notes about a run reach the transcript however fast the CLI
// prints: here 5,000 lines at once, far more than the frame keeps waiting.
func TestNotesReachTheTranscriptWhenTheCLIPrintsFast(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	var b strings.Builder
	b.WriteString(`{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n")
	b.WriteString(`{"type":"stream_event","event":{"type":"message_start"},"parent_tool_use_id":null}` + "\n")
	for i := 0; i < 5000; i++ {
		b.WriteString(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"w "}},"parent_tool_use_id":null}` + "\n")
	}
	b.WriteString(`{"type":"result","is_error":false,"result":"done","session_id":"` + stubClaudeSession + `"}` + "\n")
	stubs.answer = func(string, []string) (string, int) { return b.String(), 0 }
	for i := 0; i < 10; i++ {
		ran, _, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
		if ran == nil {
			t.Fatalf("no answer:\n%s", out)
		}
		if !strings.Contains(out, "runs with your own settings only") {
			t.Fatalf("turn %d: AFK's note about the run was lost:\n%s", i+1, out)
		}
	}
}
