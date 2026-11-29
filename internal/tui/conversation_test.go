package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// followModel is the composer with a conversation open.
func followModel(t *testing.T, cv *Conversation) *Model {
	t.Helper()
	f := fixtures(t)
	h := designHeader
	m := New(f, Options{Width: 110, FPS: 30, Dark: true, Compose: true, RunHere: true, Conversation: cv,
		Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}, Header: &h})
	m.Init()
	m.Update(previewMsg{f.ex, m.previewFlags(), m.previewGen})
	return m
}

func send(m *Model, text string) {
	typeText(m, text)
	// A command typed out in full runs on enter; one that is completed
	// first needs a second.
	m.Update(key("enter"))
}

func TestComposerShowsTheConversation(t *testing.T) {
	cv := &Conversation{Harness: "codex", Label: "codex / gpt-6.1-sol · medium", Turn: 2}
	m := followModel(t, cv)
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "↳ codex / gpt-6.1-sol · medium · same conversation · turn 2") {
		t.Errorf("the conversation line:\n%s", s)
	}
	if !strings.Contains(s, followPlaceholder) || strings.Contains(s, composePlaceholder) {
		t.Errorf("the input's hint:\n%s", s)
	}
	// A follow-up is a task like any other: enter hands it back to run.
	send(m, "now add a test")
	if d := m.Decision(); !d.RunHere || d.Fresh || d.Reroute || d.Prompt != "now add a test" {
		t.Fatalf("enter: %+v", d)
	}

	// Without a conversation, or where tasks don't run inside AFK, there
	// is no line.
	if s := ansi.Strip(followModel(t, nil).Render()); strings.Contains(s, "conversation") || !strings.Contains(s, composePlaceholder) {
		t.Errorf("no conversation:\n%s", s)
	}
	m = followModel(t, cv)
	m.opt.RunHere = false
	if s := ansi.Strip(m.Render()); strings.Contains(s, "same conversation") {
		t.Errorf("not running here:\n%s", s)
	}
}

func TestNewLeavesTheConversation(t *testing.T) {
	m := followModel(t, &Conversation{Harness: "codex", Label: "codex / sol", Turn: 3})
	send(m, "/new")
	s := ansi.Strip(m.Render())
	if strings.Contains(s, "same conversation") || !strings.Contains(s, "new conversation: the next task is routed afresh") || !strings.Contains(s, composePlaceholder) {
		t.Errorf("after /new:\n%s", s)
	}
	send(m, "something else")
	if d := m.Decision(); !d.RunHere || !d.Fresh || d.Reroute {
		t.Fatalf("%+v", d)
	}
	// With none open it says so and changes nothing.
	m = followModel(t, nil)
	send(m, "/new")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "no conversation to leave") {
		t.Errorf("/new with none:\n%s", s)
	}
	send(m, "x")
	if d := m.Decision(); d.Fresh {
		t.Errorf("%+v", d)
	}
}

func TestRouteRoutesTheNextTaskAgain(t *testing.T) {
	cv := &Conversation{Harness: "codex", Label: "codex / sol", Turn: 2}
	m := followModel(t, cv)
	send(m, "/route")
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "↳ routed again · stays with codex only if it is picked") {
		t.Errorf("after /route:\n%s", s)
	}
	if cv.Reroute {
		t.Error("/route changed the caller's conversation")
	}
	send(m, "a different kind of task")
	if d := m.Decision(); !d.RunHere || !d.Reroute || d.Fresh {
		t.Fatalf("%+v", d)
	}
	// It is carried into the next composer when no task ran in between.
	m = followModel(t, &Conversation{Harness: "codex", Label: "codex / sol", Turn: 2, Reroute: true})
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "routed again") {
		t.Errorf("carried over:\n%s", s)
	}
	// /new after /route drops both.
	send(m, "/new")
	send(m, "x")
	if d := m.Decision(); d.Reroute || !d.Fresh {
		t.Fatalf("%+v", d)
	}
	m = followModel(t, nil)
	send(m, "/route")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "no conversation to stay in") {
		t.Errorf("/route with none:\n%s", s)
	}
}

