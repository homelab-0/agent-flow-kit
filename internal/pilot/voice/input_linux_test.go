package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice/voicetest"
)

const graph = `[
 {"id":30,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"speakers","media.class":"Audio/Sink"}}},
 {"id":31,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"speakers.monitor","media.class":"Audio/Source"}}},
 {"id":32,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"laptop","node.description":"Laptop\u001b[31m mic","media.class":"Audio/Source","priority.session":9}}},
 {"id":33,"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"headset","node.description":"Headset","media.class":"Audio/Source"}}},
 {"id":34,"type":"PipeWire:Interface:Node","info":null},
 {"id":35,"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"default"},"metadata":[
  {"subject":0,"key":"default.audio.sink","value":{"name":"speakers"}},
  {"subject":0,"key":"default.audio.source","value":{"name":"DEFAULT"}}]}]`

// stubGraph writes a pw-dump that prints the graph above, with this default.
func stubGraph(t *testing.T, dir, source string) {
	t.Helper()
	writeGraph(t, dir, strings.Replace(graph, "DEFAULT", source, 1))
	script(t, dir, "pw-dump", "env > "+dir+"/env\n[ \"$*\" = --no-colors ] || exit 9\ncat "+dir+"/graph")
}

func TestDefaultOutput(t *testing.T) {
	dir := tools(t, "headset")
	for name, sink := range map[string]string{"speakers": "speakers", "gone": "", "auto_null": "", "laptop": "", "muted": "", "at 0": "", "at 1%": "speakers", "odd": "speakers"} { // that is a microphone
		writeGraph(t, dir, strings.Replace(graph, `"value":{"name":"speakers"}`, `"value":{"name":"`+name+`"}`, 1))
		params := map[string]string{"muted": `{"mute":true,"channelVolumes":[1.0]}`, "at 0": `{"mute":false,"channelVolumes":[0.0,0.0]}`, "at 1%": `{"channelVolumes":[0,0.000001]}`, "odd": `7`}[name]
		if params != "" {
			writeGraph(t, dir, strings.Replace(graph, `"info":{`, `"info":{"params":{"Props":[`+params+`]},`, 1))
		}
		if name == "auto_null" {
			writeGraph(t, dir, strings.ReplaceAll(graph, `"speakers"`, `"auto_null"`))
		}
		if got, err := DefaultOutput(t.Context()); got != sink || (err == nil) != (sink != "") {
			t.Error(name, got, err)
		}
	}
}

func writeGraph(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "graph"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tools puts the pw-dump above first on PATH. Every other sound program
// there, pw-record too, refuses to run and fails the test.
func tools(t *testing.T, source string) string {
	t.Helper()
	dir := t.TempDir()
	if err := voicetest.Deny(dir); err != nil {
		t.Fatal(err)
	}
	stubGraph(t, dir, source)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := voicetest.Check(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if calls := voicetest.Denied(dir); len(calls) > 0 {
			t.Error("discovery ran", calls)
		}
	})
	return dir
}

func TestDefaultInput(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "secret")
	t.Setenv("PIPEWIRE_NODE", "laptop")
	t.Setenv("PIPEWIRE_REMOTE", "stand-in")
	dir := tools(t, "headset")
	if in, err := DefaultInput(t.Context()); err != nil || in != (Input{"headset", "Headset"}) {
		t.Fatal(in, err)
	}
	if list, err := Inputs(t.Context()); err != nil || len(list) != 2 || list[0].ID != "headset" || list[1] != (Input{"laptop", "Laptop[31m mic"}) {
		t.Fatal(list, err)
	}
	env, err := os.ReadFile(dir + "/env")
	if err != nil || strings.Contains(string(env), "secret") || strings.Contains(string(env), "PIPEWIRE_NODE") || !strings.Contains(string(env), "PIPEWIRE_REMOTE=stand-in\n") {
		t.Error("wrong environment", err)
	}
	for _, monitor := range []string{"speakers", "speakers.monitor", "gone", ""} {
		tools(t, monitor)
		if in, err := DefaultInput(t.Context()); err == nil || !strings.Contains(err.Error(), "no default microphone") {
			t.Fatal(monitor, in, err)
		}
		if list, err := Inputs(t.Context()); err != nil || len(list) != 2 || list[0].ID != "laptop" {
			t.Fatal(monitor, list, err)
		}
	}
}

