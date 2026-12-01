// Package harnessfiles shows and edits each agent CLI's own files where
// the CLI keeps them: its global instruction file, its sub-agent
// definitions, a persona file, and the settings in its global settings
// file that its harness module declares.
//
// Nothing is copied to a central place. AFK reads and writes the CLI's
// own file through the module's paths, the same way MCP and skills sync
// do: a lock, a backup, a write beside the file and a rename, a read back,
// and a rollback when the read back is wrong. AFK records a hash of each
// file it wrote or adopted, so an edit made inside the CLI later shows as
// changed outside AFK and is never undone silently.
package harnessfiles

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Schema is the JSON schema name of a Report.
const Schema = "afk-harness-files/1"

// Kinds of file.
const (
	KindInstructions = "instructions"
	KindAgent        = "agent"
	KindPersona      = "persona"
	KindSettings     = "settings"
)

// Target is one installed CLI and its files on this machine, with every
// path resolved (harness.Manifest.FilesIn).
type Target struct {
	Harness string
	Display string
	Files   harness.Files
}

// Env is where AFK keeps the hashes of the files it manages, and its
// backups (beside the state file, under backups/files).
type Env struct {
	State string
	Now   func() time.Time
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e Env) backupDir() string { return filepath.Join(filepath.Dir(e.State), "backups", "files") }

