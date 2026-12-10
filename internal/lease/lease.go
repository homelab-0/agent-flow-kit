// Package lease keeps which local models AFK's runs are using now, and
// what AFK does with a model once its runs end: after local.idle with no
// run on it, a model AFK loaded is unloaded and a server AFK started is
// stopped (and kept as stopped, so the next route to it starts it
// again). Nothing here talks to an engine: the main program does what a
// mark asks for.
package lease

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const (
	// LeaseDir holds one file per run that holds a model.
	LeaseDir = "leases"
	// FileName holds the idle marks, the stopped servers and the models
	// AFK saw on the engines it installed.
	FileName = "local-idle.json"
)

// What AFK does once a model has been idle long enough.
const (
	// Expire: the engine unloads it itself (Ollama's keep_alive, which
	// AFK sets when the run ends); the mark only says AFK loaded it.
	Expire = "expire"
	// Unload: AFK asks the engine to unload the model (llama.cpp's
	// router, LM Studio).
	Unload = "unload"
	// Stop: AFK stops the server it started for the model (afk local
	// run), and keeps it as stopped.
	Stop = "stop"
)

// Lease is one run holding a model.
type Lease struct {
	ID     string `json:"id"`
	Engine string `json:"engine"`
	URL    string `json:"url"`
	Model  string `json:"model"`
	// PID and Ident are the AFK process that runs it: a lease whose
	// process is gone counts as released.
	PID   int       `json:"pid"`
	Ident string    `json:"ident,omitempty"`
	At    time.Time `json:"at"`
	// Owned says AFK may unload the model (or stop its server) once idle:
	// it was cold when the run began, an earlier AFK run had loaded it,
	// AFK started its server, or local.idle_others is on.
	Owned bool `json:"owned"`
	// Action is what AFK does once it is idle (Expire, Unload, Stop; ""
	// nothing).
	Action string `json:"action,omitempty"`
	// Run is the afk local run record that serves it, for Stop.
	Run string `json:"run,omitempty"`
}

// Key is the model a lease holds.
func (l Lease) Key() string { return key(l.URL, l.Model) }

// server is the server a lease is on: a Stop acts on the whole server,
// whatever name a run asked for its model by.
func (l Lease) server() string { return serverOf(l.URL) }

func key(url, model string) string {
	return serverOf(url) + "|" + strings.ToLower(model)
}

// serverOf is the server a URL reaches: the same for localhost,
// 127.0.0.1 and ::1 on one port, so runs that reach one server by
// different names hold it together.
func serverOf(u string) string {
	if c, ok := router.CanonLocalURL(u); ok {
		return c
	}
	return strings.TrimRight(u, "/")
}

// Mark is a model AFK's runs used and left: due, AFK acts on it.
type Mark struct {
	Engine string    `json:"engine"`
	URL    string    `json:"url"`
	Model  string    `json:"model"`
	Action string    `json:"action"`
	Run    string    `json:"run,omitempty"`
	Since  time.Time `json:"since"`
	Due    time.Time `json:"due"`
}

// Key is the model a mark is for.
func (m Mark) Key() string { return key(m.URL, m.Model) }

func (m Mark) server() string { return serverOf(m.URL) }

// Parked is a server AFK stopped for being idle, or an engine AFK
// installed, that routing may still pick: AFK starts it first.
type Parked struct {
	Engine string   `json:"engine"`
	URL    string   `json:"url"`
	Models []string `json:"models"`
	// Run and Recipe name the afk local run that served it, and Again
	// the options that start it the same way (its port among them).
	Run    string   `json:"run,omitempty"`
	Recipe string   `json:"recipe,omitempty"`
	Again  []string `json:"again,omitempty"`
	// Install names the engine AFK installed (afk local engine add) for
	// one that AFK saw running; the engine starts it.
	Install string    `json:"install,omitempty"`
	At      time.Time `json:"at"`
}

// Doc is the file's content.
type Doc struct {
	Marks  []Mark   `json:"marks,omitempty"`
	Parked []Parked `json:"parked,omitempty"`
}

