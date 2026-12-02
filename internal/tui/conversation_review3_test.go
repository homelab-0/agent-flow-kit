package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// pinnedFake answers a preview as the engine does: a pinned CLI or model
// gives the pinned route and no row per CLI, and a model nothing serves is
// an error. A model named in gateway is one a gateway route serves.
type pinnedFake struct {
	*fake
	gateway map[string]bool
	asked   int
}

func (f *pinnedFake) Explain(_ context.Context, fl engine.RouteFlags, _ string) (*engine.Explain, error) {
	f.asked++
	ex := *f.ex
	switch {
	case fl.Model == "nope":
		return nil, errors.New("no installed CLI is known to serve nope; name one with --harness")
	case fl.Model != "" || fl.Harness != "":
		h := fl.Harness
		if h == "" {
			h = "claude"
		}
		ex.Choice = engine.Route{Harness: h, Model: fl.Model, Pinned: true}
		if f.gateway[fl.Model] {
			ex.Choice.LaunchClass, ex.Choice.GatewayURL = "claude-gateway", "http://gw:4000"
		}
		ex.ByHarness = nil
	}
	return &ex, nil
}

func pinnedCompose(t *testing.T, cv *Conversation, follows func() bool) (*Model, *pinnedFake) {
	t.Helper()
	f := &pinnedFake{fake: fixtures(t), gateway: map[string]bool{"gw-model": true}}
	h := designHeader
	m := New(f, Options{Width: 110, FPS: 30, Dark: true, Compose: true, RunHere: true, Conversation: cv, Follows: follows, Panel: &fakePanel{},
		Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}, Header: &h})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 40})
	m.Update(m.previewCmd()())
	return m, f
}

// run types a slash command and takes what the composer asks for next (the
// preview, routed again) back to it.
func run(m *Model, text string) {
	typeText(m, text)
	if _, cmd := m.Update(key("enter")); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
}

