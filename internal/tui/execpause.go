package tui

import (
	"bufio"
	"fmt"
	"io"
	"os/exec"
	"runtime"

	tea "charm.land/bubbletea/v2"
)

// pausedCmd runs a command AFK handed the terminal to (an update, a
// sign-in, a sync), then waits for ↵ before AFK draws again, so what the
// command said can be read. Without the wait the full-screen tab would
// cover it at once.
type pausedCmd struct {
	c      *exec.Cmd
	in     io.Reader
	out    io.Writer
	noWait bool // an editor: its own screen was the point
	clear  bool // start on a clear screen
}

func (p *pausedCmd) SetStdin(r io.Reader)  { p.in = r; p.c.Stdin = r }
func (p *pausedCmd) SetStdout(w io.Writer) { p.out = w; p.c.Stdout = w }
func (p *pausedCmd) SetStderr(w io.Writer) { p.c.Stderr = w }

func (p *pausedCmd) Run() error {
	// Not on Windows: there the console AFK leaves may not read escape
	// sequences, and would print this one as text.
	if p.clear && !p.noWait && p.out != nil && runtime.GOOS != "windows" {
		fmt.Fprint(p.out, "\x1b[H\x1b[2J")
	}
	err := p.c.Run()
	if p.noWait || p.in == nil || p.out == nil {
		return err
	}
	fmt.Fprint(p.out, "\n  ↵ back to AFK ")
	_, _ = bufio.NewReader(p.in).ReadString('\n')
	return err
}

// execPaused hands the terminal to argv and calls back with its error once
// ↵ has been pressed after it. With clear, the command starts on a clear
// screen: a tab opened from the composer leaves, under it, the composer's
// last frame with the cursor somewhere inside it, and what the command
// printed was drawn over that frame.
func execPaused(argv []string, noWait, clear bool, fn func(error) tea.Msg) tea.Cmd {
	return tea.Exec(newPaused(argv, noWait, clear), fn)
}

func newPaused(argv []string, noWait, clear bool) *pausedCmd {
	return &pausedCmd{c: exec.Command(argv[0], argv[1:]...), noWait: noWait, clear: clear}
}