// Item is one file of a CLI.
type Item struct {
	Harness string `json:"harness"`
	Kind    string `json:"kind"`
	// Name is an agent file's name without .md (what show and edit
	// take), else the kind. Title is the name: line of an agent's front
	// matter, when it says something else.
	Name   string `json:"name"`
	Title  string `json:"title,omitempty"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Bytes  int64  `json:"bytes"`
	Lines  int    `json:"lines"`
	// Model and Description are an agent file's model: and
	// description: lines, as written.
	Model       string `json:"model,omitempty"`
	Description string `json:"description,omitempty"`
	// Managed is whether AFK wrote or adopted this file; Changed is
	// whether it differs from what AFK last recorded.
	Managed bool `json:"managed"`
	Changed bool `json:"changed"`
}

// Value is one declared setting and what the file says now.
type Value struct {
	harness.Setting
	// Value is the setting as written in the file ("" when unset).
	Value string `json:"value"`
	Set   bool   `json:"set"`
}

// Harness is everything AFK knows about one CLI's files.
type Harness struct {
	Harness string `json:"harness"`
	Display string `json:"display"`
	Items   []Item `json:"items"`
	// SettingsFile is the settings file; Settings are the declared
	// settings in it, Other the names of its other top-level keys
	// (never their values: a settings file can hold keys).
	SettingsFile   string   `json:"settings_file,omitempty"`
	SettingsFormat string   `json:"settings_format,omitempty"`
	Settings       []Value  `json:"settings"`
	Other          []string `json:"other"`
	Checked        string   `json:"checked,omitempty"`
	Problems       []string `json:"problems,omitempty"`
}

// Report is every CLI's files.
type Report struct {
	Schema    string    `json:"schema"`
	Harnesses []Harness `json:"harnesses"`
	// Unsupported are installed CLIs whose module names no files.
	Unsupported []string `json:"unsupported"`
}

type managed struct {
	Hash string `json:"hash"`
	At   string `json:"at"`
}

type state struct {
	Version int                `json:"version"`
	Managed map[string]managed `json:"managed"` // by path
}

func (e Env) load() (state, error) {
	st := state{Version: 1, Managed: map[string]managed{}}
	b, err := os.ReadFile(e.State)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", e.State, err)
	}
	if st.Managed == nil {
		st.Managed = map[string]managed{}
	}
	return st, nil
}

func (e Env) save(st state) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteJSON(e.State, append(b, '\n'))
}

func (e Env) lock() (*statefile.Lock, error) {
	if err := os.MkdirAll(filepath.Dir(e.State), 0o700); err != nil {
		return nil, err
	}
	return statefile.Acquire(e.State+".lock", 10*time.Second, 5*time.Minute)
}

func hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fileHash is what AFK notes about a file. For a settings file it is the
// declared settings' values only: other parts of AFK (MCP sync) and the
// CLI itself write other keys of the same file, and those aren't a
// change to what AFK manages there.
func fileHash(t Target, path string, b []byte) string {
	if path != t.Files.Settings || len(t.Files.Setting) == 0 {
		return hash(b)
	}
	doc, _, err := decode(t.Files.SettingsFormat, b)
	if err != nil {
		return hash(b)
	}
	vals := map[string]any{}
	for _, s := range t.Files.Setting {
		if v, ok := lookup(doc, strings.Split(s.Key, ".")); ok {
			vals[s.Name] = norm(v)
		}
	}
	j, _ := json.Marshal(vals) // map keys are sorted
	return "settings:" + hash(j)
}

// Scan reads every target's files. It changes nothing.
func (e Env) Scan(targets []Target, unsupported []string) (*Report, error) {
	st, err := e.load()
	if err != nil {
		return nil, err
	}
	r := &Report{Schema: Schema, Harnesses: []Harness{}, Unsupported: unsupported}
	if r.Unsupported == nil {
		r.Unsupported = []string{}
	}
	for _, t := range targets {
		r.Harnesses = append(r.Harnesses, e.scanOne(st, t))
	}
	return r, nil
}

func (e Env) scanOne(st state, t Target) Harness {
	h := Harness{Harness: t.Harness, Display: t.Display, Items: []Item{}, Settings: []Value{}, Other: []string{}, Checked: t.Files.Checked}
	add := func(kind, name, path string) *Item {
		it := Item{Harness: t.Harness, Kind: kind, Name: name, Path: path}
		if b, err := os.ReadFile(path); err == nil {
			it.Exists, it.Bytes, it.Lines = true, int64(len(b)), lines(b)
			if m, ok := st.Managed[path]; ok {
				it.Managed, it.Changed = true, m.Hash != fileHash(t, path, b)
			}
			if kind == KindAgent {
				fm := frontmatter(b)
				it.Model, it.Description = fm["model"], fm["description"]
				if n := fm["name"]; n != "" && n != name {
					it.Title = n
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			h.Problems = append(h.Problems, err.Error())
		} else if _, ok := st.Managed[path]; ok {
			it.Managed, it.Changed = true, true
		}
		h.Items = append(h.Items, it)
		return &h.Items[len(h.Items)-1]
	}
	f := t.Files
	if f.Instructions != "" {
		add(KindInstructions, KindInstructions, f.Instructions)
	}
	if f.Persona != "" {
		add(KindPersona, KindPersona, f.Persona)
	}
	if f.Agents != "" {
		seen := map[string]bool{}
		for _, dir := range append([]string{f.Agents}, f.AgentsAlso...) {
			names, err := agentFiles(dir)
			if err != nil {
				h.Problems = append(h.Problems, err.Error())
			}
			for _, n := range names {
				if name := strings.TrimSuffix(n, ".md"); !seen[name] {
					seen[name] = true
					add(KindAgent, name, filepath.Join(dir, n))
				}
			}
		}
	}
	if f.Settings != "" && f.SettingsFormat != "" {
		h.SettingsFile, h.SettingsFormat = f.Settings, f.SettingsFormat
		add(KindSettings, KindSettings, f.Settings)
		vals, other, err := readSettings(f)
		if err != nil {
			h.Problems = append(h.Problems, err.Error())
		}
		h.Settings, h.Other = vals, other
	}
	return h
}

// agentFiles lists the Markdown files in an agents folder, sorted.
func agentFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ents {
		if !strings.HasSuffix(d.Name(), ".md") {
			continue
		}
		ok := d.Type().IsRegular()
		if d.Type()&fs.ModeSymlink != 0 {
			// A file linked in from dotfiles counts; it is edited
			// through the link.
			fi, err := os.Stat(filepath.Join(dir, d.Name()))
			ok = err == nil && fi.Mode().IsRegular()
		}
		if ok {
			out = append(out, d.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func lines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := bytes.Count(b, []byte("\n"))
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// frontmatter reads the simple "key: value" lines of a Markdown file's
// front matter (between the first two "---" lines). Nested YAML is
// skipped; only the top-level scalars AFK shows are read.
func frontmatter(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return out
	}
	for sc.Scan() {
		l := sc.Text()
		if strings.TrimSpace(l) == "---" {
			break
		}
		if l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

var reAgentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidAgentName says a name can be an agent file's name.
func ValidAgentName(s string) bool { return reAgentName.MatchString(s) && !strings.Contains(s, "..") }

// Find is the target for a CLI.
func Find(targets []Target, name string) (Target, bool) {
	for _, t := range targets {
		if t.Harness == name {
			return t, true
		}
	}
	return Target{}, false
}

// Path is the file of a kind for a CLI ("" when its module names none).
// For an agent, name picks the file in the agents folder.
func Path(t Target, kind, name string) (string, error) {
	f := t.Files
	switch kind {
	case KindInstructions:
		if f.Instructions == "" {
			return "", fmt.Errorf("AFK doesn't know %s's global instruction file", t.Harness)
		}
		return f.Instructions, nil
	case KindPersona:
		if f.Persona == "" {
			return "", fmt.Errorf("%s has no persona file AFK knows", t.Harness)
		}
		return f.Persona, nil
	case KindSettings:
		if f.Settings == "" {
			return "", fmt.Errorf("AFK doesn't know %s's settings file", t.Harness)
		}
		return f.Settings, nil
	case KindAgent:
		if f.Agents == "" {
			return "", fmt.Errorf("AFK doesn't know where %s keeps sub-agents", t.Harness)
		}
		if !ValidAgentName(name) {
			return "", fmt.Errorf("%q isn't an agent name (letters, digits, . _ -)", name)
		}
		// An agent already in another folder the CLI reads is edited
		// there; a new one goes in the first.
		for _, dir := range append([]string{f.Agents}, f.AgentsAlso...) {
			p := filepath.Join(dir, name+".md")
			if _, err := os.Lstat(p); err == nil {
				return p, nil
			}
		}
		return filepath.Join(f.Agents, name+".md"), nil
	}
	return "", fmt.Errorf("unknown kind %q (instructions, agent, persona or settings)", kind)
}

// AgentTemplate is a new agent file's starting text.
func AgentTemplate(name string) []byte {
	return []byte("---\nname: " + name + "\ndescription: \n---\n\n")
}

// Backup copies a file into a new backup folder before it is edited by
// hand, and returns that folder ("" when the file doesn't exist yet).
func (e Env) Backup(harnessName, path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dir := e.newBackup()
	bp := filepath.Join(dir, harnessName, filepath.Base(path))
	if err := os.MkdirAll(filepath.Dir(bp), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(bp, b, 0o600); err != nil {
		return "", err
	}
	e.pruneBackups(20)
	return dir, nil
}

// Record notes a file's current content as AFK's (after an edit made
// through AFK, or on adopt), so a later change elsewhere shows. targets
// say which files are settings files.
func (e Env) Record(targets []Target, paths ...string) error {
	l, err := e.lock()
	if err != nil {
		return err
	}
	defer l.Release()
	st, err := e.load()
	if err != nil {
		return err
	}
	now := e.now().UTC().Format(time.RFC3339)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		st.Managed[p] = managed{Hash: e.noteHash(targets, p, b), At: now}
	}
	return e.save(st)
}

func (e Env) noteHash(targets []Target, p string, b []byte) string {
	for _, t := range targets {
		if t.Files.Settings == p {
			return fileHash(t, p, b)
		}
	}
	return hash(b)
}

// ErrChanged says a file changed while it was open in the editor.
var ErrChanged = errors.New("changed while it was open in your editor")

// WriteEdited puts an edited copy of a file in place: only when the file
// is still what the editor was given (before; existed false for a new
// file), so a change made meanwhile, by the CLI or another part of AFK,
// is never lost. The old file is backed up first and the new one noted.
// It returns the backup folder ("" for a new file) and whether the file
// was written (it can be, and noting it still fail).
func (e Env) WriteEdited(t Target, path string, before []byte, existed bool, out []byte) (backup string, written bool, err error) {
	fl, err := statefile.FileLock(filepath.Dir(e.State), path)
	if err != nil {
		return "", false, err
	}
	defer fl.Release()
	real := realPath(path)
	now, err := os.ReadFile(real)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if existed {
			return "", false, fmt.Errorf("%s was removed %w", path, ErrChanged)
		}
	case err != nil:
		return "", false, err
	case !existed || !bytes.Equal(now, before):
		return "", false, fmt.Errorf("%s %w", path, ErrChanged)
	}
	if existed {
		if backup, err = e.Backup(t.Harness, path); err != nil {
			return "", false, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		return backup, false, err
	}
	if err := statefile.WriteFile(real, out); err != nil {
		return backup, false, err
	}
	return backup, true, e.Record([]Target{t}, path)
}

// Forget stops AFK tracking a file. The file is left as it is.
func (e Env) Forget(paths ...string) error {
	l, err := e.lock()
	if err != nil {
		return err
	}
	defer l.Release()
	st, err := e.load()
	if err != nil {
		return err
	}
	for _, p := range paths {
		delete(st.Managed, p)
	}
	return e.save(st)
}

func (e Env) newBackup() string { return e.newBackupIn(e.backupDir()) }

func (e Env) newBackupIn(dir string) string {
	stamp := e.now().UTC().Format("20060102T150405Z")
	p := filepath.Join(dir, stamp)
	for i := 2; exists(p); i++ {
		p = filepath.Join(dir, fmt.Sprintf("%s-%03d", stamp, i))
	}
	return p
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func (e Env) pruneBackups(n int) { e.pruneBackupsIn(e.backupDir(), n) }

func (e Env) pruneBackupsIn(dir string, n int) {
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) <= n {
		return
	}
	var names []string
	for _, d := range ents {
		if d.IsDir() {
			names = append(names, d.Name())
		}
	}
	sort.Strings(names)
	// The oldest backup is the file as it was before AFK first changed
	// it: it stays, and the newest n-1 with it.
	for _, old := range names[1:max(1, len(names)-n+1)] {
		_ = os.RemoveAll(filepath.Join(dir, old))
	}
}

// realPath follows a symlinked file (dotfiles), even to a target that
// doesn't exist yet, so the link stays.
func realPath(p string) string { return statefile.RealPath(p) }