// Pinning another CLI means the next task can't be a follow-up, and the
// line says so before it is sent.
func TestAPinToAnotherCLIStartsANewConversation(t *testing.T) {
	m := followModel(t, &Conversation{Harness: "codex", Label: "codex / sol", Turn: 2})
	send(m, "/harness claude")
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "↳ new conversation · the next task goes to claude, as pinned") || strings.Contains(s, "same conversation") {
		t.Errorf("pinned elsewhere:\n%s", s)
	}
	send(m, "/harness codex")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "same conversation · turn 2") {
		t.Errorf("pinned to its own CLI:\n%s", s)
	}
}

func TestTheMenuListsNewAndRoute(t *testing.T) {
	m := followModel(t, nil)
	typeText(m, "/")
	var names []string
	for _, it := range m.menuItems() {
		names = append(names, it.cmd.name)
	}
	all := strings.Join(names, " ")
	if !strings.Contains(all, "new") || !strings.Contains(all, "route") {
		t.Errorf("menu %q", names)
	}
}

func step(id, name, detail, status string) *session.Event {
	return &session.Event{Kind: session.Tool, Step: &session.Step{ID: id, Name: name, Detail: detail, Status: status}}
}

func TestRunModelShowsWhatTheCLIIsDoing(t *testing.T) {
	m := NewRun(true, false, func(context.Context, func(RunEvent)) {})
	start := time.Unix(1795000000, 0)
	m.now = func() time.Time { return start.Add(3 * time.Second) }
	m.started = start
	feed := func(evs ...RunEvent) {
		for _, e := range evs {
			m.Update(runEventMsg{e, true})
		}
	}
	feed(RunEvent{Label: "codex / sol", Reset: true},
		RunEvent{Event: &session.Event{Kind: session.Started, Session: "ses_12345"}},
		RunEvent{Event: step("a", "shell", "rg since", session.StepStarted)},
		RunEvent{Event: &session.Event{Kind: session.Text, Text: "I'll add the flag.\n\nFirst the "}},
		RunEvent{Event: &session.Event{Kind: session.Text, Text: "parser."}})
	s := ansi.Strip(m.Render())
	for _, want := range []string{"  shell rg since …", "  I'll add the flag.", "  First the parser.", "Running  codex / sol · 3s"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	// A step's end replaces its start, and a failed one stands out.
	feed(RunEvent{Event: step("a", "shell", "rg since", session.StepFailed)})
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "shell rg since (failed)") || strings.Contains(s, "rg since …") {
		t.Errorf("after the step ended:\n%s", s)
	}
	// Only the last steps and the last lines of the answer are kept on
	// screen, each cut to the window.
	m.Update(teaSize(40, 30))
	for i := 0; i < 20; i++ {
		feed(RunEvent{Event: step("", "Read", "file"+strings.Repeat("x", i)+".go", session.StepDone)})
	}
	feed(RunEvent{Event: &session.Event{Kind: session.Text, Text: "\n" + strings.Repeat("line of the answer that is rather long\n", 30) + "the end"}})
	out := plainLines(m.Render())
	steps, text := 0, 0
	for _, l := range out {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("a line wider than the window: %q", l)
		}
		switch {
		case strings.HasPrefix(l, "  Read "):
			steps++
		case strings.HasPrefix(l, "  line of") || strings.HasPrefix(l, "  rather") || strings.HasPrefix(l, "  the end"):
			text++
		}
	}
	if steps != liveSteps || text == 0 || text > liveLines || !strings.Contains(strings.Join(out, "\n"), "…16 earlier steps") || !strings.Contains(strings.Join(out, "\n"), "the end") {
		t.Errorf("%d steps, %d answer lines:\n%s", steps, text, strings.Join(out, "\n"))
	}
	// Another attempt starts clean.
	feed(RunEvent{Label: "claude / opus", Reset: true})
	if s := ansi.Strip(m.Render()); strings.Contains(s, "Read") || strings.Contains(s, "the end") || !strings.Contains(s, "claude / opus") {
		t.Errorf("after a failover:\n%s", s)
	}
}

