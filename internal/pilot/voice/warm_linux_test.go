package voice

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWarmWhisper(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	w, err := NewWhisper(script(t, dir, "whisper-cli", `
case "$*" in *"--file - "*) ;; *) echo cold; exit ;; esac
echo $$ >> `+log+`
n=$(wc -c)
[ "$n" -gt 0 ] && echo "bytes $n"
[ "$n" -gt 64044 ] && sleep 60
exit 0
`), model(t, dir), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tr, stop := w.warm()
	defer stop()
	lines := func() int { b, _ := os.ReadFile(log); return bytes.Count(b, []byte("\n")) }
	for deadline := time.Now().Add(5 * time.Second); lines() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not started ahead of time")
		}
	}
	if text, err := tr.Transcribe(t.Context(), tone(2*time.Second)); err != nil || strings.TrimSpace(text) != "bytes 64044" {
		t.Fatal(text, err)
	}
	// The short window would cut this off.
	if text, err := tr.Transcribe(t.Context(), tone(15*time.Second)); err != nil || strings.TrimSpace(text) != "cold" {
		t.Fatal(text, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := tr.Transcribe(ctx, tone(3*time.Second)); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 900*time.Millisecond {
		t.Fatal(err, time.Since(start))
	}
	stop()
	gone(t, log)
}

func TestWarmWhisperFallback(t *testing.T) {
	for _, reply := range []string{"exit 1", "exit 0", "cat >/dev/null; exit 0"} {
		dir := t.TempDir()
		w, err := NewWhisper(script(t, dir, "whisper-cli", `case "$*" in *"--file - "*) `+reply+` ;; esac; echo cold`), model(t, dir), "en")
		if err != nil {
			t.Fatal(err)
		}
		tr, stop := w.warm()
		for range 2 {
			if text, err := tr.Transcribe(t.Context(), tone(300*time.Millisecond)); err != nil || strings.TrimSpace(text) != "cold" {
				t.Error(reply, text, err)
			}
		}
		stop()
		w.Close()
	}
}

// The helper runs the program and model that were checked, whatever has
// those names by the time it starts, and does not see AFK's environment.
func TestWarmWhisperPinned(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "secret")
	m := model(t, dir)
	path := script(t, dir, "whisper-cli", `d=`+dir+`
n=$(wc -c)
[ "$n" -gt 0 ] || exit 0
printf '%s\n' "$@" > $d/args; env > $d/env; pwd > $d/pwd; cat "$2" > $d/model
echo checked`)
	w, err := NewWhisper(path, m, "en")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for from, to := range map[string]string{script(t, dir, "other-cli", "echo replaced"): path, script(t, dir, "other-model", ""): m} {
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	tr, stop := w.warm()
	defer stop()
	if text, err := Transcribe(t.Context(), tr, tone(200*time.Millisecond)); err != nil || text != "checked" {
		t.Fatal(text, err)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	want := strings.Join([]string{"--model", "/proc/self/fd/3", "--file", "-", "--language", "en", "--no-gpu", "--no-timestamps", "--no-prints", "--output-txt", "--audio-ctx", "768", ""}, "\n")
	if !strings.HasPrefix(read("args"), want) || read("env") == "" || strings.Contains(read("env"), "secret") || read("pwd") != "/\n" || read("model") != "model" {
		t.Error(read("args"), read("env"), read("pwd"), read("model"))
	}
}

// warmed starts a stand-in that behaves differently for each window. Inside
// short, $n counts the bytes received and helpers without a clip have left.
// Inside full, the clip is descriptor 3. Both can use files in $dir.
func warmed(t *testing.T, short, full string) (tr Transcriber, dir string) {
	t.Helper()
	dir = t.TempDir()
	w, err := NewWhisper(script(t, dir, "whisper-cli", `
dir='`+dir+`'
case "$*" in *"--file - "*"--audio-ctx 768 "*)
	echo $$ >> $dir/pids
	n=$(wc -c)
	[ "$n" -gt 0 ] || exit 0
	`+short+`
	exit ;;
esac
echo $$ >> $dir/pids
n=$(wc -c < /proc/self/fd/3)
`+full), model(t, dir), "en")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	tr, stop := w.warm()
	t.Cleanup(func() {
		stop()
		gone(t, dir+"/pids")
	})
	return tr, dir
}

// The short window repeated or dropped phrases from 9 seconds on.
func TestWarmWindowBoundary(t *testing.T) {
	const limit = 8 * bytesPerSec
	tr, _ := warmed(t, `[ "$n" -gt 288000 ] && echo "Open it. Open it." || echo "short $n"`, `echo "full $n"`)
	for _, tc := range []struct {
		bytes int
		want  string
	}{
		{limit - 2, "short 256042"},
		{limit, "short 256044"},
		{limit + 2, "full 256046"},
		{2 * bytesPerSec, "short 64044"}, // still warm after a long clip
		{9 * bytesPerSec, "full 288044"},
		{14 * bytesPerSec, "full 448044"},
		{14*bytesPerSec + 2, "full 448046"},
		{2 * bytesPerSec, "short 64044"},
	} {
		if text, err := Transcribe(t.Context(), tr, Audio{pcm: tone(15 * time.Second).pcm[:tc.bytes]}); err != nil || text != tc.want {
			t.Errorf("%d bytes: got %q %v, want %q", tc.bytes, text, err, tc.want)
		}
	}
}

// People do repeat themselves, so neither window's text is edited.
func TestWarmKeepsRepeatedWords(t *testing.T) {
	tr, _ := warmed(t, `echo "Stop. Stop."`, `echo "Go back. Go back."`)
	for d, want := range map[time.Duration]string{time.Second: "Stop. Stop.", 12 * time.Second: "Go back. Go back."} {
		if text, err := Transcribe(t.Context(), tr, tone(d)); err != nil || text != want {
			t.Errorf("%v: %q %v", d, text, err)
		}
	}
}

// A long clip the full window cannot read is an error. It is not retried in
// the short window, whose text could be wrong without anyone noticing.
func TestWarmLongClipFailure(t *testing.T) {
	for reply, want := range map[string]string{
		"exit 3":                               "exit status 3",
		"echo 'error: failed to read' >&2":     "could not read",
		"head -c 70000 /dev/zero | tr '\\0' a": "too much text",
		"exit 0":                               ErrNoSpeech.Error(),
	} {
		tr, dir := warmed(t, `echo "$n" >> $dir/short; echo "short $n"`, reply)
		if text, err := Transcribe(t.Context(), tr, tone(12*time.Second)); text != "" || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q %v", reply, text, err)
		}
		if got, err := os.ReadFile(dir + "/short"); err == nil {
			t.Errorf("%s: short window was given %s", reply, got)
		}
		if text, err := Transcribe(t.Context(), tr, tone(2*time.Second)); err != nil || text != "short 64044" {
			t.Errorf("%s: next short clip: %q %v", reply, text, err)
		}
	}
}

func TestWarmLongClipCancel(t *testing.T) {
	tr, dir := warmed(t, `echo "short $n"`, `echo early; echo $$ > $dir/full; sleep 60`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if b, _ := os.ReadFile(dir + "/full"); len(b) > 0 {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	start := time.Now()
	if text, err := Transcribe(ctx, tr, tone(12*time.Second)); text != "" || !errors.Is(err, context.Canceled) || time.Since(start) > 10*time.Second {
		t.Fatal(text, err, time.Since(start))
	}
	gone(t, dir+"/full")
	if text, err := Transcribe(t.Context(), tr, tone(2*time.Second)); err != nil || text != "short 64044" {
		t.Fatal(text, err)
	}
}
