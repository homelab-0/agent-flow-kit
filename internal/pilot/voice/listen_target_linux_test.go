package voice

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

// listening puts stand-ins for pw-dump, which prints these objects, and for
// pw-record first on PATH. Each notes every start in dir, before anything else.
func listening(t *testing.T, objects, record string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	writeGraph(t, dir, objects)
	list := script(t, dir, "pw-dump", "echo x >> "+dir+"/lookups\ncat "+dir+"/graph")
	path := script(t, dir, "pw-record", "echo \"$*\" >> "+dir+"/starts; env > "+dir+"/env\n"+record)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := voicetest.Check(deniedDir, list, path); err != nil {
		t.Fatal(err)
	}
	return dir
}

// starts has the arguments of each recorder that ran, one per line.
func starts(dir string) string {
	lines, _ := os.ReadFile(dir + "/starts")
	return string(lines)
}

// opened is what starts returns after Listen opened this microphone once.
func opened(id string) string {
	return "--raw --rate 16000 --channels 1 --format f32 --latency 20ms --target " + id + " --properties " + pinned + " -\n"
}

func withDefault(source string) string { return strings.Replace(graph, "DEFAULT", source, 1) }

var wordless = fake(func(context.Context, Audio) (string, error) { return "", nil })

// Listen keeps an Input that was chosen earlier. When it opens, the name must
// still mean one source. What the default is by then does not matter.
func TestListenTarget(t *testing.T) {
	const source, name = "Audio/Source", `"node.name":"mic"`
	def := func(name string) string {
		return defaults("default", "default.audio.source", `{"name":"`+name+`"}`)
	}
	mic, other := node(source, name), node(source, `"node.name":"other"`)
	const opens, unsure, missing = "stopped (exit status 1)", "cannot tell which source is the microphone Desk", "Desk is not connected"
	for _, tc := range []struct {
		name  string
		graph []string
		want  string
	}{
		{"still the default", []string{mic, other, def("mic")}, opens},
		{"another default", []string{mic, other, def("other")}, opens},
		{"a speaker is the default", []string{mic, node("Audio/Sink", `"node.name":"spk"`), def("spk")}, opens},
		{"no default", []string{mic, other}, opens},
		{"two defaults", []string{mic, other, def("mic"), def("other")}, opens},
		{"others share a name", []string{mic, other, other, def("other")}, opens},
		{"others share a name and path", []string{mic, other, node(source, `"node.name":"x","object.path":"other"`), def("mic")}, opens},
		{"its own path is its name", []string{node(source, name+`,"object.path":"mic"`), def("mic")}, opens},
		{"nodes that deliver no sound share its name", []string{mic, node("Audio/Sink", name), node("Stream/Input/Audio", name), def("mic")}, opens},
		{"a virtual source", []string{node("Audio/Source/Virtual", name), def("mic")}, opens},

		{"two of the same name", []string{mic, mic, def("mic")}, unsure},
		{"two of the same name, another default", []string{mic, other, mic, def("other")}, unsure},
		{"two of the same name, no default", []string{mic, mic}, unsure},
		{"a monitor of the same name", []string{node(source, name+`,"device.class":"monitor"`), mic, def("mic")}, unsure},
		{"an app of the same name", []string{node("Stream/Output/Audio", name), mic, def("mic")}, unsure},
		{"another source has the name as its path", []string{node(source, `"node.name":"x","object.path":"mic"`), mic, def("mic")}, unsure},
		{"an app has the name as its path", []string{mic, node("Stream/Output/Audio", `"node.name":"x","object.path":"mic"`), def("other")}, unsure},
		{"a device for both ways of the same name", []string{mic, node("Audio/Duplex", name), def("mic")}, unsure},
		{"an internal source of the same name", []string{node("Audio/Source/Internal", name), mic, def("mic")}, unsure},
		{"an unknown kind of the same name", []string{mic, node("Audio/Source/Input", name), def("other")}, unsure},

		{"a device for both ways", []string{node("Audio/Duplex", name), def("mic")}, missing},
		{"an internal source", []string{node("Audio/Source/Internal", name), def("mic")}, missing},
		{"gone", []string{other, def("other")}, missing},
		{"only its name as a path", []string{node(source, `"node.name":"x","object.path":"mic"`), def("x")}, missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := listening(t, "["+strings.Join(tc.graph, ",")+"]", "exit 1")
			err := Input{ID: "mic", Name: "Desk"}.Listen(t.Context(), wordless, func(Event) {})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Error("want", tc.want, "got", err)
			}
			want := ""
			if tc.want == opens {
				want = opened("mic")
			}
			if got := starts(dir); got != want {
				t.Errorf("recorders %q, want %q", got, want)
			}
		})
	}

	// The choice is made first. A default that changes before the microphone
	// opens must not move it, and must not refuse it.
	dir := listening(t, withDefault("headset"), "exit 1")
	in, err := DefaultInput(t.Context())
	if err != nil || in.ID != "headset" {
		t.Fatal(in, err)
	}
	writeGraph(t, dir, withDefault("laptop"))
	if err := in.Listen(t.Context(), wordless, func(Event) {}); err == nil || !strings.Contains(err.Error(), opens) {
		t.Error(err)
	}
	if got := starts(dir); got != opened("headset") {
		t.Errorf("retargeted: %q", got)
	}
}

