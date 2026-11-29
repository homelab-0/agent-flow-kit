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
	// Adopt says how making File the source would be asked for, when it
	// would run: AdoptPlain, or AdoptReplace when the project's source
	// says something else, so adopt takes --replace. For a link fix it is
	// the other choice; "" when adopt would be refused.
	Adopt string `json:"adopt,omitempty"`
	// Note says it in a sentence.
	Note string `json:"note"`
	// Checked is what the manifest's table was checked against.
	Checked string `json:"checked,omitempty"`

	// others are the files a link or adopt fix could be about besides
	// File, in the order they would be tried when File's is refused.
	others []string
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

// oldPointers are the two lines those pointers held, one of them each.
// Anything else under that first line is someone's own text.
var oldPointers = []string{"@" + Source, "@[" + Source + "](" + Source + ")"}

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
	// alt is where the file really is, when that is another folder of the
	// project than its name says (the name is a link, or sits in a linked
	// folder). An include line is a path from a folder, and AFK can't tell
	// which of the two a CLI starts from. out says the file is really
	// outside the project, where the same holds and AFK can't even say
	// what a line would name.
	alt string
	out bool
}

// carries reports whether the file at rel brings the source to a CLI
// with this include form ("" for one that can't include a file). A file
// that is really in another folder carries it by an include line only
// when the line names the source from both.
func (k kind) carries(include, rel string) bool {
	if k.same || k.current {
		return true
	}
	return include != "" && !k.out && includes(k.body, include, rel) && (k.alt == "" || includes(k.body, include, k.alt))
}

// unsure reports whether the file has an include line that names the
// source from its name's folder and not from the folder it is really in.
func (k kind) unsure(include, rel string) bool {
	if k.same || k.current || include == "" || !includes(k.body, include, rel) {
		return false
	}
	return k.out || (k.alt != "" && !includes(k.body, include, k.alt))
}

// fences follows a Markdown text line by line and says which lines are
// inside a fenced code block. A block opens with three or more backticks
// or tildes and closes only with the same character, at least as many of
// them, and nothing after. Backticks with a backtick later on the line are
// a code span, not a fence.
type fences struct {
	char byte // the character of the open fence, 0 outside one
	n    int  // how many of them opened it
}

// in reports whether the line is part of a fenced block (its opening and
// closing lines count). A fence may be indented, as it is in a list.
func (f *fences) in(line string) bool {
	t := strings.TrimSpace(line)
	n := 0
	for n < len(t) && (t[0] == '`' || t[0] == '~') && t[n] == t[0] {
		n++
	}
	if f.char == 0 {
		if n >= 3 && !(t[0] == '`' && strings.Contains(t[n:], "`")) {
			f.char, f.n = t[0], n
			return true
		}
		return false
	}
	if n >= f.n && t[0] == f.char && t[n:] == "" {
		f.char, f.n = 0, 0
	}
	return true
}

// uncommented is a line without what is inside an HTML comment. open says
// a comment was open when the line began, and is returned for the next
// line. AFK can't tell that a CLI follows an include someone commented
// out, so it takes it that the CLI doesn't.
func uncommented(line string, open bool) (string, bool) {
	var b strings.Builder
	for {
		if open {
			i := strings.Index(line, "-->")
			if i < 0 {
				return b.String(), true
			}
			line, open = line[i+3:], false
			// What stood on either side of the comment doesn't run together.
			b.WriteByte(' ')
		}
		i := strings.Index(line, "<!--")
		if i < 0 {
			b.WriteString(line)
			return b.String(), false
		}
		b.WriteString(line[:i])
		line, open = line[i+4:], true
	}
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
	// Most texts hold no include at all, and Scan asks this of every file
	// before every run.
	if !holdsAny(text, wants) {
		return false
	}
	var f fences
	commented := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if !commented && f.in(line) {
			continue
		}
		if line, commented = uncommented(line, commented); line == "" {
			continue
		}
		if includesIn(line, wants) {
			return true
		}
	}
	return false
}

// includesIn reports whether one line, with its comments taken out, holds
// one of the include forms as a word of its own.
func includesIn(line string, wants []string) bool {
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
	return false
}