// What a CLI prints as it works can't drive the terminal from the running
// frame or from the transcript.
func TestStepsAndAnswerTailAreSafeToPrint(t *testing.T) {
	var log session.Log
	log.Add(session.Event{Kind: session.Tool, Step: &session.Step{Name: "Ba\x1b[2Jsh\nnext", Detail: "ok", Status: session.StepDone}})
	log.Add(session.Event{Kind: session.Tool, Step: &session.Step{ID: "x", Name: "shell", Detail: "sleep 100", Status: session.StepStarted}})
	th := NewTheme(true)
	got := ansi.Strip(th.StepsText(log, 12, 80))
	if strings.Contains(got, "\x1b") || got != "  Ba[2Jsh next ok\n  shell sleep 100" {
		t.Errorf("%q", got)
	}
	if th.StepsText(session.Log{}, 12, 80) != "" {
		t.Error("a turn with no steps printed something")
	}
	for i := 0; i < 20; i++ {
		log.Add(session.Event{Kind: session.Tool, Step: &session.Step{Name: "Read", Status: session.StepDone}})
	}
	if got := plainLines(th.StepsText(log, 12, 80)); len(got) != 13 || got[12] != "  …and 10 more steps" {
		t.Errorf("%q", got)
	}
	tail := answerTail("a\x1b]0;title\x07b\r\nsecond\tline\n\n", 8, 40)
	if len(tail) != 2 || strings.ContainsAny(strings.Join(tail, ""), "\x1b\x07\r\t") {
		t.Errorf("%q", tail)
	}
	// A cut in the middle of a character leaves no broken bytes.
	long := strings.Repeat("é", liveTail)
	for _, l := range answerTail(long, 3, 20) {
		if strings.ContainsRune(l, '�') || ansi.StringWidth(l) > 20 {
			t.Errorf("%q", l)
		}
	}
}

func teaSize(w, h int) tea.WindowSizeMsg { return tea.WindowSizeMsg{Width: w, Height: h} }

// Every group a setting is filed under has a place in the Config tab's
// order. One that hasn't would be sorted in with the first group.
func TestEveryConfigGroupHasAPlace(t *testing.T) {
	placed := map[string]bool{}
	for _, g := range cfgGroups {
		placed[g] = true
	}
	for key, m := range cfgKnown {
		if !placed[m.group] {
			t.Errorf("%s is in the group %q, which the Config tab's order doesn't list", key, m.group)
		}
	}
}

// servedFake routes a pinned model to the CLI that serves it, as the
// engine does: the conversation's CLI (Stay) when it is one of them.
type servedFake struct {
	*fake
	served map[string][]string // model -> the CLIs that serve it
	asked  []engine.RouteFlags
}

func (f *servedFake) Explain(_ context.Context, fl engine.RouteFlags, _ string) (*engine.Explain, error) {
	f.asked = append(f.asked, fl)
	ex := *f.ex
	if fl.Model == "" || fl.Harness != "" {
		return &ex, nil
	}
	by := f.served[fl.Model]
	switch {
	case slices.Contains(by, fl.Stay):
		ex.Choice = engine.Route{Harness: fl.Stay, Model: fl.Model}
	case len(by) == 1:
		ex.Choice = engine.Route{Harness: by[0], Model: fl.Model}
	default:
		return nil, errors.New("choose one with --harness")
	}
	return &ex, nil
}

