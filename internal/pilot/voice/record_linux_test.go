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

const pinned = "{ node.dont-fallback = true, node.dont-reconnect = true, node.dont-move = true, stream.capture.sink = false }"

// movable stands in for pw-record under a session manager. A stream that names
// its microphone and has all four properties stays there, and ends when it
// goes. Any other follows the route file. The headset sounds like a, everything
// else like b.
const movable = `pinned=yes
case "$*" in *"--target headset "*) ;; *) pinned= ;; esac
for p in 'node.dont-fallback = true' 'node.dont-reconnect = true' 'node.dont-move = true' 'stream.capture.sink = false'; do
  case "$*" in *"$p"*) ;; *) pinned= ;; esac
done
emit() {
  if [ $pinned ] || [ "$(cat DIR/route)" = headset ]; then s=a; else s=b; fi
  head -c 6400 /dev/zero | tr '\0' $s
}
trap 'exit 1' INT
echo ran > DIR/ran
emit
until [ -e DIR/event ]; do sleep .01; done
if [ $pinned ] && [ -e DIR/unplugged ]; then exit 1; fi
emit
echo > DIR/settled
while :; do sleep .01; done
`

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Error(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Whatever the session manager does with other streams, a recording holds the
// microphone that was the default at the start, or fails.
func TestRecordStaysWithTheDefault(t *testing.T) {
	for _, tc := range []struct {
		name, def, before, after string
		unplug                   bool
		err                      string
	}{
		{name: "nothing changes", def: "headset", before: "headset", after: "headset"},
		{name: "an earlier recording was moved to the speaker", def: "headset", before: "speakers", after: "speakers"},
		{name: "the default changes to the speaker", def: "headset", before: "headset", after: "speakers"},
		{name: "the default changes to another microphone", def: "headset", before: "headset", after: "laptop"},
		{name: "unplugged", def: "headset", before: "headset", after: "laptop", unplug: true, err: "stopped early"},
		{name: "the speaker is the default", def: "speakers", before: "speakers", after: "speakers", err: "no default microphone"},
		{name: "a monitor is the default", def: "speakers.monitor", before: "speakers", after: "speakers", err: "no default microphone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubGraph(t, dir, tc.def)
			put(t, dir+"/route", tc.before)
			r := stubRecorder(t, script(t, dir, "pw-record", strings.ReplaceAll(movable, "DIR", dir)), 10*time.Second)
			finish := make(chan struct{})
			started := 0
			a, err := r.Record(t.Context(), finish, func() {
				started++
				go func() {
					put(t, dir+"/route", tc.after)
					if tc.unplug {
						put(t, dir+"/unplugged", "")
					}
					put(t, dir+"/event", "")
					for range 500 {
						if exists(dir + "/settled") {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
					close(finish)
				}()
			})
			if bytes.ContainsRune(a.pcm, 'b') {
				t.Error("recorded another source")
			}
			if tc.err == "" {
				if err != nil || len(a.pcm) != 12800 || started != 1 {
					t.Error(err, len(a.pcm), started)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) || len(a.pcm) != 0 {
				t.Error("want", tc.err, "got", err, len(a.pcm))
			}
			if opens := tc.unplug; exists(dir+"/ran") != opens || (started == 1) != opens {
				t.Error("opened a source it should have refused", started)
			}
		})
	}
}

func TestRecordCommand(t *testing.T) {
	for name, value := range map[string]string{
		"PIPEWIRE_NODE": "laptop", "PIPEWIRE_PROPS": "{ target.object = laptop }", "ANTHROPIC_API_KEY": "secret",
		"XDG_RUNTIME_DIR": "/nonexistent/run", "XDG_CONFIG_HOME": "/nonexistent/config",
		"PIPEWIRE_RUNTIME_DIR": "/nonexistent/pipewire", "PIPEWIRE_REMOTE": "nonexistent-0",
	} {
		t.Setenv(name, value)
	}
	for _, early := range []*Early{nil, NewEarly(t.Context(), fake(func(context.Context, Audio) (string, error) { return "", nil }))} {
		dir := t.TempDir()
		stubGraph(t, dir, "headset")
		script(t, dir, "pw-dump", "env > "+dir+"/dump-env; echo x >> "+dir+"/lookups; cat "+dir+"/graph")
		r := stubRecorder(t, script(t, dir, "pw-record", "printf '%s\\n' \"$@\" > "+dir+"/args; env > "+dir+"/env\n"+loud+"exec sleep 60\n"), 10*time.Second)
		// The default counts when recording starts, not when the tools were
		// found. The tools themselves were approved and stay the same.
		put(t, dir+"/graph", strings.Replace(graph, "DEFAULT", "laptop", 1))
		if err := os.Remove(dir + "/pw-dump"); err != nil {
			t.Fatal(err)
		}
		script(t, dir, "pw-dump", "exit 1")
		finish := make(chan struct{})
		a, err := r.RecordWithEarly(t.Context(), finish, func() {
			// A later default must not trigger another lookup.
			put(t, dir+"/graph", strings.Replace(graph, "DEFAULT", "headset", 1))
			close(finish)
		}, early)
		if err != nil || len(a.pcm) == 0 {
			t.Fatal(err, len(a.pcm))
		}
		args, _ := os.ReadFile(dir + "/args")
		want := strings.Join([]string{"--raw", "--rate", "16000", "--channels", "1", "--format", "s16", "--target", "laptop", "--properties", pinned, "-", ""}, "\n")
		if string(args) != want {
			t.Errorf("got %q, want %q", args, want)
		}
		if lookups, _ := os.ReadFile(dir + "/lookups"); string(lookups) != "x\n" {
			t.Errorf("lookups %q", lookups)
		}
		for _, name := range []string{"/env", "/dump-env"} {
			env, _ := os.ReadFile(dir + name)
			for _, kept := range []string{"XDG_RUNTIME_DIR=/nonexistent/run", "XDG_CONFIG_HOME=/nonexistent/config", "PIPEWIRE_RUNTIME_DIR=/nonexistent/pipewire", "PIPEWIRE_REMOTE=nonexistent-0"} {
				if !strings.Contains(string(env), kept+"\n") {
					t.Error(name, "lost", kept)
				}
			}
			for _, dropped := range []string{"PIPEWIRE_NODE", "PIPEWIRE_PROPS", "secret"} {
				if strings.Contains(string(env), dropped) {
					t.Error(name, "passed on", dropped)
				}
			}
		}
	}
}

// Without one certain microphone nothing opens, nothing starts and nothing is
// left for recognition.
func TestRecordRefusesUncertainInput(t *testing.T) {
	node := func(name, class, more string) string {
		return `{"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"` + name + `","media.class":"` + class + `"` + more + `}}},`
	}
	defaults := func(names ...string) string {
		var s []string
		for _, name := range names {
			s = append(s, `{"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[{"subject":0,"key":"default.audio.source","value":{"name":"`+name+`"}}]}`)
		}
		return strings.Join(s, ",") + "]"
	}
	mic := node("mic", "Audio/Source", "")
	const none, unsure, unlisted, unread = "no default microphone", "cannot tell which", "could not list microphones", "could not read"
	for _, tc := range []struct{ name, graph, after, err string }{
		{"control", "[" + mic + defaults("mic"), "", ""},
		{"other nodes that deliver no sound under this name", "[" + mic + node("mic", "Audio/Sink", "") + node("mic", "Stream/Input/Audio", "") + defaults("mic", "mic"), "", ""},
		{"failed", "[" + mic + defaults("mic"), "echo private >&2; exit 3", unlisted},
		{"empty", "", "", unread},
		{"truncated", "[" + mic, "", unread},
		{"not a graph", "private", "", unread},
		{"no nodes", "[]", "", none},
		{"no default", "[" + strings.TrimSuffix(mic, ",") + "]", "", none},
		{"empty default", "[" + mic + defaults(""), "", none},
		{"default gone", "[" + mic + defaults("gone"), "", none},
		{"default is a sink", "[" + mic + node("spk", "Audio/Sink", "") + defaults("spk"), "", none},
		{"default is marked as a monitor", "[" + node("m", "Audio/Source", `,"device.class":"monitor"`) + defaults("m"), "", none},
		{"default is an app", "[" + node("app", "Stream/Output/Audio", "") + defaults("app"), "", none},
		{"two defaults", "[" + mic + node("mic2", "Audio/Source", "") + defaults("mic2", "mic"), "", unsure},
		{"two microphones with one name", "[" + mic + mic + defaults("mic"), "", unsure},
		{"a monitor with the same name", "[" + mic + node("mic", "Audio/Source", `,"device.class":"monitor"`) + defaults("mic"), "", unsure},
		{"an app with the same name", "[" + mic + node("mic", "Stream/Output/Audio", "") + defaults("mic"), "", unsure},
		{"a path with the same name", "[" + mic + node("x", "Audio/Source", `,"object.path":"mic"`) + defaults("mic"), "", unsure},
		{"a device for both ways with the same name", "[" + mic + node("mic", "Audio/Duplex", "") + defaults("mic"), "", unsure},
		{"an internal source with the same name", "[" + mic + node("mic", "Audio/Source/Internal", "") + defaults("mic"), "", unsure},
		{"an unknown kind with the same name", "[" + mic + node("mic", "Audio/Source/Input", "") + defaults("mic"), "", unsure},
		{"default is a device for both ways", "[" + node("mic", "Audio/Duplex", "") + defaults("mic"), "", none},
		{"default is an internal source", "[" + node("mic", "Audio/Source/Internal", "") + defaults("mic"), "", none},
		{"default is a virtual source", "[" + node("mic", "Audio/Source/Virtual", "") + defaults("mic"), "", ""},
		{"a cleared default too", "[" + mic + defaults("mic", ""), "", unsure},
		{"default of another object", "[" + mic + strings.Replace(defaults("mic"), `"subject":0`, `"subject":77`, 1), "", none},
		{"automatic", "[" + node("auto", "Audio/Source", "") + defaults("auto"), "", none},
		{"serial", "[" + node("42", "Audio/Source", "") + defaults("42"), "", none},
		{"serial in Lua", "[" + node("0x2A", "Audio/Source", "") + defaults("0x2A"), "", none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir+"/graph", tc.graph)
			script(t, dir, "pw-dump", "cat "+dir+"/graph\n"+tc.after)
			r := stubRecorder(t, script(t, dir, "pw-record", "touch "+dir+"/ran\n"+loud+"exec sleep 60\n"), 10*time.Second)
			e := NewEarly(t.Context(), fake(func(context.Context, Audio) (string, error) { return "words", nil }))
			defer e.Cancel()
			finish := make(chan struct{})
			started := 0
			a, err := r.RecordWithEarly(t.Context(), finish, func() { started++; close(finish) }, e)
			text, final := e.Finish(t.Context(), a)
			if tc.err == "" {
				if err != nil || started != 1 || text != "words" || final != nil {
					t.Fatal(err, started, text, final)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), "private") {
				t.Error("want", tc.err, "got", err)
			}
			if started != 0 || len(a.pcm) != 0 || exists(dir+"/ran") || text != "" || !errors.Is(final, context.Canceled) {
				t.Error("went on without a microphone", started, len(a.pcm), exists(dir+"/ran"), text, final)
			}
		})
	}
}

// A lookup that hangs counts towards the recording's own limits, and its
// processes end with it.
func TestRecordLookupEnds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit time.Duration
		end   func(context.Context) (context.Context, context.CancelFunc)
		want  string
	}{
		{"time limit", 300 * time.Millisecond, context.WithCancel, "could not list microphones"},
		{"canceled", 10 * time.Second, func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			time.AfterFunc(300*time.Millisecond, cancel)
			return ctx, cancel
		}, context.Canceled.Error()},
		{"session over", 10 * time.Second, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 300*time.Millisecond)
		}, context.DeadlineExceeded.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script(t, dir, "pw-dump", "sleep 60 & echo $$ $! > "+dir+"/pids; wait")
			r := stubRecorder(t, script(t, dir, "pw-record", "touch "+dir+"/ran\n"+loud), tc.limit)
			ctx, cancel := tc.end(t.Context())
			defer cancel()
			began := time.Now()
			a, err := r.Record(ctx, nil, func() { t.Error("started") })
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(a.pcm) != 0 || time.Since(began) > 3*time.Second {
				t.Error(err, len(a.pcm), time.Since(began))
			}
			if exists(dir + "/ran") {
				t.Error("opened a microphone")
			}
			gone(t, dir+"/pids")
		})
	}
}

// The microphone goes away while the first part is already being transcribed.
func TestEarlyEndsWithItsMicrophone(t *testing.T) {
	dir := t.TempDir()
	r := stubRecorder(t, script(t, dir, "pw-record", loud+"head -c 9600 /dev/zero; until [ -e "+dir+"/busy ]; do sleep .01; done; exit 1\n"), 10*time.Second)
	exited := make(chan struct{})
	calls := 0
	e := NewEarly(t.Context(), fake(func(ctx context.Context, _ Audio) (string, error) {
		calls++
		defer close(exited)
		put(t, filepath.Join(dir, "busy"), "")
		<-ctx.Done()
		return "stale", nil
	}))
	a, err := r.RecordWithEarly(t.Context(), nil, func() {}, e)
	if err == nil || !strings.Contains(err.Error(), "stopped early (exit status 1)") || len(a.pcm) != 0 {
		t.Fatal(err, len(a.pcm))
	}
	select {
	case <-exited:
	default:
		t.Fatal("recognition still running")
	}
	if text, err := e.Finish(t.Context(), a); text != "" || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(text, err, calls)
	}
}
