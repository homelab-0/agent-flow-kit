package harnessfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// ExtSchema is the JSON schema name of an ExtReport.
const ExtSchema = "afk-harness-extensions/1"

// Scopes of an extension.
const (
	ScopeUser    = "user"
	ScopeProject = "project"
)

// How AFK turns an extension on and off.
const (
	// SwitchCommand runs the CLI's own command (claude plugin disable).
	SwitchCommand = "command"
	// SwitchMove takes the extension out of the CLI's files into AFK's
	// state, and puts it back as it was.
	SwitchMove = "move"
)

// ExtTarget is one installed CLI and the extension kinds its module
// declares, with user paths resolved (harness.Manifest.ExtensionsIn).
type ExtTarget struct {
	Harness string
	Display string
	Kinds   []harness.Extension
}

// Runner runs one of a CLI's own commands in dir and returns what it
// printed on stdout.
type Runner func(ctx context.Context, dir string, argv []string) ([]byte, error)

// Ext is one extension of a CLI.
type Ext struct {
	Harness string `json:"harness"`
	Kind    string `json:"kind"`
	// Format is how the module keeps this kind (harness.ExtensionFormats).
	Format string `json:"format"`
	Scope  string `json:"scope"`
	// Name is what on and off take: a file's path in its folder without
	// the extension, a plugin's id, a hook's event, matcher and a short
	// hash of what it runs.
	Name string `json:"name"`
	On   bool   `json:"on"`
	// Switch is how AFK turns it on and off: command, move, or "" when
	// it can't.
	Switch string `json:"switch"`
	// Run is the command a hook or status line runs, as written.
	Run string `json:"run,omitempty"`
	// Path is where it is, or was before AFK took it out.
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	// Off is when AFK took it out.
	Off string `json:"off_since,omitempty"`
}

// ExtHarness is one CLI's extensions.
type ExtHarness struct {
	Harness  string              `json:"harness"`
	Display  string              `json:"display"`
	Items    []Ext               `json:"items"`
	Kinds    []harness.Extension `json:"kinds"`
	Problems []string            `json:"problems,omitempty"`
}

// ExtReport is every CLI's extensions.
type ExtReport struct {
	Schema    string       `json:"schema"`
	Repo      string       `json:"repo,omitempty"`
	Harnesses []ExtHarness `json:"harnesses"`
	// Unsupported are installed CLIs whose module declares no extensions.
	Unsupported []string `json:"unsupported"`
}

