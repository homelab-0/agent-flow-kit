package voice

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

// script writes a stand-in program. It never touches audio devices.
func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSpeakerLimitsOriginalBytes(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "received")
	script(t, dir, "espeak-ng", "[ \"$*\" = --stdin ] || exit 9\n/bin/cat > \""+dest+"\"")
	t.Setenv("PATH", dir)
	s, err := FindSpeaker()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Read(t.Context(), "a"+strings.Repeat(" ", 4095)+"b"); err == nil {
		t.Fatal("accepted oversized answer")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("started reader")
	}
	if err := s.Read(t.Context(), "a"+strings.Repeat(" ", 4094)+"b"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "a b" {
		t.Fatal(string(got), err)
	}
}

func gone(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(string(data)) {
		pid, _ := strconv.Atoi(field)
		if pid < 2 {
			t.Fatal("bad pid", field)
		}
		deadline := time.Now().Add(3 * time.Second)
		for alive(pid) {
			if time.Now().After(deadline) {
				t.Fatal("still running", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// A killed grandchild can stay a zombie until init reaps it.
func alive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(stat), ") ")
	return !strings.HasPrefix(after, "Z")
}

const loud = "head -c 32000 /dev/zero | tr '\\0' a\n"

// stubRecorder finds the stand-in at path as AFK would. Its default microphone
// is headset, unless the test wrote a pw-dump of its own beside it.
func stubRecorder(t *testing.T, path string, limit time.Duration) Recorder {
	t.Helper()
	dir := filepath.Dir(path)
	if !exists(dir + "/pw-dump") {
		stubGraph(t, dir, "headset")
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := voicetest.Check(deniedDir, path, dir+"/pw-dump"); err != nil {
		t.Fatal(err)
	}
	r, err := FindRecorder()
	if err != nil || r.Path != path {
		t.Fatal(r.Path, err)
	}
	r.limit = limit
	t.Cleanup(r.Close)
	return r
}

func TestRecord(t *testing.T) {
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	t.Setenv("ANTHROPIC_API_KEY", "secret")
	t.Setenv("PIPEWIRE_NODE", "laptop")
	// A child process shows that the whole group goes away.
	wait := "sleep 60 & echo $$ $! > " + pids + "\n"
	for _, tc := range []struct {
		name, body    string
		limit         time.Duration
		finish, abort bool
		bytes         int
		err           string
	}{
		{name: "finish flushes", body: "trap 'printf tail; exit 1' INT\n" + wait + loud + "wait\n", finish: true, bytes: 32004},
		{name: "finish ignored", body: "trap '' INT\n" + wait + loud + "while :; do sleep 1; done\n", finish: true, bytes: 32000},
		{name: "cancel", body: wait + loud + "wait\n", abort: true, err: context.Canceled.Error()},
		{name: "time limit", body: wait + loud + "wait\n", limit: 1200 * time.Millisecond, bytes: 32000},
		{name: "size limit", body: wait + "tr '\\0' a </dev/zero\n", limit: time.Second, bytes: 32000},
		{name: "early exit", body: wait + loud + "exit 0\n", err: "stopped early (exit status 0)"},
		{name: "failure", body: wait + "echo private >&2; exit 7\n", err: "stopped early (exit status 7)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.limit == 0 {
				tc.limit = 20 * time.Second
			}
			body := "env > " + dir + "/env; echo \"$*\" > " + dir + "/args\n" + tc.body
			r := stubRecorder(t, script(t, dir, "pw-record", body), tc.limit)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finish := make(chan struct{})
			began := time.Now()
			a, err := r.Record(ctx, finish, func() {
				// Let the whole second arrive before ending it.
				time.AfterFunc(300*time.Millisecond, func() {
					if tc.finish {
						close(finish)
					} else if tc.abort {
						cancel()
					}
				})
			})
			if time.Since(began) > 10*time.Second {
				t.Error("slow stop")
			}
			if len(a.pcm) != tc.bytes || (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Error(len(a.pcm), err)
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Error("leaked program output", err)
			}
			gone(t, pids)
			env, _ := os.ReadFile(dir + "/env")
			args, _ := os.ReadFile(dir + "/args")
			if bytes.Contains(env, []byte("secret")) || bytes.Contains(env, []byte("PIPEWIRE_NODE")) ||
				string(args) != "--raw --rate 16000 --channels 1 --format s16 --target headset --properties "+pinned+" -\n" {
				t.Errorf("%s%s", env, args)
			}
		})
	}
}

func TestRecordNoAudio(t *testing.T) {
	dir := t.TempDir()
	// A late first sample must not extend the recording window.
	r := stubRecorder(t, script(t, dir, "pw-record", "echo $$ > "+dir+"/pids; sleep 2; printf late; exec sleep 60\n"), time.Second)
	_, err := r.Record(t.Context(), nil, func() { t.Error("started without audio") })
	if !errors.Is(err, errNoAudio) {
		t.Error(err)
	}
	gone(t, dir+"/pids")
}

func model(t *testing.T, dir string) string {
	t.Helper()
	// A shell would run this name.
	path := filepath.Join(dir, "m $(touch PWNED); `touch PWNED`.bin")
	if err := os.WriteFile(path, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWhisperPreservesParentAfterSymlink(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll("trusted/nested", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("trusted/nested", "link"); err != nil {
		t.Fatal(err)
	}
	script(t, ".", "whisper", "echo wrong-executable")
	script(t, "trusted", "whisper", `cat "$2"`)
	for _, name := range []string{"model", "trusted/model"} {
		if err := os.WriteFile(name, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	system := os.Getenv("PATH")
	t.Setenv("PATH", dir+"/link/..:"+system)
	for _, prefix := range []string{"link/../", dir + "/link/../", ""} {
		w, err := NewWhisper(prefix+"whisper", "link/../model", "en")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Close)
		if got, err := Transcribe(t.Context(), w, tone(time.Second)); err != nil || got != "trusted/model" {
			t.Errorf("wrong executable or model: %q, %v", got, err)
		}
	}
	t.Setenv("PATH", ".:"+system)
	if _, err := NewWhisper("whisper", "model", "en"); err == nil {
		t.Fatal("accepted implicit relative helper")
	}
}

func TestWhisper(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "secret")
	m := model(t, dir)
	path := script(t, dir, "whisper-cli", `d=`+dir+`
printf '%s\n' "$@" > $d/args; env > $d/env; pwd > $d/pwd; cat "$4" > $d/audio; readlink "$4" > $d/link
echo ' Hello there.'`)
	w, err := NewWhisper(path, m, "en")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	a := tone(200 * time.Millisecond)
	got, err := Transcribe(t.Context(), w, a)
	if err != nil || got != "Hello there." {
		t.Fatal(got, err)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	want := strings.Join([]string{"--model", "/proc/self/fd/4", "--file", "/proc/self/fd/3", "--language", "en", "--no-gpu", "--no-timestamps", "--no-prints", ""}, "\n")
	if read("args") != want || strings.Contains(read("env"), "secret") || read("pwd") != "/\n" || !strings.HasPrefix(read("link"), "/memfd:") {
		t.Error(read("args"), read("env"), read("pwd"), read("link"))
	}
	heard, err := ReadWAV(strings.NewReader(read("audio")))
	if err != nil || heard.Duration() != 1100*time.Millisecond || !bytes.HasPrefix(heard.pcm, a.pcm) || len(a.pcm) != 6400 {
		t.Error(heard.Duration(), err)
	}
	if _, err := os.Lstat(dir + "/PWNED"); !os.IsNotExist(err) {
		t.Error("a shell ran the model name", err)
	}
}

func TestWhisperFailures(t *testing.T) {
	dir := t.TempDir()
	m := model(t, dir)
	for name, tc := range map[string]struct{ body, want string }{
		"exit":       {"echo partial; echo private >&2; exit 3", "exit status 3"},
		"unread":     {"echo 'error: failed to read private' >&2", "could not read"},
		"whitespace": {"echo 'error: failed to read private' >&2; echo '   '", "could not read"},
		"silence":    {"echo noise >&2", ErrNoSpeech.Error()},
		"flood":      {"yes private", "too much text"},
		"invalid":    {`printf 'a\377'`, "invalid text"},
		"background": {"sleep 60 & echo $! > " + dir + "/pids; echo fine", ""},
	} {
		w, err := NewWhisper(script(t, dir, "whisper-"+name, tc.body), m, "en")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Close)
		got, err := Transcribe(t.Context(), w, tone(time.Second))
		if tc.want == "" {
			if err != nil || got != "fine" {
				t.Error(name, got, err)
			}
			gone(t, dir+"/pids")
		} else if err == nil || got != "" || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Error(name, got, err)
		}
	}
}

func TestWhisperCancel(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWhisper(script(t, dir, "whisper-cli", "sleep 60 & echo $$ $! > "+dir+"/pids; echo early; wait"), model(t, dir), "en")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer w.Close()
	time.AfterFunc(400*time.Millisecond, cancel)
	if got, err := Transcribe(ctx, w, tone(time.Second)); got != "" || !errors.Is(err, context.Canceled) {
		t.Error(got, err)
	}
	gone(t, dir+"/pids")
}

func TestUnavailable(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if _, err := FindRecorder(); err == nil {
		t.Error("found a recorder")
	}
	script(t, dir, "pw-record", "exit 1")
	if _, err := FindRecorder(); err == nil || !strings.Contains(err.Error(), "pw-dump not found") {
		t.Error("recorder without a device list", err)
	}
	m := model(t, dir)
	if _, err := NewWhisper("", m, "en"); err == nil {
		t.Error("found whisper-cli")
	}
	path := script(t, dir, "whisper-cli", "exit 1")
	if w, err := NewWhisper("", m, "auto"); err != nil || w.Path != path {
		t.Error(w, err)
	} else {
		w.Close()
	}
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", dir, fifo, filepath.Join(dir, "missing")} {
		if _, err := NewWhisper("", bad, "en"); err == nil {
			t.Error("accepted model", bad)
		}
	}
	if err := os.Chmod(m, 0); err != nil {
		t.Fatal(err)
	}
	if err := unix.Access(m, unix.R_OK); err == unix.EACCES {
		if _, err := NewWhisper("", m, "en"); err == nil {
			t.Error("accepted unreadable model")
		}
	}
	for _, bad := range []string{"", "--help", "en us", "EN"} {
		if _, err := NewWhisper("", m, bad); err == nil {
			t.Error("accepted language", bad)
		}
	}
}

// A hard-killed AFK must not leave the microphone open.
func TestRecorderDiesWithParent(t *testing.T) {
	if dir := os.Getenv("AFK_TEST_VOICE_PARENT"); dir != "" {
		_, _ = stubRecorder(t, dir+"/pw-record", time.Minute).Record(context.Background(), nil, func() {})
		os.Exit(0)
	}
	dir := t.TempDir()
	stubGraph(t, dir, "headset")
	script(t, dir, "pw-record", "echo $$ > "+dir+"/tmp; mv "+dir+"/tmp "+dir+"/pids; echo aa; exec sleep 60\n")
	cmd := exec.Command(os.Args[0], "-test.run=^TestRecorderDiesWithParent$")
	cmd.Env = append(os.Environ(), "AFK_TEST_VOICE_PARENT="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for range 500 {
		if _, err := os.Stat(dir + "/pids"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	gone(t, dir+"/pids")
	// The helper had refusing programs of its own, and called none.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var denied []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "afk-test-denied-") {
			denied = append(denied, filepath.Join(dir, e.Name()))
		}
	}
	if len(denied) != 1 {
		t.Fatal("the helper's sound programs were not denied:", denied)
	}
	if _, err := os.Stat(denied[0] + "/pw-record"); err != nil {
		t.Fatal(err)
	}
	if calls := voicetest.Denied(denied[0]); len(calls) > 0 {
		t.Error("the helper ran", calls)
	}
}