// An ID that is listed, or was chosen and recorded from before, is no
// permission to record. Listen and Record both look again, and open nothing
// unless the ID means exactly one supported source.
func TestChosenInputIsCheckedAgain(t *testing.T) {
	const name = `"node.name":"mic"`
	mic, other := node("Audio/Source", name), node("Audio/Source", `"node.name":"other"`)
	chosen, cleared := defaults("default", "default.audio.source", `{"name":"mic"}`), defaults("default", "default.audio.source", "null")
	const opens, missing, none, unsure = "", "not connected", "no default microphone", "cannot tell which"
	for _, tc := range []struct {
		change         string
		graph          []string
		listed         int // how often Inputs shows the ID
		listen, record string
	}{
		{"nothing", []string{mic, other, chosen}, 1, opens, opens},
		{"virtual by now", []string{node("Audio/Source/Virtual", name), chosen}, 1, opens, opens},
		{"a speaker and a recording program of that name", []string{node("Audio/Sink", name), node("Stream/Input/Audio", name), mic, chosen}, 1, opens, opens},
		// Only Record depends on the default.
		{"the default is unclear", []string{mic, chosen, cleared}, 1, opens, unsure},
		{"the default is gone", []string{mic}, 1, opens, none},

		{"missing", []string{other, chosen}, 0, missing, none},
		{"twice", []string{mic, mic, chosen}, 2, unsure, unsure},
		{"once more as a virtual source", []string{mic, node("Audio/Source/Virtual", name), chosen}, 2, unsure, unsure},
		{"shared with a device for both ways", []string{mic, node("Audio/Duplex", name), chosen}, 1, unsure, unsure},
		{"shared with an internal source", []string{node("Audio/Source/Internal", name), mic, chosen}, 1, unsure, unsure},
		{"shared with an unknown source", []string{mic, node("Audio/Source/Input", name), chosen}, 1, unsure, unsure},
		{"shared with an unknown sink", []string{node("Audio/Source/Virtual/Sink", name), mic, chosen}, 1, unsure, unsure},
		{"shared with a path", []string{mic, node("Audio/Duplex", `"node.name":"x","object.path":"mic"`), chosen}, 1, unsure, unsure},

		{"a device for both ways by now", []string{node("Audio/Duplex", name), other, chosen}, 0, missing, none},
		{"an internal source by now", []string{node("Audio/Source/Internal", name), other, chosen}, 0, missing, none},
		{"an unknown source by now", []string{node("Audio/Source/Input", name), other, chosen}, 0, missing, none},
		{"a monitor by now", []string{node("Audio/Source", name+`,"device.class":"monitor"`), other, chosen}, 0, missing, none},
	} {
		t.Run(tc.change, func(t *testing.T) {
			dir := listening(t, "["+mic+","+chosen+"]", "head -c 64000 /dev/zero; exec sleep 60")
			check := func(how, want, args string, run func() error) {
				t.Helper()
				os.Remove(dir + "/starts")
				err := run()
				if want == opens && err != nil || want != opens && (err == nil || !strings.Contains(err.Error(), want)) {
					t.Errorf("%s: want %q, got %v", how, want, err)
				}
				if want != opens {
					args = ""
				}
				if got := starts(dir); got != args {
					t.Errorf("%s: recorders %q, want %q", how, got, args)
				}
			}
			listen := func(in Input) func() error {
				return func() error {
					ctx, mute := context.WithCancel(t.Context())
					defer mute()
					err := in.Listen(ctx, wordless, func(Event) { mute() })
					if errors.Is(err, context.Canceled) {
						return nil // muted once sound arrived
					}
					return err
				}
			}
			in, err := DefaultInput(t.Context())
			if err != nil || in.ID != "mic" {
				t.Fatal(in, err)
			}
			rec, err := FindRecorder()
			if err != nil {
				t.Fatal(err)
			}
			defer rec.Close()
			rec.limit = 10 * time.Second
			record := func() error {
				finish := make(chan struct{})
				a, err := rec.Record(t.Context(), finish, func() { close(finish) })
				if (err == nil) != (len(a.pcm) > 0) {
					t.Error("recorded", len(a.pcm), err)
				}
				return err
			}
			listens, records := opened("mic"), strings.Replace(opened("mic"), "f32 --latency 20ms", "s16", 1)
			check("Listen at first", opens, listens, listen(in))
			check("Record at first", opens, records, record)

			writeGraph(t, dir, "["+strings.Join(tc.graph, ",")+"]")
			check("Listen", tc.listen, listens, listen(in))
			check("Record", tc.record, records, record)
			list, err := Inputs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			listed := 0
			for _, in := range list {
				if in.ID == "mic" {
					listed++
					check("Listen to a listed one", tc.listen, listens, listen(in))
				}
			}
			if listed != tc.listed {
				t.Errorf("listed %d times in %v", listed, list)
			}
		})
	}
}

// People see the short, safe name that discovery made, also when Listen
// refuses. The recorder still gets the whole ID.
func TestListenNames(t *testing.T) {
	long := strings.Repeat("é", 200)
	dir := listening(t, "["+node("Audio/Source", `"node.name":"`+long+`"`)+","+node("Audio/Source", `"node.name":"mic\u001b[2J"`)+","+node("Audio/Source", `"node.name":"\u001b_"`)+"]", "exit 1")
	list, err := Inputs(t.Context())
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	err = list[0].Listen(t.Context(), wordless, func(Event) {})
	if err == nil || !strings.HasPrefix(err.Error(), "the microphone "+strings.Repeat("é", 127)+"… stopped (exit status 1)") {
		t.Error(err)
	}
	if got := starts(dir); got != opened(long) {
		t.Errorf("wrong target in %q", got)
	}
	writeGraph(t, dir, "[]")
	for i, name := range []string{"mic[2J", `"\x1b_"`} {
		err := list[i+1].Listen(t.Context(), nil, nil)
		if err == nil || err.Error() != "the microphone "+name+" is not connected" {
			t.Errorf("%q", err)
		}
	}
}