// parkedExt is an extension AFK took out of a CLI's files.
type parkedExt struct {
	Harness string `json:"harness"`
	Kind    string `json:"kind"`
	Format  string `json:"format"`
	Scope   string `json:"scope"`
	Name    string `json:"name"`
	// Source is the file it was in (or was, for a files kind); Repo the
	// repository of a project one.
	Source string `json:"source"`
	Repo   string `json:"repo,omitempty"`
	// Stored is the copy in AFK's state, for a files kind.
	Stored string `json:"stored,omitempty"`
	// Key, Event, Matcher and Value are a key kind's place and value.
	Key     string          `json:"key,omitempty"`
	Event   string          `json:"event,omitempty"`
	Matcher string          `json:"matcher,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	// Group, Pos, Alone and Siblings are where a hook or array element
	// was, so it goes back there (see entry).
	Group    *int   `json:"group,omitempty"`
	Pos      *int   `json:"pos,omitempty"`
	Alone    bool   `json:"alone,omitempty"`
	Siblings string `json:"siblings,omitempty"`
	// Rank orders the parked hooks that go back at the same place in
	// the same group: lower first, as they were.
	Rank int `json:"rank,omitempty"`
	// GroupRank orders the groups of their own (Alone, or a group AFK
	// emptied) that go back at the same place: lower first.
	GroupRank int `json:"group_rank,omitempty"`
	// Orders is the key order of the JSON objects at its place as the
	// file had them, so it goes back as it was written even when
	// nothing like it is left there to copy the order from.
	Orders map[string][]string `json:"orders,omitempty"`
	Run    string              `json:"run,omitempty"`
	At     string              `json:"at"`
}

type parkedState struct {
	Version int         `json:"version"`
	Parked  []parkedExt `json:"parked"`
}

func (e Env) parkedDir() string  { return filepath.Join(filepath.Dir(e.State), "parked") }
func (e Env) parkedFile() string { return filepath.Join(e.parkedDir(), "parked.json") }

func (e Env) loadParked() (parkedState, error) {
	st := parkedState{Version: 1}
	b, err := os.ReadFile(e.parkedFile())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", e.parkedFile(), err)
	}
	return st, nil
}

func (e Env) saveParked(st parkedState) error {
	if err := os.MkdirAll(e.parkedDir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteJSON(e.parkedFile(), append(b, '\n'))
}

// Extensions lists every target's extensions, on and off. It changes
// nothing; a plugin list is read by running the CLI's own list command
// (in repo, when given, so its project plugins show).
func (e Env) Extensions(ctx context.Context, targets []ExtTarget, unsupported []string, repo string, run Runner) (*ExtReport, error) {
	ps, err := e.loadParked()
	if err != nil {
		return nil, err
	}
	r := &ExtReport{Schema: ExtSchema, Repo: repo, Harnesses: []ExtHarness{}, Unsupported: unsupported}
	if r.Unsupported == nil {
		r.Unsupported = []string{}
	}
	for _, t := range targets {
		h := ExtHarness{Harness: t.Harness, Display: t.Display, Items: []Ext{}, Kinds: t.Kinds}
		for _, k := range t.Kinds {
			items, err := listKind(ctx, t.Harness, k, repo, run)
			if err != nil {
				h.Problems = append(h.Problems, fmt.Sprintf("%s: %v", k.Kind, err))
			}
			h.Items = append(h.Items, items...)
		}
		for _, p := range ps.Parked {
			if p.Harness != t.Harness || !parkedHere(p, t, repo) {
				continue
			}
			h.Items = append(h.Items, Ext{Harness: p.Harness, Kind: p.Kind, Format: p.Format, Scope: p.Scope, Name: p.Name,
				Switch: SwitchMove, Run: p.Run, Path: p.Source, Off: p.At})
		}
		// After the parked ones: a file a settings entry loads stays
		// hidden while that entry is off too.
		h.Items = dropLoadedBySettings(h.Items)
		sort.SliceStable(h.Items, func(i, j int) bool {
			a, b := h.Items[i], h.Items[j]
			if a.Kind != b.Kind {
				return slices.Index(harness.ExtensionKinds, a.Kind) < slices.Index(harness.ExtensionKinds, b.Kind)
			}
			if a.Scope != b.Scope {
				return a.Scope == ScopeUser
			}
			return a.Name < b.Name
		})
		r.Harnesses = append(r.Harnesses, h)
	}
	return r, nil
}

// dropLoadedBySettings leaves out a plugin file that a settings file
// loads by its file:// URL: it is listed once, as that settings entry,
// so turning it off changes the setting and not the file it points at.
func dropLoadedBySettings(items []Ext) []Ext {
	loaded := map[string]bool{}
	for _, x := range items {
		if x.Format == "json-array" && strings.HasPrefix(x.Name, "file://") {
			if p := fileURLPath(x.Name, runtime.GOOS); p != "" {
				loaded[filepath.Clean(filepath.FromSlash(p))] = true
			}
		}
	}
	if len(loaded) == 0 {
		return items
	}
	out := items[:0]
	for _, x := range items {
		if x.Format == "files" && x.Off == "" && loaded[filepath.Clean(x.Path)] {
			continue
		}
		out = append(out, x)
	}
	return out
}

// parkedHere says a parked extension belongs in this listing: a user
// one whose kind the module still declares, a project one of this
// repository.
func parkedHere(p parkedExt, t ExtTarget, repo string) bool {
	declared := false
	for _, k := range t.Kinds {
		declared = declared || k.Kind == p.Kind && k.Format == p.Format
	}
	if !declared {
		return false
	}
	if p.Scope == ScopeUser {
		return true
	}
	return repo != "" && p.Repo == repo
}

// places is every file or folder of a kind, with its scope: the user
// ones, then the repository's.
type place struct{ scope, path string }

func userDirs(k harness.Extension) []string {
	var out []string
	for _, d := range strings.Split(k.Dir, "|") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}

func dirPlaces(k harness.Extension, repo string) []place {
	var out []place
	for _, d := range userDirs(k) {
		out = append(out, place{ScopeUser, d})
	}
	if repo != "" {
		for _, d := range strings.Split(k.ProjectDir, "|") {
			if d = strings.TrimSpace(d); d != "" {
				out = append(out, place{ScopeProject, filepath.Join(repo, filepath.FromSlash(d))})
			}
		}
	}
	return out
}

func filePlaces(k harness.Extension, repo string) []place {
	var out []place
	for _, f := range strings.Split(k.File, "|") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, place{ScopeUser, f})
		}
	}
	if repo != "" {
		for _, f := range k.ProjectFiles {
			out = append(out, place{ScopeProject, filepath.Join(repo, filepath.FromSlash(f))})
		}
	}
	return out
}

func listKind(ctx context.Context, cli string, k harness.Extension, repo string, run Runner) ([]Ext, error) {
	var out []Ext
	var problems []string
	switch k.Format {
	case "files", "folders":
		seen := map[string]bool{}
		for _, pl := range dirPlaces(k, repo) {
			if fi, err := os.Stat(pl.path); err != nil || !fi.IsDir() {
				continue
			}
			var names map[string]string
			var err error
			if k.Format == "files" {
				names, err = filesIn(pl.path, k.Ext)
			} else {
				names, err = foldersIn(pl.path, k.Marker)
			}
			if err != nil {
				problems = append(problems, err.Error())
			}
			for n, p := range names {
				if seen[p] {
					continue
				}
				seen[p] = true
				x := Ext{Harness: cli, Kind: k.Kind, Format: k.Format, Scope: pl.scope, Name: n, On: true, Path: p}
				if k.Format == "files" && !k.ListOnly {
					x.Switch = SwitchMove
				}
				out = append(out, x)
			}
		}
	case "claude-hooks", "json-key", "json-array", "toml-key":
		for _, pl := range filePlaces(k, repo) {
			b, err := os.ReadFile(pl.path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			doc, _, err := decode(docFormat(k), b)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", pl.path, err))
				continue
			}
			state := hookState(k)
			for _, en := range entries(k, doc) {
				x := Ext{Harness: cli, Kind: k.Kind, Format: k.Format, Scope: pl.scope, Name: en.name, On: true, Switch: SwitchMove, Run: en.run, Path: pl.path}
				if k.ListOnly {
					x.Switch = ""
				}
				if on, ok := state[fmt.Sprintf("%s:%s:%d:%d", pl.path, snake(en.event), en.group, en.pos)]; ok {
					x.On = on
				}
				out = append(out, x)
			}
		}
	case "toml-tables", "json-tables":
		for _, pl := range filePlaces(k, repo) {
			b, err := os.ReadFile(pl.path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			if len(bytes.TrimSpace(b)) == 0 {
				continue
			}
			doc, _, err := decode(strings.TrimSuffix(k.Format, "-tables"), b)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", pl.path, err))
				continue
			}
			var v any = doc
			if k.Key != "." {
				v, _ = lookup(doc, strings.Split(k.Key, "."))
			}
			tables, _ := v.(map[string]any)
			for name, t := range tables {
				// Only an object (a table) is one; "$schema" or a version
				// beside them isn't.
				tm, ok := t.(map[string]any)
				if !ok {
					continue
				}
				on := true
				if en, ok := tm["enabled"].(bool); ok {
					on = en
				}
				out = append(out, Ext{Harness: cli, Kind: k.Kind, Format: k.Format, Scope: pl.scope, Name: name, On: on, Path: pl.path})
			}
		}
	case "claude-plugins":
		if run == nil {
			return nil, nil
		}
		dir := repo
		b, err := run(ctx, dir, k.List)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", strings.Join(k.List, " "), err)
		}
		// Claude Code prints id and scope; Copilot CLI name and source.
		var ps []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Version string `json:"version"`
			Scope   string `json:"scope"`
			Source  string `json:"source"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(b, &ps); err != nil {
			return nil, fmt.Errorf("%s printed something AFK can't read: %v", strings.Join(k.List, " "), err)
		}
		for _, p := range ps {
			if p.ID == "" {
				p.ID = p.Name
			}
			if p.Scope == "" {
				p.Scope = p.Source
			}
			if p.ID == "" {
				continue
			}
			x := Ext{Harness: cli, Kind: k.Kind, Format: k.Format, Scope: p.Scope, Name: p.ID, On: p.Enabled, Version: p.Version}
			if x.Version == "unknown" {
				x.Version = ""
			}
			if len(k.Enable) > 0 {
				x.Switch = SwitchCommand
			}
			out = append(out, x)
		}
	}
	if len(problems) > 0 {
		return out, errors.New(strings.Join(problems, "; "))
	}
	return out, nil
}

