// Package instructions works out whether a project's instructions reach
// each agent CLI. AGENTS.md at the repository root is the one source.
// Each CLI's manifest says which files that CLI reads, so AFK can say
// which CLI would start without the project's rules, and write the small
// file that fixes it for a CLI that reads another name.
//
// AFK never changes a file it didn't write unless it is asked to, one
// file at a time (Adopt, Link).
package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Source is the file every CLI should end up reading.
const Source = "AGENTS.md"

// Reader is one CLI and what its manifest says it reads.
type Reader struct {
	Harness string
	// Installed says the CLI is on this machine. The others still count
	// for which files are instruction files, and get no row.
	Installed bool
	// Version is the installed version ("" when it isn't known).
	Version string
	// Groups, Pick, Since, Include and Writes are the manifest's
	// instructions table. No groups means AFK doesn't know.
	Groups  [][]string
	Pick    string
	Since   map[string]string
	Include string
	Writes  string
	Checked string
}

// The states a CLI can be in for one project.
const (
	OK       = "ok"       // it reads the project's instructions
	None     = "none"     // the project has no instruction file it could read
	Missing  = "missing"  // it reads none of the project's files; AFK can write its file
	Shadowed = "shadowed" // it reads a hand-written file that leaves the source out
	Stale    = "stale"    // AFK's copy for it is older than the source
	Unknown  = "unknown"  // its manifest doesn't say what it reads
)

// The fixes a row can name.
const (
	FixSync  = "sync"  // afk instructions sync writes or refreshes its file
	FixLink  = "link"  // afk instructions link <file> adds a line that includes the source
	FixAdopt = "adopt" // afk instructions adopt <file> makes that file the source
)

// Row is one CLI's state in a project.
type Row struct {
	Harness string `json:"harness"`
	State   string `json:"state"`
	// Reads are the files at the root it reads, as its documentation
	// says.
	Reads []string `json:"reads"`
	// Via is the file the source reaches it through, when that is not
	// the source itself.
	Via string `json:"via,omitempty"`
	// File is the file a fix is about, and Fix what to run.
	File string `json:"file,omitempty"`
	Fix  string `json:"fix,omitempty"`
	// Note says it in a sentence.
	Note string `json:"note"`
	// Checked is what the manifest's table was checked against.
	Checked string `json:"checked,omitempty"`
}

// Starts reports whether the CLI would start without instructions the
// project has: the case worth a warning.
func (r Row) Starts() bool {
	return r.State == Missing || r.State == Shadowed || r.State == Stale
}

// Status is a project's instructions and each CLI's state.
type Status struct {
	Root string `json:"root"`
	// Source is "AGENTS.md" when the project has one.
	Source string `json:"source,omitempty"`
	// Files are the instruction files found at the root, with who wrote
	// each.
	Files []File `json:"files"`
	Rows  []Row  `json:"harnesses"`
}

// File is one instruction file at the root.
type File struct {
	Path string `json:"path"`
	// By is "you" for a hand-written file, "afk" for one AFK wrote, and
	// "afk, edited" for one of AFK's that was changed since.
	By string `json:"by"`
	// Includes says the file pulls in the source.
	Includes bool `json:"includes_source,omitempty"`
}

// Row returns a CLI's row.
func (s Status) Row(harness string) (Row, bool) {
	for _, r := range s.Rows {
		if r.Harness == harness {
			return r, true
		}
	}
	return Row{}, false
}

const markPrefix = "<!-- afk:instructions "

// pointer is the file AFK writes for a CLI that can include another file.
func pointer(include string) string {
	return markPrefix + "pointer to " + Source + ". AFK wrote this file (afk instructions sync). Edit " + Source + ", not this file. -->\n" +
		includeLine(include) + "\n"
}

