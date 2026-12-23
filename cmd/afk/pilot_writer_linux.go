package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"golang.org/x/sys/unix"
)

type writerTerminal struct {
	mu  sync.Mutex
	fd  int
	out io.Writer
}

// An approval must come from the controlling terminal after its prompt.
// Discard queued lines so pasting a note cannot also grant later actions.
func (t *writerTerminal) line(ctx context.Context, prompt string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil || t.fd < 0 {
		return "", false
	}
	attr, err := unix.IoctlGetTermios(t.fd, unix.TCGETS)
	if err != nil || attr.Lflag&unix.ICANON == 0 || unix.IoctlSetInt(t.fd, unix.TCFLSH, unix.TCIFLUSH) != nil {
		return "", false
	}
	if _, err := fmt.Fprint(t.out, prompt+" › "); err != nil {
		return "", false
	}
	var buf [1024]byte
	for ctx.Err() == nil {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}}, 50)
		if err == unix.EINTR || err == nil && n == 0 {
			continue
		}
		if err != nil {
			break
		}
		n, err = unix.Read(t.fd, buf[:])
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err != nil || n < 1 || buf[n-1] != '\n' || ctx.Err() != nil {
			break
		}
		return string(buf[:n-1]), true
	}
	return "", false
}

func (t *writerTerminal) confirm(ctx context.Context, message, word string) bool {
	if word != "" {
		message += "\nType " + word + " to approve or press Enter to cancel"
	}
	line, ok := t.line(ctx, message)
	return ok && line == word
}

func pilotWriter(out, errs io.Writer) int {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(errs, "Pilot Writer needs an interactive terminal for each approval.")
		return 1
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Fprintln(errs, "Pilot Writer needs a controlling terminal.")
		return 1
	}
	tty := &writerTerminal{fd: fd, out: out}
	defer func() {
		tty.mu.Lock()
		defer tty.mu.Unlock()
		unix.Close(tty.fd)
		tty.fd = -1
	}()
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	fmt.Fprintln(out, "Pilot · LibreOffice Writer · temporary document on Wayland")
	fmt.Fprintln(out, "A local Ollama model proposes two actions. You approve each one.")
	fmt.Fprintln(out, "Use a non-sensitive note. It appears in Writer and terminal scrollback, never in the model prompt.")
	fmt.Fprintln(out, "The document won't be saved or printed. Ctrl+C cancels. Session limit after entering the note is three minutes.")
	tag, ok := tty.line(ctx, "Installed Ollama model (for example qwen3:8b)")
	if !ok || tag == "" {
		return 1
	}
	model, err := desktop.NewLocalDraftModel(strings.TrimSpace(tag))
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	text, ok := tty.line(ctx, "Note to insert (one line)")
	if !ok || text == "" {
		return 1
	}
	result, err := desktop.RunWriter(ctx, model, text, desktop.WriterUI{
		Message: func(message string) { fmt.Fprintln(out, message) },
		Confirm: tty.confirm,
	})
	if result.Unverified != "" {
		fmt.Fprintln(errs, "An action could not be verified. It was not retried.")
	}
	if errors.Is(err, desktop.ErrDenied) || errors.Is(err, context.Canceled) {
		fmt.Fprintf(out, "Stopped · Verified %d of 2 actions.\n", result.Verified)
		return 0
	}
	if err != nil {
		fmt.Fprintln(errs, "Pilot Writer stopped:", err)
		return 1
	}
	fmt.Fprintln(out, "Verified the draft and Print Preview. Temporary Writer session closed.")
	return 0
}