// A model pinned with no CLI stays in the conversation when its CLI serves
// that model, and goes to the CLI that does otherwise. The line above the
// input says which before the task is sent.
func TestAPinnedModelSaysWhereTheNextTaskGoes(t *testing.T) {
	f := &servedFake{fake: fixtures(t), served: map[string][]string{
		"gpt-6.1-sol": {"codex"}, "opus": {"claude"}, "shared": {"claude", "codex"}, "both-others": {"codex", "grok"},
	}}
	h := designHeader
	m := New(f, Options{Width: 110, FPS: 30, Dark: true, Compose: true, RunHere: true,
		Conversation: &Conversation{Harness: "claude", Label: "claude / sonnet · medium", Turn: 2},
		Now:          func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}, Header: &h})
	m.Init()
	m.Update(m.previewCmd()()) // the preview the composer opens with
	// command types a slash command and runs what the composer asks for
	// next: the preview, routed again.
	command := func(text string) {
		t.Helper()
		typeText(m, text)
		_, cmd := m.Update(key("enter"))
		if cmd == nil {
			t.Fatalf("%s: the preview was not routed again", text)
		}
		msg := cmd()
		if _, ok := msg.(previewMsg); !ok {
			t.Fatalf("%s: %T", text, msg)
		}
		m.Update(msg)
	}
	line := func() string {
		for _, l := range strings.Split(ansi.Strip(m.Render()), "\n") {
			if strings.Contains(l, "↳") {
				return strings.TrimSpace(l)
			}
		}
		return ""
	}
	typeText(m, "/model gpt-6.1-sol")
	_, cmd := m.Update(key("enter"))
	// Until the preview is back, the line promises neither.
	if got := line(); !strings.Contains(got, "↳ same conversation if claude serves gpt-6.1-sol, else a new one") {
		t.Errorf("before the preview: %q", got)
	}
	m.Update(cmd())
	if got := line(); got != "↳ new conversation · gpt-6.1-sol runs on codex" {
		t.Errorf("a model of another CLI: %q", got)
	}
	if last := f.asked[len(f.asked)-1]; last.Stay != "claude" || last.Model != "gpt-6.1-sol" {
		t.Errorf("the preview was routed with %+v", last)
	}
	for _, tc := range [][2]string{
		{"/model opus", "↳ claude / sonnet · medium · same conversation · turn 2"},
		{"/model shared", "↳ claude / sonnet · medium · same conversation · turn 2"},
		{"/model both-others", "↳ same conversation if claude serves both-others, else a new one"},
		// The command alone lifts the pin. With a space after it the
		// menu is open, and enter would take the menu's first model.
		{"/model", "↳ claude / sonnet · medium · same conversation · turn 2"},
	} {
		command(tc[0])
		if got := line(); !strings.Contains(got, tc[1]) {
			t.Errorf("%s: %q", tc[0], got)
		}
	}
	if m.opt.Flags.Model != "" {
		t.Errorf("/model left the pin %q", m.opt.Flags.Model)
	}
	// A preview that comes back after the pins changed says nothing about
	// the pins in hand.
	typeText(m, "/model gpt-6.1-sol")
	_, old := m.Update(key("enter"))
	command("/model opus")
	m.Update(old())
	if got := line(); !strings.Contains(got, "same conversation · turn 2") {
		t.Errorf("a late preview for other pins: %q", got)
	}
	// /route: the router picks, whatever is pinned.
	command("/model gpt-6.1-sol")
	command("/route")
	if got := line(); !strings.Contains(got, "routed again · stays with claude only if it is picked") {
		t.Errorf("/route: %q", got)
	}
	if last := f.asked[len(f.asked)-1]; last.Stay != "" {
		t.Errorf("routed again with %+v", last)
	}
}

// A long shell command is shown in full in the transcript, wrapped under
// its first line, and no line reaches the terminal's last column.
func TestLongStepWrapsInTheTranscript(t *testing.T) {
	cmd := `/usr/bin/bash -lc "rg -n -i 'hindsight' /home/devbox/.codex/config.toml /home/devbox/.mcp.json /home/devbox/.config/mcp.json"`
	var log session.Log
	log.Add(session.Event{Kind: session.Tool, Step: &session.Step{Name: "shell", Detail: cmd, Status: session.StepDone}})
	th := NewTheme(true)
	lines := plainLines(th.StepsText(log, 12, 60))
	if len(lines) < 2 {
		t.Fatalf("not wrapped: %q", lines)
	}
	var all []string
	for i, l := range lines {
		if w := ansi.StringWidth(l); w >= 60 {
			t.Errorf("line %d is %d cells wide: %q", i, w, l)
		}
		if i > 0 && !strings.HasPrefix(l, "    ") {
			t.Errorf("continuation not indented: %q", l)
		}
		all = append(all, strings.TrimSpace(l))
	}
	if got := strings.Join(all, " "); strings.ReplaceAll(got, " ", "") != strings.ReplaceAll("shell "+cmd, " ", "") {
		t.Errorf("text lost in wrapping:\n%s", got)
	}
	// A huge one stops after a few lines, and says it was cut.
	log = session.Log{}
	log.Add(session.Event{Kind: session.Tool, Step: &session.Step{Name: "shell", Detail: strings.Repeat("word ", 400), Status: session.StepDone}})
	lines = plainLines(th.StepsText(log, 12, 60))
	if len(lines) != stepWrapLines || !strings.HasSuffix(lines[len(lines)-1], "…") {
		t.Errorf("%d lines, last %q", len(lines), lines[len(lines)-1])
	}
}
