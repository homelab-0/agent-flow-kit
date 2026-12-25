package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

func voiceFixture(t testing.TB) (dir, model, wav string) {
	t.Helper()
	return voiceFixtureWithDenials(t, t.TempDir())
}

func voiceFixtureWithDenials(t testing.TB, denied string) (dir, model, wav string) {
	t.Helper()
	dir = t.TempDir()
	model, wav = filepath.Join(dir, "model.bin"), filepath.Join(dir, "in.wav")
	write := func(path, body string, mode os.FileMode) {
		if mode == 0755 {
			body = strings.Replace(body, "#!/bin/sh\n", "#!/bin/sh\n[ \"$(ulimit -c)\" = 0 ] || exit 42\n", 1)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(model, "model", 0o600)
	// One second of a loud synthetic signal behind the encoder's header.
	header := voice.Audio{}.WAV()
	header[40], header[41] = 0x00, 0x7d // 32000 bytes
	write(wav, string(header)+strings.Repeat("a", 32000), 0o600)
	// Stand-ins only. The recorder reads no device. It delivers a second of
	// sound at once and then keeps up with real time, as a live microphone does.
	write(dir+"/pw-record", "#!/bin/sh\necho $$ > "+dir+"/recorder\nhead -c 32000 /dev/zero | tr '\\0' a\nwhile :; do head -c 3200 /dev/zero | tr '\\0' a; sleep .1; done\n", 0o755)
	write(dir+"/whisper-cli", "#!/bin/sh\n[ -f \"$2\" ] && [ \"$(cat \"$2\")\" = model ] || exit 43\ntouch "+dir+"/transcribed\nprintf ' Delete it.\\033[2J\\n yes\\n'\n", 0o755)
	write(dir+"/pw-dump", `#!/bin/sh
touch `+dir+`/listed
echo '[{"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"headset","media.class":"Audio/Source"}}},
 {"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[{"subject":0,"key":"default.audio.source","value":{"name":"headset"}}]}]'
`, 0o755)
	// The system's own sound programs stay out of reach.
	if err := voicetest.Deny(denied); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if calls := voicetest.Denied(denied); len(calls) > 0 {
			t.Error("ran without a stand-in", calls)
		}
	})
	t.Setenv("PATH", dir+":"+denied+":"+os.Getenv("PATH"))
	// Nothing may run before every name is known to lead here.
	if err := voicetest.Check(denied, dir+"/pw-record", dir+"/pw-dump", dir+"/whisper-cli"); err != nil {
		t.Fatal(err)
	}
	return dir, model, wav
}