// copyOf is the file AFK writes for a CLI that can't: the source's text
// under a line that says so. The line records the text's hash, so a copy
// that was edited since, or that the source has moved on from, shows.
func copyOf(src []byte) string {
	return markPrefix + "copy of " + Source + " sha256:" + hash(src) + ". AFK wrote this file (afk instructions sync). Edit " + Source + ", not this file. -->\n" +
		string(src)
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func includeLine(include string) string {
	return strings.NewReplacer("{path}", Source, "{name}", Source).Replace(include)
}

var copyRE = regexp.MustCompile(`^<!-- afk:instructions copy of AGENTS\.md sha256:([0-9a-f]{64})\.`)

// kind says who wrote a file and whether it carries the source.
type kind struct {
	by       string // "you", "afk", "afk, edited"
	includes bool   // pulls in or holds the current source
	same     bool   // a hand-written file with the source's own text (a symlink to it, say)
	stale    bool   // AFK's copy of an older source
}

// includes reports whether text pulls in the source with one of the
// include forms.
func includes(text string, forms []string) bool {
	for _, line := range strings.Split(text, "\n") {
		for _, f := range forms {
			if f == "" {
				continue
			}
			want := includeLine(f)
			for _, w := range []string{want, strings.Replace(want, Source, "./"+Source, 1)} {
				i := strings.Index(line, w)
				if i < 0 {
					continue
				}
				before := i == 0 || strings.ContainsRune(" \t(>*-", rune(line[i-1]))
				end := i + len(w)
				after := end == len(line) || strings.ContainsRune(" \t.,;:)", rune(line[end]))
				if before && after {
					return true
				}
			}
		}
	}
	return false
}

// classify reads one file. forms are the include forms of the CLIs that
// read it; src is the source's text (nil when there is none).
func classify(text string, forms []string, src []byte) kind {
	if !strings.HasPrefix(text, markPrefix) {
		if src != nil && text == string(src) {
			return kind{by: "you", includes: true, same: true}
		}
		return kind{by: "you", includes: src != nil && includes(text, forms)}
	}
	first, body, _ := strings.Cut(text, "\n")
	if m := copyRE.FindStringSubmatch(first); m != nil {
		switch {
		case hash([]byte(body)) != m[1]:
			return kind{by: "afk, edited"}
		case src != nil && hash(src) == m[1]:
			return kind{by: "afk", includes: true}
		}
		return kind{by: "afk", stale: true}
	}
	for _, f := range forms {
		if f != "" && text == pointer(f) {
			return kind{by: "afk", includes: src != nil}
		}
	}
	// A pointer for a form no reader here uses, or one that was edited.
	return kind{by: "afk, edited", includes: src != nil && includes(body, forms)}
}

// versionLess compares dotted versions number by number.
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(strings.TrimLeft(as[i], "v"))
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(strings.TrimLeft(bs[i], "v"))
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// readsName reports whether this install reads a name at all (an older
// one may not).
func (r Reader) readsName(name string) bool {
	since := r.Since[name]
	return since == "" || r.Version == "" || !versionLess(r.Version, since)
}

// names are every file name the reader's manifest lists.
func (r Reader) names() []string {
	var out []string
	for _, g := range r.Groups {
		out = append(out, g...)
	}
	return out
}

// present is the files at root, among names, that exist, each once (two
// spellings of one file on a file system that ignores case count once; a
// symlink to another of them is a file of its own).
func present(root string, names []string) []string {
	var out []string
	var infos []os.FileInfo
	for _, n := range names {
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(n)))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		dup := false
		for i, o := range infos {
			dup = dup || (strings.EqualFold(out[i], n) && os.SameFile(o, fi))
		}
		if !dup {
			out, infos = append(out, n), append(infos, fi)
		}
	}
	return out
}

// reads is the files at root this install reads.
func (r Reader) reads(root string) []string {
	var out []string
	for _, g := range r.Groups {
		var names []string
		for _, n := range g {
			if r.readsName(n) {
				names = append(names, n)
			}
		}
		got := present(root, names)
		out = append(out, got...)
		if len(got) > 0 && r.Pick == "first" {
			break
		}
	}
	return present(root, out)
}

func readFile(root, rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	return string(b), err == nil
}