// Alive reports whether the process pid (with the start time ident)
// still runs.
type Alive func(pid int, ident string) bool

// Dir is where the files are, in the local-engines state folder.
func leaseDir(state string) string { return filepath.Join(state, LeaseDir) }

// Path is the idle file in the local-engines state folder state.
func Path(state string) string { return filepath.Join(state, FileName) }

// Read is the idle file (empty when missing or unreadable).
func Read(state string) Doc {
	var d Doc
	if b, err := os.ReadFile(Path(state)); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	return d
}

// lockWait is how long a change waits for the file: AFK holds it while
// it unloads an idle model or stops an idle server (each bounded to a
// minute or so), so a run that starts meanwhile finds the server stopped
// (and starts it) instead of losing it under its feet.
const lockWait = 3 * time.Minute

// lockStale is when a lock left by a killed AFK is taken over. The
// holder touches it after each action, so a held lock is never this old.
const lockStale = 3 * time.Minute

// update changes the idle file under its lock.
func update(state string, fn func(*Doc) error) error {
	return updateWait(state, lockWait, func(d *Doc, _ func()) error { return fn(d) })
}

// updateWait is update waiting at most wait for the lock; fn may call
// touch to show it still holds it.
func updateWait(state string, wait time.Duration, fn func(d *Doc, touch func()) error) error {
	if err := os.MkdirAll(filepath.Join(state, "locks"), 0o700); err != nil {
		return err
	}
	l, err := statefile.Acquire(filepath.Join(state, "locks", "local-idle.lock"), wait, lockStale)
	if err != nil {
		return err
	}
	defer l.Release()
	d := Read(state)
	if err := fn(&d, l.Touch); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(d, "", "  ")
	return statefile.WriteJSON(Path(state), b)
}