// hookState is which hooks the CLI's state table says it runs, by the
// table's key ("<file>:<event>:<group>:<hook>"): true unless its
// enabled is false. Empty when the kind has no state table.
func hookState(k harness.Extension) map[string]bool {
	out := map[string]bool{}
	if k.StateFile == "" || k.StateTable == "" {
		return out
	}
	b, err := os.ReadFile(k.StateFile)
	if err != nil {
		return out
	}
	doc, _, err := decode("toml", b)
	if err != nil {
		return out
	}
	v, _ := lookup(doc, strings.Split(k.StateTable, "."))
	tables, _ := v.(map[string]any)
	for key, t := range tables {
		tm, _ := t.(map[string]any)
		on := true
		if en, ok := tm["enabled"].(bool); ok {
			on = en
		}
		out[key] = on
	}
	return out
}

// snake is an event name as Codex keys it: PreToolUse, pre_tool_use.
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func docFormat(k harness.Extension) string {
	if k.Format == "toml-key" {
		return "toml"
	}
	return "json"
}

// filesIn is every file under dir with one of exts, by its path from
// dir without the extension ("/" between folders). A symlink counts
// when it leads to a regular file.
func filesIn(dir string, exts []string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(d.Name())
		if !slices.Contains(exts, ext) || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		out[strings.TrimSuffix(filepath.ToSlash(rel), ext)] = p
		return nil
	})
	return out, err
}

// foldersIn is every folder in dir that holds marker.
func foldersIn(dir, marker string) (map[string]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range ents {
		p := filepath.Join(dir, d.Name())
		if fi, err := os.Stat(filepath.Join(p, marker)); err == nil && fi.Mode().IsRegular() {
			out[d.Name()] = p
		}
	}
	return out, nil
}

// entry is one extension in a settings file.
type entry struct {
	name, run      string
	event, matcher string
	value          any
	// group is a hook's group in its event, pos its place in the group
	// (or an array element's place in the array); -1 when not known.
	// alone is a hook that is its group's only one; siblings a hash of
	// the group's other hooks, which is how the group is found again.
	group, pos int
	siblings   string
	alone      bool
}

func shortHash(v any) string {
	b, _ := json.Marshal(norm(v)) // map keys are sorted
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:3])
}

// runOf is the command an extension's value runs, as far as it says.
func runOf(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, e := range x {
			parts = append(parts, fmt.Sprint(e))
		}
		return strings.Join(parts, " ")
	case map[string]any:
		if c, ok := x["command"].(string); ok {
			return c
		}
		if t, ok := x["type"].(string); ok {
			return "(" + t + ")"
		}
	}
	return ""
}

