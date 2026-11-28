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
	"io"
	"os"
	"path"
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
	// Stale says it is AFK's copy of an older source.
	Stale bool `json:"stale,omitempty"`
	// Personal says it is a personal or override file (CLAUDE.local.md,
	// AGENTS.override.md): left out of the shared instructions on purpose.
	Personal bool `json:"personal,omitempty"`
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

// MaxFile is the largest instructions file AFK reads.
const MaxFile = 1 << 20

// AFK writes three kinds of file, each under one comment line that says
// so and carries the SHA-256 of what follows it. A file whose text no
// longer matches that hash was edited since, and is its editor's.
const (
	whatPointer = "pointer to" // lines that include the source
	whatCopy    = "copy of"    // the source's text, for a CLI that can't include a file
	whatNote    = "note about" // nothing: every CLI that reads the file reads the source too
)

var markRE = regexp.MustCompile(`^<!-- afk:instructions (pointer to|copy of|note about) AGENTS\.md sha256:([0-9a-f]{64})\.`)

// oldPointerMark is the first line of the pointers AFK wrote before they
// carried a hash.
const oldPointerMark = markPrefix + "pointer to " + Source + ". AFK wrote this file (afk instructions sync). Edit " + Source + ", not this file. -->"

func marked(what, tail, body string) string {
	return markPrefix + what + " " + Source + " sha256:" + hash([]byte(body)) + ". " + tail + " -->\n" + body
}

const editSource = "AFK wrote this file (afk instructions sync). Edit " + Source + ", not this file."

// pointer is the file AFK writes at rel for CLIs that can include another
// file: one include line for each form.
func pointer(rel string, forms ...string) string {
	var b strings.Builder
	for _, f := range forms {
		b.WriteString(includeLine(f, rel) + "\n")
	}
	return marked(whatPointer, editSource, b.String())
}

// copyOf is the file AFK writes for a CLI that can't include one: the
// source's text. Its hash is the source's, so a copy the source has moved
// on from shows.
func copyOf(src []byte) string {
	return marked(whatCopy, editSource, string(src))
}

// noteOf is what is left of a file whose text became the source when
// every CLI that reads it reads the source too: nothing but the line that
// says so. A copy there would only say everything twice.
func noteOf() string {
	return marked(whatNote, "AFK moved this file's text to "+Source+", which every CLI that reads this file reads too. Edit "+Source+", not this file.", "")
}

// hash is the SHA-256 of a text with its line ends as "\n", so a checkout
// that turns them into "\r\n" doesn't make AFK's own files look edited.
func hash(b []byte) string {
	sum := sha256.Sum256([]byte(lf(string(b))))
	return hex.EncodeToString(sum[:])
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// sourcePath is the source as a file at rel names it: AGENTS.md from the
// root, ../AGENTS.md from .claude/CLAUDE.md. A CLI resolves an include
// from the file that holds it.
func sourcePath(rel string) string {
	p, err := filepath.Rel(filepath.Dir(filepath.FromSlash(rel)), Source)
	if err != nil {
		return Source
	}
	return filepath.ToSlash(p)
}

func includeWith(include, p string) string {
	return strings.NewReplacer("{path}", p, "{name}", Source).Replace(include)
}

// includeLine is the line that includes the source from the file at rel.
func includeLine(include, rel string) string {
	return includeWith(include, sourcePath(rel))
}

// kind says who wrote a file and what it holds.
type kind struct {
	by      string // "you", "afk", "afk, edited"
	what    string // for AFK's own: whatPointer, whatCopy or whatNote
	same    bool   // a hand-written file with the source's own text (a symlink to it, say)
	current bool   // AFK's copy of the source as it is now
	stale   bool   // AFK's copy of an older source
	body    string // the text an include line is looked for in
}

// carries reports whether the file at rel brings the source to a CLI
// with this include form ("" for one that can't include a file).
func (k kind) carries(include, rel string) bool {
	return k.same || k.current || (include != "" && includes(k.body, include, rel))
}

// includes reports whether the text of the file at rel pulls in the
// source with this include form. A line inside a code fence is an
// example, not an include.
func includes(text, include, rel string) bool {
	if include == "" {
		return false
	}
	p := sourcePath(rel)
	wants := []string{includeWith(include, p), includeWith(include, "./"+p)}
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		for _, w := range wants {
			for from := 0; ; {
				i := strings.Index(line[from:], w)
				if i < 0 {
					break
				}
				i += from
				before := i == 0 || strings.ContainsRune(" \t(>*-", rune(line[i-1]))
				end := i + len(w)
				after := end == len(line) || strings.ContainsRune(" \t.,;:)", rune(line[end]))
				if before && after {
					return true
				}
				from = i + 1
			}
		}
	}
	return false
}

