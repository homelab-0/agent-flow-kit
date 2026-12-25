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

		{"both ways", []string{node("Audio/Duplex", name), chosen}, ""},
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
	go func() {
		// Cancel once it runs. The deadline is only for a test that fails.
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(dir + "/pids"); err == nil {
				break
			}
		}
		cancel()
	}()
	if in, err := DefaultInput(ctx); in != (Input{}) || !errors.Is(err, context.Canceled) {
		t.Error(in, err)
	}
	gone(t, dir+"/pids")

	t.Setenv("PATH", t.TempDir())
	refused("missing", "pw-dump not found")
}