// entries are a key kind's extensions in a decoded file.
func entries(k harness.Extension, doc map[string]any) []entry {
	var out []entry
	switch k.Format {
	case "claude-hooks":
		events, _ := doc["hooks"].(map[string]any)
		names := make([]string, 0, len(events))
		for ev := range events {
			names = append(names, ev)
		}
		sort.Strings(names)
		for _, ev := range names {
			groups, _ := events[ev].([]any)
			for gi, g := range groups {
				gm, _ := g.(map[string]any)
				matcher, _ := gm["matcher"].(string)
				hs, _ := gm["hooks"].([]any)
				for hi, h := range hs {
					name := ev
					if matcher != "" {
						name += "[" + matcher + "]"
					}
					others := slices.Delete(slices.Clone(hs), hi, hi+1)
					out = append(out, entry{name: name + "#" + shortHash(h), run: runOf(h), event: ev, matcher: matcher, value: h, group: gi, pos: hi, alone: len(hs) == 1, siblings: shortHash(others)})
				}
			}
		}
	case "json-key", "toml-key":
		path := strings.Split(k.Key, ".")
		if v, ok := lookup(doc, path); ok {
			out = append(out, entry{name: path[len(path)-1], run: runOf(v), value: v, group: -1, pos: -1})
		}
	case "json-array":
		if v, ok := lookup(doc, strings.Split(k.Key, ".")); ok {
			arr, _ := v.([]any)
			for i, e := range arr {
				// A string, or a [name, options] pair (OpenCode takes
				// both); the whole element is what is parked.
				name, _ := e.(string)
				if t, ok := e.([]any); ok && len(t) > 0 {
					name, _ = t[0].(string)
				}
				if name != "" {
					out = append(out, entry{name: name, value: e, group: -1, pos: i})
				}
			}
		}
	}
	return out
}

// ExtChange is one extension turned on or off.
type ExtChange struct {
	Harness string `json:"harness"`
	Kind    string `json:"kind"`
	Scope   string `json:"scope"`
	Name    string `json:"name"`
	On      bool   `json:"on"`
	// Already is true when it was already that way and nothing changed.
	Already bool   `json:"already,omitempty"`
	Path    string `json:"path"`
	Backup  string `json:"backup,omitempty"`
	Stored  string `json:"stored,omitempty"`
	Ran     string `json:"ran,omitempty"`
}

// FindExt picks the extension to turn on (or off) by kind and name in
// a listing. Only those not already that way count, so a parked one and
// one made since by the same name are told apart. scope and path ("" for
// any) pick between the rest; copies that are the same hook in the same
// file are one.
func FindExt(h ExtHarness, kind, name, scope, path string, on bool) (Ext, error) {
	var named, hits []Ext
	for _, x := range h.Items {
		if x.Kind != kind || x.Name != name || scope != "" && x.Scope != scope || path != "" && x.Path != path {
			continue
		}
		named = append(named, x)
		if x.On != on {
			hits = append(hits, x)
		}
	}
	if len(hits) == 0 && len(named) > 0 {
		// Already that way: SwitchExt says so.
		hits = named
	}
	switch {
	case len(hits) == 0:
		return Ext{}, fmt.Errorf("%s has no %s called %s", h.Harness, kind, name)
	case len(hits) > 1 && !slices.ContainsFunc(hits[1:], func(x Ext) bool { return x.Path != hits[0].Path || x.Scope != hits[0].Scope || x.On != hits[0].On }):
		return hits[0], nil
	case len(hits) > 1:
		var where []string
		for _, x := range hits {
			where = append(where, x.Scope+" "+x.Path)
		}
		return Ext{}, fmt.Errorf("%s has more than one %s called %s (%s); say which with --scope or --path", h.Harness, kind, name, strings.Join(where, ", "))
	}
	return hits[0], nil
}

// SwitchExt turns one listed extension on or off, the way its kind
// allows: the CLI's own command, or AFK moving it out of the CLI's files
// into its state and back.
func (e Env) SwitchExt(ctx context.Context, t ExtTarget, x Ext, on bool, run Runner, repo string) (*ExtChange, error) {
	ch := &ExtChange{Harness: x.Harness, Kind: x.Kind, Scope: x.Scope, Name: x.Name, On: on, Path: x.Path}
	if x.On == on {
		ch.Already = true
		return ch, nil
	}
	k, ok := kindOf(t, x)
	if !ok {
		return nil, fmt.Errorf("%s's module no longer declares its %s", t.Harness, x.Kind)
	}
	switch x.Switch {
	case SwitchCommand:
		argv := k.Disable
		if on {
			argv = k.Enable
		}
		argv = fill(argv, map[string]string{"id": x.Name, "scope": x.Scope})
		ch.Ran = strings.Join(argv, " ")
		if run == nil {
			return nil, errors.New("no way to run " + ch.Ran)
		}
		if _, err := run(ctx, repo, argv); err != nil {
			return nil, fmt.Errorf("%s: %v", ch.Ran, err)
		}
		return ch, nil
	case SwitchMove:
		l, err := e.lock()
		if err != nil {
			return nil, err
		}
		defer l.Release()
		if on {
			return ch, e.unpark(t, k, x, ch)
		}
		return ch, e.park(t, k, x, repo, ch)
	}
	return nil, fmt.Errorf("AFK can't turn %s's %s %s on or off; %s", t.Harness, x.Kind, x.Name, orNote(k.Note, "do it in "+t.Display))
}

func orNote(note, other string) string {
	if note != "" {
		return note
	}
	return other
}

func fill(argv []string, vals map[string]string) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		for k, v := range vals {
			a = strings.ReplaceAll(a, "{"+k+"}", v)
		}
		out[i] = a
	}
	return out
}

// kindOf is the declared kind an extension came from.
func kindOf(t ExtTarget, x Ext) (harness.Extension, bool) {
	for _, k := range t.Kinds {
		if k.Kind == x.Kind && k.Format == x.Format {
			return k, true
		}
	}
	return harness.Extension{}, false
}

