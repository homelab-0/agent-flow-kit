package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPilotWriterArgs(t *testing.T) {
	for _, arg := range []string{"--print", "--yes", "--file", "note"} {
		if got := pilotCmd([]string{"writer", arg}, io.Discard, io.Discard); got != 2 {
			t.Fatal(arg, got)
		}
	}
	for _, arg := range []string{"--compose", "--yes", "--file", "note"} {
		if got := pilotCmd([]string{"writer", "--compose", arg}, io.Discard, io.Discard); got != 2 {
			t.Fatal(arg, got)
		}
	}
}

func writerPTY(t *testing.T) (int, int) {
	t.Helper()
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { unix.Close(master) })
	n, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(fmt.Sprintf("/dev/pts/%d", n), unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	return master, fd
}

func TestWriterJobControl(t *testing.T) {
	if mode := os.Getenv("AFK_PRIVATE_WRITER_TTY"); mode == "exact" || mode == "compose" {
		// The parent sends Ctrl+Z at the model prompt. Do not supply
		// any answers or connect to a desktop, portal or model.
		args := []string{"writer"}
		if mode == "compose" {
			args = append(args, "--compose")
		}
		if pilotCmd(args, os.Stdout, os.Stderr) != 1 {
			os.Exit(2)
		}
		os.Exit(0)
	}
	for _, mode := range []string{"exact", "compose"} {
		t.Run(mode, func(t *testing.T) { testWriterJobControl(t, mode) })
	}
}

func testWriterJobControl(t *testing.T, mode string) {
	master, fd := writerPTY(t)
	slave := os.NewFile(uintptr(fd), "private-tty")
	defer slave.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWriterJobControl$")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = []string{"AFK_PRIVATE_WRITER_TTY=" + mode, "HOME=" + t.TempDir(), "GORACE=atexit_sleep_ms=0"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	var text string
	for !strings.Contains(text, " › ") {
		var buf [1024]byte
		if n, err := unix.Poll([]unix.PollFd{{Fd: int32(master), Events: unix.POLLIN}}, 3000); n != 1 || err != nil {
			t.Fatal("no model prompt", err)
		}
		n, err := unix.Read(master, buf[:])
		if err != nil {
			t.Fatal(err)
		}
		text += string(buf[:n])
	}
	if strings.Contains(text, "never in the model prompt") != (mode == "exact") ||
		strings.Contains(text, "With your approval, local Ollama drafts it") != (mode == "compose") {
		t.Fatal("wrong disclosure", mode, text)
	}
	if _, err := unix.Write(master, []byte{26}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || ctx.Err() != nil {
		t.Fatal("Ctrl+Z failed to cancel", err)
	}
}

func TestWriterTerminal(t *testing.T) {
	// A private PTY only. Queued text must never authorize another step.
	master, fd := writerPTY(t)
	defer unix.Close(fd)
	tty := writerTerminal{fd: fd}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	send := func(line string) {
		if n, err := unix.Write(master, []byte(line)); err != nil || n != len(line) {
			t.Fatal(n, err)
		}
	}
	flushCheck := func() {
		var buf [1024]byte
		n, err := unix.Read(fd, buf[:])
		if err != unix.EAGAIN || n > 0 {
			t.Fatal("text remained available to the shell", n, err)
		}
	}
	prompt := func() string {
		var buf [2048]byte
		var text string
		for !strings.Contains(text, " › ") {
			if n, err := unix.Poll([]unix.PollFd{{Fd: int32(master), Events: unix.POLLIN}}, 1000); n != 1 || err != nil {
				t.Fatal("missing prompt", err)
			}
			n, err := unix.Read(master, buf[:])
			if err != nil {
				t.Fatal(err)
			}
			text += string(buf[:n])
		}
		// A PTY reader can run between the kernel write and the
		// post-prompt input flush. Wait until that critical section ends.
		time.Sleep(20 * time.Millisecond)
		return text
	}
	flow := func(value int) {
		if err := unix.IoctlSetInt(fd, unix.TCXONC, value); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(ctx context.Context, word string) <-chan bool {
		done := make(chan bool, 1)
		code := ""
		if word == "insert" {
			code = "9317"
		} else if word == "preview" {
			code = "2845"
		}
		go func() { done <- tty.confirm(ctx, "Review", word, code) }()
		return done
	}
	// While output is suspended even a valid fixed answer sent before
	// the prompt should be discarded. Use a plain line to isolate flushing.
	flow(unix.TCOOFF)
	answer := make(chan string, 1)
	go func() { line, _ := tty.line(ctx, "Note"); answer <- line }()
	time.Sleep(20 * time.Millisecond)
	send("queued\n")
	flow(unix.TCOON)
	prompt()
	send("fresh\n")
	if got := <-answer; got != "fresh" {
		t.Fatalf("accepted early input %q", got)
	}
	first := ask(ctx, "open")
	text := prompt()
	_, after, ok := strings.Cut(text, "Type ")
	if !ok || len(after) < 4 {
		t.Fatal("missing approval challenge", text)
	}
	send(after[:4] + "\npreview\n")
	if !<-first {
		t.Fatal("missing first approval")
	}
	flushCheck()
	visible := ask(ctx, "insert")
	// The PTY also echoes answers to earlier prompts.
	if _, text, ok := strings.Cut(prompt(), "Review"); !ok || strings.Contains(text, "9317") || !strings.Contains(text, "shown in Writer") {
		t.Fatal("missing visual challenge or leaked code", text)
	}
	send("9317\n")
	if !<-visible {
		t.Fatal("rejected Writer code")
	}
	second := ask(ctx, "preview")
	if _, text, ok := strings.Cut(prompt(), "Review"); !ok || strings.Contains(text, "2845") || !strings.Contains(text, "shown in Writer") {
		t.Fatal("leaked preview code")
	}
	send("9317\nREMAINDER\n")
	if <-second {
		t.Fatal("accepted the previous action's code")
	}
	flushCheck()
	long := ask(ctx, "preview")
	prompt()
	send(strings.Repeat("x", 1024) + "REMAINDER\n")
	if <-long {
		t.Fatal("accepted long input")
	}
	flushCheck()
	last := ask(ctx, "insert")
	prompt()
	send("unfinished")
	cancel()
	if <-last {
		t.Fatal("accepted after cancellation")
	}
	flushCheck()
	flow(unix.TCOOFF)
	short, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	select {
	case ok := <-ask(short, "insert"):
		if ok {
			t.Fatal("approved with output held")
		}
	case <-time.After(500 * time.Millisecond):
		flow(unix.TCOON)
		t.Fatal("terminal write hung after cancellation")
	}
	flow(unix.TCOON)
}