func convLineOf(m *Model) string {
	for _, l := range strings.Split(ansi.Strip(m.Render()), "\n") {
		if strings.Contains(l, "↳") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// /model with a name nothing serves (a typo): the status line keeps the
// routes it had, and the menus still have models and CLIs to put it right
// with.
func TestAMistypedModelKeepsTheStatusLineAndTheMenus(t *testing.T) {
	m, _ := pinnedCompose(t, nil, nil)
	models, clis := len(m.modelNames()), len(m.harnessNames())
	if models < 2 || clis < 2 {
		t.Fatalf("fixture: %d models, %d CLIs", models, clis)
	}
	run(m, "/model nope")
	if out := ansi.Strip(m.Render()); strings.Contains(out, "checking routes…") {
		t.Errorf("after /model nope nothing is being checked:\n%s", out)
	}
	if len(m.modelNames()) != models || len(m.harnessNames()) != clis {
		t.Errorf("the menus offer models %q and CLIs %q", m.modelNames(), m.harnessNames())
	}
	if m.pinned != nil {
		t.Error("a preview that failed is still where the next task goes")
	}
}

// A pin that works is routed with the pinned route only. The menus keep
// every CLI and model, so the pin can be changed for another.
func TestAPinLeavesTheMenusWhatTheyHad(t *testing.T) {
	m, _ := pinnedCompose(t, nil, nil)
	models, clis := len(m.modelNames()), len(m.harnessNames())
	run(m, "/harness claude")
	if got := m.harnessNames(); len(got) != clis || len(m.modelNames()) != models {
		t.Errorf("after /harness claude the menus offer CLIs %q and models %q", got, m.modelNames())
	}
	if m.pinned == nil || !m.pinned.Choice.Pinned {
		t.Errorf("where the next task goes is not the pinned route: %+v", m.pinned)
	}
	// A preview with nothing pinned replaces what the status line shows.
	run(m, "/clear")
	if m.preview != m.pinned || m.preview == nil {
		t.Error("an unpinned preview did not become the status line's")
	}
}

// A composer opened with a pin has only the pinned preview to show: it is
// better than "checking routes…" for good.
func TestAComposerOpenedWithAPinShowsItsPreview(t *testing.T) {
	f := &pinnedFake{fake: fixtures(t)}
	m := New(f, Options{Width: 110, FPS: 30, Dark: true, Compose: true, RunHere: true, Flags: engine.RouteFlags{Harness: "claude"},
		Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"}})
	m.Init()
	m.Update(m.previewCmd()())
	if m.preview == nil || strings.Contains(ansi.Strip(m.Render()), "checking routes…") {
		t.Error("the status line is still checking routes")
	}
}

// Two previews for the same pins, the first one back last and failed: it
// was asked for before the one in hand and takes nothing away.
func TestAPreviewAskedForEarlierIsNotTaken(t *testing.T) {
	m, _ := pinnedCompose(t, &Conversation{Harness: "claude", Label: "claude / sonnet", Turn: 2}, nil)
	typeText(m, "/model sonnet")
	_, first := m.Update(key("enter"))
	run(m, "/model opus")
	typeText(m, "/model sonnet")
	_, second := m.Update(key("enter"))
	m.Update(second())
	if m.pinned == nil || m.pinned.Choice.Model != "sonnet" {
		t.Fatalf("the preview in hand: %+v", m.pinned)
	}
	late := first().(previewMsg)
	if late.f != m.previewFlags() {
		t.Fatalf("fixture: the late preview is for other pins: %+v", late.f)
	}
	late.ex = nil // the earlier request failed
	m.Update(late)
	if m.pinned == nil || m.pinned.Choice.Model != "sonnet" {
		t.Errorf("a preview asked for earlier replaced the one in hand: %+v", m.pinned)
	}
}

// A conversation through a gateway is carried on only by a route through
// that gateway. A model pinned that runs on the CLI's own sign-in starts a
// new conversation, and the line says so before the task is sent.
func TestAPinnedModelInAGatewayConversation(t *testing.T) {
	gw := engine.Route{Harness: "claude", Model: "q", LaunchClass: "claude-gateway", GatewayURL: "http://gw:4000"}
	m, _ := pinnedCompose(t, &Conversation{Harness: "claude", Label: "claude / q", Route: gw, Turn: 2}, nil)
	for _, tc := range [][2]string{
		{"/model opus", "↳ new conversation · opus runs on its own sign-in, not through a gateway"},
		{"/model gw-model", "↳ claude / q · same conversation · turn 2 · context unknown"},
		{"/model", "↳ claude / q · same conversation · turn 2 · context unknown"},
		// The CLI pinned too: the same CLI, and still another launch.
		{"/harness claude", "↳ claude / q · same conversation · turn 2 · context unknown"},
		{"/model opus", "↳ new conversation · opus runs on its own sign-in, not through a gateway"},
	} {
		run(m, tc[0])
		if got := convLineOf(m); got != tc[1] {
			t.Errorf("%s: %q, want %q", tc[0], got, tc[1])
		}
	}
	// Until the preview is back the line promises neither.
	typeText(m, "/model gw-model")
	m.Update(key("enter"))
	if got := convLineOf(m); got != "↳ same conversation if gw-model runs through a gateway, else a new one" {
		t.Errorf("before the preview: %q", got)
	}
	// On its own sign-in, the CLI and a model of it pinned: the same
	// conversation, known without a preview.
	m, _ = pinnedCompose(t, &Conversation{Harness: "claude", Label: "claude / sonnet", Route: engine.Route{Harness: "claude", Model: "sonnet"}, Turn: 2}, nil)
	run(m, "/harness claude")
	typeText(m, "/model opus")
	m.Update(key("enter"))
	if got := convLineOf(m); got != "↳ claude / sonnet · same conversation · turn 2 · context unknown" {
		t.Errorf("a model of the conversation's CLI, pinned with it: %q", got)
	}
}

// session.follow can be switched on the Config tab of the composer a
// conversation is open in. Back from the tabs, the line follows it.
func TestTheConversationLineFollowsTheSwitch(t *testing.T) {
	on := true
	m, f := pinnedCompose(t, &Conversation{Harness: "claude", Label: "claude / sonnet", Turn: 2}, func() bool { return on })
	back := func() {
		t.Helper()
		if cmd := m.openPanel(TabConfig); cmd != nil {
			m.Update(cmd())
		}
		if m.panel == nil {
			t.Fatal("the tabs did not open")
		}
		_, cmd := m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
		if m.panel != nil {
			t.Fatal("1 did not come back to the composer")
		}
		if cmd != nil {
			if batch, ok := cmd().(tea.BatchMsg); ok {
				for _, c := range batch {
					if c == nil {
						continue
					}
					if msg, ok := c().(previewMsg); ok {
						m.Update(msg)
					}
				}
			}
		}
	}
	run(m, "/model opus")
	if got := convLineOf(m); !strings.Contains(got, "same conversation") {
		t.Fatalf("with a conversation: %q", got)
	}
	back()
	asked := f.asked
	if got := convLineOf(m); !strings.Contains(got, "same conversation") {
		t.Errorf("back from the tabs with nothing changed: %q", got)
	}
	on = false
	back()
	if got := convLineOf(m); got != "" || m.previewFlags().Stay != "" {
		t.Errorf("session.follow switched off: the line %q, the preview routed with %+v", got, m.previewFlags())
	}
	// The input's hint is of the conversation too.
	if s := ansi.Strip(m.Render()); strings.Contains(s, followPlaceholder) || !strings.Contains(s, composePlaceholder) {
		t.Errorf("session.follow switched off, and the input still asks for a follow-up:\n%s", s)
	}
	if f.asked == asked {
		t.Error("the preview was not routed again without the conversation")
	}
	on = true
	back()
	if got := convLineOf(m); !strings.Contains(got, "same conversation") || m.previewFlags().Stay != "claude" {
		t.Errorf("switched back on: %q, %+v", got, m.previewFlags())
	}
	if s := ansi.Strip(m.Render()); !strings.Contains(s, followPlaceholder) {
		t.Errorf("switched back on, and the input does not ask for a follow-up:\n%s", s)
	}
}