// park takes an extension out of the CLI's files into AFK's state.
func (e Env) park(t ExtTarget, k harness.Extension, x Ext, repo string, ch *ExtChange) error {
	ps, err := e.loadParked()
	if err != nil {
		return err
	}
	now := e.now().UTC().Format(time.RFC3339)
	p := parkedExt{Harness: t.Harness, Kind: x.Kind, Format: k.Format, Scope: x.Scope, Name: x.Name, Source: x.Path, Run: x.Run, At: now}
	if x.Scope == ScopeProject {
		p.Repo = repo
	}
	if k.Format == "files" {
		stored := filepath.Join(e.parkedDir(), "files", t.Harness, time.Now().UTC().Format("20060102T150405.000000000Z"), filepath.Base(x.Path))
		if err := moveFile(x.Path, stored); err != nil {
			return err
		}
		p.Stored, ch.Stored = stored, stored
		ps.Parked = append(ps.Parked, p)
		if err := e.saveParked(ps); err != nil {
			// Put it back: a file AFK can't find again is worse than one
			// left on.
			if berr := moveFile(stored, x.Path); berr != nil {
				return fmt.Errorf("%w; the file is at %s", err, stored)
			}
			return err
		}
		return nil
	}
	return e.editEntry(t, k, x.Path, nil, func(doc map[string]any, orders map[string][]string) error {
		en, ok := findEntry(k, doc, x.Name)
		if !ok {
			return fmt.Errorf("%s is no longer in %s", x.Name, x.Path)
		}
		if k.Format == "toml-key" {
			if _, err := tomlValue(en.value); err != nil {
				return fmt.Errorf("AFK couldn't put %s back as it is (%v), so it was left on", x.Name, err)
			}
		}
		keep := en.value
		if k.Format == "toml-key" {
			keep = tomlFloats(keep)
		}
		v, err := json.Marshal(keep)
		if err != nil {
			return err
		}
		p.Key, p.Event, p.Matcher, p.Value, p.Alone, p.Siblings = k.Key, en.event, en.matcher, v, en.alone, en.siblings
		p.Orders = ordersUnder(orders, entryPlace(k, en.event))
		if en.group >= 0 {
			p.Group = &en.group
		}
		if en.pos >= 0 {
			p.Pos = &en.pos
		}
		before := hookGroups(k, doc, en.event)
		removeEntry(k, doc, en)
		f := followGroups(ps.Parked, t.Harness, x.Path, k.Format, en.event, before, hookGroups(k, doc, en.event), hookOp{group: en.group, pos: en.pos})
		p.Rank, p.GroupRank = f.rank, f.groupRank
		if f.token != "" {
			p.Siblings = f.token
		}
		return nil
	}, ch, func() error {
		ps.Parked = append(ps.Parked, p)
		return e.saveParked(ps)
	})
}

// unpark puts a parked extension back where it was.
func (e Env) unpark(t ExtTarget, k harness.Extension, x Ext, ch *ExtChange) error {
	ps, err := e.loadParked()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(ps.Parked, func(p parkedExt) bool {
		return p.Harness == t.Harness && p.Kind == x.Kind && p.Format == x.Format && p.Scope == x.Scope && p.Name == x.Name && p.Source == x.Path
	})
	if i < 0 {
		return fmt.Errorf("AFK has no record of taking %s out of %s", x.Name, x.Path)
	}
	p := ps.Parked[i]
	rest := slices.Delete(slices.Clone(ps.Parked), i, i+1)
	if p.Format == "files" {
		if !exists(p.Stored) {
			// Its copy is gone (state cleared): nothing to put back, so
			// the record goes too.
			ps.Parked = rest
			if err := e.saveParked(ps); err != nil {
				return err
			}
			return fmt.Errorf("AFK's copy of %s (%s) is gone, so there is nothing to put back; AFK no longer lists it", x.Name, p.Stored)
		}
		if exists(p.Source) {
			return fmt.Errorf("%s is there again (made in %s since); AFK's copy is in %s", p.Source, t.Display, p.Stored)
		}
		if err := moveFile(p.Stored, p.Source); err != nil {
			return err
		}
		ps.Parked = rest
		if err := e.saveParked(ps); err != nil {
			_ = moveFile(p.Source, p.Stored)
			return err
		}
		_ = os.Remove(filepath.Dir(p.Stored))
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(p.Value))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("AFK's copy of %s: %w", x.Name, err)
	}
	v = numbers(v, p.Format == "toml-key")
	return e.editEntry(t, k, p.Source, p.Orders, func(doc map[string]any, _ map[string][]string) error {
		if _, ok := findEntry(k, doc, p.Name); ok {
			return fmt.Errorf("%s is in %s again (set in %s since); AFK's copy was left as it is", p.Name, p.Source, t.Display)
		}
		en := entry{event: p.Event, matcher: p.Matcher, value: v, group: -1, pos: -1, alone: p.Alone, siblings: p.Siblings}
		if p.Group != nil {
			en.group = *p.Group
		}
		if p.Pos != nil {
			en.pos = *p.Pos
		}
		before := hookGroups(k, doc, en.event)
		at, err := addEntry(k, doc, en)
		if err != nil {
			return err
		}
		followGroups(rest, t.Harness, p.Source, k.Format, en.event, before, hookGroups(k, doc, en.event), hookOp{add: true, group: at.group, pos: at.pos, oldPos: en.pos, rank: p.Rank, groupRank: p.GroupRank, siblings: p.Siblings})
		return nil
	}, ch, func() error {
		ps.Parked = rest
		return e.saveParked(ps)
	})
}

