// Package runevents keeps what each run does as it does it: one
// events.ndjson file per run, in the state folder's events folder, with a
// line for the run starting, each tool call and file change its CLI
// reports, its token and context figures, and how it ended. The process
// that runs the work writes it; anything else (afk runs follow, afk host,
// the web UI) reads it, during the run or after.
//
// A file holds what the CLI's stream said a step was about (a command,
// a path, a query), cut to one line, with keys already hidden by the
// launcher. It never holds the task or the answer: those stay where they
// are kept today (a background run's job file), or nowhere.
package runevents

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Schema is the version each line carries.
const Schema = "afk-event/1"

// Kinds of event.
const (
	// Started: the run began. Where says what kind of run (bg, here,
	// print, race, second).
	Started = "started"
	// Route: an attempt began on a route. A run that fails over to
	// another route has one per attempt.
	Route = "route"
	// Session: the CLI named its session.
	Session = "session"
	// Step: a tool call or a file change started, ended or failed.
	Step = "step"
	// Usage: the tokens the CLI reported for the turn.
	Usage = "usage"
	// Context: how full the session's window is, as the CLI reported.
	Context = "context"
	// Compacted: the CLI compacted the session during the turn.
	Compacted = "compacted"
	// Truncated: the file reached MaxBytes; steps after this aren't kept,
	// only how the run ended.
	Truncated = "truncated"
	// Ended: the run is over. Status is done, failed or stopped. Nothing
	// follows it.
	Ended = "ended"
)

// Statuses an Ended event may carry.
const (
	Done    = "done"
	Failed  = "failed"
	Stopped = "stopped"
)

// Event is one line of a run's events file.
type Event struct {
	Schema string `json:"schema"`
	// Seq counts the run's events from 1, so a reader that has seen up to
	// n asks for what came after.
	Seq  int    `json:"seq"`
	At   string `json:"at"`
	Run  string `json:"run"`
	Kind string `json:"kind"`
	// Where is set on Started.
	Where string `json:"where,omitempty"`
	// Harness and Model are set on Route.
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	// SessionID is set on Session.
	SessionID string `json:"session,omitempty"`
	// Step is set on Step.
	Step *StepInfo `json:"step,omitempty"`
	// Input and Output are set on Usage.
	Input  int `json:"input,omitempty"`
	Output int `json:"output,omitempty"`
	// Used and Window are set on Context (Window 0: not reported).
	Used   int `json:"used,omitempty"`
	Window int `json:"window,omitempty"`
	// Status, Exit and Error are set on Ended.
	Status string `json:"status,omitempty"`
	Exit   int    `json:"exit,omitempty"`
	Error  string `json:"error,omitempty"`
}

// StepInfo is a tool call or a file change, as the CLI reported it.
type StepInfo struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Op     string `json:"op,omitempty"`
	// Status is started, done or failed.
	Status string `json:"status"`
}

// MaxBytes is the most one run's file grows to. A run past it keeps its
// steps so far and how it ended.
const MaxBytes = 4 << 20

// maxDetail is the longest step detail kept, in bytes.
const maxDetail = 400

// maxError is the longest error kept on Ended, in bytes.
const maxError = 2000

// idRE is a run id: r- and hex digits, as runrec.Reserve makes them.
var idRE = regexp.MustCompile(`^r-[0-9a-f]{2,32}$`)

// ValidID reports whether id can name an events file.
func ValidID(id string) bool { return idRE.MatchString(id) }

// Dir is the events folder in a state folder.
func Dir(state string) string { return filepath.Join(state, "events") }

// Path is a run's events file.
func Path(dir, id string) string { return filepath.Join(dir, id+".ndjson") }

// Writer appends a run's events. It is safe to use from several
// goroutines. A nil *Writer does nothing, so a run whose file couldn't be
// opened goes on without one.
type Writer struct {
	mu      sync.Mutex
	f       *os.File
	run     string
	seq     int
	size    int64
	cut     bool
	ended   bool
	now     func() time.Time
	maxSize int64
	// lock is held while the writer is open, so a reader can tell a
	// writer that is still there from one that was killed (Writing).
	lock *os.File
}

// lockPath is the file a writer holds a lock on while it writes.
func lockPath(dir, id string) string { return filepath.Join(dir, id+".lock") }

