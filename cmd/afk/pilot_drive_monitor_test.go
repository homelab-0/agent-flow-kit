package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
)

func TestPilotWhichMonitor(t *testing.T) {
	one := computer.Monitor{Name: "DP-1", Width: 2560, Height: 1440, Maker: "Dell U27"}
	two := computer.Monitor{Name: "HDMI-A-1", Left: 2560, Width: 1920, Height: 1080}
	gone := errors.New("gone")
	for name, c := range map[string]struct {
		named, typed string
		all          []computer.Monitor
		fails        error
		want, shows  string // and "" if there is no question
		err          error
	}{
		"two":         {"", "2\r", []computer.Monitor{one, two}, nil, "HDMI-A-1", "2 HDMI-A-1, 1920x1080", nil},
		"wrong first": {"", "\r3\r0\ryes\r01\r21\x7f\x7f1\r", []computer.Monitor{one, two}, nil, "DP-1", "1 DP-1, 2560x1440, Dell U27", nil},
		"esc":         {"", "1\x1b", []computer.Monitor{one, two}, nil, "", "Which monitor", tea.ErrInterrupted},
		"ctrl+c":      {"", "1\x03", []computer.Monitor{one, two}, nil, "", "Which monitor", tea.ErrInterrupted},
		"one":         {"", "", []computer.Monitor{one}, nil, "DP-1", "", nil}, // so that no other one can replace it,
		"named":       {"DP-9", "", nil, gone, "DP-9", "", nil},                // Open says that it isn't there
		"no desktop":  {"", "", nil, gone, "", "", gone},
	} {
		var out bytes.Buffer
		got, err := pilotWhichMonitor(t.Context(), c.named, func(context.Context) ([]computer.Monitor, error) { return c.all, c.fails },
			func(ctx context.Context, all []computer.Monitor, _ ...tea.ProgramOption) (string, error) {
				return askMonitor(ctx, all, tea.WithInput(strings.NewReader(c.typed)), tea.WithOutput(&out), tea.WithWindowSize(80, 24), tea.WithoutSignalHandler())
			})
		if s := strings.Join(strings.Fields(ansi.Strip(monitorQuestion{all: append(c.all, one), width: 80}.View().Content)), " "); got != c.want || !errors.Is(err, c.err) || (out.Len() > 0) != (c.shows != "") || !strings.Contains(s, c.shows) {
			t.Errorf("%s: %q, %v, %s", name, got, err, s)
		}
	}
	m, _ := monitorQuestion{all: []computer.Monitor{one, two}, width: 80, typed: "3"}.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if q := m.(monitorQuestion); q.chosen != "" || q.typed != "" || !strings.Contains(q.View().Content, `no monitor "3"`) {
		t.Error(q)
	}
	if _, end := m.Update(tea.KeyPressMsg{Code: 'с', BaseCode: 'c', Mod: tea.ModCtrl}); end == nil { // a Cyrillic layout
		t.Error("Ctrl+C does nothing")
	}
}