func findEntry(k harness.Extension, doc map[string]any, name string) (entry, bool) {
	for _, en := range entries(k, doc) {
		if en.name == name {
			return en, true
		}
	}
	return entry{}, false
}

// hookPlace is where addEntry put a hook: its group and its place in it.
type hookPlace struct{ group, pos int }

// groupSnap is one hook group as it stood at a moment: which group it
// is (its map), its matcher and a hash of its hooks then.
type groupSnap struct {
	id      uintptr
	matcher string
	hooks   string
}

// hookGroups is the groups of an event's hooks as they are now, for
// followGroups. The hashes are taken now, since AFK changes a group's
// hooks in place.
func hookGroups(k harness.Extension, doc map[string]any, event string) []groupSnap {
	if k.Format != "claude-hooks" {
		return nil
	}
	events, _ := doc["hooks"].(map[string]any)
	groups, _ := events[event].([]any)
	out := make([]groupSnap, len(groups))
	for i, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok || gm == nil {
			continue
		}
		matcher, _ := gm["matcher"].(string)
		hs, _ := gm["hooks"].([]any)
		out[i] = groupSnap{id: reflect.ValueOf(gm).Pointer(), matcher: matcher, hooks: shortHash(hs)}
	}
	return out
}

// goneGroup marks the parked hooks of a group AFK emptied: the first of
// them put back makes the group again, and the rest join it.
const goneGroup = "gone:"

// followGroups keeps the places of the other hooks AFK has taken out of
// an event's groups in step with a change AFK just made there, so each
// still names its own group, not one that only looks like it. A group
// is followed by identity (the same map before and after). op is the
// change: the hook taken out of group at pos (add false), or put in at
// group and pos (add true) with the rank and siblings of its record.
// Hooks that go back at the same place keep their order by rank. It
// returns the rank and siblings for the record of a hook taken out.
func followGroups(ps []parkedExt, harnessName, source, format, event string, before, after []groupSnap, op hookOp) followed {
	if format != "claude-hooks" || op.group < 0 {
		return followed{}
	}
	index := map[uintptr]int{}
	for i, g := range after {
		if g.id != 0 {
			index[g.id] = i
		}
	}
	// tracks is the index in before of the group r is still in step
	// with, if any. The others (a group of their own to make, or one
	// changed by hand) hold a slot: the place among the groups where
	// theirs goes.
	tracks := func(r *parkedExt) (int, bool) {
		g := *r.Group
		if r.Alone || strings.HasPrefix(r.Siblings, goneGroup) || g < 0 || g >= len(before) {
			return 0, false
		}
		b := before[g]
		return g, b.id != 0 && b.matcher == r.Matcher && b.hooks == r.Siblings
	}
	var recs []*parkedExt
	for i := range ps {
		r := &ps[i]
		if r.Harness == harnessName && r.Source == source && r.Format == format && r.Event == event && r.Group != nil && r.Pos != nil {
			recs = append(recs, r)
		}
	}
	set := func(r *parkedExt, group, pos int) { r.Group, r.Pos = &group, &pos }

	if !op.add {
		if op.group >= len(before) {
			return followed{}
		}
		changed := before[op.group].id
		_, still := index[changed]
		out := followed{}
		g0 := op.group
		if !still {
			b, _ := json.Marshal([]any{source, event, op.group, op.pos, time.Now().UnixNano()})
			h := sha256.Sum256(b)
			out.token = goneGroup + hex.EncodeToString(h[:12])
			for _, r := range recs {
				if _, ok := tracks(r); !ok && *r.Group == g0 {
					out.groupRank = max(out.groupRank, r.GroupRank+1)
				}
			}
		}
		for _, r := range recs {
			if _, ok := tracks(r); ok && before[*r.Group].id == changed && *r.Pos == op.pos {
				out.rank = max(out.rank, r.Rank+1)
			}
		}
		for _, r := range recs {
			g, ok := tracks(r)
			if !ok {
				s := *r.Group
				if !still {
					switch {
					case s == g0+1:
						s = g0
						r.GroupRank += out.groupRank + 1
					case s > g0+1:
						s--
					}
				}
				set(r, s, *r.Pos)
				continue
			}
			pos := *r.Pos
			if before[g].id == changed {
				switch {
				case pos == op.pos+1:
					// It was just after the one taken out: now at its
					// place, after it.
					pos--
					r.Rank += out.rank + 1
				case pos > op.pos:
					pos--
				}
			}
			n, ok := index[before[g].id]
			if !ok {
				set(r, g0, pos)
				r.Siblings, r.GroupRank = out.token, out.groupRank
				continue
			}
			set(r, n, pos)
			r.Siblings = after[n].hooks
		}
		return out
	}

	if op.group >= len(after) {
		return followed{}
	}
	n := op.group
	created := true
	for _, b := range before {
		if b.id == after[n].id {
			created = false
		}
	}
	for _, r := range recs {
		if created && strings.HasPrefix(op.siblings, goneGroup) && r.Siblings == op.siblings {
			// One of the made-again group's: it joins it, before or
			// after the one put back as it was.
			pos := 0
			if *r.Pos > op.oldPos || *r.Pos == op.oldPos && r.Rank > op.rank {
				pos = 1
			}
			r.Rank = *r.Pos*1_000_000 + r.Rank
			r.Alone, r.GroupRank = false, 0
			set(r, n, pos)
			r.Siblings = after[n].hooks
			continue
		}
		g, ok := tracks(r)
		if !ok {
			s := *r.Group
			if created && (s > n || s == n && r.GroupRank > op.groupRank) {
				s++
			}
			set(r, s, *r.Pos)
			continue
		}
		at := index[before[g].id]
		pos := *r.Pos
		if !created && at == n && (pos > op.pos || pos == op.pos && r.Rank > op.rank) {
			pos++
		}
		set(r, at, pos)
		r.Siblings = after[at].hooks
	}
	return followed{}
}

