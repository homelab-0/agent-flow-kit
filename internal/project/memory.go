package project

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const (
	historyLimit = 40
	NoteLimit    = 300
)

// Memory lives beside runs. The checkout key and folder comparisons are
// digests of canonical paths. Never store prompts, logs or branch names here.
type Memory struct {
	State, Root, Dir string
	Trusted          bool
}

type entry struct {
	At                   time.Time
	Run, Started, Folder string
	Area                 string `json:",omitempty"`
	Checkout             string `json:",omitempty"`
	Preset, Verdict      string
	Exit                 int
}

type snapshot struct{ Branch, Commit, Staged, Work string }

type journal struct {
	Generation     string
	Version        int
	Off            bool
	Decision, Next string
	Recent         []entry
	Last           snapshot
}

type Recall struct {
	Hint, CheckPreset          string
	Recap                      []string
	revision                   string
	Off                        bool
	Decision, Next, Suggestion string
	Lines                      []string
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func (m Memory) path() string {
	return filepath.Join(m.State, "project-memory", digest(m.Root)+".json")
}

// Never open a FIFO, follow a link or decode unbounded state on startup.
func readState(path string, limit int64, target any) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(path)
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("invalid state file")
	}
	f, err := statefile.OpenRegular(root, name, info)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != info.Size() {
		return errors.New("state changed")
	}
	return json.Unmarshal(data, target)
}

func cleanNote(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= NoteLimit && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Keep the journal out of working files, including when a custom
// AFK_STATE_DIR points into the checkout or through a directory link.
func (m Memory) validate() error {
	if !filepath.IsAbs(m.Root) || !filepath.IsAbs(m.State) || !filepath.IsAbs(m.Dir) {
		return errors.New("open a Git project first")
	}
	dir := filepath.Dir(m.path())
	for {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) && filepath.Dir(dir) != dir {
			dir = filepath.Dir(dir)
			continue
		}
		if err != nil || dir == filepath.Dir(m.path()) && !info.IsDir() {
			return errors.New("invalid memory folder")
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		// Comparing path strings misses case aliases and macOS /var links.
		root, err := os.Stat(m.Root)
		if err != nil {
			return err
		}
		for {
			ancestor, err := os.Stat(real)
			if err != nil {
				return err
			}
			if os.SameFile(root, ancestor) {
				return errors.New("keep AFK state outside the project")
			}
			parent := filepath.Dir(real)
			if parent == real {
				return nil
			}
			real = parent
		}
	}
}

func (m Memory) load() (journal, error) {
	if err := m.validate(); err != nil {
		return journal{}, err
	}
	// The state mover keeps different versions as .old, .old-2, etc.
	// Never guess which recording decision wins. Keep recording suspended
	// until a confirmed reset removes every conflicting journal.
	path := m.path()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return journal{}, err
	}
	for _, e := range entries {
		if conflictCopy(filepath.Base(path), e.Name()) {
			return journal{}, errors.New("conflicting project memory")
		}
	}
	var j journal
	err = readState(m.path(), 64<<10, &j)
	if errors.Is(err, os.ErrNotExist) {
		return journal{Version: 1}, nil
	}
	if err != nil || j.Version != 1 || len(j.Recent) > historyLimit || !cleanNote(j.Decision) || !cleanNote(j.Next) {
		return journal{}, errors.New("cannot read project memory")
	}
	return j, nil
}

