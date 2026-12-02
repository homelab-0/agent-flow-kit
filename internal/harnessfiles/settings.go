package harnessfiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// readSettings reads the declared settings and the names of the other
// top-level keys. A missing file has every setting unset.
func readSettings(f harness.Files) ([]Value, []string, error) {
	vals := make([]Value, 0, len(f.Setting))
	for _, s := range f.Setting {
		vals = append(vals, Value{Setting: s})
	}
	other := []string{}
	b, err := os.ReadFile(f.Settings)
	if errors.Is(err, os.ErrNotExist) {
		return vals, other, nil
	}
	if err != nil {
		return vals, other, err
	}
	doc, _, err := decode(f.SettingsFormat, b)
	if err != nil {
		return vals, other, fmt.Errorf("%s: %w", f.Settings, err)
	}
	declared := map[string]bool{}
	for i, s := range f.Setting {
		declared[s.Key] = true
		if v, ok := lookup(doc, s.Path()); ok {
			vals[i].Value, vals[i].Set = show(v), true
		}
	}
	for k, v := range doc {
		if !covered(declared, k, v) {
			other = append(other, k)
		}
	}
	sort.Strings(other)
	return vals, other, nil
}

// covered says every value under key is a declared setting, so the key
// isn't listed among the rest: "permissions" holding only
// permissions.defaultMode is, one that also holds "allow" isn't.
func covered(declared map[string]bool, key string, v any) bool {
	if declared[key] {
		return true
	}
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return false
	}
	for k, c := range m {
		if !covered(declared, key+"."+k, c) {
			return false
		}
	}
	return true
}