// followed is what followGroups gives the record of a hook taken out:
// its rank among those at its place, and, when its group is gone, the
// mark it shares with the others from that group and the group's rank.
type followed struct {
	rank, groupRank int
	token           string
}

// hookOp is the change followGroups follows.
type hookOp struct {
	add        bool
	group, pos int
	// For a hook put back: its record's place, rank and siblings.
	oldPos, rank, groupRank int
	siblings                string
}

// removeEntry takes en out of doc, and the event, group, array or key
// it leaves empty.
func removeEntry(k harness.Extension, doc map[string]any, en entry) {
	switch k.Format {
	case "claude-hooks":
		events, _ := doc["hooks"].(map[string]any)
		groups, _ := events[en.event].([]any)
		var keep []any
		for gi, g := range groups {
			if gi == en.group {
				gm, _ := g.(map[string]any)
				hs, _ := gm["hooks"].([]any)
				if en.pos >= 0 && en.pos < len(hs) {
					hs = slices.Delete(slices.Clone(hs), en.pos, en.pos+1)
					if len(hs) == 0 {
						continue
					}
					gm["hooks"] = hs
				}
			}
			keep = append(keep, g)
		}
		if len(keep) == 0 {
			delete(events, en.event)
		} else {
			events[en.event] = keep
		}
		if len(events) == 0 {
			delete(doc, "hooks")
		}
	case "json-key", "toml-key":
		put(doc, strings.Split(k.Key, "."), nil, true)
	case "json-array":
		path := strings.Split(k.Key, ".")
		v, _ := lookup(doc, path)
		arr, _ := v.([]any)
		if en.pos >= 0 && en.pos < len(arr) {
			arr = slices.Delete(slices.Clone(arr), en.pos, en.pos+1)
		}
		if len(arr) == 0 {
			put(doc, path, nil, true)
		} else {
			put(doc, path, arr, false)
		}
	}
}

// addEntry puts en back into doc where it was: a hook into its group
// (its own group again when it was the only one; else the first group
// with its matcher, or a new one, when its group has changed), an
// array element at its place, a key where it was.
func addEntry(k harness.Extension, doc map[string]any, en entry) (hookPlace, error) {
	none := hookPlace{group: -1, pos: -1}
	switch k.Format {
	case "claude-hooks":
		events, ok := doc["hooks"].(map[string]any)
		if !ok {
			if _, there := doc["hooks"]; there {
				return none, errors.New("hooks in the settings isn't an object")
			}
			events = map[string]any{}
			doc["hooks"] = events
		}
		groups, _ := events[en.event].([]any)
		var placed hookPlace
		newGroup := func(at int) {
			g := map[string]any{"hooks": []any{en.value}}
			if en.matcher != "" {
				g["matcher"] = en.matcher
			}
			i := min(max(at, 0), len(groups))
			events[en.event] = slices.Insert(slices.Clone(groups), i, any(g))
			placed = hookPlace{group: i, pos: 0}
		}
		if (en.alone || strings.HasPrefix(en.siblings, goneGroup)) && en.group >= 0 {
			newGroup(en.group)
			return placed, nil
		}
		into := func(gi int, gm map[string]any, at int) {
			hs, _ := gm["hooks"].([]any)
			if at < 0 || at > len(hs) {
				at = len(hs)
			}
			gm["hooks"] = slices.Insert(slices.Clone(hs), at, en.value)
			placed = hookPlace{group: gi, pos: at}
		}
		// Its group is the one at its place with its matcher and the
		// hooks it was taken from. AFK keeps that place in step with its
		// own changes (followGroups); when the group there isn't that one
		// (changed by hand since), a group of its own just after runs it
		// the same way, rather than a guess at which alike group it was.
		if en.group >= 0 && en.group < len(groups) {
			gm, _ := groups[en.group].(map[string]any)
			matcher, _ := gm["matcher"].(string)
			hs, _ := gm["hooks"].([]any)
			if gm != nil && matcher == en.matcher && en.siblings != "" && shortHash(hs) == en.siblings {
				into(en.group, gm, en.pos)
				return placed, nil
			}
		}
		if en.group >= 0 {
			newGroup(en.group + 1)
			return placed, nil
		}
		newGroup(len(groups))
		return placed, nil
	case "json-key", "toml-key":
		path := strings.Split(k.Key, ".")
		if err := parentsAreObjects(doc, path); err != nil {
			return none, err
		}
		put(doc, path, en.value, false)
	case "json-array":
		path := strings.Split(k.Key, ".")
		if err := parentsAreObjects(doc, path); err != nil {
			return none, err
		}
		v, _ := lookup(doc, path)
		arr, ok := v.([]any)
		if v != nil && !ok {
			return none, fmt.Errorf("%s in the settings isn't a list", k.Key)
		}
		at := en.pos
		if at < 0 || at > len(arr) {
			at = len(arr)
		}
		put(doc, path, slices.Insert(slices.Clone(arr), at, en.value), false)
	}
	return none, nil
}