// A live writer can be suspended for longer than any stale-lock
// timeout. Use a kernel lock, released on close or process death.
func journalLock(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("invalid journal lock")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockJournal(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func conflictCopy(base, name string) bool {
	suffix, ok := strings.CutPrefix(name, base)
	if !ok || suffix == "" {
		return false
	}
	// Repeated state moves can generate .old-2.old and similar names.
	for suffix != "" {
		suffix, ok = strings.CutPrefix(suffix, ".old")
		if !ok {
			return false
		}
		if n, numbered := strings.CutPrefix(suffix, "-"); numbered {
			digits, _, _ := strings.Cut(n, ".")
			if _, err := strconv.ParseUint(digits, 10, 32); err != nil {
				return false
			}
			suffix = n[len(digits):]
		}
	}
	return true
}

func movingCopy(base, name string) bool {
	target, _, ok := strings.Cut(name, ".afk-moving-")
	target, dot := strings.CutPrefix(target, ".")
	return ok && dot && (target == base || conflictCopy(base, target))
}

// Only remove this journal's abandoned atomic writes and, on confirmed
// erase, state-move conflict copies. Never follow links or remove folders.
func cleanCopies(path string, erase bool) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, base+".tmp.") || erase && (conflictCopy(base, name) || movingCopy(base, name)) {
			if !e.Type().IsRegular() {
				return errors.New("unexpected journal copy")
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m Memory) change(erase bool, edit func(*journal) error) error {
	path := m.path()
	if err := m.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := journalLock(path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var j journal
	if erase {
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
				return errors.New("invalid journal file")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		j = journal{Version: 1, Off: true, Generation: rand.Text()}
	} else {
		j, err = m.load()
		if err != nil {
			return err
		}
		if err = edit(&j); err != nil {
			return err
		}
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if err = statefile.WriteJSON(path, data); err != nil {
		return err
	}
	return cleanCopies(path, erase)
}

// Edit compares the field the user saw, so a second terminal can't
// silently overwrite a newer note. Forget retains only the off switch.
func (m Memory) Edit(field, old, value string) error {
	value = strings.TrimSpace(value)
	if !cleanNote(value) {
		return errors.New("use a short, single-line note")
	}
	return m.change(field == "forget", func(j *journal) error {
		switch field {
		case "enable":
			j.Off = false
			return nil
		case "decision", "next":
			p := &j.Decision
			if field == "next" {
				p = &j.Next
			}
			if j.Off || *p != old {
				return errors.New("memory changed; reopen it first")
			}
			*p = value
			return nil
		}
		return errors.New("unknown memory action")
	})
}

func (m Memory) inspect() snapshot {
	if m.Trusted {
		if s, err := gitstat.InspectVisible(m.Dir); err == nil && s.Root == m.Root {
			return snapshot{digest(s.Ref), digest(s.Head), s.Index, s.Work}
		}
	}
	return snapshot{}
}

// Begin binds a pending action to the opt-out generation before
// starting any agent or check. An erase also invalidates in-flight work.
type Recording struct {
	Memory
	generation string
	checkout   string
	Area       string
	disabled   bool
	err        error
}

// RatingIdentity returns a fingerprint of the Git directory or worktree
// file, or an empty string if checkout ratings cannot be scoped safely.
func (m Memory) RatingIdentity() string {
	return gitIdentity(filepath.Join(m.Root, ".git"))
}

func (m Memory) Begin() Recording {
	j, err := m.load()
	rec := Recording{Memory: m, generation: j.Generation, disabled: j.Off, err: err}
	if err == nil && !j.Off {
		rec.checkout = m.RatingIdentity()
	}
	return rec
}

func (m Recording) Record(r runrec.Record) error {
	if m.err != nil || m.disabled {
		return m.err
	}
	e := entry{At: time.Now().UTC(), Run: r.ID, Started: r.StartedAt, Folder: digest(m.Dir)}
	// Bind each turn separately. A new turn in a replacement checkout
	// must never make older turns at that path eligible again.
	if r.ID != "" && m.checkout != "" && m.checkout == m.RatingIdentity() {
		e.Checkout = m.checkout
		if evidence.ValidArea(m.Area) {
			e.Area = m.Area
		}
	}
	if r.ID != "" && filepath.Clean(r.Dir) != m.Dir {
		actual, err := filepath.EvalSymlinks(r.Dir)
		if err != nil || actual != m.Dir {
			return errors.New("run directory changed")
		}
	}
	if report := r.Evidence; report != nil && (evidence.Verification{Preset: report.Preset}).Command() != "" {
		e.Preset, e.Verdict, e.Exit = report.Preset, report.Verdict, report.Exit
	}
	now := m.inspect()
	return m.change(false, func(j *journal) error {
		if j.Off || m.generation != j.Generation {
			return nil
		}
		if len(j.Recent) == 0 || e.At.After(j.Recent[0].At) {
			j.Last = now
		}
		j.Recent = append(j.Recent, e)
		slices.SortStableFunc(j.Recent, func(a, b entry) int { return b.At.Compare(a.At) })
		j.Recent = j.Recent[:min(historyLimit, len(j.Recent))]
		return nil
	})
}

func (m Memory) Hint() string {
	j, err := m.load()
	if err != nil || j.Off {
		return ""
	}
	return j.hint(digest(m.Dir))
}

func (j journal) hint(folder string) string {
	switch {
	case j.Next != "":
		return "Next step saved"
	case len(j.Recent) > 0:
		if e := j.Recent[0]; e.Folder == folder && e.check() != "" {
			return "Last check · " + e.check()
		}
		return "Welcome back"
	case j.Decision != "":
		return "Decision saved"
	}
	return ""
}

func (e entry) check() string {
	if (evidence.Verification{Preset: e.Preset}).Command() == "" {
		return ""
	}
	return e.Preset + " " + (evidence.Report{Verdict: e.Verdict, Exit: e.Exit}).CheckResult()
}

func (m Memory) changes(old snapshot) string {
	if old.Commit == "" || !m.Trusted {
		return "Checkout comparison unavailable."
	}
	now := m.inspect()
	if now.Commit == "" {
		return "Checkout comparison unavailable."
	}
	var diff []string
	if old.Branch != now.Branch {
		diff = append(diff, "branch")
	}
	if old.Commit != now.Commit {
		diff = append(diff, "commit")
	}
	if old.Staged != now.Staged {
		diff = append(diff, "index")
	}
	if old.Work != now.Work {
		diff = append(diff, "working files")
	}
	if len(diff) == 0 {
		return "No Git changes detected since last activity."
	}
	return "Changed since last activity · " + strings.Join(diff, ", ") + ". Review before continuing."
}

func (m Memory) run(e entry) (runrec.Record, bool) {
	var r runrec.Record
	if !validRunID(e.Run) {
		return r, false
	}
	err := readState(filepath.Join(m.State, "runs", e.Run+".json"), 1<<20, &r)
	return r, err == nil && matchesEntry(e, r)
}

func validRunID(id string) bool {
	return strings.HasPrefix(id, "r-") && filepath.IsLocal(id) && filepath.Base(id) == id && cleanNote(id)
}

func matchesEntry(e entry, r runrec.Record) bool {
	if r.Schema != runrec.Schema || r.Where != "here" || r.ID != e.Run || r.StartedAt != e.Started || !filepath.IsAbs(r.Dir) {
		return false
	}
	if digest(filepath.Clean(r.Dir)) == e.Folder {
		return true
	}
	dir, err := filepath.EvalSymlinks(r.Dir)
	return err == nil && digest(dir) == e.Folder
}

// RatedTurn joins a saved rating with its checkout-bound area.
type RatedTurn struct {
	runrec.Record
	Area string
}

// RatedTurns intersects the enabled journal with the caller's history
// window. Use journal order even if several turns ended in the same second.
func (m Memory) RatedTurns(records []runrec.Record) []RatedTurn {
	j, err := m.load()
	if err != nil || j.Off || len(j.Recent) == 0 {
		return nil
	}
	checkout := m.RatingIdentity()
	if checkout == "" {
		return nil
	}
	byID := make(map[string]*runrec.Record, len(j.Recent))
	for _, e := range j.Recent {
		if e.Checkout == checkout && validRunID(e.Run) {
			byID[e.Run] = nil
		}
	}
	for i := range records {
		r := &records[i]
		if prev, ok := byID[r.ID]; ok {
			if prev != nil || r.Outcome == nil {
				// A reused or ambiguous run ID cannot supply a vote.
				delete(byID, r.ID)
			} else {
				byID[r.ID] = r
			}
		}
	}
	var out []RatedTurn
	for _, e := range j.Recent {
		if r := byID[e.Run]; r != nil && e.Checkout == checkout && e.Started != "" && matchesEntry(e, *r) {
			turn := RatedTurn{Record: *r}
			if evidence.ValidArea(e.Area) {
				turn.Area = e.Area
			}
			out = append(out, turn)
			delete(byID, e.Run)
		}
	}
	return out
}

func (m Memory) Recall() (Recall, error) {
	j, err := m.load()
	if err != nil {
		return Recall{}, err
	}
	if j.Off {
		return Recall{Off: true}, nil
	}
	v := Recall{Hint: j.hint(digest(m.Dir)), Decision: j.Decision, Next: j.Next, revision: revision(j)}
	if len(j.Recent) == 0 {
		return v, nil
	}
	latest := j.Recent[0]
	runs := make(map[string]runrec.Record)
	v.Recap = append(v.Recap, "Last activity · "+latest.At.Local().Format("02 Jan 2006 15:04"), m.changes(j.Last))
	type score struct{ solved, rated int }
	ratings := map[string]score{}
	checks := 0
	lastRun := false
	for i, e := range j.Recent {
		if c := e.check(); c != "" && checks < 5 {
			if e.Folder != digest(m.Dir) {
				c += " (other folder)"
			}
			if i > 0 || e.Folder != digest(m.Dir) {
				v.Lines = append(v.Lines, e.At.Local().Format("02 Jan 15:04")+" · "+c)
			}
			checks++
		}
		if e.Run == "" {
			continue
		}
		r, ok := m.run(e)
		if !ok {
			continue
		}
		if e.Folder == digest(m.Dir) {
			runs[e.Run] = r
		}
		if !lastRun {
			v.Lines = append(v.Lines, "Latest available flight · afk runs flight "+r.ID)
			lastRun = true
		}
		if r.Outcome == nil || r.Route.Model == "" || !cleanNote(r.Route.Model) || !cleanNote(r.Route.Harness) {
			continue
		}
		name := r.Route.Harness + " / " + r.Route.Model
		s := ratings[name]
		switch *r.Outcome {
		case runrec.Solved:
			s.solved++
		case runrec.Partly, runrec.WrongPick:
		default:
			continue
		}
		s.rated++
		ratings[name] = s
	}
	if latest.Folder == digest(m.Dir) {
		v.summarize(latest, runs)
	} else {
		v.Recap = append(v.Recap, "Last activity was in another folder.")
	}
	v.Lines = append(append([]string{}, v.Recap...), v.Lines...)
	if checks == 0 {
		v.Lines = append(v.Lines, "No recent AFK checks. Try Ctrl+T.")
	}
	if len(ratings) == 0 {
		v.Lines = append(v.Lines, "Use /rate after a turn to compare models here.")
	} else {
		names := slices.SortedFunc(maps.Keys(ratings), func(a, b string) int {
			x, y := ratings[a], ratings[b]
			return cmp.Or(cmp.Compare(y.solved*x.rated, x.solved*y.rated), cmp.Compare(y.rated, x.rated), cmp.Compare(a, b))
		})
		for _, name := range names {
			s := ratings[name]
			v.Lines = append(v.Lines, fmt.Sprintf("%s · %d/%d rated solved", name, s.solved, s.rated))
		}
	}
	return v, nil
}
