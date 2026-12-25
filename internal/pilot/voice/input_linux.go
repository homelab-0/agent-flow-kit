package voice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// Input is one microphone. ID is its PipeWire node name, which survives
// unplugging and restarts. Name is for people. It may be shortened, and
// several microphones can have the same one.
type Input struct{ ID, Name string }

const (
	maxGraph = 32 << 20
	maxName  = 128 // characters
)

var (
	errNoList   = errors.New("could not list microphones. Check that PipeWire is running")
	pipewireEnv = []string{"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PIPEWIRE_RUNTIME_DIR", "PIPEWIRE_REMOTE"}
	// What Lua, and so WirePlumber, may read as a number.
	number = regexp.MustCompile(`^[-+]?(0[xX][[:xdigit:].]+([pP][-+]?\d+)?|[\d.]+([eE][-+]?\d+)?)$`)
)

// Inputs lists the microphones PipeWire knows. It asks for the device list
// only and records nothing. A clear default comes first, but the first one
// need not be the default. Being listed does not make an ID safe to record
// from: another node may share it. Only DefaultInput checks that.
func Inputs(ctx context.Context) ([]Input, error) {
	l, err := findLister()
	if err != nil {
		return nil, err
	}
	defer l.Close()
	found, err := l.inputs(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(found.list, func(a, b Input) int {
		switch {
		case a.ID == b.ID:
			return 0
		case a.ID == found.def:
			return -1
		case b.ID == found.def:
			return 1
		}
		return 0
	})
	return found.list, nil
}

// DefaultInput names the default microphone without recording. It is the
// default at this moment, and people can change it at any time.
func DefaultInput(ctx context.Context) (Input, error) {
	l, err := findLister()
	if err != nil {
		return Input{}, err
	}
	defer l.Close()
	return l.defaultInput(ctx)
}

// lister asks PipeWire for its devices with a pinned pw-dump.
type lister struct {
	path   string
	binary *os.File
}

func findLister() (lister, error) {
	path, binary, err := pinCommand("pw-dump")
	if err != nil {
		return lister{}, errors.New("pw-dump not found. Voice needs PipeWire's tools")
	}
	return lister{path, binary}, nil
}

func (l lister) Close() { l.binary.Close() }

func (l lister) defaultInput(ctx context.Context) (Input, error) {
	found, err := l.inputs(ctx)
	if err != nil {
		return Input{}, err
	}
	in, count := found.find(found.def)
	switch {
	case found.defaults:
		return Input{}, errors.New("cannot tell which microphone is the default. Choose one again in your sound settings")
	case count == 0:
		return Input{}, errors.New("no default microphone that AFK can use. Connect one or choose it in your sound settings. Devices that are input and output in one are not supported")
	case count > 1:
		return Input{}, errors.New("cannot tell which microphone is the default, because something else uses the same name. Choose another one in your sound settings")
	}
	return in, nil
}

func (l lister) inputs(ctx context.Context) (devices, error) {
	limited, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	cmd := exec.Command("/proc/self/fd/3", "--no-colors")
	cmd.Args[0] = l.path
	cmd.ExtraFiles = []*os.File{l.binary}
	cmd.Env = environment(pipewireEnv...)
	cmd.Dir = "/"
	out := &capture{max: maxGraph}
	cmd.Stdout = out
	_, err := procgroup.Run(limited, cmd, nil, 0)
	if ctx.Err() != nil {
		return devices{}, ctx.Err()
	}
	if err != nil || out.over {
		return devices{}, errNoList
	}
	found, err := parseInputs(out.buf.Bytes())
	if err != nil {
		return devices{}, errors.New("could not read PipeWire's device list")
	}
	return found, nil
}

type devices struct {
	list     []Input
	def      string         // the default source's node name, which may not be in list
	defaults bool           // there are several different defaults, so def is empty
	names    map[string]int // how many nodes, listed or not, a recorder could take for this target
}

// find returns the microphone with this ID, and how many nodes a recorder
// told to use it could take. Only one is safe. None means no such microphone.
func (d devices) find(id string) (Input, int) {
	i := slices.IndexFunc(d.list, func(in Input) bool { return in.ID == id })
	if i < 0 {
		return Input{}, 0
	}
	return d.list[i], d.names[id]
}

// text is a JSON string. Anything else, such as a number too large for Go,
// reads as empty, so that one odd property cannot hide every microphone.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	*t = ""
	if b[0] != '"' {
		return nil
	}
	return json.Unmarshal(b, (*string)(t))
}

func parseInputs(graph []byte) (found devices, err error) {
	var objects []struct {
		Type string
		Info struct{ Props map[string]text }
		// Metadata objects have these beside info.
		Props    map[string]text
		Metadata []struct {
			Subject json.RawMessage
			Key     text
			Value   json.RawMessage
		}
	}
	if err := json.Unmarshal(graph, &objects); err != nil {
		return devices{}, err
	}
	found.names = map[string]int{}
	seen := false
	for _, o := range objects {
		if o.Props["metadata.name"] == "default" {
			for _, m := range o.Metadata {
				// Subject 0 is the whole system.
				if m.Key != "default.audio.source" || string(m.Subject) != "0" {
					continue
				}
				// A cleared or unreadable default is one without a name.
				var value map[string]text
				_ = json.Unmarshal(m.Value, &value)
				name := string(value["name"])
				found.defaults = found.defaults || seen && found.def != name
				found.def, seen = name, true
			}
		}
		if o.Type != "PipeWire:Interface:Node" {
			continue
		}
		p := o.Info.Props
		class, id := p["media.class"], string(p["node.name"])
		// WirePlumber takes the first node that delivers sound and has the
		// target as its name or object path. Which kinds deliver sound may
		// differ between versions, so leave out only plain speakers and
		// recording programs.
		if class != "Audio/Sink" && class != "Stream/Input/Audio" {
			found.names[id]++
			if path := string(p["object.path"]); path != id {
				found.names[path]++
			}
		}
		// List only the kinds known to be microphones. Audio/Source/Internal
		// is a part of another source, and a recorder may not get linked to
		// Audio/Duplex but to another microphone instead. A speaker's monitor
		// is not a microphone, even when it is the default source.
		if class != "Audio/Source" && class != "Audio/Source/Virtual" ||
			p["device.class"] == "monitor" || strings.HasSuffix(id, ".monitor") || !isTarget(id) {
			continue
		}
		// Any program can name a node. Show no terminal controls from it.
		name, err := clean(string(p["node.description"]))
		if err != nil {
			name, err = clean(id)
		}
		if err != nil {
			name = strconv.Quote(id)
		}
		if r := []rune(name); len(r) > maxName {
			name = string(r[:maxName-1]) + "…"
		}
		found.list = append(found.list, Input{ID: id, Name: name})
	}
	if found.defaults {
		found.def = ""
	}
	return found, nil
}

// isTarget reports whether pw-record --target takes this node name as a name.
// It reads auto as no target at all, 0 as no link and a number as a serial.
// Decoding JSON replaces invalid text, so such a name is not the node's own.
func isTarget(name string) bool {
	return name != "" && name != "auto" && !strings.ContainsRune(name, utf8.RuneError) &&
		!number.MatchString(strings.TrimSpace(name))
}