// Writing reports whether a writer has run id's file open now: false
// once it closed, or its process ended in any way. Where locks don't
// work it says true while the lock file is there.
func Writing(dir, id string) bool {
	if !ValidID(id) {
		return false
	}
	f, err := os.OpenFile(lockPath(dir, id), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if !locksWork {
		return true
	}
	if tryLock(f) {
		unlock(f)
		return false
	}
	return true
}

// Open creates (or carries on) the events file of run id in dir.
func Open(dir, id string) (*Writer, error) {
	if !ValidID(id) {
		return nil, fmt.Errorf("%q is not a run id", id)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := Path(dir, id)
	// A file left by an earlier attempt under the same id (none is
	// expected: ids are reserved) is carried on, its numbering too.
	// A half-written last line (its writer was killed mid-write) is cut
	// off, so the next event starts a line of its own. A file that ended
	// takes nothing more.
	seq, size, ended, cut := 0, int64(0), false, false
	evs, whole, err := readFrom(dir, id, 0, 0)
	if err != nil {
		return nil, err
	}
	if len(evs) > 0 {
		seq, ended = evs[len(evs)-1].Seq, Over(evs)
		for _, e := range evs {
			cut = cut || e.Kind == Truncated
		}
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > whole {
		if err := os.Truncate(path, whole); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err == nil {
		size = info.Size()
	}
	lk, err := os.OpenFile(lockPath(dir, id), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !tryLock(lk) {
		lk.Close()
		f.Close()
		return nil, fmt.Errorf("run %s's events are being written by another process", id)
	}
	return &Writer{f: f, run: id, seq: seq, size: size, ended: ended, cut: cut, now: time.Now, maxSize: MaxBytes, lock: lk}, nil
}

// Add writes one event: it is numbered, dated and tagged with the run.
// Errors are dropped: the events are a view of the run, never a reason
// for it to fail.
func (w *Writer) Add(e Event) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil || w.ended {
		return
	}
	if e.Kind != Ended && w.cut {
		return
	}
	e = clean(e)
	if e.Kind != Ended && w.size >= w.maxSize {
		w.cut = true
		e = Event{Kind: Truncated}
	}
	w.seq++
	e.Schema, e.Seq, e.Run, e.At = Schema, w.seq, w.run, w.now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	n, err := w.f.Write(b)
	if err != nil {
		// A line written in part (a full disk) is taken back, so the
		// next one starts a line of its own.
		if n > 0 && w.f.Truncate(w.size) != nil {
			w.size += int64(n)
		}
		w.seq--
		return
	}
	w.size += int64(n)
	if e.Kind == Ended {
		w.ended = true
	}
}

// End writes the Ended event (unless one was written) and closes the
// file.
func (w *Writer) End(status string, exit int, errText string) {
	if w == nil {
		return
	}
	w.Add(Event{Kind: Ended, Status: status, Exit: exit, Error: errText})
	w.Close()
}

// Close closes the file without writing an end.
func (w *Writer) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
	if w.lock != nil {
		unlock(w.lock)
		_ = w.lock.Close()
		_ = os.Remove(w.lock.Name())
		w.lock = nil
	}
}

// clean keeps an event's text to one short line each.
func clean(e Event) Event {
	if e.Step != nil {
		s := *e.Step
		s.Detail = oneLine(s.Detail, maxDetail)
		s.Name = oneLine(s.Name, 80)
		s.ID = oneLine(s.ID, 128)
		e.Step = &s
	}
	e.Error = oneLine(e.Error, maxError)
	e.Model = oneLine(e.Model, 200)
	e.Harness = oneLine(e.Harness, 80)
	e.SessionID = oneLine(e.SessionID, 128)
	return e
}

func oneLine(s string, max int) string {
	if s == "" {
		return s
	}
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "?")), " ")
	if len(s) <= max {
		return s
	}
	// The mark is counted in max.
	cut := max - len("…")
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// Read returns the run's events numbered after from, in order. A run with
// no file has none (and no error). A line that doesn't decode, such as
// the half-written last one of a run still going, is skipped.
func Read(dir, id string, from int) ([]Event, error) {
	evs, _, err := readFrom(dir, id, from, 0)
	return evs, err
}

// readFrom reads from byte offset off and returns the events after seq
// from and the offset of the first byte not yet read as a whole line.
func readFrom(dir, id string, from int, off int64) ([]Event, int64, error) {
	if !ValidID(id) {
		return nil, off, fmt.Errorf("%q is not a run id", id)
	}
	f, err := os.Open(Path(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, off, nil
	}
	if err != nil {
		return nil, off, err
	}
	defer f.Close()
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return nil, off, err
		}
	}
	var out []Event
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			off += int64(len(line))
			var e Event
			if json.Unmarshal(bytes.TrimSpace(line), &e) == nil && e.Schema == Schema && e.Seq > from {
				out = append(out, e)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return out, off, err
			}
			break
		}
	}
	return out, off, nil
}

// Over reports whether the events end the run.
func Over(evs []Event) bool {
	return len(evs) > 0 && evs[len(evs)-1].Kind == Ended
}

// ErrGone is what Follow returns when the run stopped without an end:
// its file was removed, or gone said its writer is no more.
var ErrGone = errors.New("the run stopped without saying how it ended")

