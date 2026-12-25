package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
	"golang.org/x/sys/unix"
)

// People check the programs on the consent screen before they type the code.
// It must show each one AFK will run, from wherever it came, and none may run
// before that.
func TestPilotVoiceConsentPrograms(t *testing.T) {
	if command := os.Getenv("AFK_PRIVATE_CONSENT"); command != "" {
		model, code := os.Getenv("AFK_PRIVATE_CONSENT_MODEL"), 0
		if command == "voice" {
			code = pilotCmd([]string{"voice", "--model", model}, os.Stdout, os.Stderr)
		} else {
			code = talkTerminal(voiceOptions{model: model, language: "en"}, os.Stderr, func(context.Context, string, string, bool, func(string)) (pilot.Offer, error) {
				return pilot.Offer{}, errors.New("this test sends nothing")
			})
		}
		if code != 0 {
			t.Fail()
		}
		return
	}
	for _, command := range []string{"voice", "talk"} {
		for _, tc := range []struct{ name, answer string }{
			{"approve", ""},
			{"decline", "\n"},
			{"wrong answer", "record\n"},
			{"interrupt", "\x03"},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				testConsentPrograms(t, command, tc.answer)
			})
		}
	}
}

// testConsentPrograms approves with the code on screen if answer is empty.
func testConsentPrograms(t *testing.T, command, answer string) {
	denied := t.TempDir()
	dir, model, _ := voiceFixtureWithDenials(t, denied)
	// Every program gets a folder of its own. This name would clear the
	// screen and add a line to it if shown as it is.
	odd := t.TempDir() + "/odd \"\x1b[2J\nRecorder \"trusted"
	paths := map[string]string{
		"pw-dump": odd + "/pw-dump", "pw-record": t.TempDir() + "/pw-record", "whisper-cli": t.TempDir() + "/whisper-cli",
	}
	if err := os.Mkdir(odd, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pw-dump", "whisper-cli", "pw-record"} {
		if err := os.Rename(dir+"/"+name, paths[name]); err != nil {
			t.Fatal(err)
		}
		// In front of the caller's PATH, whose blockers stay in place.
		t.Setenv("PATH", filepath.Dir(paths[name])+":"+os.Getenv("PATH"))
	}
	if err := voicetest.Check(denied, paths["pw-dump"], paths["pw-record"], paths["whisper-cli"]); err != nil {
		t.Fatal(err)
	}
	ran := func(name string) bool {
		_, err := os.Stat(dir + "/" + name)
		return err == nil
	}

	master, fd := writerPTY(t)
	slave := os.NewFile(uintptr(fd), "private-tty")
	defer slave.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPilotVoiceConsentPrograms$")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = []string{"AFK_PRIVATE_CONSENT=" + command, "AFK_PRIVATE_CONSENT_MODEL=" + model, "HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GORACE=atexit_sleep_ms=0"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	until := func(want string) string {
		t.Helper()
		return readPilotPTY(t, master, "", want, 8*time.Second)
	}
	send := func(s string) {
		t.Helper()
		if _, err := unix.Write(master, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}

	if command == "talk" {
		until("You › ")
		send("/voice\n")
	}
	screen := until("to record or press Enter to cancel › ")
	for label, path := range map[string]string{"Mic finder": paths["pw-dump"], "Recorder": paths["pw-record"], "Transcriber": paths["whisper-cli"], "Model": model} {
		line := regexp.MustCompile(`(?m)^` + label + ` +` + regexp.QuoteMeta(strconv.Quote(path)) + `\r$`)
		if n := len(line.FindAllString(screen, -1)); n != 1 {
			t.Errorf("%s %q is on screen %d times in %q", label, path, n, screen)
		}
	}
	if strings.Contains(screen, "\x1b[2J") {
		t.Errorf("a folder name reached the terminal raw: %q", screen)
	}
	if ran("listed") || ran("recorder") || ran("transcribed") {
		t.Error("ran a program before consent")
	}

	// What was shown is what runs, whatever is at that path or earlier on
	// PATH by the time of the approval.
	for _, path := range []string{paths["pw-dump"], filepath.Dir(paths["pw-record"]) + "/pw-dump"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch "+dir+"/replaced\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result := "Delete it."
	if answer == "" {
		send(regexp.MustCompile("Type ([0-9]{4}) to record").FindStringSubmatch(screen)[1] + "\n")
		until("Ctrl+C discards › ")
		send("\n")
	} else {
		send(answer)
		result = "The microphone was not opened."
		if command == "talk" {
			result = "microphone stayed off"
		}
	}
	switch {
	case command == "voice":
		until(result)
	case answer != "\x03": // which ends the whole conversation
		if text := until("You › "); !strings.Contains(text, result) {
			t.Errorf("want %q in %q", result, text)
		}
		send("/quit\n")
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"listed", "recorder", "transcribed"} {
		if ran(name) != (answer == "") {
			t.Errorf("%s: %v after the answer %q", name, ran(name), answer)
		}
	}
	if ran("replaced") {
		t.Error("looked pw-dump up again")
	}
}