// Scan works out each reader's state for the project at root.
func Scan(root string, readers []Reader) Status {
	st := Status{Root: root, Files: []File{}, Rows: []Row{}}
	var src []byte
	if b, err := os.ReadFile(filepath.Join(root, Source)); err == nil {
		src = b
		st.Source = Source
	}
	// Each file is read by the include forms of the CLIs that list it.
	forms := map[string][]string{}
	var all []string
	for _, r := range readers {
		for _, n := range r.names() {
			if _, ok := forms[n]; !ok {
				all = append(all, n)
			}
			forms[n] = append(forms[n], r.Include)
		}
	}
	kinds := map[string]kind{}
	for _, n := range present(root, all) {
		if n == Source {
			st.Files = append(st.Files, File{Path: n, By: "you"})
			continue
		}
		text, ok := readFile(root, n)
		if !ok {
			continue
		}
		k := classify(text, forms[n], src)
		kinds[n] = k
		st.Files = append(st.Files, File{Path: n, By: k.by, Includes: k.includes})
	}
	sort.SliceStable(st.Files, func(i, j int) bool { return st.Files[i].Path == Source && st.Files[j].Path != Source })
	// What a project without a source still has: hand-written files.
	var own []string
	for _, f := range st.Files {
		if f.By != "afk" {
			own = append(own, f.Path)
		}
	}
	for _, r := range readers {
		if !r.Installed {
			continue
		}
		row := Row{Harness: r.Harness, Reads: []string{}, Checked: r.Checked}
		if len(r.Groups) == 0 {
			row.State, row.Note = Unknown, "AFK doesn't know which files it reads"
			st.Rows = append(st.Rows, row)
			continue
		}
		if got := r.reads(root); got != nil {
			row.Reads = got
		}
		kindOf := func(n string) kind {
			if k, ok := kinds[n]; ok {
				return k
			}
			// The same file under another spelling.
			text, _ := readFile(root, n)
			return classify(text, forms[n], src)
		}
		switch {
		case src == nil && len(own) == 0:
			row.State, row.Note = None, "this project has no instructions file"
		case src == nil:
			// No source yet: does it read any of what the project has?
			got := ""
			for _, n := range row.Reads {
				if kindOf(n).by != "afk" {
					got = n
					break
				}
			}
			if got != "" {
				row.State, row.Note = OK, "reads "+got
				break
			}
			row.State, row.File, row.Fix = Missing, own[0], FixAdopt
			row.Note = "reads none of this project's instructions (" + strings.Join(own, ", ") + ")"
		default:
			row.State, row.Note, row.Via, row.File, row.Fix = r.withSource(root, row.Reads, kindOf)
		}
		st.Rows = append(st.Rows, row)
	}
	return st
}

// withSource is a reader's state in a project that has the source.
func (r Reader) withSource(root string, reads []string, kindOf func(string) kind) (state, note, via, file, fix string) {
	for _, n := range reads {
		if n == Source {
			return OK, "reads " + Source, "", "", ""
		}
	}
	for _, n := range reads {
		if k := kindOf(n); k.includes {
			how := "which includes " + Source
			if k.same {
				how = "which is " + Source + "'s own text"
			}
			if k.by == "afk" {
				how = "AFK's pointer to " + Source
				if r.Include == "" {
					how = "AFK's copy of " + Source
				}
			}
			return OK, "reads " + n + ", " + how, n, "", ""
		}
	}
	for _, n := range reads {
		if kindOf(n).stale {
			return Stale, "reads " + n + ", AFK's copy of an older " + Source, "", n, FixSync
		}
	}
	// It reads nothing that carries the source. AFK writes its file when
	// that file isn't there yet; a file someone wrote is theirs.
	if r.Writes != "" {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(r.Writes))); errors.Is(err, os.ErrNotExist) {
			if len(reads) == 0 {
				return Missing, "doesn't read " + Source + sinceNote(r), "", r.Writes, FixSync
			}
			return Missing, "reads " + strings.Join(reads, ", ") + " and not " + Source, "", r.Writes, FixSync
		}
	}
	if len(reads) == 0 {
		return Missing, "doesn't read " + Source + sinceNote(r), "", "", ""
	}
	// A personal or override file (CLAUDE.local.md, AGENTS.override.md)
	// is left out of the source on purpose: it is said, and no fix is
	// offered for it.
	hand, fix := "", ""
	for _, n := range reads {
		if l := strings.ToLower(n); strings.Contains(l, ".local.") || strings.Contains(l, ".override.") {
			continue
		}
		hand, fix = n, FixAdopt
		if r.Include != "" {
			fix = FixLink
		}
		break
	}
	return Shadowed, "reads " + strings.Join(reads, ", ") + ", which " + map[bool]string{true: "doesn't", false: "don't"}[len(reads) == 1] + " include " + Source, "", hand, fix
}