// node and defaults are single objects of a graph.
func node(class, props string) string {
	return `{"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"` + class + `",` + props + `}}}`
}

func defaults(metadata, key, value string) string {
	return `{"type":"PipeWire:Interface:Metadata","props":{"metadata.name":"` + metadata + `"},"metadata":[{"subject":0,"key":"` + key + `","value":` + value + `}]}`
}

// Each case is a change to a computer whose default is its only headset.
func TestDefaultInputAfterChanges(t *testing.T) {
	const source, name = "default.audio.source", `"node.name":"headset"`
	mic, chosen := node("Audio/Source", name), defaults("default", source, `{"name":"headset"}`)
	const none, unclear = "no default microphone", "cannot tell which microphone"
	elsewhere := strings.Replace(defaults("default", source, `{"name":"headset"}`), `"subject":0`, `"subject":77`, 1)
	dir := tools(t, "headset")
	for _, tc := range []struct {
		change string
		graph  []string
		want   string // part of the error, if any
	}{
		{"nothing", []string{mic, chosen}, ""},
		{"default listed first", []string{chosen, mic}, ""},
		{"unplugged", []string{chosen}, none},
		{"no default", []string{mic}, none},
		{"cleared default", []string{mic, defaults("default", source, "null")}, none},
		{"unnamed default", []string{mic, defaults("default", source, "{}")}, none},
		{"default of another type", []string{mic, defaults("default", source, `"headset"`)}, none},
		{"default name of another type", []string{mic, defaults("default", source, `{"name":7}`)}, none},
		{"only a configured default", []string{mic, defaults("default", "default.configured.audio.source", `{"name":"headset"}`)}, none},
		{"only other metadata", []string{mic, defaults("settings", source, `{"name":"headset"}`)}, none},

		{"same model twice", []string{mic, mic, chosen}, unclear},
		{"virtual source of that name", []string{mic, chosen, node("Audio/Source/Virtual", name)}, unclear},
		{"playing program of that name", []string{node("Stream/Output/Audio", name), mic, chosen}, unclear},
		{"node of that name without a class", []string{mic, `{"type":"PipeWire:Interface:Node","info":{"props":{` + name + `}}}`, chosen}, unclear},
		{"object path of that name", []string{node("Audio/Source", `"node.name":"other","object.path":"headset"`), mic, chosen}, unclear},
		{"two defaults", []string{mic, chosen, node("Audio/Source", `"node.name":"other"`), defaults("default", source, `{"name":"other"}`)}, unclear},
		{"two defaults and back", []string{mic, chosen, defaults("default", source, `{"name":"other"}`), chosen}, unclear},

		{"same default twice", []string{mic, chosen, chosen}, ""},
		{"own object path", []string{node("Audio/Source", name+`,"object.path":"headset"`), chosen}, ""},
		{"speaker of that name", []string{node("Audio/Sink", name), mic, chosen}, ""},
		{"recording program of that name", []string{node("Stream/Input/Audio", name), mic, chosen}, ""},
		{"device of that name", []string{strings.Replace(mic, "Node", "Device", 1), mic, chosen}, ""},
		{"others that share a name", []string{node("Audio/Source", `"node.name":"other"`), node("Audio/Source", `"node.name":"other"`), mic, chosen}, ""},

		// Hidden nodes may still take the recording, so they count.
		{"device for both ways of that name", []string{mic, node("Audio/Duplex", name), chosen}, unclear},
		{"internal source of that name", []string{node("Audio/Source/Internal", name), mic, chosen}, unclear},
		{"unknown kind of that name", []string{node("Audio/Source/Input", name), mic, chosen}, unclear},

		{"default of another object", []string{mic, elsewhere}, none},
		{"another object's default too", []string{mic, elsewhere, chosen, elsewhere}, ""},
		{"default without an object", []string{mic, strings.Replace(chosen, `"subject":0,`, "", 1)}, none},
		{"misspelled default", []string{mic, defaults("default", source, `{"Name":"headset"}`)}, none},
		{"huge numbers", []string{`{"type":"PipeWire:Interface:Client","info":{"props":{"x":1e999}}}`, node("Audio/Source", name+`,"x":-1e999`), chosen}, ""},
		{"metadata with a number as key", []string{mic, strings.Replace(chosen, `[{`, `[{"subject":1e999,"key":42,"value":1e999},{`, 1)}, ""},

		// Some versions of WirePlumber may not link a recorder to one.
		{"both ways", []string{node("Audio/Duplex", name), chosen}, none},
		{"internal", []string{node("Audio/Source/Internal", name), chosen}, none},
		{"virtual", []string{node("Audio/Source/Virtual", name), chosen}, ""},
		{"monitor", []string{node("Audio/Source", name+`,"device.class":"monitor"`), chosen}, none},
		{"speaker", []string{node("Audio/Sink", name), chosen}, none},
		{"camera", []string{node("Video/Source", name), chosen}, none},
	} {
		writeGraph(t, dir, "["+strings.Join(tc.graph, ",")+"]")
		in, err := DefaultInput(t.Context())
		if tc.want == "" && (err != nil || in != (Input{"headset", "headset"})) ||
			tc.want != "" && (err == nil || in != (Input{}) || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %+v %v", tc.change, in, err)
		}
	}
}