// classify reads one file's text. src is the source's text (nil when
// there is none).
func classify(text string, src []byte) kind {
	text = lf(text)
	if !strings.HasPrefix(text, markPrefix) {
		if src != nil && text == lf(string(src)) {
			return kind{by: "you", same: true, body: text}
		}
		return kind{by: "you", body: text}
	}
	first, body, _ := strings.Cut(text, "\n")
	if first == oldPointerMark && !strings.Contains(strings.TrimRight(body, "\n"), "\n") && strings.HasSuffix(strings.TrimSpace(body), Source+")") || first == oldPointerMark && strings.TrimSpace(body) == "@"+Source {
		return kind{by: "afk", what: whatPointer, body: body}
	}
	m := markRE.FindStringSubmatch(first)
	if m == nil || hash([]byte(body)) != m[2] {
		// One of AFK's that was changed since: its editor's now.
		return kind{by: "afk, edited", body: body}
	}
	k := kind{by: "afk", what: m[1], body: body}
	if k.what == whatCopy {
		k.current = src != nil && hash(src) == m[2]
		k.stale = !k.current
	}
	return k
}

// versionLess compares dotted versions number by number. Only the digits
// a part starts with count, and a version with a suffix (2.1.277-rc.1)
// comes before the same version without one.
func versionLess(a, b string) bool {
	core := func(v string) (nums []int, pre bool) {
		v = strings.TrimLeft(v, "vV")
		if i := strings.IndexAny(v, "-+"); i >= 0 {
			pre = v[i] == '-'
			v = v[:i]
		}
		for _, part := range strings.Split(v, ".") {
			n := 0
			for n < len(part) && part[n] >= '0' && part[n] <= '9' {
				n++
			}
			x, _ := strconv.Atoi(part[:n])
			nums = append(nums, x)
		}
		return nums, pre
	}
	as, apre := core(a)
	bs, bpre := core(b)
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x != y {
			return x < y
		}
	}
	return apre && !bpre
}

// readsName reports whether this install reads a name at all. A name
// that came with a version is read only by an install known to be at
// least that version: one AFK couldn't ask is taken not to read it, so
// the worst AFK does is write a pointer the CLI didn't need.
func (r Reader) readsName(name string) bool {
	since := r.Since[name]
	return since == "" || (r.Version != "" && !versionLess(r.Version, since))
}

// names are every file name the reader's manifest lists.
func (r Reader) names() []string {
	var out []string
	for _, g := range r.Groups {
		out = append(out, g...)
	}
	return out
}