// decode reads a settings file into plain maps. An empty file is an
// empty document. A JSON file with comments or trailing commas (JSONC,
// which OpenCode and Gemini CLI take) is read with them left out, and
// commented says so: AFK reads such a file but doesn't rewrite it.
func decode(format string, b []byte) (doc map[string]any, commented bool, err error) {
	doc = map[string]any{}
	if len(bytes.TrimSpace(b)) == 0 {
		return doc, false, nil
	}
	switch format {
	case "json":
		if err = json.Unmarshal(b, &doc); err != nil {
			doc = map[string]any{}
			if plain := stripJSONC(b); !bytes.Equal(plain, b) && json.Unmarshal(plain, &doc) == nil {
				return doc, true, nil
			}
		}
	case "toml":
		err = toml.Unmarshal(b, &doc)
	default:
		err = fmt.Errorf("unknown settings format %q", format)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, false, err
}

// stripJSONC takes the comments and trailing commas out of JSONC text,
// leaving strings alone.
func stripJSONC(b []byte) []byte {
	var out []byte
	inStr, esc := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && (b[i] != '*' || b[i+1] != '/') {
				i++
			}
			i++
			out = append(out, ' ')
		case c == ']' || c == '}':
			// A comma before the closing bracket, past any space, goes.
			j := len(out) - 1
			for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j--
			}
			if j >= 0 && out[j] == ',' {
				out = append(out[:j], out[j+1:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// Valid says a settings file's text parses in its format (JSONC too,
// for a JSON file).
func Valid(format string, b []byte) error {
	_, commented, err := decode(format, b)
	if err == nil && format == "json" && !commented && len(bytes.TrimSpace(b)) > 0 {
		_, err = members(b)
	}
	return err
}

func lookup(doc map[string]any, path []string) (any, bool) {
	var cur any = doc
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// show is a value as a person reads it: a string as itself, anything
// else as JSON.
func show(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// Setting is the declared setting of a CLI by name.
func Setting(t Target, name string) (harness.Setting, error) {
	for _, s := range t.Files.Setting {
		if s.Name == name {
			return s, nil
		}
	}
	var names []string
	for _, s := range t.Files.Setting {
		names = append(names, s.Name)
	}
	if len(names) == 0 {
		return harness.Setting{}, fmt.Errorf("%s's module declares no settings AFK can change; edit them in %s", t.Harness, t.Harness)
	}
	return harness.Setting{}, fmt.Errorf("%s has no setting %q AFK can change (it knows %s); edit others in %s", t.Harness, name, strings.Join(names, ", "), t.Harness)
}

// Parse turns what someone typed into the setting's value.
func Parse(s harness.Setting, in string) (any, error) {
	switch s.Kind {
	case "bool":
		switch strings.ToLower(in) {
		case "true", "on", "yes":
			return true, nil
		case "false", "off", "no":
			return false, nil
		}
		return nil, fmt.Errorf("%s takes true or false", s.Name)
	case "int":
		n, err := strconv.Atoi(in)
		if err != nil {
			return nil, fmt.Errorf("%s takes a whole number", s.Name)
		}
		return n, nil
	case "enum":
		if !slices.Contains(s.Values, in) {
			return nil, fmt.Errorf("%s takes %s", s.Name, strings.Join(s.Values, ", "))
		}
		return in, nil
	}
	if strings.ContainsFunc(in, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, fmt.Errorf("%s can't hold control characters", s.Name)
	}
	if strings.TrimSpace(in) == "" {
		return nil, fmt.Errorf("%s needs a value (use unset to remove it)", s.Name)
	}
	return in, nil
}

// Loosens says the value lets the CLI do more without asking.
func Loosens(s harness.Setting, value string) bool { return slices.Contains(s.Loosens, value) }

// Change is one setting written.
type Change struct {
	Harness string `json:"harness"`
	Setting string `json:"setting"`
	File    string `json:"file"`
	Before  string `json:"before"`
	After   string `json:"after"`
	WasSet  bool   `json:"was_set"`
	Unset   bool   `json:"unset"`
	// Backup is the folder holding the file as it was ("" for a new file).
	Backup string `json:"backup,omitempty"`
}

// Set writes one declared setting into the CLI's settings file where it
// is (unset removes it). The rest of the file is kept: a JSON file keeps
// its other keys in their order, a TOML file changes only that key's
// line. The file is read back, and put back as it was if the setting or
// anything else didn't come out as expected.
func (e Env) Set(t Target, name, in string, unset bool) (*Change, error) {
	s, err := Setting(t, name)
	if err != nil {
		return nil, err
	}
	var val any
	if !unset {
		if val, err = Parse(s, in); err != nil {
			return nil, err
		}
	}
	file := t.Files.Settings
	// The file's own lock first (MCP sync writes some of the same files),
	// then AFK's notes.
	fl, err := statefile.FileLock(filepath.Dir(e.State), file)
	if err != nil {
		return nil, err
	}
	defer fl.Release()
	l, err := e.lock()
	if err != nil {
		return nil, err
	}
	defer l.Release()
	st, err := e.load()
	if err != nil {
		return nil, err
	}
	path := realPath(file)
	before, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old, commented, err := decode(t.Files.SettingsFormat, before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; fix it in %s first", file, err, t.Harness)
	}
	if commented {
		return nil, fmt.Errorf("%s has comments, which AFK would lose by rewriting it; change %s with afk harness files edit %s settings, or in %s", file, name, t.Harness, t.Harness)
	}
	ch := &Change{Harness: t.Harness, Setting: name, File: file, Unset: unset}
	if v, ok := lookup(old, s.Path()); ok {
		ch.Before, ch.WasSet = show(v), true
	}
	if !unset {
		ch.After = show(val)
	}
	if unset && !ch.WasSet {
		return ch, nil
	}
	var out []byte
	switch t.Files.SettingsFormat {
	case "json":
		out, err = setJSON(before, s.Path(), val, unset, nil)
	case "toml":
		out, err = setTOML(before, s.Key, val, unset)
	default:
		err = fmt.Errorf("unknown settings format %q", t.Files.SettingsFormat)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	// What the CLI will read must be the old document with only this
	// setting changed.
	want, _, _ := decode(t.Files.SettingsFormat, before)
	put(want, s.Path(), val, unset)
	got, _, err := decode(t.Files.SettingsFormat, out)
	if err == nil && !sameDoc(want, got) && unset {
		// Taking out a table's (or an object's) last key takes it out
		// too, and so on up the path.
		pruneEmpty(want, s.Path()[:len(s.Path())-1])
	}
	if err != nil || !sameDoc(want, got) {
		return nil, fmt.Errorf("%s: the edit didn't come out as only %s changing, so nothing was written; edit it in %s", file, name, t.Harness)
	}
	backup, err := e.rewrite(e.backupDir(), t.Harness, file, t.Files.SettingsFormat, before, existed, out, want, func(after []byte) error {
		st.Managed[file] = managed{Hash: fileHash(t, file, after), At: e.now().UTC().Format(time.RFC3339)}
		return e.save(st)
	})
	ch.Backup = backup
	if err != nil {
		return nil, err
	}
	return ch, nil
}

// rewrite puts out in place of a settings file that held before (or
// nothing, when !existed), and checks that it reads back as want. The
// old file is backed up first, and put back when the read back or then
// fails. It returns the backup folder ("" for a new file).
func (e Env) rewrite(backups, harnessName, file, format string, before []byte, existed bool, out []byte, want map[string]any, then func(after []byte) error) (string, error) {
	path := realPath(file)
	backup := ""
	if existed {
		dir := e.newBackupIn(backups)
		bp := filepath.Join(dir, harnessName, filepath.Base(path))
		if err := os.MkdirAll(filepath.Dir(bp), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(bp, before, 0o600); err != nil {
			return "", err
		}
		backup = dir
	}
	if err := statefile.WriteFile(path, out); err != nil {
		return backup, err
	}
	putBack := func(cause error) (string, error) {
		var err error
		if existed {
			err = statefile.WriteFile(path, before)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			cause = fmt.Errorf("%w; putting %s back also failed: %v (the backup is in %s)", cause, file, err, backup)
		}
		return backup, cause
	}
	after, err := os.ReadFile(path)
	if err != nil {
		return putBack(err)
	}
	if back, _, err := decode(format, after); err != nil || !sameDoc(want, back) {
		return putBack(fmt.Errorf("%s didn't read back as written", file))
	}
	if then != nil {
		if err := then(after); err != nil {
			return putBack(err)
		}
	}
	e.pruneBackupsIn(backups, 20)
	return backup, nil
}

// put sets or removes a dotted path in plain maps, making the maps on
// the way.
func put(doc map[string]any, path []string, val any, unset bool) {
	m := doc
	for _, p := range path[:len(path)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			if unset {
				return
			}
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	if unset {
		delete(m, path[len(path)-1])
		return
	}
	m[path[len(path)-1]] = val
}

// pruneEmpty takes out the objects along path, deepest first, that are
// empty.
func pruneEmpty(doc map[string]any, path []string) {
	for n := len(path); n > 0; n-- {
		parent := doc
		for _, p := range path[:n-1] {
			next, ok := parent[p].(map[string]any)
			if !ok {
				return
			}
			parent = next
		}
		if m, ok := parent[path[n-1]].(map[string]any); ok && len(m) == 0 {
			delete(parent, path[n-1])
		} else {
			return
		}
	}
}

// sameDoc compares two decoded documents, with numbers compared by value
// (JSON gives float64, TOML int64).
func sameDoc(a, b map[string]any) bool { return reflect.DeepEqual(norm(a), norm(b)) }

func norm(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = norm(v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = norm(v)
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case float32:
		return float64(x)
	}
	return v
}

// --- JSON: keep every other key and its order -----------------------------

type member struct {
	key string
	val json.RawMessage
}

// members reads a JSON object's keys in order, each value as written.
func members(b []byte) ([]member, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	var out []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out = append(out, member{k, raw})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("text after the JSON object")
	}
	return out, nil
}

func encodeMembers(ms []member) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.key)
		b.Write(k)
		b.WriteByte(':')
		b.Write(m.val)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// setObj sets or removes a dotted path inside a JSON object's text.
func setObj(b []byte, path []string, val []byte, unset bool) ([]byte, error) {
	ms, err := members(b)
	if err != nil {
		return nil, err
	}
	at := -1
	for i, m := range ms {
		if m.key == path[0] {
			at = i
		}
	}
	if len(path) == 1 {
		switch {
		case unset && at >= 0:
			ms = append(ms[:at], ms[at+1:]...)
		case unset:
		case at >= 0:
			ms[at].val = val
		default:
			ms = append(ms, member{path[0], val})
		}
		return encodeMembers(ms), nil
	}
	child := []byte("{}")
	if at >= 0 {
		child = ms[at].val
		if t := bytes.TrimSpace(child); len(t) == 0 || t[0] != '{' {
			if unset {
				return encodeMembers(ms), nil
			}
			return nil, fmt.Errorf("%s isn't an object, so AFK won't replace it", path[0])
		}
	} else if unset {
		return encodeMembers(ms), nil
	}
	nc, err := setObj(child, path[1:], val, unset)
	if err != nil {
		return nil, err
	}
	switch {
	case unset && at >= 0:
		// An object the unset left empty goes too, so setting a value
		// and taking it out again leaves the file as it was.
		if inner, err := members(nc); err == nil && len(inner) == 0 {
			ms = append(ms[:at], ms[at+1:]...)
		} else {
			ms[at].val = nc
		}
	case at >= 0:
		ms[at].val = nc
	default:
		ms = append(ms, member{path[0], nc})
	}
	return encodeMembers(ms), nil
}

func setJSON(b []byte, path []string, val any, unset bool, hints map[string][]string) ([]byte, error) {
	var vb []byte
	if !unset {
		// Objects keep the key order the file had at the same place, so
		// a value put back reads as it did; keys new there go last.
		// hints give the order where the file has none.
		orders := keyOrders(b)
		for at, keys := range hints {
			orders[at] = mergeOrder(orders[at], keys)
		}
		var err error
		if vb, err = orderedJSON(val, strings.Join(path, "\x00"), orders); err != nil {
			return nil, err
		}
	}
	out, err := setObj(b, path, vb, unset)
	if err != nil {
		return nil, err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, out, "", "  "); err != nil {
		return nil, err
	}
	// A file that ended without a newline (Pi writes its own that way)
	// still does, so a value set and taken out leaves it as it was.
	if len(b) == 0 || bytes.HasSuffix(b, []byte("\n")) {
		pretty.WriteByte('\n')
	}
	return pretty.Bytes(), nil
}

// keyOrders is, for each place in a JSON document (keys from the top,
// "*" for any array element, joined by NUL), the order its objects'
// keys first appear in.
// mergeOrder is have, with each key of hint that have lacks put after
// the key hint has before it (first when none).
func mergeOrder(have, hint []string) []string {
	out := slices.Clone(have)
	for i, k := range hint {
		if slices.Contains(out, k) {
			continue
		}
		at := 0
		for j := i - 1; j >= 0; j-- {
			if n := slices.Index(out, hint[j]); n >= 0 {
				at = n + 1
				break
			}
		}
		out = slices.Insert(out, at, k)
	}
	return out
}

func keyOrders(b []byte) map[string][]string {
	out := map[string][]string{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var walk func(at string) error
	walk = func(at string) error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'):
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k, _ := kt.(string)
				if !slices.Contains(out[at], k) {
					out[at] = append(out[at], k)
				}
				if err := walk(at + "\x00" + k); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(at + "\x00*"); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	// The top object's keys sit at "": a value's place is its keys
	// joined after that.
	if err := walk(""); err != nil {
		return out
	}
	return out
}

// orderedJSON is v as compact JSON, each object's keys in the order
// orders has for its place (at), then any others sorted.
func orderedJSON(v any, at string, orders map[string][]string) ([]byte, error) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for _, k := range orders["\x00"+at] {
			if _, ok := x[k]; ok {
				keys = append(keys, k)
			}
		}
		var rest []string
		for k := range x {
			if !slices.Contains(keys, k) {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		keys = append(keys, rest...)
		var buf bytes.Buffer
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := orderedJSON(k, "", nil)
			if err != nil {
				return nil, err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			vb, err := orderedJSON(x[k], at+"\x00"+k, orders)
			if err != nil {
				return nil, err
			}
			buf.Write(vb)
		}
		buf.WriteByte('}')
		return buf.Bytes(), nil
	case []any:
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			eb, err := orderedJSON(e, at+"\x00*", orders)
			if err != nil {
				return nil, err
			}
			buf.Write(eb)
		}
		buf.WriteByte(']')
		return buf.Bytes(), nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// --- TOML: change only the key's own line ---------------------------------

var reTable = regexp.MustCompile(`^\s*\[\[?\s*` + tomlKeyPart + `(?:\s*\.\s*` + tomlKeyPart + `)*\s*\]\]?\s*(#.*)?$`)

// tomlKeyPart is one part of a dotted TOML key: bare, "basic" (with
// escapes) or 'literal'.
const tomlKeyPart = `(?:[A-Za-z0-9_-]+|"(?:[^"\\]|\\.)*"|'[^']*')`

// topEnd is the index of the first table header line: everything before
// it is top-level. Lines inside a multi-line array or string don't count,
// so a "[" that starts one of their lines isn't taken for a header.
func topEnd(ls []string) int {
	depth, ml := 0, "" // bracket depth; the open multi-line string's quotes
	for i, l := range ls {
		if ml == "" && depth == 0 && reTable.MatchString(strings.TrimRight(l, "\r\n")) {
			return i
		}
		for k := 0; k < len(l); k++ {
			if ml != "" {
				if strings.HasPrefix(l[k:], ml) {
					k += len(ml) - 1
					ml = ""
				} else if ml == `"""` && l[k] == '\\' {
					k++
				}
				continue
			}
			switch c := l[k]; {
			case c == '#':
				k = len(l)
			case strings.HasPrefix(l[k:], `"""`), strings.HasPrefix(l[k:], "'''"):
				ml = l[k : k+3]
				k += 2
			case c == '"' || c == '\'':
				// A one-line string: skip to its end.
				for k++; k < len(l) && l[k] != c; k++ {
					if c == '"' && l[k] == '\\' {
						k++
					}
				}
			case c == '[':
				depth++
			case c == ']':
				depth = max(depth-1, 0)
			}
		}
	}
	return len(ls)
}

// tail is a key line's trailing comment (" # ...", with the space before
// it) and its line ending, so a changed line keeps both.
func tail(l string) (comment, eol string) {
	body := strings.TrimRight(l, "\r\n")
	eol = l[len(body):]
	_, v, ok := strings.Cut(body, "=")
	if !ok {
		return "", eol
	}
	off := len(body) - len(v)
	for k := 0; k < len(v); k++ {
		switch c := v[k]; c {
		case '"', '\'':
			for k++; k < len(v) && v[k] != c; k++ {
				if c == '"' && v[k] == '\\' {
					k++
				}
			}
		case '#':
			start := k
			for start > 0 && (v[start-1] == ' ' || v[start-1] == '\t') {
				start--
			}
			return body[off+start:], eol
		}
	}
	return "", eol
}

// setTOML sets, adds or removes one top-level key of a TOML file by its
// line, so comments (the line's own too), line endings and the rest of
// the file stay as they are. Set checks the result parses to the same
// document with only that key changed, which refuses a key whose value
// spans lines.
func setTOML(b []byte, key string, val any, unset bool) ([]byte, error) {
	if table, sub, ok := strings.Cut(key, "."); ok {
		return setTOMLTable(b, table, sub, val, unset)
	}
	return setTOMLTop(b, key, val, unset)
}

// setTOMLTop is setTOML for a key at the top of the file (which may be a
// dotted key written there, such as models.default = ...).
func setTOMLTop(b []byte, key string, val any, unset bool) ([]byte, error) {
	text := string(b)
	ls := strings.SplitAfter(text, "\n")
	if len(ls) > 0 && ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	end := topEnd(ls)
	reKey := regexp.MustCompile(`^\s*("` + regexp.QuoteMeta(key) + `"|'` + regexp.QuoteMeta(key) + `'|` + regexp.QuoteMeta(key) + `)\s*=`)
	at := -1
	for i := 0; i < end; i++ {
		if reKey.MatchString(ls[i]) {
			at = i
		}
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	line := ""
	if !unset {
		v, err := tomlValue(val)
		if err != nil {
			return nil, err
		}
		line = key + " = " + v
	}
	switch {
	case unset && at >= 0:
		ls = append(ls[:at], ls[at+1:]...)
	case unset:
	case at >= 0:
		comment, eol := tail(ls[at])
		ls[at] = line + comment + eol
	default:
		// After the last top-level line that isn't blank or a comment,
		// so it stays out of a table's leading comment.
		ins := 0
		for i := 0; i < end; i++ {
			t := strings.TrimSpace(ls[i])
			if t != "" && !strings.HasPrefix(t, "#") {
				ins = i + 1
			}
		}
		if ins > 0 && !strings.HasSuffix(ls[ins-1], "\n") {
			ls[ins-1] += nl
		}
		ls = append(ls[:ins], append([]string{line + nl}, ls[ins:]...)...)
	}
	return []byte(strings.Join(ls, "")), nil
}

// setTOMLTable sets, adds or removes key sub of the top-level table
// [table] by its line, as setTOML does for a top-level key. With no
// [table] in the file, a key written dotted at the top (table.sub = ...)
// is changed there; otherwise a new [table] with the key goes at the end.
// The caller checks the result parses to the old document with only this
// key changed, so a layout this can't change in place is refused.
func setTOMLTable(b []byte, table, sub string, val any, unset bool) ([]byte, error) {
	text := string(b)
	ls := strings.SplitAfter(text, "\n")
	if len(ls) > 0 && ls[len(ls)-1] == "" {
		ls = ls[:len(ls)-1]
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	line := ""
	if !unset {
		v, err := tomlValue(val)
		if err != nil {
			return nil, err
		}
		line = sub + " = " + v
	}
	reHead := regexp.MustCompile(`^\s*\[\s*("` + regexp.QuoteMeta(table) + `"|'` + regexp.QuoteMeta(table) + `'|` + regexp.QuoteMeta(table) + `)\s*\]\s*(#.*)?$`)
	head := -1
	for i := 0; i < len(ls); {
		end := i + topEnd(ls[i:])
		if end < len(ls) && reHead.MatchString(strings.TrimRight(ls[end], "\r\n")) {
			head = end
			break
		}
		if end >= len(ls) {
			break
		}
		i = end + 1
	}
	if head < 0 {
		// A dotted key at the top of the file, or a new table at the end.
		// A table already made of dotted keys there (models.default = ...)
		// gets this one the same way: a [table] header would redefine it.
		reDotted := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(table) + `\s*\.`)
		for i := 0; i < topEnd(ls); i++ {
			if reDotted.MatchString(ls[i]) {
				return setTOMLTop(b, table+"."+sub, val, unset)
			}
		}
		if unset {
			return b, nil
		}
		out := text
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += nl
		}
		if strings.TrimSpace(out) != "" {
			out += nl
		}
		return []byte(out + "[" + table + "]" + nl + line + nl), nil
	}
	start := head + 1
	end := start + topEnd(ls[start:])
	reKey := regexp.MustCompile(`^\s*("` + regexp.QuoteMeta(sub) + `"|'` + regexp.QuoteMeta(sub) + `'|` + regexp.QuoteMeta(sub) + `)\s*=`)
	at := -1
	for i := start; i < end; i++ {
		if reKey.MatchString(ls[i]) {
			at = i
		}
	}
	switch {
	case unset && at >= 0:
		ls = append(ls[:at], ls[at+1:]...)
		end--
		// A table left with nothing in it goes too, with the blank line
		// before it, so setting a key and taking it out again leaves the
		// file as it was. One with a comment in it stays.
		empty := true
		for i := start; i < end; i++ {
			if strings.TrimSpace(ls[i]) != "" {
				empty = false
			}
		}
		if empty {
			from := head
			if end == len(ls) && from > 0 && strings.TrimSpace(ls[from-1]) == "" {
				from-- // the blank line before the last table
			}
			ls = append(ls[:from], ls[end:]...)
			if from > 0 && from == len(ls) {
				// It was the last table: the file ends where the one
				// before it ended.
				ls[from-1] = strings.TrimRight(ls[from-1], "\r\n") + nl
			}
		}
	case unset:
	case at >= 0:
		comment, eol := tail(ls[at])
		ls[at] = line + comment + eol
	default:
		ins := start
		for i := start; i < end; i++ {
			t := strings.TrimSpace(ls[i])
			if t != "" && !strings.HasPrefix(t, "#") {
				ins = i + 1
			}
		}
		if !strings.HasSuffix(ls[ins-1], "\n") {
			ls[ins-1] += nl
		}
		ls = append(ls[:ins], append([]string{line + nl}, ls[ins:]...)...)
	}
	return []byte(strings.Join(ls, "")), nil
}

func tomlValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x), nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		f := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(f, ".eEnN") {
			f += ".0"
		}
		return f, nil
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			p, err := tomlValue(e)
			if err != nil {
				return "", err
			}
			parts = append(parts, p)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	}
	return "", fmt.Errorf("AFK can't write a %T into TOML", v)
}
