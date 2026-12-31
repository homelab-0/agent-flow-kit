package hotkey

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// sway is the path of its socket.
type sway string

// The kinds of messages to Sway, and an event about its workspaces.
const (
	swayRun, swaySubscribe, swayVersion, swayModes, swayConfig = 0, 2, 7, 8, 9

	swayWorkspace = 1<<31 | 0
)

func swaySend(to io.Writer, kind uint32, body string) error {
	m := binary.NativeEndian.AppendUint32([]byte("i3-ipc"), uint32(len(body)))
	_, err := to.Write(append(binary.NativeEndian.AppendUint32(m, kind), body...))
	return err
}

func swayRead(from io.Reader) (kind uint32, body []byte, err error) {
	head := make([]byte, 14)
	if _, err = io.ReadFull(from, head); err != nil {
		return 0, nil, err
	}
	size := binary.NativeEndian.Uint32(head[6:])
	if !bytes.HasPrefix(head, []byte("i3-ipc")) || size > 8<<20 {
		return 0, nil, errors.New("this isn't Sway")
	}
	body = make([]byte, size)
	_, err = io.ReadFull(from, body)
	return binary.NativeEndian.Uint32(head[10:]), body, err
}

func (s sway) ask(ctx context.Context, kind uint32, body string, answer any) error {
	conn, stop, err := dial(ctx, string(s))
	if err != nil {
		return err
	}
	defer conn.Close()
	defer stop()
	if err := swaySend(conn, kind, body); err != nil {
		return late(err)
	}
	_, reply, err := swayRead(conn)
	if err != nil {
		return late(err)
	}
	return json.Unmarshal(reply, answer)
}

// taken reads the configuration that Sway has loaded, because Sway doesn't list its
// bindings. One that was added later with swaymsg can't be seen.
func (s sway) taken(ctx context.Context, k Key) (string, error) {
	var loaded struct{ Config string }
	var version struct {
		File string `json:"loaded_config_file_name"`
	}
	if err := errors.Join(s.ask(ctx, swayConfig, "", &loaded), s.ask(ctx, swayVersion, "", &version)); err != nil {
		return "", err
	}
	r := swayReader{k: k, seen: map[string]bool{version.File: true}}
	r.read(loaded.Config, filepath.Dir(version.File))
	if r.by == "" && r.unread != "" {
		return "", fmt.Errorf("%w: Sway's configuration includes %s, which AFK can't read", ErrUnknown, shown(r.unread))
	}
	return r.by, nil
}

// swayReader looks for a key in a configuration.
type swayReader struct {
	k          Key
	seen       map[string]bool
	set        []string // names and values, the longest name first, as Sway replaces them
	by, unread string
}

func (r *swayReader) read(config, dir string) {
	var blocks []string
	for line := range strings.Lines(strings.ReplaceAll(config, "\\\n", "")) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if before, open := strings.CutSuffix(line, "{"); open {
			blocks = append(blocks, before)
			continue
		} else if line == "}" {
			blocks = blocks[:max(0, len(blocks)-1)]
			continue
		}
		words := strings.Fields(strings.Join(blocks, " ") + " " + line)
		if words[0] == "set" && len(words) > 2 {
			value := strings.Trim(strings.NewReplacer(r.set...).Replace(strings.Join(words[2:], " ")), `"'`)
			at := 0
			for at < len(r.set) && len(r.set[at]) > len(words[1]) {
				at += 2
			}
			if i := slices.Index(r.set, words[1]); i >= 0 && i%2 == 0 {
				r.set[i+1] = value
			} else {
				r.set = slices.Insert(r.set, at, words[1], value)
			}
			continue
		}
		words = strings.Fields(strings.NewReplacer(r.set...).Replace(strings.Join(words, " ")))
		if len(words) > 1 && words[0] == "include" {
			r.include(strings.Join(words[1:], " "), dir)
		}
		// In a mode the name comes first, which can have spaces.
		at := slices.IndexFunc(words, func(w string) bool { return w == "bindsym" || w == "bindcode" })
		if at < 0 || (at > 0 && words[0] != "mode") {
			continue
		}
		code := words[at] == "bindcode"
		for at++; at < len(words) && strings.HasPrefix(words[at], "--"); at++ {
		}
		if at < len(words) && r.by == "" && r.same(words[at], code) {
			r.by = shown(strings.Join(words[at+1:], " "))
		}
	}
}

func (r *swayReader) include(path, dir string) {
	if strings.HasPrefix(path, "~/") {
		path = "$HOME" + path[1:]
	}
	full := os.ExpandEnv(strings.Trim(path, `"'`))
	if !filepath.IsAbs(full) {
		full = filepath.Join(dir, full)
	}
	files, err := filepath.Glob(full)
	if err != nil || strings.ContainsAny(path, "`(") || strings.Contains(strings.Trim(path, `"'`), " ") {
		r.unread = path
		return
	}
	for _, file := range files {
		if real, err := filepath.EvalSymlinks(file); err == nil {
			file = real
		}
		if r.seen[file] {
			continue
		}
		r.seen[file] = true
		text, err := os.ReadFile(file)
		if err != nil {
			r.unread = file
		}
		r.read(string(text), filepath.Dir(file))
	}
}