// Personal reports whether a file is a personal or override file
// (CLAUDE.local.md, AGENTS.override.md): its owner keeps it out of the
// shared instructions on purpose, so AFK never offers to share it.
func Personal(name string) bool {
	l := strings.ToLower(path.Base(filepath.ToSlash(name)))
	return strings.Contains(l, ".local.") || strings.Contains(l, ".override.")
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

// readRegular reads a file that is a regular file of at most MaxFile
// bytes. Anything else (a pipe, a device, a folder, a file that large) is
// an error and is never opened to its end: an instructions file is small
// text, and AFK must not hang or fill memory on one that isn't.
func readRegular(p string) ([]byte, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(p)
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	if fi.Size() > MaxFile {
		return nil, fmt.Errorf("%s is larger than the 1 MiB AFK reads as instructions", name)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFile {
		return nil, fmt.Errorf("%s is larger than the 1 MiB AFK reads as instructions", name)
	}
	return b, nil
}

func readFile(root, rel string) (string, bool) {
	b, err := readRegular(filepath.Join(root, filepath.FromSlash(rel)))
	return string(b), err == nil
}

// readSource is the source's text (nil, nil when the project has none).
func readSource(root string) ([]byte, error) {
	b, err := readRegular(filepath.Join(root, Source))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// Scan works out each reader's state for the project at root.
func Scan(root string, readers []Reader) Status {
	st := Status{Root: root, Files: []File{}, Rows: []Row{}}
	// A source AFK can't read (too large, not a file) is no source.
	src, _ := readSource(root)
	if src != nil {
		st.Source = Source
	}
	var all []string
	seen := map[string]bool{}
	for _, r := range readers {
		for _, n := range r.names() {
			if !seen[n] {
				seen[n] = true
				all = append(all, n)
			}
		}
	}
	kinds := map[string]kind{}
	for _, n := range present(root, all) {
		if n == Source {
			if src != nil {
				st.Files = append(st.Files, File{Path: n, By: "you"})
			}
			continue
		}
		text, ok := readFile(root, n)
		if !ok {
			continue
		}
		k := classify(text, src)
		kinds[n] = k
		f := File{Path: n, By: k.by, Stale: k.stale, Personal: k.by != "afk" && Personal(n)}
		for _, r := range readers {
			f.Includes = f.Includes || (src != nil && contains(r.names(), n) && k.carries(r.Include, n))
		}
		st.Files = append(st.Files, f)
	}
	sort.SliceStable(st.Files, func(i, j int) bool { return st.Files[i].Path == Source && st.Files[j].Path != Source })
	// What a project without a source still has: files someone wrote, and
	// among them the ones that could be shared.
	var own, share []string
	for _, f := range st.Files {
		if f.By != "afk" && f.Path != Source {
			own = append(own, f.Path)
			if !f.Personal {
				share = append(share, f.Path)
			}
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
			return classify(text, src)
		}
		switch {
		case src == nil && len(own) == 0:
			row.State, row.Note = None, "this project has no instructions file"
		case src == nil:
			// No source yet: does it read any of what the project has?
			got := ""
			for _, n := range row.Reads {
				if n != Source && kindOf(n).by != "afk" {
					got = n
					break
				}
			}
			switch {
			case got != "":
				row.State, row.Note = OK, "reads "+got
			case len(share) == 0:
				// Only personal files: nothing here is meant for it.
				row.State, row.Note = None, "this project has only personal instructions ("+strings.Join(own, ", ")+")"
			default:
				row.State, row.File, row.Fix = Missing, share[0], FixAdopt
				row.Note = "reads none of this project's instructions (" + strings.Join(share, ", ") + ")"
			}
		default:
			row.State, row.Note, row.Via, row.File, row.Fix = r.withSource(root, row.Reads, kindOf)
		}
		st.Rows = append(st.Rows, row)
	}
	return st
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// withSource is a reader's state in a project that has the source.
func (r Reader) withSource(root string, reads []string, kindOf func(string) kind) (state, note, via, file, fix string) {
	for _, n := range reads {
		if n == Source {
			return OK, "reads " + Source, "", "", ""
		}
	}
	for _, n := range reads {
		if k := kindOf(n); k.carries(r.Include, n) {
			how := "which includes " + Source
			switch {
			case k.same:
				how = "which is " + Source + "'s own text"
			case k.by == "afk" && k.what == whatCopy:
				how = "AFK's copy of " + Source
			case k.by == "afk":
				how = "AFK's pointer to " + Source
			}
			return OK, "reads " + n + ", " + how, n, "", ""
		}
	}
	for _, n := range reads {
		if k := kindOf(n); k.stale {
			return Stale, "reads " + n + ", AFK's copy of an older " + Source, "", n, FixSync
		} else if k.by == "afk" {
			// AFK's own file, with no line this CLI understands: AFK
			// writes it again.
			return Stale, "reads " + n + ", AFK's file, which has no line it understands", "", n, FixSync
		}
	}
	// It reads nothing that carries the source. AFK writes its file when
	// nothing is there yet; a file or a link someone made is theirs.
	if r.Writes != "" {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(r.Writes))); errors.Is(err, os.ErrNotExist) {
			if len(reads) == 0 {
				return Missing, "doesn't read " + Source + sinceNote(r), "", r.Writes, FixSync
			}
			return Missing, "reads " + strings.Join(reads, ", ") + " and not " + Source, "", r.Writes, FixSync
		}
	}
	if len(reads) == 0 {
		note := "doesn't read " + Source + sinceNote(r)
		if r.Writes != "" {
			// Something is where AFK's file would go, and it isn't a file
			// the CLI reads: a link whose target is gone, or a folder.
			note += "; " + r.Writes + " is there and can't be read as instructions, and AFK leaves it as it is"
		}
		return Missing, note, "", "", ""
	}
	// A personal or override file is left out of the source on purpose:
	// it is said, and no fix is offered for it.
	hand, fix := "", ""
	for _, n := range reads {
		if Personal(n) {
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

// sinceNote says when an old install, or one AFK couldn't ask, is why
// the source isn't read.
func sinceNote(r Reader) string {
	v := r.Since[Source]
	switch {
	case v == "":
		return ""
	case r.Version == "":
		return " before version " + v + ", and AFK couldn't tell which version this is"
	case versionLess(r.Version, v):
		return " before version " + v + " (this is " + r.Version + ")"
	}
	return ""
}

// Action is one file AFK wrote, or would write.
type Action struct {
	// Kind is "write" (a new file of AFK's), "refresh" (AFK's own file
	// brought up to date), "source" (the source created or replaced),
	// "point" (a hand-written file replaced by a pointer, a copy or a
	// note, on request) or "link" (an include line added to a
	// hand-written file).
	Kind string `json:"kind"`
	Path string `json:"path"`
	// For are the CLIs it is for.
	For  []string `json:"for,omitempty"`
	Note string   `json:"note"`

	content string
	// was is the SHA-256 of what was at Path when the plan was made (""
	// when nothing was). Apply writes only when that is still so.
	was string
}

// rawHash is a file's hash byte for byte, for "is it still what I read".
func rawHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Fingerprint identifies a plan: the same files, changes and starting
// points give the same fingerprint. A plan shown to someone and the plan
// made again when they say yes must have the same one.
func Fingerprint(plan []Action) string {
	h := sha256.New()
	for _, a := range plan {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", a.Kind, a.Path, a.was, rawHash([]byte(a.content)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// needs reports whether the reader gets the source only through the file
// at rel: it reads rel, and with rel there it doesn't read the source
// itself.
func (r Reader) needs(rel string) bool {
	at := func(name string) int {
		for i, g := range r.Groups {
			if contains(g, name) {
				return i
			}
		}
		return -1
	}
	gr, gs := at(rel), at(Source)
	switch {
	case gr < 0:
		return false
	case gs < 0 || !r.readsName(Source):
		return true
	case r.Pick == "first":
		// The first group with a file wins: a source in a later group
		// is never reached, and one in an earlier group means rel isn't.
		return gs > gr
	}
	return false
}

// fileFor is what AFK writes at rel so the source reaches the CLIs that
// get it only through that file: lines that include it, in each of those
// CLIs' own forms; the source's text when one of them can't include a
// file; or only a note when no CLI needs the file at all. The CLIs on
// this machine decide, and when none of them needs it, every CLI AFK
// knows does.
func fileFor(rel string, readers []Reader, src []byte) (content, note string, who []string) {
	var forms []string
	copyIt, any := false, false
	collect := func(installedOnly bool) {
		for _, r := range readers {
			if (installedOnly && !r.Installed) || !r.needs(rel) {
				continue
			}
			any = true
			who = append(who, r.Harness)
			if r.Include == "" {
				copyIt = true
			} else if !contains(forms, r.Include) {
				forms = append(forms, r.Include)
			}
		}
	}
	collect(true)
	if !any {
		collect(false)
	}
	switch {
	case !any:
		return noteOf(), "a note that its text is in " + Source, nil
	case copyIt:
		return copyOf(src), "a copy of " + Source, who
	}
	return pointer(rel, forms...), "a pointer to " + Source, who
}

// Plan is what Sync would do: a file for each CLI that reads none of the
// project's instructions and whose own file isn't there, and every file
// of AFK's that is out of date. Files someone wrote are never in it.
func Plan(root string, readers []Reader) ([]Action, error) {
	src, err := readSource(root)
	if err != nil || src == nil {
		return nil, err
	}
	st := Scan(root, readers)
	byPath := map[string]*Action{}
	var order []string
	add := func(rel, kind string) *Action {
		if a := byPath[rel]; a != nil {
			return a
		}
		a := &Action{Kind: kind, Path: rel}
		a.content, a.Note, _ = fileFor(rel, readers, src)
		if kind == "refresh" {
			a.Note = "AFK's file, brought up to date with " + Source
			if b, err := readRegular(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				a.was = rawHash(b)
			}
		}
		byPath[rel] = a
		order = append(order, rel)
		return a
	}
	for _, r := range readers {
		row, ok := st.Row(r.Harness)
		if !ok || row.Fix != FixSync || row.File == "" {
			continue
		}
		kind := "write"
		if row.State == Stale {
			kind = "refresh"
		}
		a := add(row.File, kind)
		a.For = append(a.For, r.Harness)
	}
	// A copy of AFK's that no row complains about is still out of date: a
	// CLI that reads the source and the copy would get two versions.
	for _, f := range st.Files {
		if f.By == "afk" && f.Stale && byPath[f.Path] == nil {
			a := add(f.Path, "refresh")
			for _, r := range readers {
				if r.Installed && contains(r.names(), f.Path) {
					a.For = append(a.For, r.Harness)
				}
			}
		}
	}
	out := make([]Action, 0, len(order))
	for _, p := range order {
		out = append(out, *byPath[p])
	}
	return out, nil
}

// inProject is where the file at rel is once the links in its folders
// are followed. It is an error when that is outside the project: AFK
// writes a project's files, never one a link in it leads to.
func inProject(root, rel string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	p := filepath.Join(realRoot, filepath.FromSlash(rel))
	dir := filepath.Dir(p)
	for d := dir; ; d = filepath.Dir(d) {
		real, err := filepath.EvalSymlinks(d)
		if err == nil {
			tail, _ := filepath.Rel(d, dir)
			realDir := filepath.Join(real, tail)
			if realDir != realRoot && !strings.HasPrefix(realDir, realRoot+string(filepath.Separator)) {
				return "", fmt.Errorf("%s is reached through a link that leaves this project (%s); AFK writes only inside the project", rel, realDir)
			}
			return filepath.Join(realDir, filepath.Base(p)), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(d) == d {
			return "", fmt.Errorf("%s: %w", rel, err)
		}
	}
}

// isLink reports whether the path itself is a symlink.
func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// Apply writes a plan's files. It first checks every file against what
// the plan was made from, and writes nothing when one of them changed,
// appeared or turned out to be a link since: an edit made while AFK was
// asking is never lost.
func Apply(root string, plan []Action) (done []Action, err error) {
	paths := make([]string, len(plan))
	skip := make([]bool, len(plan))
	for i, a := range plan {
		p, err := inProject(root, a.Path)
		if err != nil {
			return nil, err
		}
		paths[i] = p
		fi, lerr := os.Lstat(p)
		switch {
		case errors.Is(lerr, os.ErrNotExist):
			if a.was != "" {
				return nil, fmt.Errorf("%s is gone since AFK looked at it; nothing was written", a.Path)
			}
		case lerr != nil:
			return nil, lerr
		case fi.Mode()&os.ModeSymlink != 0:
			return nil, fmt.Errorf("%s is a link; AFK leaves links as they are, and nothing was written", a.Path)
		case !fi.Mode().IsRegular():
			return nil, fmt.Errorf("%s is not a file AFK can write; nothing was written", a.Path)
		default:
			b, rerr := readRegular(p)
			switch {
			case rerr != nil:
				return nil, rerr
			case string(b) == a.content:
				skip[i] = true
			case a.was == "":
				return nil, fmt.Errorf("%s is a file AFK didn't write; left as it is, and nothing was written", a.Path)
			case rawHash(b) != a.was:
				return nil, fmt.Errorf("%s changed since AFK looked at it; nothing was written. Run it again to work from the file as it is now", a.Path)
			}
		}
	}
	for i, a := range plan {
		if skip[i] {
			continue
		}
		p := paths[i]
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return done, err
		}
		_, statErr := os.Lstat(p)
		if err := statefile.WriteFile(p, []byte(a.content)); err != nil {
			return done, err
		}
		if errors.Is(statErr, os.ErrNotExist) {
			// A project file, not state: readable like the files beside it.
			_ = os.Chmod(p, 0o644)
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

// listedAs is the name some CLI's manifest lists the file at rel under
// ("" when none does). On a file system that ignores case claude.md is
// CLAUDE.md, and is listed as that.
func listedAs(root string, readers []Reader, rel string) string {
	fold := ""
	fi, ferr := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	for _, r := range readers {
		for _, n := range r.names() {
			if n == rel {
				return n
			}
			if fold == "" && ferr == nil && strings.EqualFold(n, rel) {
				if o, err := os.Stat(filepath.Join(root, filepath.FromSlash(n))); err == nil && os.SameFile(fi, o) {
					fold = n
				}
			}
		}
	}
	return fold
}

// yours checks that the file at rel is one AFK may change on request: a
// file in the project that a CLI reads, that isn't personal, and that is
// a file and not a link to one. It returns the name it is listed under,
// where it is, and its text.
func yours(root, rel string, readers []Reader) (name, p string, text []byte, err error) {
	if Personal(rel) {
		return "", "", nil, fmt.Errorf("%s is a personal file, kept out of the shared instructions on purpose; AFK leaves it as it is", rel)
	}
	if name = listedAs(root, readers, rel); name == "" {
		return "", "", nil, fmt.Errorf("%s is not an instructions file any CLI here reads", rel)
	}
	if p, err = inProject(root, rel); err != nil {
		return "", "", nil, err
	}
	if isLink(p) {
		return "", "", nil, fmt.Errorf("%s is a link to another file; AFK leaves links as they are. Change the file it points to, or put a file in its place", rel)
	}
	if text, err = readRegular(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil, fmt.Errorf("%s: no such file", rel)
		}
		return "", "", nil, err
	}
	return name, p, text, nil
}

// ErrDiffers is returned by PlanAdopt when the project already has a
// source that says something else.
var ErrDiffers = errors.New("the project already has a different " + Source)

// handWritten is the text of one of AFK's files that was edited since,
// without what AFK put there: its first line, and the lines that include
// the source (the text is about to become the source).
func handWritten(body, rel string, readers []Reader) string {
	var keep []string
	for _, line := range strings.Split(body, "\n") {
		own := false
		for _, r := range readers {
			own = own || (r.Include != "" && strings.TrimSpace(strings.TrimRight(line, "\r")) == includeLine(r.Include, rel))
		}
		if !own {
			keep = append(keep, line)
		}
	}
	return strings.TrimLeft(strings.Join(keep, "\n"), "\r\n")
}

// PlanAdopt is what making file the source would do: its text becomes
// AGENTS.md, and the file becomes what brings AGENTS.md to the CLIs that
// read it (a pointer, a copy for a CLI that can't include a file, or only
// a note when they all read AGENTS.md anyway). When AGENTS.md exists with
// other text it is only replaced when replace is set; ErrDiffers
// otherwise.
func PlanAdopt(root, file string, readers []Reader, replace bool) ([]Action, error) {
	rel, err := inRoot(root, file)
	if err != nil {
		return nil, err
	}
	if rel == Source || isSource(root, rel) {
		return nil, fmt.Errorf("%s is already the source", rel)
	}
	name, _, b, err := yours(root, rel, readers)
	if err != nil {
		return nil, err
	}
	was := rawHash(b)
	src, err := readSource(root)
	if err != nil {
		return nil, err
	}
	switch k := classify(string(b), src); k.by {
	case "afk":
		return nil, fmt.Errorf("AFK wrote %s itself; there is nothing in it to adopt", rel)
	case "afk, edited":
		b = []byte(handWritten(k.body, rel, readers))
		if strings.TrimSpace(string(b)) == "" {
			return nil, fmt.Errorf("%s has nothing of yours in it to adopt", rel)
		}
	}
	srcPath, err := inProject(root, Source)
	if err != nil {
		return nil, err
	}
	if isLink(srcPath) {
		return nil, fmt.Errorf("%s is a link to another file; AFK leaves links as they are", Source)
	}
	var plan []Action
	switch {
	case src == nil:
		if _, err := os.Lstat(srcPath); err == nil {
			return nil, fmt.Errorf("%s is there and AFK can't read it as instructions; nothing to adopt into", Source)
		}
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "created from " + rel, content: string(b)})
	case strings.TrimSpace(lf(string(src))) == strings.TrimSpace(lf(string(b))):
		b = src
	case !replace:
		return nil, ErrDiffers
	default:
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "replaced with the text of " + rel, content: string(b), was: rawHash(src)})
	}
	a := Action{Kind: "point", Path: rel, was: was}
	var note string
	a.content, note, a.For = fileFor(name, readers, b)
	a.Note = "becomes " + strings.Replace(note, "a copy", "AFK's copy", 1)
	return append(plan, a), nil
}

// PlanLink is what keeping a hand-written file beside the source would
// do: one line that includes AGENTS.md is added at its top, in the form
// of each CLI that gets AGENTS.md only through that file.
func PlanLink(root, file string, readers []Reader) ([]Action, error) {
	rel, err := inRoot(root, file)
	if err != nil {
		return nil, err
	}
	src, err := readSource(root)
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, fmt.Errorf("this project has no %s to include; afk instructions adopt %s makes one from it", Source, rel)
	}
	switch {
	case isSource(root, rel) && rel != Source:
		return nil, fmt.Errorf("%s is %s itself (a link to it); there is nothing to add", rel, Source)
	case rel == Source:
		return nil, fmt.Errorf("%s is not an instructions file any CLI here reads", rel)
	}
	name, _, b, err := yours(root, rel, readers)
	if err != nil {
		return nil, err
	}
	if classify(string(b), src).by == "afk" {
		return nil, fmt.Errorf("AFK wrote %s itself; afk instructions sync keeps it up to date", rel)
	}
	var forms, who []string
	any := false
	collect := func(installedOnly bool) {
		for _, r := range readers {
			if installedOnly && !r.Installed {
				continue
			}
			if !r.needs(name) {
				continue
			}
			any = true
			if r.Include != "" {
				who = append(who, r.Harness)
				if !contains(forms, r.Include) {
					forms = append(forms, r.Include)
				}
			}
		}
	}
	collect(true)
	if !any {
		collect(false)
	}
	switch {
	case !any:
		return nil, fmt.Errorf("every CLI that reads %s reads %s too; there is nothing to add", rel, Source)
	case len(forms) == 0:
		return nil, fmt.Errorf("no CLI that reads %s can include another file; afk instructions adopt %s makes it the source instead", rel, rel)
	}
	text := string(b)
	var add []string
	for _, f := range forms {
		if !includes(text, f, rel) {
			add = append(add, includeLine(f, rel))
		}
	}
	if len(add) == 0 {
		return nil, nil
	}
	// The file keeps its own line ends.
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	return []Action{{Kind: "link", Path: rel, For: who, Note: "gets the line " + strings.Join(add, " and ") + " at its top",
		content: strings.Join(add, nl) + nl + nl + text, was: rawHash(b)}}, nil
}

// WrittenByAFK reports whether the file at root is one AFK wrote and
// nobody changed since.
func WrittenByAFK(root, rel string) bool {
	text, ok := readFile(root, rel)
	if !ok {
		return false
	}
	src, _ := readSource(root)
	return classify(text, src).by == "afk"
}

// Names is every file name some CLI's manifest lists, each once.
func Names(readers []Reader) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range readers {
		for _, n := range r.names() {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}
