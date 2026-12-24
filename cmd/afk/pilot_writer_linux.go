package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"golang.org/x/sys/unix"
)

type writerTerminal struct {
	mu     sync.Mutex
	fd     int
	issued []string
}

func (t *writerTerminal) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// A cancelled prompt or long paste may have more lines queued. Do
	// not return them to the calling shell.
	_ = unix.IoctlSetInt(t.fd, unix.TCFLSH, unix.TCIFLUSH)
	unix.Close(t.fd)
	t.fd = -1
}

// Use a dedicated nonblocking controlling tty in both directions. Output
// can stall indefinitely under flow control, including during cleanup.
func (t *writerTerminal) write(ctx context.Context, s string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return t.writeOutput(ctx, s, terminalText)
}

type terminalOutput int

const (
	terminalText terminalOutput = iota
	terminalMarker
	terminalApproval
)

func (t *writerTerminal) prompt(ctx context.Context, text, approval string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !t.writeOutput(ctx, text, terminalText) {
		return false
	}
	if approval != "" {
		return t.writeOutput(ctx, approval+" › ", terminalApproval)
	}
	return t.writeOutput(ctx, " › ", terminalMarker)
}

func (t *writerTerminal) writeOutput(ctx context.Context, s string, kind terminalOutput) bool {
	data := []byte(s)
	for len(data) > 0 && ctx.Err() == nil && t.fd >= 0 {
		// A stalled or partial marker can leave time for another paste.
		// Flush before each attempt, never after the complete marker.
		if kind != terminalText && unix.IoctlSetInt(t.fd, unix.TCFLSH, unix.TCIFLUSH) != nil {
			return false
		}
		n, err := unix.Write(t.fd, data)
		if err == unix.EAGAIN || err == unix.EINTR {
			if _, err := unix.Poll([]unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLOUT}}, 40); err != nil && err != unix.EINTR {
				return false
			}
			continue
		}
		// A short write might have revealed the challenge without the
		// ready marker. Never accept or reuse that challenge.
		if err != nil || n <= 0 || kind == terminalApproval && n != len(data) {
			return false
		}
		data = data[n:]
	}
	return len(data) == 0
}

func (t *writerTerminal) message(ctx context.Context, s string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.write(ctx, s+"\n")
}

// An approval must come from the controlling terminal after its prompt.
// Discard queued lines so pasting a note cannot also grant later actions.
func (t *writerTerminal) line(ctx context.Context, prompt string) (string, bool) {
	line, ok := t.readLine(ctx, prompt)
	if !ok {
		return "", false
	}
	return line, true
}

const terminalLineBytes = 1024

// readLine returns the full buffer on overflow. Only the chat composer
// handles that case separately, to retry without losing the conversation.
func (t *writerTerminal) readLine(ctx context.Context, prompt string) (string, bool) {
	return t.readPrompt(ctx, prompt, "")
}

func (t *writerTerminal) readPrompt(ctx context.Context, prompt, approval string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil || t.fd < 0 {
		return "", false
	}
	attr, err := unix.IoctlGetTermios(t.fd, unix.TCGETS)
	if err != nil || unix.IoctlSetInt(t.fd, unix.TCFLSH, unix.TCIFLUSH) != nil {
		return "", false
	}
	if attr.Lflag&(unix.ICANON|unix.ISIG) != unix.ICANON|unix.ISIG || attr.Cc[unix.VINTR] != 3 || attr.Cc[unix.VSUSP] != 26 {
		t.write(ctx, "Pilot needs a terminal with standard line input, Ctrl+C and Ctrl+Z.\n")
		return "", false
	}
	defer unix.IoctlSetInt(t.fd, unix.TCFLSH, unix.TCIFLUSH)
	if !t.prompt(ctx, prompt, approval) {
		return "", false
	}
	var buf [terminalLineBytes]byte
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
		if err != nil || n < 1 || ctx.Err() != nil {
			break
		}
		if buf[n-1] != '\n' {
			if n == len(buf) {
				return string(buf[:]), false
			}
			break
		}
		return string(buf[:n-1]), true
	}
	return "", false
}