// sinceNote says when an old install is why the source isn't read.
func sinceNote(r Reader) string {
	if v := r.Since[Source]; v != "" && r.Version != "" && versionLess(r.Version, v) {
		return " before version " + v + " (this is " + r.Version + ")"
	}
	return ""
}

// Action is one file AFK wrote, or would write.
type Action struct {
	// Kind is "write" (a new file of AFK's), "refresh" (AFK's copy
	// brought up to date), "source" (the source created or replaced),
	// "point" (a hand-written file replaced by a pointer or copy, on
	// request) or "link" (an include line added to a hand-written file).
	Kind string `json:"kind"`
	Path string `json:"path"`
	// For are the CLIs it is for.
	For  []string `json:"for,omitempty"`
	Note string   `json:"note"`

	content string
}

// Plan is what Sync would do: a file for each CLI that reads none of the
// project's instructions and whose own file isn't there (or is AFK's and
// out of date). Files someone wrote are never in it.
func Plan(root string, readers []Reader) ([]Action, error) {
	src, err := os.ReadFile(filepath.Join(root, Source))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	st := Scan(root, readers)
	byPath := map[string]*Action{}
	var order []string
	for _, r := range readers {
		row, _ := st.Row(r.Harness)
		if row.Fix != FixSync || row.File == "" {
			continue
		}
		a := byPath[row.File]
		if a == nil {
			a = &Action{Kind: "write", Path: row.File, Note: "a pointer to " + Source}
			a.content = pointer(r.Include)
			if r.Include == "" {
				a.content, a.Note = copyOf(src), "a copy of "+Source
			}
			if row.State == Stale {
				a.Kind, a.content, a.Note = "refresh", copyOf(src), "AFK's copy, brought up to date with "+Source
			}
			byPath[row.File] = a
			order = append(order, row.File)
		}
		a.For = append(a.For, r.Harness)
	}
	out := make([]Action, 0, len(order))
	for _, p := range order {
		out = append(out, *byPath[p])
	}
	return out, nil
}

// Apply writes a plan's files. A file that appeared since the plan was
// made, and isn't AFK's, is left alone and reported.
func Apply(root string, plan []Action) (done []Action, err error) {
	for _, a := range plan {
		path := filepath.Join(root, filepath.FromSlash(a.Path))
		if a.Kind == "write" || a.Kind == "refresh" {
			if b, rerr := os.ReadFile(path); rerr == nil && !strings.HasPrefix(string(b), markPrefix) {
				return done, fmt.Errorf("%s is a file AFK didn't write; left as it is", a.Path)
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return done, err
		}
		_, statErr := os.Lstat(path)
		if err := statefile.WriteFile(path, []byte(a.content)); err != nil {
			return done, err
		}
		if errors.Is(statErr, os.ErrNotExist) {
			// A project file, not state: readable like the files beside it.
			_ = os.Chmod(path, 0o644)
		}
		done = append(done, a)
	}
	return done, nil
}

// inRoot checks that a file named on the command line is one inside the
// project, and returns it relative to the root with forward slashes.
func inRoot(root, file string) (string, error) {
	p := file
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	rel, err := filepath.Rel(root, filepath.Clean(p))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is not a file in this project", file)
	}
	return filepath.ToSlash(rel), nil
}

// isSource reports whether a file is the source itself under another
// name (a symlink or a hard link to it).
func isSource(root, rel string) bool {
	a, err1 := os.Stat(filepath.Join(root, Source))
	b, err2 := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}

