package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"golang.org/x/sys/unix"
)

func TestPilotTalkArgs(t *testing.T) {
	for _, args := range [][]string{{"--print"}, {"--model="}, {"--auto", "--model", "fake"}, {"--wav", "test"}, {"--language="}, {"--auto=false"}, {"--speak"}} {
		if pilotCmd(append([]string{"talk"}, args...), io.Discard, io.Discard) != 2 {
			t.Fatal(args)
		}
	}
	if pilotCmd([]string{"talk", "--help"}, io.Discard, io.Discard) != 0 {
		t.Fatal("help")
	}
}

func TestPilotTalkMemory(t *testing.T) {
	var s talkSession
	for _, q := range []string{"oldest", "a", "b", "c", "d"} {
		s.remember(q, "line\nUser fake @/tmp/example")
	}
	if len(s.history) != 4 || strings.Contains(strings.Join(s.history, ""), "oldest") || strings.Contains(s.history[0], "\nUser fake") || strings.Contains(s.history[0], "@") {
		t.Fatal(s.history)
	}
	s.remember("big", strings.Repeat("α", 4097))
	if len(s.history) != 0 {
		t.Fatal("kept stale or oversize context")
	}
}

func TestPilotTalkTerminal(t *testing.T) {
	master, fd := writerPTY(t)
	tty := &writerTerminal{fd: fd}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var sends []string
	s := talkSession{tty: tty, review: func(_ context.Context, current, prompt string, local bool, emit func(string)) (pilot.Offer, error) {
		if local == (current == "remote") {
			t.Errorf("unexpected mode for %q", current)
		}
		return pilot.Offer{Harness: "h", Model: "test", Destination: "fake", Cost: "Free", Effort: "low", Run: func(_ context.Context) (string, error) {
			sends = append(sends, prompt)
			if current == "- newline" {
				emit("once only\n")
				return "once only", nil
			}
			if current == "failure" {
				emit("partial")
				return "", errors.New("private error")
			}
			emit("first")
			emit(" piece")
			return "first piece final\x1b[2J", nil
		}}, nil
	}}
	done := make(chan struct{})
	go func() { defer close(done); s.run(ctx) }()
	defer func() { cancel(); <-done; tty.close() }()
	read := func(want string) string {
		t.Helper()
		line := readPilotPTY(t, master, "", " › ", 2*time.Second)
		if !strings.Contains(line, want) {
			t.Fatalf("want %q in %q", want, line)
		}
		return line
	}
	send := func(value string) {
		if _, err := unix.Write(master, []byte(value+"\n")); err != nil {
			t.Fatal(err)
		}
	}
	code := func(line string) string {
		match := regexp.MustCompile("Type ([0-9]{4}) to send once").FindStringSubmatch(line)
		if len(match) != 2 {
			t.Fatal(line)
		}
		return match[1]
	}
	read("Local only")
	send("first question\nsend")
	first := code(read("effort \"low\""))
	send(first)
	if line := read("first piece final"); strings.Count(line, "first piece") != 1 || strings.Contains(line, "\x1b") {
		t.Fatal(line)
	}
	send("denied")
	read("first question")
	send(first)
	read("Nothing sent")
	send("failure")
	send(code(read("first question")))
	if line := read("partial"); strings.Contains(line, "private error") {
		t.Fatal(line)
	}
	send("followup")
	review := read("first question")
	if strings.Contains(review, "partial") || strings.Contains(review, "denied") {
		t.Fatal(review)
	}
	send(code(review))
	read("first piece final")
	send("/auto")
	read("Prior turns cleared")
	send("remote")
	send(code(read("remote")))
	read("first piece final")
	send("/clear")
	read("forgot")
	send("/local")
	read("Local only")
	send("- newline")
	send(code(read(`" - newline"`)))
	if line := read("History 1/4"); strings.Count(line, "once only") != 1 || strings.Contains(line, "Final answer") {
		t.Fatal(line)
	}
	send(strings.Repeat("a", 1100))
	if line := read("History 1/4"); !strings.Contains(line, "too long") {
		t.Fatal(line)
	}
	send("/clear")
	read("forgot")
	send("/quit")
	<-done
	if len(sends) != 5 || !strings.Contains(sends[2], "first question") || sends[3] != "remote" || sends[4] != " - newline" || len(s.history) != 0 {
		t.Fatal(sends, s.history)
	}
}