// Never let the shortcut test code also authorize a send or opening Writer.
func (t *writerTerminal) challenge(windowCode string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for range 4 {
		n, err := rand.Int(rand.Reader, big.NewInt(10000))
		if err != nil {
			return ""
		}
		code := fmt.Sprintf("%04d", n.Int64())
		if code != windowCode && !slices.Contains(t.issued, code) {
			t.issued = append(t.issued, code)
			return code
		}
	}
	return ""
}

func (t *writerTerminal) confirm(ctx context.Context, message, word, windowCode string) bool {
	if word == "" {
		line, ok := t.line(ctx, message)
		return ok && line == ""
	}
	// The window code can already be visible while terminal output is
	// stalled. Reveal a fresh prefix only in the write that signals readiness.
	code := t.challenge(windowCode)
	if code == "" {
		return false
	}
	approval := "Type " + code + " to " + word + " or press Enter to cancel"
	if word == "insert" || word == "preview" {
		if len(windowCode) != 4 {
			return false
		}
		message += "\nCheck the document before you approve " + word + ". Press Enter alone to cancel."
		approval = "Type " + code + " followed by the four digits shown in Writer’s AFK Pilot bar (no spaces)"
	} else if windowCode != "" {
		return false
	}
	line, ok := t.readPrompt(ctx, message+"\n", approval)
	return ok && line == code+windowCode
}

func pilotWriter(_ io.Writer, errs io.Writer, compose bool) int {
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(errs, "Pilot Writer needs an interactive terminal for each approval.")
		return 1
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Fprintln(errs, "Pilot Writer needs a controlling terminal.")
		return 1
	}
	tty := &writerTerminal{fd: fd}
	defer tty.close()
	// Suspending the controller would also suspend its emergency watcher.
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGTSTP)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	privacy := "Your exact text appears in Writer and terminal scrollback, never in a model prompt."
	choice := "Press Enter for no model or quota, or type an installed Ollama tag (e.g. qwen3:8b) for local planning"
	prompt := "Note to insert (one line, up to 512 bytes)"
	if compose {
		privacy = "Your request and draft appear in terminal scrollback. Review the destination and prompt before sending.\n" +
			"Auto checks availability online and can use a remote provider, gateway or plan allowance. An Ollama tag stays local."
		choice = "Type auto for one AFK draft or an installed Ollama tag (e.g. qwen3:8b) for local drafting and planning"
		prompt = "What should the note say? (one line, up to 512 bytes)"
	}
	if !tty.message(ctx, "Pilot · LibreOffice Writer · temporary document on Wayland\n"+
		"Use non-sensitive text. You approve insertion and Print Preview separately.\n"+
		privacy+"\n"+
		"The document won't be saved or printed. Ctrl+C or Ctrl+Z cancels. Three-minute limit after input.") {
		return 1
	}
	tag, ok := tty.line(ctx, choice)
	if !ok || compose && tag == "" {
		return 1
	}
	auto := compose && tag == "auto"
	var model *desktop.LocalDraftModel
	if !auto && tag != "" {
		model, err = desktop.NewLocalDraftModel(strings.TrimSpace(tag))
		if err != nil {
			tty.message(ctx, err.Error())
			return 1
		}
	}
	text, ok := tty.line(ctx, prompt)
	if !ok || text == "" {
		return 1
	}
	ui := desktop.WriterUI{Message: tty.message, Confirm: tty.confirm}
	var result desktop.Receipt
	switch {
	case auto:
		c := core.New()
		c.NoTerminal = true
		// Words in a short note (e.g. "security review") describe its
		// subject. They must not turn drafting into a high-effort audit.
		result, err = desktop.ComposeWriterAFK(ctx, pilotTaskReview(c, "quick"), text, ui)
	case compose:
		result, err = desktop.ComposeWriter(ctx, model, text, ui)
	default:
		result, err = desktop.RunWriter(ctx, model, text, ui)
	}
	report, finish := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer finish()
	if result.Unverified != "" {
		tty.message(report, "An action could not be verified. It was not retried.")
		return 1
	}
	if errors.Is(err, desktop.ErrDenied) || errors.Is(err, context.Canceled) {
		tty.message(report, fmt.Sprintf("Stopped · Verified %d of 2 actions.", result.Verified))
		return 0
	}
	if err != nil {
		tty.message(report, "Pilot Writer stopped: "+err.Error())
		return 1
	}
	tty.message(report, "Verified the draft and Print Preview. Temporary Writer session closed.")
	return 0
}