// same reports whether a combination in the configuration is the key. Sway also takes
// the name that a key has with Shift, then without naming Shift.
func (r *swayReader) same(combination string, code bool) bool {
	about, _ := find(r.k.Name)
	mask, keys := 0, []string{}
	for _, word := range strings.Split(strings.ToLower(strings.Trim(combination, `"'`)), "+") {
		bit := map[string]int{"shift": 1, "ctrl": 4, "control": 4, "mod1": 8, "alt": 8, "mod4": 64, "super": 64}[word]
		mask |= bit
		if bit == 0 && !strings.HasPrefix(word, "group") {
			keys = append(keys, word)
		}
	}
	return slices.ContainsFunc(keys, func(key string) bool { // several are pressed together
		if !code && slices.Contains(strings.Fields(strings.ToLower(about.upper)), key) {
			return r.k.Shift && mask|1 == r.k.modmask()
		}
		return mask == r.k.modmask() && (code && key == strconv.Itoa(about.code) || !code && slices.Contains(strings.Fields(strings.ToLower(about.syms)), key))
	})
}

// commands runs one command for each key in each mode, so that the keys work in all.
// With --inhibited a binding also works when a program asked for the keyboard, and to
// Sway it is another binding than the same key without it. So it never replaces one.
func (s sway) commands(ctx context.Context, actions []Action, what func(Action) (string, error)) (failed error) {
	var modes []string
	if err := s.ask(ctx, swayModes, "", &modes); err != nil {
		return err
	}
	var all []string
	for _, mode := range modes {
		if strings.ContainsAny(mode, "\"'\\$") {
			continue
		}
		for _, a := range actions {
			command, err := what(a)
			if err != nil {
				return err
			}
			all = append(all, fmt.Sprintf(`mode "%s" %s`, mode, command))
		}
	}
	var replies []struct {
		Success bool
		Error   string
	}
	if err := s.ask(ctx, swayRun, strings.Join(all, "; "), &replies); err != nil {
		return err
	}
	for _, r := range replies {
		// What the loaded configuration removed already doesn't have to be given back.
		if !r.Success && !strings.HasPrefix(r.Error, "Could not find binding") {
			return fmt.Errorf("Sway refused a key: %s", shown(r.Error))
		}
	}
	if len(replies) != len(all) {
		return errors.New("Sway refused a key")
	}
	return nil
}

// sway is a binding as Sway takes it. One with --locked works locked and unlocked, and
// is another one than without, so it is removed with the same words.
func (a Action) sway(verb string, flags string) string {
	name := a.Key.xkb()
	if a.Locked {
		flags += " --locked"
	}
	if code, ok := strings.CutPrefix(name, "code:"); ok {
		verb, name = verb+"code", code
	} else {
		verb += "sym"
	}
	return verb + " " + flags + " " + a.Key.join("Mod4", "Ctrl", "Mod1", "Shift", "+", name)
}

func (s sway) claim(ctx context.Context, actions []Action) error {
	for _, a := range actions {
		if by, err := s.taken(ctx, a.Key); err != nil {
			return err
		} else if by != "" {
			return taken(a.Key, by)
		}
	}
	err := s.commands(ctx, actions, func(a Action) (string, error) {
		run, err := a.command()
		return a.sway("bind", "--no-warn --no-repeat --inhibited") + " exec " + run, err
	})
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regret)
		defer cancel()
		_ = s.release(ctx, actions)
	}
	return err
}

// release leaves a key that the configuration uses now. The binding there is the person's.
func (s sway) release(ctx context.Context, actions []Action) error {
	var ours []Action
	for _, a := range actions {
		if by, err := s.taken(ctx, a.Key); err != nil {
			return err
		} else if by == "" {
			ours = append(ours, a)
		}
	}
	if len(ours) == 0 {
		return nil
	}
	return s.commands(ctx, ours, func(a Action) (string, error) { return a.sway("unbind", "--inhibited"), nil })
}

func (s sway) listen(ctx context.Context) (net.Conn, func(*bufio.Reader) error, error) {
	conn, stop, err := dial(ctx, string(s))
	if err != nil {
		return nil, nil, err
	}
	var answer struct{ Success bool }
	if err = swaySend(conn, swaySubscribe, `["workspace"]`); err == nil {
		var reply []byte
		if _, reply, err = swayRead(conn); err == nil {
			err = json.Unmarshal(reply, &answer)
		}
	}
	stop()
	if err != nil || !answer.Success {
		_ = conn.Close()
		return nil, nil, late(err)
	}
	return conn, func(in *bufio.Reader) error {
		for {
			var event struct{ Change string }
			kind, body, err := swayRead(in)
			if err != nil {
				return err
			}
			if json.Unmarshal(body, &event) == nil && kind == swayWorkspace && event.Change == "reload" {
				return nil
			}
		}
	}, nil
}