func TestInputsOrder(t *testing.T) {
	dir := tools(t, "headset")
	var nodes []string
	for _, name := range []string{"b", "headset", "a", "headset", "c"} {
		nodes = append(nodes, node("Audio/Source", `"node.name":"`+name+`","node.description":"`+name+` `+string(rune('1'+len(nodes)))+`"`))
	}
	writeGraph(t, dir, "["+strings.Join(append(nodes, defaults("default", "default.audio.source", `{"name":"headset"}`)), ",")+"]")
	list, err := Inputs(t.Context())
	if want := []Input{{"headset", "headset 2"}, {"headset", "headset 4"}, {"b", "b 1"}, {"a", "a 3"}, {"c", "c 5"}}; err != nil || !slices.Equal(list, want) {
		t.Fatal(list, err)
	}
	writeGraph(t, dir, "[]")
	if list, err := Inputs(t.Context()); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

// A second entry makes the default unclear, whichever comes first.
func TestUnclearDefault(t *testing.T) {
	const source = "default.audio.source"
	dir := tools(t, "headset")
	mics := node("Audio/Source", `"node.name":"laptop"`) + "," + node("Audio/Source", `"node.name":"headset"`) + ","
	chosen := defaults("default", source, `{"name":"headset"}`)
	for _, value := range []string{"null", "{}", `{"name":""}`, `{"name":7}`, `"headset"`, "[]", `{"name":"other"}`} {
		second := defaults("default", source, value)
		for _, order := range []string{chosen + "," + second, second + "," + chosen} {
			writeGraph(t, dir, "["+mics+order+"]")
			if in, err := DefaultInput(t.Context()); err == nil || in != (Input{}) || !strings.Contains(err.Error(), "cannot tell which microphone") {
				t.Errorf("%s: %+v %v", order, in, err)
			}
			if list, err := Inputs(t.Context()); err != nil || !slices.Equal(list, []Input{{"laptop", "laptop"}, {"headset", "headset"}}) {
				t.Errorf("%s: %+v %v", order, list, err)
			}
		}
	}
}

func TestInputClasses(t *testing.T) {
	mic := node("Audio/Source", `"node.name":"mic"`)
	for class, listed := range map[string]bool{
		"Audio/Source": true, "Audio/Source/Virtual": true,
		"Audio/Source/Internal": false, "Audio/Source/Monitor": false, "Audio/Source/Input": false, "Audio/Source/Virtual/Sink": false,
		"Audio/Source/": false, "Audio/Sources": false, "audio/source": false, "Audio/Duplex": false, "Stream/Output/Audio": false, "": false,
	} {
		other := node(class, `"node.name":"mic","node.description":"other"`)
		found, err := parseInputs([]byte("[" + other + "]"))
		if in, count := found.find("mic"); err != nil || (count == 1) != listed || (in == Input{"mic", "other"}) != listed || (len(found.list) == 1) != listed {
			t.Errorf("%q alone: %+v %v", class, found, err)
		}
		// Listed or not, it makes a real microphone's name unsafe.
		found, err = parseInputs([]byte("[" + mic + "," + other + "]"))
		if in, count := found.find("mic"); err != nil || count != 2 || in != (Input{"mic", "mic"}) {
			t.Errorf("%q beside a microphone: %+v %v", class, found, err)
		}
	}
}

func TestLongInputNames(t *testing.T) {
	for _, size := range []int{128, 129, 5000, 100000} {
		long := strings.Repeat("é", size)
		for _, props := range []string{`"node.name":"` + long + `"`, `"node.name":"mic","node.description":"` + long + `"`} {
			found, err := parseInputs([]byte("[" + node("Audio/Source", props) + "]"))
			if err != nil || len(found.list) != 1 {
				t.Fatal(size, len(found.list), err)
			}
			in := found.list[0]
			if in.ID != long && in.ID != "mic" {
				t.Error("changed the ID of", size)
			}
			if n := utf8.RuneCountInString(in.Name); n > 128 || !utf8.ValidString(in.Name) || size == 128 && in.Name != long || size == 129 && in.Name != long[:2*127]+"…" {
				t.Error("wrong name for", size, n)
			}
		}
	}
	// A name for people never selects a microphone.
	found, err := parseInputs([]byte("[" + node("Audio/Source", `"node.name":"a","node.description":"b"`) + "," + node("Audio/Source", `"node.name":"b","node.description":"c"`) + "]"))
	for id, want := range map[string]Input{"a": {"a", "b"}, "b": {"b", "c"}, "c": {}} {
		if in, _ := found.find(id); err != nil || in != want {
			t.Error(id, in, err)
		}
	}
}

func TestInputNames(t *testing.T) {
	for _, tc := range []struct{ props, id, name string }{
		{`"node.name":"mic","node.description":"Desk\n mic"`, "mic", "Desk mic"},
		{`"node.name":"mic","node.description":""`, "mic", "mic"},
		{`"node.name":"mic","node.description":7`, "mic", "mic"},
		{`"node.name":"mic","node.description":"\u202e"`, "mic", "mic"},
		{`"node.name":"mic\u001b[2J"`, "mic\x1b[2J", "mic[2J"},
		{`"node.name":"\u001b_"`, "\x1b_", `"\x1b_"`},
	} {
		found, err := parseInputs([]byte("[" + node("Audio/Source", tc.props) + "]"))
		if err != nil || !slices.Equal(found.list, []Input{{tc.id, tc.name}}) {
			t.Errorf("%s: %q %v", tc.props, found.list, err)
		}
	}
	// pw-dump prints a name like 42 or true without quotes.
	for _, name := range []string{`""`, `"auto"`, `"42"`, "42", "true", "null", `["mic"]`, "\"mic\xff\"", `"mic\ud800"`} {
		found, err := parseInputs([]byte("[" + node("Audio/Source", `"node.name":`+name) + "]"))
		if err != nil || len(found.list) != 0 {
			t.Errorf("%s: %q %v", name, found.list, err)
		}
	}
}

func TestIsTarget(t *testing.T) {
	for _, name := range []string{"", "auto", "0", "42", " 42\t", "-1", "+7", ".5", "1e5", "1E-5", "0x1F", "0X.8p-3", "mic\ufffd"} {
		if isTarget(name) {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{"headset", "auto2", "42nd", "0xmic", "1e5x", "4 2", "alsa_input.usb-0d8c_Headset-00.mono-fallback", "bluez_input.00_11_22_33_44_55.0", "Micrófono"} {
		if !isTarget(name) {
			t.Errorf("refused %q", name)
		}
	}
}

func TestPinnedLister(t *testing.T) {
	dir := tools(t, "headset")
	script(t, dir, "pw-dump", "pwd > "+dir+"/cwd; cat "+dir+"/graph")
	l, err := findLister()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Another program takes its place on disk. The pinned one still runs.
	if err := os.Rename(script(t, dir, "new", "echo '[]'"), dir+"/pw-dump"); err != nil {
		t.Fatal(err)
	}
	if in, err := l.defaultInput(t.Context()); err != nil || in != (Input{"headset", "Headset"}) {
		t.Error(in, err)
	}
	if cwd, err := os.ReadFile(dir + "/cwd"); err != nil || string(cwd) != "/\n" {
		t.Errorf("ran in %q %v", cwd, err)
	}
}

// Without its own deadline this would succeed, but only after 20 seconds.
func TestDiscoveryDeadline(t *testing.T) {
	dir := tools(t, "headset")
	script(t, dir, "pw-dump", "sleep 20 & echo $$ $! > "+dir+"/pids; cat "+dir+"/graph; wait")
	if in, err := DefaultInput(t.Context()); in != (Input{}) || !errors.Is(err, errNoList) {
		t.Error(in, err)
	}
	gone(t, dir+"/pids")
}

func TestDiscoveryFailures(t *testing.T) {
	dir := tools(t, "headset")
	refused := func(name, want string) {
		t.Helper()
		if in, err := DefaultInput(t.Context()); err == nil || in != (Input{}) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %+v %v", name, in, err)
		}
		if list, err := Inputs(t.Context()); err == nil || list != nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %+v %v", name, list, err)
		}
	}
	whole := strings.Replace(graph, "DEFAULT", "headset", 1)
	for name, text := range map[string]string{
		"empty":         "",
		"text":          "private",
		"cut off":       whole[:len(whole)-1],
		"two lists":     whole + whole,
		"one object":    "{}",
		"other props":   `[{"type":"PipeWire:Interface:Node","info":{"props":["private"]}}]`,
		"other entries": `[{"type":"PipeWire:Interface:Metadata","metadata":{"key":"private"}}]`,
	} {
		writeGraph(t, dir, text)
		refused(name, "could not read PipeWire's device list")
	}

	// A good list does not make up for a failure, and neither does a prefix.
	writeGraph(t, dir, whole)
	script(t, dir, "pw-dump", "cat "+dir+"/graph; echo private >&2; exit 1")
	refused("failure", errNoList.Error())
	script(t, dir, "pw-dump", "cat "+dir+"/graph; exec tr '\\0' ' ' </dev/zero")
	refused("flood", errNoList.Error())

	script(t, dir, "pw-dump", "sleep 60 & echo $$ $! > "+dir+"/pids.new; mv "+dir+"/pids.new "+dir+"/pids; cat "+dir+"/graph; wait")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := make(chan time.Time, 1)
	go func() {
		// Cancel once it runs. The deadline is only for a test that fails.
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(dir + "/pids"); err == nil {
				break
			}
		}
		cancelled <- time.Now()
		cancel()
	}()
	if in, err := DefaultInput(ctx); in != (Input{}) || !errors.Is(err, context.Canceled) {
		t.Error(in, err)
	}
	// The lookup's own limit of five seconds also ends it, only later.
	if took := time.Since(<-cancelled); took > 3*time.Second {
		t.Error("cancelling took", took)
	}
	gone(t, dir+"/pids")

	t.Setenv("PATH", t.TempDir())
	refused("missing", "pw-dump not found")
}