// formsFor are the include forms of the readers that list a file.
func formsFor(readers []Reader, rel string) (forms []string, listed bool) {
	seen := map[string]bool{}
	for _, r := range readers {
		for _, n := range r.names() {
			if n != rel {
				continue
			}
			listed = true
			if r.Include != "" && !seen[r.Include] {
				seen[r.Include] = true
				forms = append(forms, r.Include)
			}
		}
	}
	return forms, listed
}

// ErrDiffers is returned by PlanAdopt when the project already has a
// source that says something else.
var ErrDiffers = errors.New("the project already has a different " + Source)

// PlanAdopt is what making file the source would do: its text becomes
// AGENTS.md, and the file becomes a pointer to it (a copy for a CLI that
// can't include a file). When AGENTS.md exists with other text it is only
// replaced when replace is set; ErrDiffers otherwise.
func PlanAdopt(root, file string, readers []Reader, replace bool) ([]Action, error) {
	rel, err := inRoot(root, file)
	if err != nil {
		return nil, err
	}
	if rel == Source || isSource(root, rel) {
		return nil, fmt.Errorf("%s is already the source", rel)
	}
	forms, listed := formsFor(readers, rel)
	if !listed {
		return nil, fmt.Errorf("%s is not an instructions file any CLI here reads", rel)
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(b), markPrefix) {
		return nil, fmt.Errorf("AFK wrote %s itself; there is nothing in it to adopt", rel)
	}
	var plan []Action
	src, err := os.ReadFile(filepath.Join(root, Source))
	switch {
	case errors.Is(err, os.ErrNotExist):
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "created from " + rel, content: string(b)})
	case err != nil:
		return nil, err
	case strings.TrimSpace(string(src)) == strings.TrimSpace(string(b)):
		b = src
	case !replace:
		return nil, ErrDiffers
	default:
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "replaced with the text of " + rel, content: string(b)})
	}
	a := Action{Kind: "point", Path: rel, Note: "becomes a pointer to " + Source}
	if len(forms) > 0 {
		a.content = pointer(forms[0])
	} else {
		a.content, a.Note = copyOf(b), "becomes AFK's copy of "+Source
	}
	return append(plan, a), nil
}

// PlanLink is what keeping a hand-written file beside the source would
// do: one line that includes AGENTS.md is added at its top, in the form
// the CLIs that read it understand.
func PlanLink(root, file string, readers []Reader) ([]Action, error) {
	rel, err := inRoot(root, file)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, Source)); err != nil {
		return nil, fmt.Errorf("this project has no %s to include; afk instructions adopt %s makes one from it", Source, rel)
	}
	forms, listed := formsFor(readers, rel)
	switch {
	case isSource(root, rel) && rel != Source:
		return nil, fmt.Errorf("%s is %s itself (a link to it); there is nothing to add", rel, Source)
	case rel == Source || !listed:
		return nil, fmt.Errorf("%s is not an instructions file any CLI here reads", rel)
	case len(forms) == 0:
		return nil, fmt.Errorf("no CLI that reads %s can include another file; afk instructions adopt %s makes it the source instead", rel, rel)
	}
	text, ok := readFile(root, rel)
	if !ok {
		return nil, fmt.Errorf("%s: no such file", rel)
	}
	var add []string
	for _, f := range forms {
		if !includes(text, []string{f}) {
			add = append(add, includeLine(f))
		}
	}
	if len(add) == 0 {
		return nil, nil
	}
	return []Action{{Kind: "link", Path: rel, Note: "gets the line " + strings.Join(add, " and ") + " at its top",
		content: strings.Join(add, "\n") + "\n\n" + text}}, nil
}

// WrittenByAFK reports whether the file at root is one AFK wrote and
// nobody changed since.
func WrittenByAFK(root, rel string, readers []Reader) bool {
	text, ok := readFile(root, rel)
	if !ok {
		return false
	}
	forms, _ := formsFor(readers, rel)
	src, _ := os.ReadFile(filepath.Join(root, Source))
	return classify(text, forms, src).by == "afk"
}
