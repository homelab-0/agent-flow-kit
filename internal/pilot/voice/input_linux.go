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
// unplugging and restarts. Name is for people.
type Input struct{ ID, Name string }

const maxGraph = 32 << 20

var (
	errNoList   = errors.New("could not list microphones. Check that PipeWire is running")
	pipewireEnv = []string{"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "PIPEWIRE_RUNTIME_DIR", "PIPEWIRE_REMOTE"}
	// What Lua, and so WirePlumber, may read as a number.
	number = regexp.MustCompile(`^[-+]?(0[xX][[:xdigit:].]+([pP][-+]?\d+)?|[\d.]+([eE][-+]?\d+)?)$`)
)

// Inputs lists the microphones PipeWire knows, the default one first. It
// asks for the device list only and records nothing.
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
	case count == 0:
		return Input{}, errors.New("no default microphone. Connect one or choose it in your sound settings")
	case count > 1 || found.defaults:
		return Input{}, errors.New("cannot tell which microphone is the default. Choose another one in your sound settings")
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
	defaults bool           // there are several different defaults
	names    map[string]int // how many nodes a recorder could take for this target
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

func parseInputs(graph []byte) (found devices, err error) {
	var objects []struct {
		Type string
		Info struct{ Props map[string]any }
		// Metadata objects have these beside info.
		Props    map[string]any
		Metadata []struct {
			Key   string
			Value json.RawMessage
		}
	}
	if err := json.Unmarshal(graph, &objects); err != nil {
		return devices{}, err
	}
	found.names = map[string]int{}
	for _, o := range objects {
		if o.Props["metadata.name"] == "default" {
			for _, m := range o.Metadata {
				var v struct{ Name string }
				if m.Key == "default.audio.source" && json.Unmarshal(m.Value, &v) == nil {
					found.defaults = found.defaults || found.def != "" && found.def != v.Name
					found.def = v.Name
				}
			}
		}
		p := o.Info.Props
		class, _ := p["media.class"].(string)
		id, _ := p["node.name"].(string)
		if o.Type != "PipeWire:Interface:Node" {
			continue
		}
		// WirePlumber takes the first node that delivers sound and has the
		// target as its name or object path.
		if !strings.Contains(class, "Sink") && !strings.Contains(class, "Input") {
			found.names[id]++
			if path, _ := p["object.path"].(string); path != id {
				found.names[path]++
			}
		}
		// A speaker's monitor is not a microphone, even when it is the
		// default source.
		if class != "Audio/Source" && !strings.HasPrefix(class, "Audio/Source/") && class != "Audio/Duplex" ||
			p["device.class"] == "monitor" || strings.HasSuffix(id, ".monitor") || !isTarget(id) {
			continue
		}
		// Any program can name a node. Show no terminal controls from it.
		in := Input{ID: id, Name: strconv.Quote(id)}
		description, _ := p["node.description"].(string)
		for _, text := range []string{description, id} {
			if name, err := clean(text); err == nil {
				in.Name = name
				break
			}
		}
		found.list = append(found.list, in)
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
