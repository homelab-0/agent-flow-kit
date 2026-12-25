package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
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
// Inside full, the clip is descriptor 3. Both can use files in $dir. Helpers
// run the file idle, if there is one, before they list themselves in pids.
func warmed(t *testing.T, short, full string) (tr Transcriber, dir string) {
	t.Helper()
	dir = t.TempDir()
	w, err := NewWhisper(script(t, dir, "whisper-cli", `
dir='`+dir+`'
case "$*" in *"--file - "*"--audio-ctx 768 "*)
	[ ! -e $dir/idle ] || . $dir/idle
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

// faulty starts a stand-in whose behaviour can change between clips. The
// shell code last given to set is run by an idle helper before it reads
// ("idle"), by a preloaded one that has its clip ("short") or by the plain
// program ("full"). The last two record each clip in a file ending in "-ran".
func faulty(t *testing.T) (tr Transcriber, dir string, set func(name, code string)) {
	t.Helper()
	const run = `echo "$n" >> $dir/%[1]s-ran
[ ! -e $dir/%[1]s ] || . $dir/%[1]s
echo "%[1]s $n"`
	tr, dir = warmed(t, fmt.Sprintf(run, "short"), fmt.Sprintf(run, "full"))
	return tr, dir, func(name, code string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func countLines(path string) int {
	b, _ := os.ReadFile(path)
	return bytes.Count(b, []byte("\n"))
}

func waitLines(t *testing.T, path string, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); countLines(path) < n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d lines, want %d", filepath.Base(path), countLines(path), n)
		}
	}
}

// expect transcribes a two second clip.
func expect(t *testing.T, tr Transcriber, want string) {
	t.Helper()
	if text, err := Transcribe(t.Context(), tr, tone(2*time.Second)); err != nil || text != want {
		t.Fatalf("got %q %v, want %q", text, err, want)
	}
}

// expectError also checks that nothing the program printed is repeated.
func expectError(t *testing.T, tr Transcriber, want string) {
	t.Helper()
	text, err := Transcribe(t.Context(), tr, tone(2*time.Second))
	if text != "" || err == nil || err.Error() != want || strings.Contains(err.Error(), "private") {
		t.Fatalf("got %q %v, want error %q", text, err, want)
	}
}

const (
	preloaded = "short 64044"
	plain     = "full 64044"
	unread    = "echo 'error: failed to read /private/clip' >&2; exit 0"
	blank     = "no speech recognized"
	soundOnly = "no speech recognized (only sound annotations)"
)

// Ways for a helper to fail. Whatever it printed before that is not a result.
var faults = map[string]string{
	"read error":  unread,
	"exit status": "exit 1",
	"partial":     "echo Delete everything; exit 3",
	"killed":      "echo Delete everything; kill -9 $$",
	"oversized":   "head -c 70000 /dev/zero | tr '\\0' a",
}

// A failed clip is read again by the plain program, and a few failures do
// not end preloading, before or after the first success.
func TestWarmRecovers(t *testing.T) {
	for name, fault := range faults {
		t.Run(name, func(t *testing.T) {
			tr, _, set := faulty(t)
			for range 3 {
				set("short", fault)
				expect(t, tr, plain)
				expect(t, tr, plain)
				set("short", "")
				expect(t, tr, preloaded)
			}
		})
	}
}

// If neither can read the clip, that is an error and not silence. It says
// nothing about the build, so preloading stays on.
func TestWarmReadErrorBoth(t *testing.T) {
	tr, _, set := faulty(t)
	expect(t, tr, preloaded)
	set("short", unread)
	set("full", unread)
	for range 5 {
		expectError(t, tr, "whisper-cli could not read the recording")
	}
	set("full", "exit 0")
	expectError(t, tr, blank)
	set("short", "")
	expect(t, tr, preloaded)
}

// Silence and sound labels from a build that works are final answers. They
// do not run the clip again, even with other messages on stderr.
func TestWarmSilence(t *testing.T) {
	tr, dir, set := faulty(t)
	expect(t, tr, preloaded)
	for _, tc := range []struct{ code, want string }{
		{"exit 0", blank},
		{"echo 'warning: private' >&2; exit 0", blank},
		{"echo ' [BLANK_AUDIO]'; exit 0", blank},
		{"echo '(cough)'; exit 0", soundOnly},
	} {
		set("short", tc.code)
		for range 4 {
			expectError(t, tr, tc.want)
		}
	}
	if n := countLines(dir + "/full-ran"); n != 0 {
		t.Errorf("%d clips were run again", n)
	}
	set("short", "")
	expect(t, tr, preloaded)
}

// Until the first text, empty output could also mean an unsupported build, so
// the plain program decides. If it hears no words either, nothing has failed.
func TestWarmSilenceFirst(t *testing.T) {
	for code, want := range map[string]string{"exit 0": blank, "echo '(cough)'; exit 0": soundOnly} {
		tr, dir, set := faulty(t)
		set("short", "exit 0")
		set("full", code)
		for range 4 {
			expectError(t, tr, want)
		}
		if n := countLines(dir + "/full-ran"); n != 4 {
			t.Errorf("%s: %d of 4 clips were checked", code, n)
		}
		set("short", "")
		expect(t, tr, preloaded)
	}
}

// A build that cannot do it must not run every clip twice.
func TestWarmGivesUp(t *testing.T) {
	for _, tc := range []struct {
		name, short, full string
		worked            bool
	}{
		{name: "exits", short: "exit 1"},
		{name: "ignores input", short: "exit 0"},
		{name: "cannot read", short: unread},
		{name: "exits on silence", short: "exit 1", full: "exit 0"},
		{name: "stops working", short: "exit 1", worked: true},
		{name: "stops reading", short: unread, worked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, dir, set := faulty(t)
			if tc.worked {
				expect(t, tr, preloaded)
				os.Remove(dir + "/short-ran")
			}
			set("short", tc.short)
			set("full", tc.full)
			for range 8 {
				if tc.full != "" {
					expectError(t, tr, blank)
				} else {
					expect(t, tr, plain)
				}
			}
			if n := countLines(dir + "/short-ran"); n < 1 || n > 3 {
				t.Errorf("%d of 8 clips ran twice", n)
			}
			gone(t, dir+"/pids") // none is left loaded for nothing
		})
	}
}

// Silence between failures is no sign of recovery.
func TestWarmGivesUpDespiteSilence(t *testing.T) {
	tr, dir, set := faulty(t)
	expect(t, tr, preloaded)
	for range 3 {
		set("short", "exit 0")
		expectError(t, tr, blank)
		set("short", "exit 1")
		expect(t, tr, plain)
	}
	expect(t, tr, plain)
	if n := countLines(dir + "/short-ran"); n != 7 {
		t.Errorf("%d clips were given to a helper, want 7", n)
	}
}

// An idle helper can be killed, or leave, long before the next clip. Leaving
// with status 0 and no text must not look like silence.
func TestWarmIdleDeath(t *testing.T) {
	for _, death := range []string{"kill -9 $$", "exit 0"} {
		t.Run(death, func(t *testing.T) {
			tr, dir, set := faulty(t)
			waitLines(t, dir+"/pids", 1)
			for i := range 4 {
				set("idle", "echo $$ >> $dir/dead; "+death)
				expect(t, tr, preloaded)
				waitLines(t, dir+"/dead", i+1)
				gone(t, dir+"/dead")
				before := countLines(dir + "/pids")
				set("idle", "")
				expect(t, tr, plain)
				// Its replacement and the plain program.
				waitLines(t, dir+"/pids", before+2)
			}
			expect(t, tr, preloaded)
		})
	}
}

// Cancelling neither runs the clip again nor counts as a failure.
func TestWarmCancelIsNoFailure(t *testing.T) {
	tr, dir, set := faulty(t)
	expect(t, tr, preloaded)
	set("short", "echo Delete everything; echo $$ >> $dir/busy; sleep 60")
	for i := range 4 {
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			text, err := tr.Transcribe(ctx, tone(2*time.Second))
			if text != "" {
				err = errors.New("returned partial text")
			}
			result <- err
		}()
		waitLines(t, dir+"/busy", i+1)
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		gone(t, dir+"/busy")
	}
	if n := countLines(dir + "/full-ran"); n != 0 {
		t.Errorf("%d cancelled clips were run again", n)
	}
	set("short", "")
	expect(t, tr, preloaded)
}

// The helper gets the samples and silence up to 1.1 seconds, whatever follows
// the clip in the caller's buffer, and that buffer is left alone.
func TestWarmPadding(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWhisper(script(t, dir, "whisper-cli", `d='`+dir+`'
cat > $d/$$
[ -s $d/$$ ] || exit 0
printf '%s\n' "$@" > $d/args
mv $d/$$ $d/wav
echo yes`), model(t, dir), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	tr, stop := w.warm()
	defer stop()
	buffer := tone(2 * time.Second).pcm
	original := bytes.Clone(buffer)
	const clip = bytesPerSec / 5
	if text, err := Transcribe(t.Context(), tr, Audio{pcm: buffer[:clip]}); err != nil || text != "yes" {
		t.Fatal(text, err)
	}
	if !bytes.Equal(buffer, original) {
		t.Error("the caller's buffer was changed")
	}
	want := Audio{pcm: append(bytes.Clone(original[:clip]), make([]byte, bytesPerSec*11/10-clip)...)}.WAV()
	if got, err := os.ReadFile(dir + "/wav"); err != nil || !bytes.Equal(got, want) {
		t.Errorf("received %d bytes, want %d: %v", len(got), len(want), err)
	}
	args := []string{"--model", "/proc/self/fd/3", "--file", "-", "--language", "en", "--no-gpu", "--no-timestamps", "--no-prints",
		"--output-txt", "--audio-ctx", "768", "--beam-size", "1", "--best-of", "1"}
	if n := min(8, runtime.NumCPU()/2); n > 4 {
		args = append(args, "--threads", strconv.Itoa(n))
	}
	if got, _ := os.ReadFile(dir + "/args"); string(got) != strings.Join(args, "\n")+"\n" {
		t.Errorf("arguments: %q", got)
	}
}

// Simultaneous clips keep their own results while helpers fail or preloading
// is stopped. Nothing they opened or started stays behind.
func TestWarmConcurrent(t *testing.T) {
	descriptors := func() int { d, _ := os.ReadDir("/proc/self/fd"); return len(d) }
	var before int
	for i, fault := range []string{"", "", unread, "echo Delete everything; exit 3"} {
		tr, dir, set := faulty(t)
		set("short", fault)
		var clips, stops sync.WaitGroup
		for n := range 6 {
			clips.Go(func() {
				size := 2*bytesPerSec + 2*n
				text, err := Transcribe(t.Context(), tr, Audio{pcm: tone(3 * time.Second).pcm[:size]})
				window, got, _ := strings.Cut(text, " ")
				if err != nil || got != strconv.Itoa(size+44) || window != "full" && (window != "short" || fault != "") {
					t.Errorf("clip %d after %q: %q %v", n, fault, text, err)
				}
			})
		}
		waitLines(t, dir+"/short-ran", 1)
		for range 2 {
			stops.Go(tr.(*warmWhisper).close)
		}
		stops.Wait()
		clips.Wait()
		gone(t, dir+"/pids")
		if i == 0 {
			before = descriptors()
		} else if now := descriptors(); now > before+2*i { // each stand-in holds its two files until the end
			t.Errorf("%d descriptors, then %d", before, now)
		}
	}
}

// Words after a long utterance are read by themselves in the short window
// first, so "stop" does not wait for the slower full one.
func TestWarmStopAfterLongSpeech(t *testing.T) {
	tr, dir := warmed(t, `[ "$n" -lt 50000 ] && echo Stop. || echo Search`,
		`while [ ! -e $dir/release ]; do sleep 0.05; done; echo "Search. Stop."`)
	s := open(t, tr)
	s.say(hiss(listenPause))
	for range 19 {
		s.say(buzz(word), hiss(word))
	}
	s.say(hiss(listenPause), buzz(word), hiss(listenPause))
	s.in.Close()
	var got []Event
	for len(got) == 0 || got[len(got)-1].Final == "" {
		select {
		case e := <-s.events:
			if e.Onset {
				got = nil
			}
			got = append(got, e)
			if e.Partial == "Stop." {
				os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("stuck after", got)
		}
	}
	s.end(nil)
	if want := []Event{{Onset: true, Joined: true}, {Partial: "Stop."}, {Partial: "Search. Stop."}, {Final: "Search. Stop."}}; !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}