// Leases are every lease file, live or not, oldest first.
func Leases(state string) []Lease {
	ents, err := os.ReadDir(leaseDir(state))
	if err != nil {
		return nil
	}
	var out []Lease
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(leaseDir(state), e.Name()))
		if err != nil {
			continue
		}
		var l Lease
		if json.Unmarshal(b, &l) == nil && l.ID+".json" == e.Name() {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// Live are the leases whose runs still go on.
func Live(state string, alive Alive) []Lease {
	var out []Lease
	for _, l := range Leases(state) {
		if alive(l.PID, l.Ident) {
			out = append(out, l)
		}
	}
	return out
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Acquire records l as held. A model an earlier AFK run left (it has a
// mark) counts as AFK's, and its mark goes: it is in use again. A lease
// left by a run that ended without releasing it is released first.
func Acquire(state string, l Lease, now time.Time, idle time.Duration, alive Alive) (Lease, error) {
	if l.ID == "" {
		l.ID = newID()
	}
	l.At = now
	err := update(state, func(d *Doc) error {
		sweep(state, d, now, idle, alive)
		// A run already on the model: whoever loaded it, this run's lease
		// says the same, so the model is let go whichever run ends last.
		for _, o := range Live(state, alive) {
			if o.Key() == l.Key() && o.Owned {
				l.Owned = true
				if l.Action == "" {
					l.Action, l.Run = o.Action, o.Run
				}
			}
		}
		kept := d.Marks[:0]
		for _, m := range d.Marks {
			if m.Key() == l.Key() {
				l.Owned = true
				if l.Action == "" {
					l.Action = m.Action
				}
				continue
			}
			kept = append(kept, m)
		}
		d.Marks = kept
		if err := os.MkdirAll(leaseDir(state), 0o700); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(l, "", "  ")
		return statefile.WriteFile(filepath.Join(leaseDir(state), l.ID+".json"), b)
	})
	return l, err
}

// Release drops the lease id. When it was the last run on its model and
// AFK owns the model, the model gets a mark due after idle, which is
// returned (ok); idle 0 leaves every model as it is.
func Release(state, id string, now time.Time, idle time.Duration, alive Alive) (m Mark, ok bool, err error) {
	err = update(state, func(d *Doc) error {
		p := filepath.Join(leaseDir(state), id+".json")
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil // already released
		}
		var l Lease
		if json.Unmarshal(b, &l) != nil {
			_ = os.Remove(p)
			return nil
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		m, ok = leave(state, d, l, now, idle, alive)
		sweep(state, d, now, idle, alive)
		return nil
	})
	return m, ok, err
}

// leave marks l's model as left, unless another run still holds it or
// AFK doesn't own it.
func leave(state string, d *Doc, l Lease, now time.Time, idle time.Duration, alive Alive) (Mark, bool) {
	if !l.Owned || l.Action == "" || idle <= 0 {
		return Mark{}, false
	}
	for _, o := range Live(state, alive) {
		if o.ID == l.ID || !(o.Key() == l.Key() || l.Action == Stop && o.server() == l.server()) {
			continue
		}
		// Another run still uses it: that run lets it go when it ends.
		if !o.Owned || o.Action == "" {
			o.Owned, o.Action, o.Run = true, l.Action, l.Run
			b, _ := json.MarshalIndent(o, "", "  ")
			_ = statefile.WriteFile(filepath.Join(leaseDir(state), o.ID+".json"), b)
		}
		return Mark{}, false
	}
	m := Mark{Engine: l.Engine, URL: l.URL, Model: l.Model, Action: l.Action, Run: l.Run, Since: now, Due: now.Add(idle)}
	kept := d.Marks[:0]
	for _, x := range d.Marks {
		if x.Key() != m.Key() {
			kept = append(kept, x)
		}
	}
	d.Marks = append(kept, m)
	return m, true
}

// sweep releases the leases whose runs are gone (AFK was killed), and
// drops Expire marks past due: the engine unloaded the model itself.
func sweep(state string, d *Doc, now time.Time, idle time.Duration, alive Alive) {
	for _, l := range Leases(state) {
		if alive(l.PID, l.Ident) {
			continue
		}
		_ = os.Remove(filepath.Join(leaseDir(state), l.ID+".json"))
		// Nobody told Ollama how long to keep it (the run was killed):
		// the watcher unloads it instead.
		if l.Action == Expire {
			l.Action = Unload
		}
		leave(state, d, l, now, idle, alive)
	}
	kept := d.Marks[:0]
	for _, m := range d.Marks {
		if m.Action == Expire && !now.Before(m.Due) {
			continue
		}
		kept = append(kept, m)
	}
	d.Marks = kept
}

// Act releases the leases of runs that are gone, then does what each
// due mark asks (Unload, Stop) through do, for a model no run holds now,
// all under the file's lock: a run that starts on the model meanwhile
// waits, and then finds its server stopped. do returns the server to
// keep as stopped (nil: none). A mark whose action failed is dropped
// (the error goes to failed): the engine may be gone, and AFK doesn't
// try again and again. Left are the marks not due yet: next is the
// soonest (zero when none is left).
func Act(state string, now time.Time, idle time.Duration, alive Alive, do func(Mark) (*Parked, error), failed func(Mark, error)) (next time.Time, err error) {
	err = updateWait(state, lockWait, func(d *Doc, touch func()) error {
		sweep(state, d, now, idle, alive)
		held := map[string]bool{}
		for _, l := range Live(state, alive) {
			held[l.Key()] = true
			held[l.server()] = true
		}
		kept := d.Marks[:0]
		var parked []Parked
		for _, m := range d.Marks {
			switch {
			case m.Action != Unload && m.Action != Stop:
				kept = append(kept, m)
				continue
			case held[m.Key()], m.Action == Stop && held[m.server()]:
				continue // in use again: its lease marks it when it ends
			case now.Before(m.Due):
				kept = append(kept, m)
				if next.IsZero() || m.Due.Before(next) {
					next = m.Due
				}
				continue
			}
			p, err := do(m)
			touch()
			if err != nil && failed != nil {
				failed(m, err)
			}
			if err == nil && p != nil {
				parked = append(parked, *p)
			}
		}
		d.Marks = kept
		for _, p := range parked {
			park(d, p)
		}
		return nil
	})
	return next, err
}

// Watching reports whether the idle watcher has work: a mark waits for
// AFK to act on it, or a run holds a model AFK lets go of once idle (if
// that run is killed, only the watcher sees it end).
func Watching(state string, alive Alive) bool {
	if Pending(state) {
		return true
	}
	// Every lease file, not only live ones: one whose run just died is
	// turned into a mark by the next sweep, which the watcher makes.
	for _, l := range Leases(state) {
		if l.Owned && l.Action != "" {
			return true
		}
	}
	return false
}

// Pending reports whether a mark waits for AFK to act on it.
func Pending(state string) bool {
	for _, m := range Read(state).Marks {
		if m.Action == Unload || m.Action == Stop {
			return true
		}
	}
	return false
}

func park(d *Doc, p Parked) {
	u := serverOf(p.URL)
	kept := d.Parked[:0]
	for _, x := range d.Parked {
		if serverOf(x.URL) != u {
			kept = append(kept, x)
		}
	}
	d.Parked = append(kept, p)
}

// Park keeps p as a stopped engine routing may pick (an engine AFK
// installed, seen running with these models).
func Park(state string, p Parked) error {
	return update(state, func(d *Doc) error {
		for _, x := range d.Parked {
			if strings.TrimRight(x.URL, "/") == strings.TrimRight(p.URL, "/") && x.Install == p.Install &&
				x.Engine == p.Engine && x.Run == p.Run && slicesEqual(x.Models, p.Models) {
				return errUnchanged
			}
		}
		park(d, p)
		return nil
	})
}

var errUnchanged = errors.New("unchanged")

// SavePark is Park that is quiet when nothing changed.
func SavePark(state string, p Parked) error {
	if err := Park(state, p); err != nil && !errors.Is(err, errUnchanged) {
		return err
	}
	return nil
}

// Remember is SavePark that never waits: routing asks it while it
// probes, and a busy file only means the models are kept next time.
func Remember(state string, p Parked) {
	for _, x := range Read(state).Parked {
		if x.URL == p.URL && x.Install == p.Install && slicesEqual(x.Models, p.Models) {
			return
		}
	}
	_ = updateWait(state, 0, func(d *Doc, _ func()) error { park(d, p); return nil })
}

// DropMarks forgets the idle marks match picks (a server you stopped
// or started again yourself is no longer AFK's to stop).
func DropMarks(state string, match func(Mark) bool) error {
	found := false
	for _, m := range Read(state).Marks {
		found = found || match(m)
	}
	if !found {
		return nil
	}
	return update(state, func(d *Doc) error {
		kept := d.Marks[:0]
		for _, m := range d.Marks {
			if !match(m) {
				kept = append(kept, m)
			}
		}
		d.Marks = kept
		return nil
	})
}

// Own makes lease id AFK's to let go of, with action: the run started
// its server.
func Own(state, id, action, run string) error {
	p := filepath.Join(leaseDir(state), id+".json")
	return update(state, func(*Doc) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var l Lease
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		l.Owned, l.Action, l.Run = true, action, run
		b, _ = json.MarshalIndent(l, "", "  ")
		return statefile.WriteFile(p, b)
	})
}

// Forget drops the stopped engines match picks.
func Forget(state string, match func(Parked) bool) error {
	if _, ok := Find(state, match); !ok {
		return nil
	}
	return update(state, func(d *Doc) error {
		kept := d.Parked[:0]
		for _, x := range d.Parked {
			if !match(x) {
				kept = append(kept, x)
			}
		}
		d.Parked = kept
		return nil
	})
}

// Find is the first stopped engine match picks.
func Find(state string, match func(Parked) bool) (Parked, bool) {
	for _, x := range Read(state).Parked {
		if match(x) {
			return x, true
		}
	}
	return Parked{}, false
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
