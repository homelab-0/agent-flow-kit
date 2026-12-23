package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

func voiceFixture(t *testing.T) (dir, model, wav string) {
	t.Helper()
	dir = t.TempDir()
	model, wav = filepath.Join(dir, "model.bin"), filepath.Join(dir, "in.wav")
	write := func(path, body string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(model, "model", 0o600)
	// One second of a loud synthetic signal behind the encoder's header.
	header := voice.Audio{}.WAV()
	header[40], header[41] = 0x00, 0x7d // 32000 bytes
	write(wav, string(header)+strings.Repeat("a", 32000), 0o600)
	// Stand-ins only. The recorder reads no device.
	write(dir+"/pw-record", "#!/bin/sh\necho $$ > "+dir+"/recorder\nhead -c 32000 /dev/zero | tr '\\0' a\nexec sleep 60\n", 0o755)
	write(dir+"/whisper-cli", "#!/bin/sh\ntouch "+dir+"/transcribed\nprintf ' Delete it.\\033[2J\\n yes\\n'\n", 0o755)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return dir, model, wav
}

func TestPilotVoiceFile(t *testing.T) {
	dir, model, wav := voiceFixture(t)
	var out, errs bytes.Buffer
	if got := pilotCmd([]string{"voice", "--model", model, "--wav", wav}, &out, &errs); got != 0 || out.String() != "Delete it.[2J yes\n" {
		t.Fatal(got, out.String(), errs.String())
	}
	if _, err := os.Stat(dir + "/recorder"); err == nil {
		t.Error("file input opened the recorder")
	}
	fifo := dir + "/fifo"
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--wav", model}, {"--wav", fifo}, {"--wav", dir}, {"--wav", dir + "/none"}, {"--wav", wav, "--whisper", dir + "/none"},
	} {
		out.Reset()
		errs.Reset()
		got := pilotCmd(append([]string{"voice", "--model", model}, args...), &out, &errs)
		if got != 1 || out.Len() > 0 || !strings.Contains(errs.String(), voiceFallback) {
			t.Error(args, got, out.String(), errs.String())
		}
	}
}

func TestPilotVoiceNeedsTerminal(t *testing.T) {
	dir, model, _ := voiceFixture(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestPilotVoiceSession$")
	cmd.Env = []string{"AFK_PRIVATE_VOICE_MODEL=" + model, "PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	cmd.Stdin = strings.NewReader("\n\n")
	text, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(text), "interactive terminal") {
		t.Error(err, string(text))
	}
	if _, err := os.Stat(dir + "/recorder"); err == nil {
		t.Error("recorded without a terminal")
	}
}

func TestPilotVoiceSession(t *testing.T) {
	if model := os.Getenv("AFK_PRIVATE_VOICE_MODEL"); model != "" {
		args := []string{"voice", "--model", model}
		if os.Getenv("AFK_PRIVATE_VOICE_PROMPT") == "1" {
			// TestMain resets HOME, so point it back at the fixture.
			t.Setenv("HOME", filepath.Dir(model))
			args = []string{"voice"}
		}
		if pilotCmd(args, os.Stdout, os.Stderr) != 0 {
			t.Fail()
		}
		return
	}
	const speak = "RECORDING · speak now. Enter finishes, Ctrl+C discards › "
	for _, tc := range []struct {
		name, consent, finish, want string
		recorded, transcribed       bool
	}{
		{name: "finish", consent: "code", finish: "\n", want: "  Delete it.[2J yes\r\n", recorded: true, transcribed: true},
		{name: "limit", consent: "code", want: "  Delete it.[2J yes\r\n", recorded: true, transcribed: true},
		{name: "decline", consent: "\n", want: "The microphone was not opened."},
		{name: "prompt", consent: "\n", want: "The microphone was not opened."},
		{name: "wrong answer", consent: "record\n", want: "The microphone was not opened."},
		{name: "interrupt consent", consent: "\x03", want: "The microphone was not opened."},
		{name: "interrupt", consent: "code", finish: "\x03", want: "The recording was discarded.", recorded: true},
		{name: "suspend", consent: "code", finish: "\x1a", want: "The recording was discarded.", recorded: true},
		{name: "other input", consent: "code", finish: "stop\n", want: "The recording was discarded.", recorded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, model, _ := voiceFixture(t)
			if tc.name == "limit" {
				// More than 30 seconds of samples at once. Nobody presses Enter.
				body := "#!/bin/sh\necho $$ > " + dir + "/recorder\nexec tr '\\0' a </dev/zero\n"
				if err := os.WriteFile(dir+"/pw-record", []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			master, fd := writerPTY(t)
			slave := os.NewFile(uintptr(fd), "private-tty")
			defer slave.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPilotVoiceSession$")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			cmd.Env = []string{"AFK_PRIVATE_VOICE_MODEL=" + model, "PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GORACE=atexit_sleep_ms=0"}
			if tc.name == "prompt" {
				cmd.Env = append(cmd.Env, "AFK_PRIVATE_VOICE_PROMPT=1")
			}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = cmd.Wait()
			}()
			var text string
			until := func(want string) {
				t.Helper()
				text = readPilotPTY(t, master, text, want, 8*time.Second)
				time.Sleep(30 * time.Millisecond) // let the post-prompt flush end
			}
			send := func(s string) {
				if _, err := unix.Write(master, []byte(s)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "prompt" {
				until("or press Enter to cancel › ")
				send("~/model.bin\n")
			}
			until("to record or press Enter to cancel › ")
			if _, err := os.Stat(dir + "/recorder"); err == nil || strings.Contains(text, "MICROPHONE ON") {
				t.Fatal("microphone opened before consent")
			}
			if tc.consent == "code" {
				_, code, _ := strings.Cut(text, "Type ")
				send(code[:4] + "\n")
				if tc.finish != "" {
					until(speak)
					send(tc.finish)
				}
				until("○ Microphone off")
				if !strings.Contains(text, "● MICROPHONE ON") {
					t.Error("no recording signal", text)
				}
			} else {
				send(tc.consent)
			}
			until(tc.want)
			if err := cmd.Wait(); err != nil {
				t.Error(err, text)
			}
			if strings.Contains(text, "\x1b[2J") {
				t.Error("transcript reached the terminal raw")
			}
			pid, err := os.ReadFile(dir + "/recorder")
			if (err == nil) != tc.recorded {
				t.Error("recorder ran:", err == nil)
			}
			if tc.recorded {
				if _, err := os.Stat("/proc/" + strings.TrimSpace(string(pid))); err == nil || !strings.Contains(text, "○ Microphone off") {
					t.Error("recorder left running", text)
				}
			}
			if _, err := os.Stat(dir + "/transcribed"); (err == nil) != tc.transcribed {
				t.Error("transcriber ran:", err == nil)
			}
			// Only the fixture's own files may remain.
			left, _ := os.ReadDir(dir)
			for _, f := range left {
				if !strings.Contains(" model.bin in.wav pw-record whisper-cli recorder transcribed ", " "+f.Name()+" ") {
					t.Error("left behind", f.Name())
				}
			}
		})
	}
}
