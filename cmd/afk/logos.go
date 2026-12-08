package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// setupLogos gets the route logos ready for this terminal. A hint about
// tmux holding images back is shown once per machine, not on every start.
// In iTerm2 and Sixel terminals the overlay draws the images over the
// logos' tokens (wrap the program's model in tui.WithOverlay).
func setupLogos() (tui.Logos, *tui.Overlay) {
	logos, hint := tui.SetupLogos(os.Stdout, os.Getenv, tmuxShow)
	if hint != "" {
		if dir, err := runrec.Dir(); err == nil {
			hintOnce(filepath.Join(filepath.Dir(dir), "hints", "tmux-logos"), hint)
		}
	}
	for _, id := range logos {
		if id != 0 {
			return logos, nil // kitty images, or pixel marks
		}
	}
	if logos == nil {
		return nil, nil
	}
	return logos, tui.NewOverlay(os.Getenv)
}

// tmuxShow expands a tmux format for the current pane, or "" when tmux
// can't be asked.
func tmuxShow(format string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", format).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// hintOnce prints hint to stderr unless the marker file says it has been
// shown, then writes the marker.
func hintOnce(marker, hint string) {
	if _, err := os.Stat(marker); err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "afk: "+hint)
	if os.MkdirAll(filepath.Dir(marker), 0o700) == nil {
		_ = os.WriteFile(marker, nil, 0o600)
	}
}

// logosCmd is `afk logos`: how this terminal gets AFK's logos, what it
// answers when asked, and every logo (CLIs, local engines, model
// families) drawn the way the TUI draws it here.
func logosCmd(args []string, stdout, stderr io.Writer) int {
	ask := true
	for _, a := range args {
		switch a {
		case "--no-ask":
			ask = false
		case "-h", "--help":
			fmt.Fprintln(stdout, "usage: afk logos [--no-ask]\n\nShows how this terminal gets AFK's logos and draws every logo: the CLIs', the local engines' and the model families'.\n--no-ask skips asking the terminal what it supports.")
			return 0
		default:
			fmt.Fprintf(stderr, "afk logos: unknown argument %q\n", a)
			return 2
		}
	}
	tty := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	c := tui.LogoCheck{Mode: tui.DetectLogos(os.Getenv), Dark: true}
	if tty {
		c.Dark = lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	}
	if o := tui.NewOverlay(os.Getenv); o != nil {
		c.Proto = o.Proto()
		c.Forced = c.Proto == tui.ProtoSixel && strings.EqualFold(os.Getenv("AFK_LOGOS"), "sixel")
	}
	if ask && tty {
		c.Replies, c.Asked = askTerminal(), true
	}
	env := func(k string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return "-"
	}
	fmt.Fprintf(stdout, "terminal    TERM_PROGRAM %s · TERM %s · LC_TERMINAL %s", env("TERM_PROGRAM"), env("TERM"), env("LC_TERMINAL"))
	if v := os.Getenv("TERMINAL_EMULATOR"); v != "" {
		fmt.Fprintf(stdout, " · TERMINAL_EMULATOR %s", v)
	}
	if os.Getenv("TMUX") != "" {
		fmt.Fprint(stdout, " · inside tmux")
	}
	if v := os.Getenv("AFK_LOGOS"); v != "" {
		fmt.Fprintf(stdout, " · AFK_LOGOS=%s", v)
	}
	fmt.Fprintln(stdout)
	for _, l := range c.Summary() {
		fmt.Fprintln(stdout, l)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "CLIs")
	for _, cli := range tui.LogoCLIs {
		fmt.Fprintln(stdout, c.Sample(cli))
	}
	fmt.Fprintln(stdout, "\nLocal engines")
	for _, e := range tui.LogoEngines {
		fmt.Fprintln(stdout, c.EngineSample(e))
	}
	fmt.Fprintln(stdout, "\nModel families")
	for _, f := range tui.LogoFamilies() {
		fmt.Fprintln(stdout, c.FamilySample(f))
	}
	fmt.Fprintln(stdout, "\nEach line shows the logo, then its tag. If a logo shows as a blank, a box or")
	fmt.Fprintln(stdout, "broken characters, AFK_LOGOS=text turns images off; please report the lines above.")
	return 0
}

// askTerminal asks the terminal tui.TermQuestions and reads its answers
// for up to a second.
func askTerminal() tui.TermReplies {
	fd := os.Stdin.Fd()
	st, err := term.MakeRaw(fd)
	if err != nil {
		return tui.TermReplies{}
	}
	defer term.Restore(fd, st) //nolint:errcheck
	if _, err := io.WriteString(os.Stdout, tui.TermQuestions); err != nil {
		return tui.TermReplies{}
	}
	got := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				got <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				close(got)
				return
			}
		}
	}()
	var all []byte
	deadline := time.After(time.Second)
	for !tui.AnswersDone(all) {
		select {
		case b, ok := <-got:
			if !ok {
				return tui.ParseTermReplies(all)
			}
			all = append(all, b...)
		case <-deadline:
			// A slow answer still coming would land at the shell's
			// prompt: give it a moment more, still in raw mode.
			drain := time.After(300 * time.Millisecond)
			for {
				select {
				case b, ok := <-got:
					if !ok {
						return tui.ParseTermReplies(all)
					}
					all = append(all, b...)
				case <-drain:
					return tui.ParseTermReplies(all)
				}
			}
		}
	}
	return tui.ParseTermReplies(all)
}