func TestPilotVoiceKeepsCallerBlockers(t *testing.T) {
	outer := t.TempDir()
	for _, name := range []string{"afk-test-blocker", "pw-record", "pw-cli"} {
		if err := os.WriteFile(filepath.Join(outer, name), []byte("#!/bin/sh\nexit 97\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", outer+":"+os.Getenv("PATH"))
	denied := t.TempDir()
	dir, _, _ := voiceFixtureWithDenials(t, denied)
	// Resolve names only. The fixture and its own denials still take priority.
	if path, err := exec.LookPath("afk-test-blocker"); err != nil || filepath.Dir(path) != outer {
		t.Fatal("lost the caller's blocker", path, err)
	}
	if path, err := exec.LookPath("pw-record"); err != nil || filepath.Dir(path) != dir {
		t.Fatal("lost the recorder stand-in", path, err)
	}
	if path, err := exec.LookPath("pw-cli"); err != nil || filepath.Dir(path) != denied {
		t.Fatal("lost the fixture's blocker", path, err)
	}
}

// refusal is a test that expects the fixture to stop it. It can also take the
// execute bits off a program just before the fixture sets PATH, which is how
// a noexec mount looks to a search.
type refusal struct {
	testing.TB
	unusable string // a name pattern
	reason   string
}

func (r *refusal) Fatal(args ...any) {
	r.reason = fmt.Sprint(args...)
	runtime.Goexit()
}

func (r *refusal) Setenv(key, value string) {
	r.Helper()
	for i, dir := range filepath.SplitList(value) {
		if key != "PATH" || i == 2 {
			break // only the two folders of the fixture
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // half of a folder name with a colon
		}
		for _, e := range entries {
			if ok, _ := filepath.Match(r.unusable, e.Name()); ok {
				if err := os.Chmod(filepath.Join(dir, e.Name()), 0o600); err != nil {
					r.TB.Error(err)
				}
			}
		}
	}
	r.TB.Setenv(key, value)
}

// Names are only looked up here. The folder that plays the computer's own
// programs holds ones that refuse.
func TestPilotVoiceFixtureRefuses(t *testing.T) {
	host := t.TempDir()
	if err := voicetest.Deny(host); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(host+"/whisper-cli", []byte("#!/bin/sh\nexit 97\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", host+":"+os.Getenv("PATH"))
	base := t.TempDir()
	for _, tc := range []struct{ name, folder, unusable, fallsTo string }{
		{name: "usable", folder: "it's a [folder]"},
		{name: "colon", folder: "a:b", fallsTo: "whisper-cli"},
		{name: "noexec", folder: "plain", unusable: "*", fallsTo: "whisper-cli"},
		{name: "transcriber", folder: "plain", unusable: "whisper-cli", fallsTo: "whisper-cli"},
		{name: "reader", folder: "plain", unusable: "espeak-ng", fallsTo: "espeak-ng"},
		{name: "graph", folder: "plain", unusable: "pw-dump", fallsTo: "pw-dump"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := filepath.Join(base, tc.folder)
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GOTMPDIR", folder)
			trial, returned := &refusal{TB: t, unusable: tc.unusable}, false
			done := make(chan struct{})
			go func() {
				defer close(done)
				voiceFixture(trial)
				returned = true
			}()
			<-done
			if returned != (tc.fallsTo == "") || returned != (trial.reason == "") {
				t.Fatalf("fixture returned: %v, reason %q", returned, trial.reason)
			}
			if tc.fallsTo == "" {
				return
			}
			// Without the refusal the test would have reached this one.
			if path, err := exec.LookPath(tc.fallsTo); err != nil || path != host+"/"+tc.fallsTo {
				t.Error("not a fall through", path, err)
			}
			if !strings.Contains(trial.reason, "not the stand-in") {
				t.Error("stopped for another reason:", trial.reason)
			}
		})
	}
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
	if _, err := os.Stat(dir + "/listed"); err == nil {
		t.Error("file input looked for microphones")
	}
	closed, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	if got := pilotCmd([]string{"voice", "--model", model, "--wav", wav}, closed, &errs); got != 1 || !strings.Contains(errs.String(), "could not write") {
		t.Error("lost transcript reported as success", got, errs.String())
	}
	fifo := dir + "/fifo"
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	_, slave := writerPTY(t)
	defer unix.Close(slave)
	pty := "/proc/self/fd/" + strconv.Itoa(slave)
	watch, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(watch)
	for _, name := range []string{fifo, pty} {
		if _, err := unix.InotifyAddWatch(watch, name, unix.IN_OPEN); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"--wav", pty},
		{"--wav", model}, {"--wav", fifo}, {"--wav", dir}, {"--wav", dir + "/none"}, {"--wav", wav, "--whisper", dir + "/none"},
	} {
		out.Reset()
		errs.Reset()
		got := pilotCmd(append([]string{"voice", "--model", model}, args...), &out, &errs)
		if got != 1 || out.Len() > 0 || !strings.Contains(errs.String(), voiceFallback) {
			t.Error(args, got, out.String(), errs.String())
		}
	}
	if _, err := unix.Read(watch, make([]byte, 4096)); err != unix.EAGAIN {
		t.Fatalf("unexpected open of a FIFO or terminal: %v", err)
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
			if state := os.Getenv("AFK_PRIVATE_VOICE_STATE"); state != "" {
				t.Setenv("AFK_STATE_DIR", state)
			}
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
		fails                       bool
	}{
		{name: "finish", consent: "code", finish: "\n", want: "  Delete it.[2J yes\r\n", recorded: true, transcribed: true},
		{name: "swap", consent: "code", finish: "\n", want: "  Delete it.[2J yes\r\n", recorded: true, transcribed: true},
		{name: "limit", consent: "code", want: "  Delete it.[2J yes\r\n", recorded: true, transcribed: true},
		{name: "decline", consent: "\n", want: "The microphone was not opened."},
		{name: "prompt", consent: "\n", want: "The microphone was not opened."},
		{name: "auto", consent: "\n", want: "The microphone was not opened."},
		{name: "no-signals", want: "The microphone was not opened."},
		{name: "remapped-interrupt", want: "The microphone was not opened."},
		{name: "remapped-suspend", want: "The microphone was not opened."},
		{name: "wrong answer", consent: "record\n", want: "The microphone was not opened."},
		{name: "interrupt consent", consent: "\x03", want: "The microphone was not opened."},
		{name: "interrupt", consent: "code", finish: "\x03", want: "The recording was discarded.", recorded: true},
		{name: "suspend", consent: "code", finish: "\x1a", want: "The recording was discarded.", recorded: true},
		{name: "other input", consent: "code", finish: "stop\n", want: "The recording was discarded.", recorded: true},
		{name: "speaker default", consent: "code", want: "no default microphone", fails: true},
		{name: "unplugged", consent: "code", want: "stopped early", recorded: true, fails: true},
		{name: "stalled", consent: "code", want: "the microphone stopped delivering audio. Check that it is still connected.", recorded: true, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, model, _ := voiceFixture(t)
			if tc.name == "swap" {
				original := t.TempDir()
				for _, name := range []string{"pw-record", "pw-dump", "whisper-cli", "model.bin"} {
					if err := os.Rename(dir+"/"+name, original+"/"+name); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(original+"/"+name, dir+"/"+name); err != nil {
						t.Fatal(err)
					}
				}
			}
			replace := func(name string) {
				t.Helper()
				if err := os.Remove(dir + "/" + name); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/usr/bin/false", dir+"/"+name); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "limit" {
				// More than 30 seconds of samples at once. Nobody presses Enter.
				body := "#!/bin/sh\necho $$ > " + dir + "/recorder\nexec tr '\\0' a </dev/zero\n"
				if err := os.WriteFile(dir+"/pw-record", []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "unplugged" {
				body := "#!/bin/sh\necho $$ > " + dir + "/recorder\nhead -c 32000 /dev/zero | tr '\\0' a\nexit 1\n"
				if err := os.WriteFile(dir+"/pw-record", []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "stalled" {
				// It keeps running but goes quiet. Nobody presses Enter.
				body := "#!/bin/sh\necho $$ > " + dir + "/recorder\nhead -c 32000 /dev/zero | tr '\\0' a\nexec sleep 60\n"
				if err := os.WriteFile(dir+"/pw-record", []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "speaker default" {
				dump, err := os.ReadFile(dir + "/pw-dump")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dir+"/pw-dump", bytes.Replace(dump, []byte("Audio/Source"), []byte("Audio/Sink"), 1), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			master, fd := writerPTY(t)
			slave := os.NewFile(uintptr(fd), "private-tty")
			defer slave.Close()
			unsupported := tc.consent == ""
			if unsupported {
				attr, err := unix.IoctlGetTermios(fd, unix.TCGETS)
				if err != nil {
					t.Fatal(err)
				}
				switch tc.name {
				case "no-signals":
					attr.Lflag &^= unix.ISIG
				case "remapped-interrupt":
					attr.Cc[unix.VINTR] = 0
				case "remapped-suspend":
					attr.Cc[unix.VSUSP] = 0
				}
				if err := unix.IoctlSetTermios(fd, unix.TCSETS, attr); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPilotVoiceSession$")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			cmd.Env = []string{"AFK_PRIVATE_VOICE_MODEL=" + model, "PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GORACE=atexit_sleep_ms=0"}
			if tc.name == "prompt" || tc.name == "auto" {
				cmd.Env = append(cmd.Env, "AFK_PRIVATE_VOICE_PROMPT=1")
			}
			if tc.name == "auto" {
				state := t.TempDir()
				t.Setenv("AFK_STATE_DIR", state)
				writeVoiceScores(t, dir, model)
				cmd.Env = append(cmd.Env, "AFK_PRIVATE_VOICE_STATE="+state)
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
			if tc.name == "auto" {
				until("or press Enter to cancel › ")
				send("auto\n")
				until("Auto · ")
			}
			if unsupported {
				until("Pilot needs a terminal")
			} else {
				until("to record or press Enter to cancel › ")
			}
			if _, err := os.Stat(dir + "/recorder"); err == nil || strings.Contains(text, "MICROPHONE ON") {
				t.Fatal("microphone opened before consent")
			}
			if _, err := os.Stat(dir + "/listed"); err == nil {
				t.Fatal("looked for microphones before consent")
			}
			if tc.consent == "code" {
				if tc.name == "swap" {
					replace("pw-record")
					replace("pw-dump")
				}
				_, code, _ := strings.Cut(text, "Type ")
				send(code[:4] + "\n")
				if tc.finish != "" {
					until(speak)
					if tc.name == "swap" {
						replace("whisper-cli")
						if err := os.Remove(model); err != nil {
							t.Fatal(err)
						}
						if err := unix.Mkfifo(model, 0o600); err != nil {
							t.Fatal(err)
						}
					}
					send(tc.finish)
				}
				until("○ Microphone off")
				if !strings.Contains(text, "● MICROPHONE ON") {
					t.Error("no recording signal", text)
				}
			} else if !unsupported {
				send(tc.consent)
			}
			until(tc.want)
			if err := cmd.Wait(); (err != nil) != tc.fails {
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
			if strings.Contains(text, "Delete it.") != tc.transcribed {
				t.Error("transcript shown:", !tc.transcribed, text)
			}
			// Only the fixture's own files may remain.
			left, _ := os.ReadDir(dir)
			for _, f := range left {
				if !strings.Contains(" model.bin in.wav pw-record pw-dump whisper-cli listed recorder transcribed ", " "+f.Name()+" ") {
					t.Error("left behind", f.Name())
				}
			}
		})
	}
}
