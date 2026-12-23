package main

import (
	"context"
	"fmt"
	"io"
	"strings"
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
}

func TestWriterTerminal(t *testing.T) {
	// A private PTY only. Queued text must never authorize another step.
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip(err)
	}
	defer unix.Close(master)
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
	defer unix.Close(fd)
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	tty := writerTerminal{fd: fd, out: w}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	send := func(line string) {
		if _, err := unix.Write(master, []byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(word string) <-chan bool {
		done := make(chan bool, 1)
		go func() { done <- tty.confirm(ctx, "Review", word) }()
		var buf [256]byte
		n, err := r.Read(buf[:])
		if err != nil || !strings.Contains(string(buf[:n]), word) {
			t.Fatal("missing prompt", err)
		}
		return done
	}
	first := ask("insert")
	send("insert\npreview\n")
	if !<-first {
		t.Fatal("missing first approval")
	}
	second := ask("preview")
	send("\n")
	if <-second {
		t.Fatal("accepted queued preview")
	}
	last := ask("insert")
	cancel()
	if <-last {
		t.Fatal("accepted after cancellation")
	}
}