// parentsAreObjects says each key above the last of path is an object
// or not there, so putting a value at path overwrites nothing else (not
// even a null someone set).
func parentsAreObjects(doc map[string]any, path []string) error {
	m := doc
	for i, p := range path[:len(path)-1] {
		v, there := m[p]
		if !there {
			return nil
		}
		next, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s in the settings isn't an object, so AFK can't put %s back without overwriting it", strings.Join(path[:i+1], "."), strings.Join(path, "."))
		}
		m = next
	}
	return nil
}

// editEntry changes one key of a CLI's settings file: change edits the
// decoded document, and only the key it touches is written back (a JSON
// file keeps its other keys in their order, a TOML file its other
// lines). The result must read back as the old document with only that
// change; then runs before AFK lets go of the file, and the file is put
// back if it fails.
// editEntry changes one entry of a key kind's file. change gets the
// file's key orders (JSON only); hints are key orders to use where the
// file has none, such as a parked entry's own.
func (e Env) editEntry(t ExtTarget, k harness.Extension, file string, hints map[string][]string, change func(doc map[string]any, orders map[string][]string) error, ch *ExtChange, then func() error) error {
	format := docFormat(k)
	fl, err := statefile.FileLock(filepath.Dir(e.State), file)
	if err != nil {
		return err
	}
	defer fl.Release()
	path := realPath(file)
	before, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	want, commented, err := decode(format, before)
	if err != nil {
		return fmt.Errorf("%s: %w; fix it in %s first", file, err, t.Display)
	}
	if commented {
		return fmt.Errorf("%s has comments, which AFK would lose by rewriting it; change it in %s", file, t.Display)
	}
	var orders map[string][]string
	if format != "toml" {
		orders = keyOrders(before)
	}
	if err := change(want, orders); err != nil {
		return err
	}
	top := strings.Split(k.Key, ".")[:1]
	if k.Format == "claude-hooks" {
		top = []string{"hooks"}
	}
	val, has := lookup(want, top)
	var out []byte
	if format == "toml" {
		out, err = setTOML(before, top[0], val, !has)
	} else {
		out, err = setJSON(before, top, val, !has, hints)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	check, _, err := decode(format, out)
	if err != nil || !sameDoc(want, check) {
		return fmt.Errorf("%s: the edit didn't come out as only %s changing, so nothing was written; change it in %s", file, ch.Name, t.Display)
	}
	backup, err := e.rewrite(filepath.Join(filepath.Dir(e.State), "backups", "extensions"), t.Harness, file, format, before, existed, out, want, func([]byte) error { return then() })
	ch.Backup = backup
	return err
}

// moveFile moves a file, across file systems too. A symlink moves as a
// symlink.
func moveFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if exists(to) {
		return fmt.Errorf("%s is already there", to)
	}
	err := os.Rename(from, to)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	fi, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
	} else {
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, b, fi.Mode().Perm()); err != nil {
			_ = os.Remove(to)
			return err
		}
	}
	if err := os.Remove(from); err != nil {
		_ = os.Remove(to)
		return err
	}
	return nil
}

// tomlFloats copies v with each whole float written as one (1.0), so
// a TOML float that is parked comes back a float, not an integer.
func tomlFloats(v any) any {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return x
		}
		f := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(f, ".eE") {
			f += ".0"
		}
		return json.Number(f)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = tomlFloats(x[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k := range x {
			out[k] = tomlFloats(x[k])
		}
		return out
	}
	return v
}

// numbers turns the json.Numbers of a parked value back into what the
// file had: whole numbers as int64 for TOML, float64 otherwise.
func numbers(v any, toml bool) any {
	switch x := v.(type) {
	case json.Number:
		if toml {
			if i, err := x.Int64(); err == nil {
				return i
			}
		}
		f, _ := x.Float64()
		return f
	case []any:
		for i := range x {
			x[i] = numbers(x[i], toml)
		}
	case map[string]any:
		for k := range x {
			x[k] = numbers(x[k], toml)
		}
	}
	return v
}

// entryPlace is the path, as keyOrders keys it, of the objects an entry
// of k lives in: a hook's event, else the key.
func entryPlace(k harness.Extension, event string) string {
	if k.Format == "claude-hooks" {
		return "\x00hooks\x00" + event
	}
	return "\x00" + strings.ReplaceAll(k.Key, ".", "\x00")
}

// ordersUnder is the part of orders at place or inside it, and the
// order of the object place is in (where an emptied event was).
func ordersUnder(orders map[string][]string, place string) map[string][]string {
	parent := place[:strings.LastIndex(place, "\x00")]
	var out map[string][]string
	for at, keys := range orders {
		if at == place || at == parent || strings.HasPrefix(at, place+"\x00") {
			if out == nil {
				out = map[string][]string{}
			}
			out[at] = keys
		}
	}
	return out
}

// fileURLPath is the path a file:// URL names on goos, with slashes,
// or "" for one that names no file here (relative, or on another
// host outside Windows). On Windows file:///C:/x is C:/x and
// file://server/share/x the UNC path //server/share/x.
func fileURLPath(raw, goos string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" {
		return ""
	}
	p := u.Path
	switch {
	case u.Host != "" && u.Host != "localhost":
		if goos != "windows" {
			return ""
		}
		return "//" + u.Host + p
	case goos == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':':
		return p[1:]
	}
	return p
}