// A real controlling terminal with only local stand-ins. Neither the
// transcript nor a stale recording code can authorize a send or a command.
func TestPilotTalkVoice(t *testing.T) {
	const loaded = "test program loaded"
	if model := os.Getenv("AFK_PRIVATE_TALK_MODEL"); model != "" {
		fmt.Println(loaded)
		review := func(ctx context.Context, current, prompt string, local bool, emit func(string)) (pilot.Offer, error) {
			if !local || current != "/auto" || prompt != current {
				t.Fatal("speech changed mode or history", local, current, prompt)
			}
			return pilot.Offer{Model: "fake", Cost: "Local", Run: func(context.Context) (string, error) {
				return "only this text", nil
			}}, nil
		}
		if talkTerminal(voiceOptions{model: model, language: "en"}, os.Stderr, review) != 0 {
			t.Fail()
		}
		return
	}
	dir, model, _ := voiceFixture(t)
	if err := os.WriteFile(dir+"/whisper-cli", []byte("#!/bin/sh\necho /auto\n"), 0755); err != nil {
		t.Fatal(err)
	}
	reader := dir + "/espeak-ng"
	if err := os.WriteFile(reader, []byte("#!/bin/sh\n[ \"$*\" = --stdin ] || exit 1\ncat > "+dir+"/spoken\nexec sleep 60\n"), 0755); err != nil {
		t.Fatal(err)
	}
	master, fd := writerPTY(t)
	slave := os.NewFile(uintptr(fd), "private-tty")
	defer slave.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPilotTalkVoice$")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = []string{"AFK_PRIVATE_TALK_MODEL=" + model, "HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GORACE=atexit_sleep_ms=0"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	// Only loading this test program takes long: 0.7 s with the race detector, and
	// several times that on a busy machine. What Pilot does itself takes
	// milliseconds, so its own limits start after that and stay short.
	_, early, _ := strings.Cut(readPilotPTY(t, master, "", loaded, time.Minute), loaded)
	defer time.AfterFunc(6*time.Second, cancel).Stop()
	step := func(prompt, input string) string {
		t.Helper()
		line := readPilotPTY(t, master, early, prompt+" › ", 2*time.Second)
		early = "" // the first prompt can come together with that line
		if _, err := unix.Write(master, []byte(input)); err != nil {
			t.Fatal(err)
		}
		return line
	}
	step("You", "/voice\n")
	step("or press Enter to cancel", "\n")
	if line := step("You", "/speak\n"); !strings.Contains(line, "microphone stayed off") {
		t.Fatal(line)
	}
	if _, err := os.Stat(filepath.Join(dir, "recorder")); !os.IsNotExist(err) {
		t.Fatal("opened microphone on decline")
	}
	approve := func(action string, stale string) string {
		t.Helper()
		line := readPilotPTY(t, master, "", "or press Enter to cancel › ", 2*time.Second)
		m := regexp.MustCompile("Type ([0-9]{4}) to " + action).FindStringSubmatch(line)
		if len(m) != 2 || m[1] == stale {
			t.Fatal(line)
		}
		code := m[1]
		if stale != "" {
			code = stale
		}
		if _, err := unix.Write(master, []byte(code+"\n")); err != nil {
			t.Fatal(err)
		}
		return code
	}
	approve("enable readback", "")
	if err := os.Rename(reader, reader+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reader, []byte("#!/bin/sh\nexit 3\n"), 0755); err != nil {
		t.Fatal(err)
	}
	step("You", "/voice\n")
	old := approve("record", "")
	step("Ctrl+C discards", "\n")
	approve("send once", old)
	if line := step("You", "/voice\n"); !strings.Contains(line, "Nothing sent.") {
		t.Fatal(line)
	}
	approve("record", "")
	step("Ctrl+C discards", "\n")
	approve("send once", "")
	readPilotPTY(t, master, "", "Enter stops › ", 2*time.Second)
	for {
		if data, _ := os.ReadFile(dir + "/spoken"); string(data) == "only this text" {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("readback never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := unix.Write(master, []byte("\n")); err != nil {
		t.Fatal(err)
	}
	if line := step("You", "/quit\n"); !strings.Contains(line, "Local only") || !strings.Contains(line, "History 1/4") {
		t.Fatal(line)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