// holdsAny reports whether text holds one of the strings anywhere.
func holdsAny(text string, wants []string) bool {
	for _, w := range wants {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// classify reads one file's text. src is the source's text (nil when
// there is none).
func classify(text string, src []byte) kind {
	raw := text
	text = lf(text)
	if !strings.HasPrefix(text, markPrefix) {
		if src != nil && text == lf(string(src)) {
			return kind{by: "you", same: true, body: text}
		}
		return kind{by: "you", body: text}
	}
	first, body, _ := strings.Cut(text, "\n")
	if first == oldPointerMark && contains(oldPointers, strings.TrimRight(body, "\n")) {
		return kind{by: "afk", what: whatPointer, body: body}
	}
	m := markRE.FindStringSubmatch(first)
	// A copy made before the hash was taken with "\n" line ends carries the
	// hash of its bytes.
	_, rawBody, _ := strings.Cut(raw, "\n")
	if m == nil || (hash([]byte(body)) != m[2] && rawHash([]byte(rawBody)) != m[2]) {
		// One of AFK's that was changed since: its editor's now.
		return kind{by: "afk, edited", body: body}
	}
	k := kind{by: "afk", what: m[1], body: body}
	if k.what == whatCopy {
		k.current = src != nil && (hash(src) == m[2] || rawHash(src) == m[2])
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

// tree is a project's files: the ones on disk and, over them, the text a
// plan would leave (none for the project as it is). Scan and Plan read
// through it, so AFK can say what else a plan leads to before anything is
// written.
type tree struct {
	root string
	over map[string]string
}

func (t tree) path(rel string) string { return filepath.Join(t.root, filepath.FromSlash(rel)) }

// read is the text of the file at rel. A link to a file the plan
// changes reads as what the plan leaves there.
func (t tree) read(rel string) (string, bool) {
	if s, ok := t.over[rel]; ok {
		return s, true
	}
	if len(t.over) > 0 {
		if s, ok := t.over[t.linkTarget(rel)]; ok {
			return s, true
		}
	}
	b, err := readRegular(t.path(rel))
	return string(b), err == nil
}

// exists reports whether anything is at rel: a file, a link, a folder.
func (t tree) exists(rel string) bool {
	if _, ok := t.over[rel]; ok {
		return true
	}
	_, err := os.Lstat(t.path(rel))
	return !errors.Is(err, os.ErrNotExist)
}

// source is the source's text (nil, nil when the project has none).
func (t tree) source() ([]byte, error) {
	if s, ok := t.over[Source]; ok {
		return []byte(s), nil
	}
	return readSource(t.root)
}

// changeable reports whether the file at rel is one AFK changes when it
// is asked to: a file in the project, not a link to one.
func (t tree) changeable(rel string) bool {
	p, err := inProject(t.root, rel)
	return err == nil && !isLink(p)
}

// adoptable reports whether adopt could write the source here: where it
// goes is free, or holds a file that is not a link.
func (t tree) adoptable() bool {
	if _, ok := t.over[Source]; ok {
		return true
	}
	p, err := inProject(t.root, Source)
	if err != nil || isLink(p) {
		return false
	}
	if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
		return true
	}
	src, err := readSource(t.root)
	return err == nil && src != nil
}

// linkTarget is the file of this project a link at rel leads to, by its
// path from the root. It is "" when rel isn't a link, or leads out of the
// project or to nothing.
func (t tree) linkTarget(rel string) string {
	p := t.path(rel)
	if !isLink(p) {
		return ""
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	realRoot, err := filepath.EvalSymlinks(t.root)
	if err != nil {
		return ""
	}
	in, err := filepath.Rel(realRoot, real)
	if err != nil || in == "." || in == ".." || strings.HasPrefix(in, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(in)
}

// writable is the file AFK writes to change what is read at rel: rel
// itself, or the project file a link at rel leads to. A link is never
// written, whatever it leads to. It is "" when there is no file AFK may
// change: the file is the source under another name, or the link leaves
// the project, or leads to a personal file.
func (t tree) writable(rel string) string {
	if isSource(t.root, rel) {
		return ""
	}
	if t.changeable(rel) {
		return rel
	}
	if to := t.linkTarget(rel); to != "" && !Personal(to) && t.changeable(to) {
		return to
	}
	return ""
}

// kind reads the file at rel. A file that is the source under another
// name (AGENTS.md is a link to it, or it to AGENTS.md) is the source's own
// text whatever its first line says: it is never one of AFK's files, so
// nothing ever writes it again.
func (t tree) kind(rel string, src []byte) (kind, bool) {
	text, ok := t.read(rel)
	if !ok {
		return kind{by: "you"}, false
	}
	if src != nil && rel != Source && isSource(t.root, rel) {
		return kind{by: "you", same: true, body: lf(text)}, true
	}
	k := classify(text, src)
	k.alt, k.out = t.elsewhere(rel)
	return k, true
}

// elsewhere is where the file at rel really is, by its path from the
// root, when that is in another folder of the project than rel's own. It
// is "" for a file that is where its name says. out says the file is
// really outside the project: a link leads there.
func (t tree) elsewhere(rel string) (in string, out bool) {
	real, err := filepath.EvalSymlinks(t.path(rel))
	if err != nil {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(t.root)
	if err != nil {
		return "", false
	}
	in, err = filepath.Rel(realRoot, real)
	if err != nil {
		return "", false
	}
	if in == ".." || strings.HasPrefix(in, ".."+string(filepath.Separator)) {
		return "", true
	}
	if in = filepath.ToSlash(in); path.Dir(in) != path.Dir(path.Clean(rel)) {
		return in, false
	}
	return "", false
}

// present is the files, among names, that exist, each once (two spellings
// of one file on a file system that ignores case count once; a symlink to
// another of them is a file of its own).
func (t tree) present(names []string) []string {
	var out []string
	var infos []os.FileInfo
	for _, n := range names {
		fi, err := os.Stat(t.path(n))
		if err != nil || !fi.Mode().IsRegular() {
			if _, ok := t.over[n]; !ok {
				continue
			}
			fi = nil
		}
		dup := false
		for i, o := range infos {
			dup = dup || out[i] == n || (fi != nil && o != nil && strings.EqualFold(out[i], n) && os.SameFile(o, fi))
		}
		if !dup {
			out, infos = append(out, n), append(infos, fi)
		}
	}
	return out
}

// reads is the files in the project this install reads.
func (r Reader) reads(t tree) []string {
	var out []string
	for _, g := range r.Groups {
		var names []string
		for _, n := range g {
			if r.readsName(n) {
				names = append(names, n)
			}
		}
		got := t.present(names)
		out = append(out, got...)
		if len(got) > 0 && r.Pick == "first" {
			break
		}
	}
	return t.present(out)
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

// Scan works out each reader's state for the project at root. The fix a
// row names is one that runs: each is planned here, and a fix that would
// be refused is not named. A file is planned once, however many rows name
// it: Scan runs before every task.
func Scan(root string, readers []Reader) Status {
	st := scan(tree{root: root}, readers)
	type planned struct {
		adopt    string // AdoptPlain or AdoptReplace, "" when refused
		adoptErr error
		linked   bool // PlanLink was asked
		linkErr  error
	}
	plans := map[string]*planned{}
	adopt := func(file string) *planned {
		p := plans[file]
		if p == nil {
			p = &planned{}
			plans[file] = p
			if planning != nil {
				planning(FixAdopt, file)
			}
			switch _, replaces, err := planAdopt(root, file, readers, true); {
			case err != nil:
				p.adoptErr = err
			case replaces:
				p.adopt = AdoptReplace
			default:
				p.adopt = AdoptPlain
			}
		}
		return p
	}
	link := func(file string) error {
		p := adopt(file)
		if !p.linked {
			p.linked = true
			if planning != nil {
				planning(FixLink, file)
			}
			_, p.linkErr = PlanLink(root, file, readers)
		}
		return p.linkErr
	}
	for i := range st.Rows {
		row := &st.Rows[i]
		if row.Fix != FixLink && row.Fix != FixAdopt {
			continue
		}
		// The first of the row's files with a change that runs is the one
		// named: a line added to it when that is what the row asked for,
		// else the file made the source.
		first, wanted := row.File, row.Fix
		row.Fix, row.File = "", ""
		for _, file := range append([]string{first}, row.others...) {
			p := adopt(file)
			if wanted == FixLink && link(file) == nil {
				row.Fix, row.File, row.Adopt = FixLink, file, p.adopt
				break
			}
			if p.adopt != "" {
				row.Fix, row.File, row.Adopt = FixAdopt, file, p.adopt
				break
			}
		}
		if row.Fix != "" {
			continue
		}
		// Nothing runs. The reason given is the first file's: for a line
		// that can't be added when that was asked for, without the advice
		// to adopt, which is refused as well.
		why := adopt(first).adoptErr
		if wanted == FixLink {
			why = link(first)
			var r linkRefused
			if errors.As(why, &r) {
				why = errors.New(r.why)
			}
		}
		row.Note += "; AFK has no change to offer for " + first + " as it is: " + why.Error()
	}
	return st
}

// planning, when a test sets it, is told of each plan Scan makes.
var planning func(fix, file string)

// linkRefused is a line PlanLink can't add, with what to do instead. The
// advice names adopt, and is left out where adopt is refused too.
type linkRefused struct{ why, advice string }

func (e linkRefused) Error() string { return e.why + e.advice }

// How a row's file would be adopted (Row.Adopt).
const (
	AdoptPlain   = "adopt"
	AdoptReplace = "replace"
)

func scan(t tree, readers []Reader) Status {
	root := t.root
	st := Status{Root: root, Files: []File{}, Rows: []Row{}}
	// A source AFK can't read (too large, not a file) is no source.
	src, _ := t.source()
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
	for _, n := range t.present(all) {
		if n == Source {
			if src != nil {
				st.Files = append(st.Files, File{Path: n, By: "you"})
			}
			continue
		}
		k, ok := t.kind(n, src)
		if !ok {
			continue
		}
		kinds[n] = k
		f := File{Path: n, By: k.by, Stale: k.stale, Personal: k.by != "afk" && Personal(n)}
		for _, r := range readers {
			f.Includes = f.Includes || (src != nil && contains(r.names(), n) && k.carries(r.Include, n))
		}
		st.Files = append(st.Files, f)
	}
	sort.SliceStable(st.Files, func(i, j int) bool { return st.Files[i].Path == Source && st.Files[j].Path != Source })
	// What a project without a source still has: files someone wrote, and
	// among them the ones meant for everyone. Of those, AFK can make a
	// source from the ones that are files and not links.
	var own, shared, share []string
	for _, f := range st.Files {
		if f.By != "afk" && f.Path != Source {
			own = append(own, f.Path)
			if !f.Personal {
				shared = append(shared, f.Path)
				if t.changeable(f.Path) {
					share = append(share, f.Path)
				}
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
		if got := r.reads(t); got != nil {
			row.Reads = got
		}
		kindOf := func(n string) kind {
			if k, ok := kinds[n]; ok {
				return k
			}
			// The same file under another spelling, or one AFK can't read:
			// that one brings nothing to anyone.
			k, _ := t.kind(n, src)
			return k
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
			case len(shared) == 0:
				// Only personal files: nothing here is meant for it.
				row.State, row.Note = None, "this project has only personal instructions ("+strings.Join(own, ", ")+")"
			case !t.adoptable():
				// Something is where the source would go, and it is no
				// source: a fix named here would be refused.
				row.State = Missing
				row.Note = "reads none of this project's instructions (" + strings.Join(shared, ", ") + "); " + Source + " is there and can't be read as instructions (a link that leads nowhere, a folder, or a file too large), and AFK leaves it as it is"
			case len(share) == 0:
				// Every one of them is a link: there is none AFK would
				// make a source from.
				row.State = Missing
				row.Note = "reads none of this project's instructions (" + strings.Join(shared, ", ") + "); " + linksNote(shared)
			default:
				row.State, row.File, row.Fix, row.others = Missing, share[0], FixAdopt, share[1:]
				row.Note = "reads none of this project's instructions (" + strings.Join(shared, ", ") + ")"
			}
		default:
			row.State, row.Note, row.Via, row.File, row.Fix, row.others = r.withSource(t, row.Reads, kindOf)
		}
		st.Rows = append(st.Rows, row)
	}
	return st
}

// linksNote says that AFK leaves these files, which are links, as they
// are.
func linksNote(names []string) string {
	if len(names) == 1 {
		return names[0] + " is a link to another file, and AFK leaves links as they are"
	}
	return strings.Join(names, " and ") + " are links to other files, and AFK leaves links as they are"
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
func (r Reader) withSource(t tree, reads []string, kindOf func(string) kind) (state, note, via, file, fix string, others []string) {
	for _, n := range reads {
		if n == Source {
			return OK, "reads " + Source, "", "", "", nil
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
			return OK, "reads " + n + ", " + how, n, "", "", nil
		}
	}
	// One of AFK's files reached through a link AFK can't write to. With
	// nothing of the person's beside it, that is the whole story. With a
	// file of theirs beside it, the row is about that file, which may take
	// a fix that runs, and the link is said after it.
	old, link := "", ""
	for _, n := range reads {
		k := kindOf(n)
		if !k.stale && k.by != "afk" {
			continue
		}
		note, what := "reads "+n+", AFK's copy of an older "+Source, "a link to AFK's copy of an older "+Source
		switch {
		case k.stale:
		case k.unsure(r.Include, n):
			// AFK's pointer, moved to another folder and linked back.
			note = "reads " + n + ", a link to AFK's file in another folder, where its include line may name another file"
			what = "a link to AFK's file in another folder, where its include line may name another file"
		default:
			// AFK's own file, with no line this CLI understands: AFK
			// writes it again.
			note = "reads " + n + ", AFK's file, which has no line it understands"
			what = "a link to AFK's file, which has no line it understands"
		}
		// Through a link, the file to write is the one the link leads
		// to. With none in the project there is no fix that runs.
		w := t.writable(n)
		if w == "" {
			if old == "" {
				old, link = note+"; "+linksNote([]string{n}), n+" is "+what+", and AFK leaves links as they are"
			}
			continue
		}
		return Stale, note, "", w, FixSync, nil
	}
	if old != "" {
		theirs := false
		for _, n := range reads {
			k := kindOf(n)
			theirs = theirs || (!Personal(n) && t.changeable(n) && !k.stale && k.by != "afk")
		}
		if !theirs {
			return Stale, old, "", "", "", nil
		}
	}
	// It reads nothing that carries the source. AFK writes its file when
	// nothing is there yet; a file or a link someone made is theirs.
	if r.Writes != "" {
		if !t.exists(r.Writes) {
			if len(reads) == 0 {
				return Missing, "doesn't read " + Source + sinceNote(r), "", r.Writes, FixSync, nil
			}
			return Missing, "reads " + strings.Join(reads, ", ") + " and not " + Source, "", r.Writes, FixSync, nil
		}
	}
	if len(reads) == 0 {
		note := "doesn't read " + Source + sinceNote(r)
		if r.Writes != "" {
			// Something is where AFK's file would go, and it isn't a file
			// the CLI reads: a link whose target is gone, or a folder.
			note += "; " + r.Writes + " is there and can't be read as instructions, and AFK leaves it as it is"
		}
		return Missing, note, "", "", "", nil
	}
	// A personal or override file is left out of the source on purpose:
	// it is said, and no fix is offered for it. Nor for a link: the fix a
	// row names is one that runs.
	hand, fix := "", ""
	var links []string
	for _, n := range reads {
		if Personal(n) {
			continue
		}
		if !t.changeable(n) {
			links = append(links, n)
			continue
		}
		if hand != "" {
			others = append(others, n)
			continue
		}
		hand, fix = n, FixAdopt
		if r.Include != "" {
			fix = FixLink
		}
	}
	note = "reads " + strings.Join(reads, ", ") + ", which " + map[bool]string{true: "doesn't", false: "don't"}[len(reads) == 1] + " include " + Source
	for _, n := range reads {
		if kindOf(n).unsure(r.Include, n) {
			note = "reads " + n + ", which includes " + Source + " from its own folder, but is really a file in another folder, and AFK can't tell which of the two the line is read from"
			break
		}
	}
	if hand == "" && len(links) > 0 {
		note += "; " + linksNote(links)
	}
	if link != "" {
		note += "; " + link
	}
	if fix == FixAdopt && !t.adoptable() {
		// Adopt writes the source, and this one is a link.
		return Shadowed, note + "; " + linksNote([]string{Source}), "", "", "", nil
	}
	return Shadowed, note, "", hand, fix, others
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
	// "keep" (the source as it is, when the plan counts on it staying
	// so), "point" (a hand-written file replaced by a pointer, a copy or
	// a note, on request) or "link" (an include line added to a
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

// Says is the action in a sentence without its full stop, for a plan
// shown before it is run: "GEMINI.md is written for gemini: a pointer to
// AGENTS.md".
func (a Action) Says() string {
	who := ""
	if len(a.For) > 0 {
		who = " for " + strings.Join(a.For, ", ")
	}
	switch a.Kind {
	case "source":
		return a.Path + " is " + a.Note
	case "write":
		return a.Path + " is written" + who + ": " + a.Note
	case "refresh":
		return a.Path + " is written again" + who + ": " + a.Note
	}
	return a.Path + " " + a.Note
}

// Wrote is the action in a sentence once it is done ("Would write" before
// it): "Wrote GEMINI.md for gemini: a pointer to AGENTS.md".
func (a Action) Wrote(verb string) string {
	who := ""
	if len(a.For) > 0 {
		who = " for " + strings.Join(a.For, ", ")
	}
	return verb + " " + a.Path + who + ": " + a.Note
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
	case gr < 0 || !r.readsName(rel):
		// It doesn't read rel at all, or this install is too old to.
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

// needsAny reports whether the reader gets the source only through one
// file, given every name that file goes by.
func (r Reader) needsAny(names []string) bool {
	for _, n := range names {
		if r.needs(n) {
			return true
		}
	}
	return false
}

// fromElsewhere reports whether the reader gets to a file by a name in
// another folder than the file's own (names[0]): a link to it from
// somewhere else, whether or not it also reads the file under its own
// name. An include line is a path from a folder, and AFK can't tell which
// of the two the CLI would start from, so such a reader gets the source's
// text.
func (r Reader) fromElsewhere(names []string) bool {
	for _, n := range names[1:] {
		if r.needs(n) && path.Dir(n) != path.Dir(names[0]) {
			return true
		}
	}
	return false
}

// linkedFolder reports whether the file at rel is in another folder of
// the project than its path says: one of the folders on the way is a
// link. A path written into the file would be read from either.
func linkedFolder(root, rel string) bool {
	p, err := inProject(root, rel)
	if err != nil {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	in, err := filepath.Rel(realRoot, p)
	return err == nil && filepath.ToSlash(in) != path.Clean(rel)
}

// spellings is every name the file at rel goes by: rel, and each other
// name in a CLI's manifest that is the same file. On a file system that
// ignores case CLAUDE.MD is CLAUDE.md, and a CLI that reads the one reads
// the other. A name that is a link to the file is the file too: a CLI
// that reads CLAUDE.md, a link to .github/copilot-instructions.md, reads
// whatever that file says.
func spellings(root string, readers []Reader, rel string) []string {
	out := []string{rel}
	fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return out
	}
	for _, r := range readers {
		for _, n := range r.names() {
			if contains(out, n) {
				continue
			}
			// The same file by any way there: another spelling, a link to
			// it, or a name through a linked folder.
			p := filepath.Join(root, filepath.FromSlash(n))
			if o, err := os.Stat(p); err == nil && os.SameFile(fi, o) {
				out = append(out, n)
			}
		}
	}
	return out
}

// fileFor is what AFK writes at a file so the source reaches the CLIs
// that get it only through that file: lines that include it, in each of
// those CLIs' own forms; the source's text when one of them can't include
// a file; or only a note when no CLI needs the file at all. names is
// every name the file goes by, the one it is written under first. The
// CLIs on this machine decide, and when none of them needs it, every CLI
// AFK knows does. elsewhere says the file sits in a linked folder, where
// no include line can be trusted, so it gets the text.
func fileFor(names []string, readers []Reader, src []byte, elsewhere bool) (content, note string, who []string) {
	rel := names[0]
	var forms []string
	copyIt, any := false, false
	collect := func(installedOnly bool) {
		for _, r := range readers {
			if (installedOnly && !r.Installed) || !r.needsAny(names) {
				continue
			}
			any = true
			who = append(who, r.Harness)
			if r.Include == "" || elsewhere || r.fromElsewhere(names) {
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
		return noteOf(), "a one-line note that its text is in " + Source + ", which every CLI AFK knows of that reads this file reads too", nil
	case copyIt:
		return copyOf(src), "a copy of " + Source, who
	}
	return pointer(rel, forms...), "a pointer to " + Source, who
}

// Plan is what Sync would do: a file for each CLI that reads none of the
// project's instructions and whose own file isn't there, and every file
// of AFK's that is out of date. Files someone wrote are never in it.
func Plan(root string, readers []Reader) ([]Action, error) {
	return planFor(tree{root: root}, readers)
}

func planFor(t tree, readers []Reader) ([]Action, error) {
	src, err := t.source()
	if err != nil || src == nil {
		return nil, err
	}
	st := scan(t, readers)
	byPath := map[string]*Action{}
	var order []string
	add := func(rel, kind string) *Action {
		if a := byPath[rel]; a != nil {
			return a
		}
		a := &Action{Kind: kind, Path: rel}
		a.content, a.Note, _ = fileFor(spellings(t.root, readers, rel), readers, src, linkedFolder(t.root, rel))
		if kind == "refresh" {
			a.Note = "AFK's file, brought up to date with " + Source
			if b, err := readRegular(t.path(rel)); err == nil {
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
		if f.By != "afk" || !f.Stale {
			continue
		}
		// A link to AFK's copy is that copy: the file is written, never
		// the link.
		w := t.writable(f.Path)
		if w == "" || byPath[w] != nil {
			continue
		}
		a := add(w, "refresh")
		for _, r := range readers {
			if r.Installed && (contains(r.names(), f.Path) || contains(r.names(), w)) && !contains(a.For, r.Harness) {
				a.For = append(a.For, r.Harness)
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
			in, rerr := filepath.Rel(realRoot, realDir)
			if rerr != nil || in == ".." || strings.HasPrefix(in, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("%s is reached through a link that leaves this project (%s); AFK writes only inside the project", rel, realDir)
			}
			// Every folder on the way that is there must be a folder. A
			// Windows junction is none: it is not a symlink, so it was not
			// followed above, and it can lead anywhere.
			at := realRoot
			for _, part := range strings.Split(in, string(filepath.Separator)) {
				if part == "." || part == "" {
					continue
				}
				at = filepath.Join(at, part)
				fi, lerr := os.Lstat(at)
				if errors.Is(lerr, os.ErrNotExist) {
					break
				}
				if lerr != nil || !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
					return "", fmt.Errorf("%s: %s is not a plain folder of this project; AFK writes only inside the project", rel, part)
				}
			}
			return filepath.Join(realDir, filepath.Base(p)), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(d) == d {
			return "", fmt.Errorf("%s: %w", rel, err)
		}
		if _, lerr := os.Lstat(d); lerr == nil {
			// Something is there and leads nowhere: a link whose target
			// is gone.
			return "", fmt.Errorf("%s: %s is a link that leads nowhere; AFK leaves links as they are", rel, filepath.Base(d))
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

// handWritten is a file's text without the lines that include the source
// (the text is about to become the source, and would include itself).
// Every form AFK counts as an include is looked for. A line that is
// nothing but the include is left out; one that includes the source in
// the middle of a sentence, or beside a comment, can't be taken out
// without changing what the person wrote, and is returned as inline. For one of AFK's files that
// was edited since, body is what follows its first line.
func handWritten(body, rel string, readers []Reader) (text, inline string) {
	var keep []string
	var f fences
	commented, dropped := false, false
	p := sourcePath(rel)
	// The forms an include can take here, worked out once: Scan asks this
	// of every hand-written file before every run.
	var all []string
	forms := make([][]string, len(readers))
	for i, r := range readers {
		if r.Include != "" {
			forms[i] = []string{includeWith(r.Include, p), includeWith(r.Include, "./"+p)}
			all = append(all, forms[i]...)
		}
	}
	if !holdsAny(body, all) {
		return body, ""
	}
	for _, line := range strings.Split(body, "\n") {
		l := strings.TrimRight(line, "\r")
		own := false
		if commented || !f.in(l) {
			var vis string
			vis, commented = uncommented(l, commented)
			for i, r := range readers {
				if vis == "" || forms[i] == nil || !includesIn(vis, forms[i]) {
					continue
				}
				// Only a line that is the include and nothing else is taken
				// out. One that also holds a comment, or closes one, has
				// more of the person's on it.
				if t := strings.TrimSpace(l); t == includeWith(r.Include, p) || t == includeWith(r.Include, "./"+p) {
					own = true
				} else if inline == "" {
					inline = strings.TrimSpace(l)
				}
			}
		}
		if !own {
			keep = append(keep, line)
		}
		dropped = dropped || own
	}
	if !dropped {
		return body, inline
	}
	return strings.TrimLeft(strings.Join(keep, "\n"), "\r\n"), inline
}

// includesSource reports whether a text, read as the source at the root,
// includes the source in any CLI's form.
func includesSource(text string, readers []Reader) bool {
	for _, r := range readers {
		if r.Include != "" && includes(text, r.Include, Source) {
			return true
		}
	}
	return false
}

// selfInclude is the first line of a text that, read as the source at the
// root, includes the source.
func selfInclude(text string, readers []Reader) string {
	for _, line := range strings.Split(text, "\n") {
		if includesSource(strings.TrimRight(line, "\r"), readers) {
			return strings.TrimSpace(line)
		}
	}
	return Source
}

// cutLine is a line of someone's file short enough to quote in a note: a
// paragraph written on one line is cut after its first words.
func cutLine(line string) string {
	const most = 80
	r := []rune(line)
	if len(r) <= most {
		return line
	}
	return strings.TrimRight(string(r[:most]), " \t") + "…"
}

// includesInline is why a file can't be adopted as it is: one of its
// lines includes the source in the middle of other text.
func includesInline(rel, line string) error {
	line = cutLine(line)
	return fmt.Errorf("%s includes %s in the line %q. As the source it would include itself, and AFK doesn't rewrite a sentence of yours: take that line out, then adopt", rel, Source, line)
}

// PlanAdopt is what making file the source would do: its text becomes
// AGENTS.md, and the file becomes what brings AGENTS.md to the CLIs that
// read it (a pointer, a copy for a CLI that can't include a file, or only
// a note when they all read AGENTS.md anyway). When AGENTS.md exists with
// other text it is only replaced when replace is set; ErrDiffers
// otherwise.
func PlanAdopt(root, file string, readers []Reader, replace bool) ([]Action, error) {
	plan, _, err := planAdopt(root, file, readers, replace)
	return plan, err
}

// planAdopt is PlanAdopt, and also says whether the plan replaces a
// source that says something else (which PlanAdopt refuses without
// replace).
func planAdopt(root, file string, readers []Reader, replace bool) ([]Action, bool, error) {
	rel, err := inRoot(root, file)
	if err != nil {
		return nil, false, err
	}
	if rel == Source || isSource(root, rel) {
		return nil, false, fmt.Errorf("%s is already the source", rel)
	}
	name, _, b, err := yours(root, rel, readers)
	if err != nil {
		return nil, false, err
	}
	was := rawHash(b)
	src, err := readSource(root)
	if err != nil {
		return nil, false, err
	}
	switch k := classify(string(b), src); k.by {
	case "afk":
		return nil, false, fmt.Errorf("AFK wrote %s itself; there is nothing in it to adopt", rel)
	case "afk, edited":
		own, inline := handWritten(k.body, rel, readers)
		if inline != "" {
			return nil, false, includesInline(rel, inline)
		}
		b = []byte(strings.TrimLeft(own, "\r\n"))
		if strings.TrimSpace(string(b)) == "" {
			return nil, false, fmt.Errorf("%s has nothing of yours in it to adopt", rel)
		}
	default:
		// A line that includes the source (afk instructions link put one
		// there) is not for the source: it would include itself.
		own, inline := handWritten(string(b), rel, readers)
		if inline != "" {
			return nil, false, includesInline(rel, inline)
		}
		if own != string(b) {
			if strings.TrimSpace(own) == "" {
				return nil, false, fmt.Errorf("%s only includes %s; there is nothing in it to adopt", rel, Source)
			}
			b = []byte(own)
		}
	}
	// The text is read from the root once it is the source. A line that
	// meant another file from the folder it was in (@AGENTS.md in
	// .claude/CLAUDE.md is .claude/AGENTS.md) would there include the
	// source itself.
	if _, inline := handWritten(string(b), Source, readers); inline != "" || includesSource(string(b), readers) {
		if inline == "" {
			inline = selfInclude(string(b), readers)
		}
		return nil, false, fmt.Errorf("%s has the line %q. In %s at the root of the project that line would include %s itself: take the line out, or say which file it means, then adopt", rel, cutLine(inline), Source, Source)
	}
	srcPath, err := inProject(root, Source)
	if err != nil {
		return nil, false, err
	}
	if isLink(srcPath) {
		return nil, false, fmt.Errorf("%s is a link to another file; AFK leaves links as they are", Source)
	}
	var plan []Action
	replaces := false
	switch {
	case src == nil:
		if _, err := os.Lstat(srcPath); err == nil {
			return nil, false, fmt.Errorf("%s is there and AFK can't read it as instructions; nothing to adopt into", Source)
		}
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "created from " + rel, content: string(b)})
	case strings.TrimSpace(lf(string(src))) == strings.TrimSpace(lf(string(b))):
		// The source already says it. The file is about to lose its text,
		// so the plan holds the source to what it says now: when it
		// changes or goes while AFK asks, nothing is written.
		b = src
		plan = append(plan, Action{Kind: "keep", Path: Source, Note: "already says the same, and stays as it is", content: string(src), was: rawHash(src)})
	case !replace:
		return nil, false, ErrDiffers
	default:
		replaces = true
		plan = append(plan, Action{Kind: "source", Path: Source, Note: "replaced with the text of " + rel, content: string(b), was: rawHash(src)})
	}
	a := Action{Kind: "point", Path: rel, was: was}
	var note string
	names := spellings(root, readers, name)
	a.content, note, a.For = fileFor(names, readers, b, linkedFolder(root, rel))
	a.Note = "becomes " + strings.Replace(note, "a copy", "AFK's copy", 1)
	plan = append(plan, a)
	// With that done, what would afk instructions sync write? It is part
	// of the plan, so a yes is a yes to every file that gets written.
	over := map[string]string{}
	for _, n := range names {
		over[n] = a.content
	}
	for _, p := range plan {
		over[p.Path] = p.content
	}
	more, err := planFor(tree{root: root, over: over}, readers)
	if err != nil {
		return nil, false, err
	}
	for _, m := range more {
		if _, ok := over[m.Path]; !ok {
			plan = append(plan, m)
		}
	}
	return plan, replaces, nil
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
	names := spellings(root, readers, name)
	var forms, who []string
	any, elsewhere := false, false
	linked := linkedFolder(root, rel)
	collect := func(installedOnly bool) {
		for _, r := range readers {
			if installedOnly && !r.Installed {
				continue
			}
			if !r.needsAny(names) {
				continue
			}
			any = true
			// A CLI that gets here by a link in another folder can't be
			// given an include line: see fromElsewhere.
			if r.Include != "" && (linked || r.fromElsewhere(names)) {
				elsewhere = true
			}
			if r.Include != "" && !linked && !r.fromElsewhere(names) {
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
	case len(forms) == 0 && elsewhere:
		return nil, linkRefused{
			why:    fmt.Sprintf("a CLI gets to %s through a link from another folder, and a line that includes %s would name a different file from there, so AFK adds none. Put the text of %s into %s yourself", rel, Source, rel, Source),
			advice: fmt.Sprintf(", or make it the source with afk instructions adopt %s", rel),
		}
	case len(forms) == 0:
		return nil, linkRefused{
			why:    fmt.Sprintf("no CLI that reads %s can include another file", rel),
			advice: fmt.Sprintf("; afk instructions adopt %s makes it the source instead", rel),
		}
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

// CanAdopt reports whether adopt could write the source in this project:
// where AGENTS.md goes is free, or holds a file that is not a link.
func CanAdopt(root string) bool { return tree{root: root}.adoptable() }

// WrittenByAFK reports whether the file at root is one AFK wrote and
// nobody changed since.
func WrittenByAFK(root, rel string) bool {
	t := tree{root: root}
	text, ok := t.read(rel)
	if !ok {
		return false
	}
	src, _ := t.source()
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