// Follow calls fn with each event of the run numbered after from, as they
// are written, until the run ends, gone stops returning true, or ctx ends.
// gone is asked while nothing new comes: a run whose writer died without
// an end (its process was killed) would otherwise be followed for good.
// It returns the number of the last event passed on, and ErrGone when
// the run stopped without an end.
func Follow(ctx context.Context, dir, id string, from int, poll time.Duration, gone func() bool, fn func(Event)) (int, error) {
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	var off int64
	last := from
	seen := false
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		evs, next, err := readFrom(dir, id, last, off)
		if err != nil {
			return last, err
		}
		off = next
		if off > 0 {
			seen = true
		}
		for _, e := range evs {
			fn(e)
			last = e.Seq
			if e.Kind == Ended {
				return last, nil
			}
		}
		if len(evs) == 0 && seen {
			// Removed: the run keeps no record, and nothing more comes.
			if _, err := os.Stat(Path(dir, id)); errors.Is(err, os.ErrNotExist) {
				return last, ErrGone
			}
		}
		if len(evs) == 0 && gone != nil && gone() {
			return last, ErrGone
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-t.C:
		}
	}
}

// Prune removes the events files of runs that ended before cutoff (by the
// file's last change), and returns how many it removed.
func Prune(dir string, cutoff time.Time) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		name := e.Name()
		id, ok := strings.CutSuffix(name, ".ndjson")
		lock := false
		if !ok {
			// A lock left by a writer that was killed.
			id, lock = strings.CutSuffix(name, ".lock")
		}
		if e.IsDir() || (!ok && !lock) || !ValidID(id) || (lock && Writing(dir, id)) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(dir, name)) == nil && !lock {
			n++
		}
	}
	return n
}

// Runs lists the ids of the runs with an events file in dir, newest
// change first.
func Runs(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type f struct {
		id  string
		mod time.Time
	}
	var fs []f
	for _, e := range ents {
		name := e.Name()
		id := strings.TrimSuffix(name, ".ndjson")
		if e.IsDir() || id == name || !ValidID(id) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fs = append(fs, f{id, info.ModTime()})
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.After(fs[j].mod) })
	out := make([]string, len(fs))
	for i, x := range fs {
		out[i] = x.id
	}
	return out
}

// Tailer reads what the runs in a folder wrote since it last looked, for
// a process that passes every run's events on as they come (afk host).
// It is not safe for use from several goroutines.
type Tailer struct {
	Dir  string
	pos  map[string]tailPos
	init bool
}

type tailPos struct {
	off  int64
	seq  int
	size int64
}

// Poll returns the events written since the last call, each run's in
// order. The first call only notes where each file ends: it returns what
// runs write from then on. A file that appears later is read from its
// start, and one that shrank (removed and begun again) is read afresh.
func (t *Tailer) Poll() []Event {
	ents, err := os.ReadDir(t.Dir)
	if err != nil {
		if !t.init {
			t.init, t.pos = true, map[string]tailPos{}
		}
		return nil
	}
	if t.pos == nil {
		t.pos = map[string]tailPos{}
	}
	var out []Event
	live := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		id := strings.TrimSuffix(name, ".ndjson")
		if e.IsDir() || id == name || !ValidID(id) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		live[id] = true
		p, known := t.pos[id]
		if known && info.Size() == p.size {
			continue
		}
		if known && info.Size() < p.size {
			p = tailPos{}
		}
		evs, off, err := readFrom(t.Dir, id, p.seq, p.off)
		if err != nil {
			continue
		}
		p.off, p.size = off, off
		if len(evs) > 0 {
			p.seq = evs[len(evs)-1].Seq
		}
		t.pos[id] = p
		if t.init {
			out = append(out, evs...)
		}
	}
	for id := range t.pos {
		if !live[id] {
			delete(t.pos, id)
		}
	}
	t.init = true
	return out
}

// Last returns a run's newest event, reading only the end of its file,
// for lists that show many runs. ok is false when it has none.
func Last(dir, id string) (Event, bool) {
	if !ValidID(id) {
		return Event{}, false
	}
	f, err := os.Open(Path(dir, id))
	if err != nil {
		return Event{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Event{}, false
	}
	const tail = 16 << 10
	off := max(info.Size()-tail, 0)
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return Event{}, false
	}
	lines := bytes.Split(buf, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		var e Event
		if json.Unmarshal(bytes.TrimSpace(lines[i]), &e) == nil && e.Schema == Schema {
			return e, true
		}
	}
	return Event{}, false
}

// Head is a run's first events: those in the file's first 16 KB, which
// hold its start and its route.
func Head(dir, id string) []Event {
	if !ValidID(id) {
		return nil
	}
	f, err := os.Open(Path(dir, id))
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 16<<10)
	n, _ := io.ReadFull(f, buf)
	lines := bytes.Split(buf[:n], []byte{'\n'})
	if n == len(buf) && len(lines) > 0 {
		lines = lines[:len(lines)-1] // cut off in the middle
	}
	var out []Event
	for _, l := range lines {
		var e Event
		if json.Unmarshal(bytes.TrimSpace(l), &e) == nil && e.Schema == Schema {
			out = append(out, e)
		}
	}
	return out
}
