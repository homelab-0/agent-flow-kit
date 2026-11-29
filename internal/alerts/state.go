package alerts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Schema is the version of the alerts state file. Version 1 kept one
// record per threshold; it is read and brought forward.
const (
	Schema   = "afk-alerts/2"
	schemaV1 = "afk-alerts/1"
)

// The places an alert is shown. Each keeps its own record, so an alert
// printed for a script is still shown in the TUI, and the other way
// round.
const (
	ChannelCheck   = "check"   // afk pools check's output
	ChannelTUI     = "tui"     // the line in the TUI
	ChannelDesktop = "desktop" // a desktop notification
	ChannelHook    = "hook"    // a limit.alert hook
)

// sameWindow is how far apart two reset times can be and still be the
// same window: a CLI that reports "resets in N minutes" lands a little
// differently each time it is asked.
const sameWindow = 15 * time.Minute

// forget is how long a record without a reset time is kept for a window
// AFK doesn't know the length of, when nothing reports that plan any
// more. One for a named window is kept for the window's length.
const forget = 8 * 24 * time.Hour

// dipMargin is how far under its threshold a figure with no known reset
// has to be reported before the window is taken to have turned over. A
// figure that wavers by a point around a threshold is the same window.
const dipMargin = 5

// fired is one alert that was shown.
type fired struct {
	At     string `json:"at"`
	Resets string `json:"resets_at,omitempty"`
	// Read is when the CLI reported the figure the alert was about, for
	// a figure with no reset time: the window it is of is taken to be
	// over a window's length after that.
	Read string `json:"read_at,omitempty"`
	// Threshold is the highest share shown, for a used alert.
	Threshold int `json:"threshold,omitempty"`
	// Also are the other windows the same alert was shown for that are
	// still running. A plan can have several windows of one length (a
	// group of models each), and the alert is for the fullest: when
	// that changes from one to the other and back, neither is new.
	Also []fired `json:"also,omitempty"`
}

// maxAlso is how many other windows a record remembers.
const maxAlso = 8

// state is alerts.json: which alerts were shown where, for which window.
// A record's key is "<pool>/<window>/<kind>".
type state struct {
	Schema string                      `json:"schema"`
	Fired  map[string]map[string]fired `json:"fired"`
	// NoNotifierSaid records that a command said this system has no
	// desktop notifier, so it is said once there. NotifierFailed is the
	// same for a notifier that is there and fails, with its error. The
	// TUI says each once of its own (NoNotifierTUI, NotifierFailedTUI):
	// the command that found out may have been a status bar's.
	NoNotifierSaid    bool   `json:"no_notifier_said,omitempty"`
	NoNotifierTUI     bool   `json:"no_notifier_said_tui,omitempty"`
	NotifierFailed    bool   `json:"notifier_failed_said,omitempty"`
	NotifierFailedTUI bool   `json:"notifier_failed_said_tui,omitempty"`
	NotifierError     string `json:"notifier_error,omitempty"`
}

func readState(path string) state {
	st := state{Schema: Schema, Fired: map[string]map[string]fired{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	var got state
	if json.Unmarshal(b, &got) != nil || (got.Schema != Schema && got.Schema != schemaV1) {
		return st // unreadable or from another version: start over
	}
	if got.Fired == nil {
		got.Fired = map[string]map[string]fired{}
	}
	if got.Schema == schemaV1 {
		// A used alert was recorded once per threshold
		// ("<pool>/<window>/used:80"). The highest one shown is what
		// the window's one record holds now.
		for _, ch := range got.Fired {
			for id, f := range ch {
				i := strings.LastIndexByte(id, ':')
				if i < 0 || !strings.HasSuffix(id[:i], "/"+KindUsed) {
					continue
				}
				delete(ch, id)
				n, err := strconv.Atoi(id[i+1:])
				if err != nil {
					continue
				}
				f.Threshold = n
				if was, ok := ch[id[:i]]; !ok || was.Threshold < n {
					ch[id[:i]] = f
				}
			}
		}
		got.Schema = Schema
	}
	return got
}

// update runs fn on the state under the file's lock and writes it back
// when fn says it changed.
func update(path string, fn func(st *state) bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lk, err := statefile.Acquire(path+".lock", 2*time.Second, 10*time.Second)
	if err != nil {
		return err
	}
	defer lk.Release()
	st := readState(path)
	if !fn(&st) {
		return nil
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteJSON(path, append(b, '\n'))
}

// Fresh returns the active alerts not yet shown on a channel, and records
// them as shown. An alert is shown once per window: its record is dropped
// when the window's reset passes, and (for a figure with no known reset)
// when the figure is reported well under the threshold again or the
// window's length has gone by. A used alert is shown again in the same
// window only for a higher threshold.
//
// When the state file can't be locked or written nothing is returned, so
// a broken state directory never repeats the same alert every minute.
func Fresh(path, channel string, res Result, now time.Time) ([]Alert, error) {
	var out []Alert
	err := update(path, func(st *state) bool {
		changed := prune(st, res, now)
		out = pending(st, channel, res, now)
		record(st, channel, out, now)
		return changed || len(out) > 0
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Pending is Fresh without the record: the alerts are returned and stay
// new until Mark says they were shown. It is for a channel that may not
// get to show what it asked for.
func Pending(path, channel string, res Result, now time.Time) ([]Alert, error) {
	var out []Alert
	err := update(path, func(st *state) bool {
		changed := prune(st, res, now)
		out = pending(st, channel, res, now)
		return changed
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Mark records alerts as shown on a channel.
func Mark(path, channel string, shown []Alert, now time.Time) error {
	if len(shown) == 0 {
		return nil
	}
	return update(path, func(st *state) bool {
		record(st, channel, shown, now)
		return true
	})
}

// pending is the active alerts a channel has no record of for their
// window.
func pending(st *state, channel string, res Result, now time.Time) []Alert {
	var out []Alert
	ch := st.Fired[channel]
	for _, a := range res.Active {
		if t, err := time.Parse(time.RFC3339, a.Resets); err == nil && !t.After(now) {
			// Worked out a while ago, and its window has ended since:
			// there is nothing left to tell.
			continue
		}
		f, ok := ch[a.key()]
		if ok && f.shown(a) {
			continue
		}
		if ok && f.older(a) {
			// A reading older than the one on record: it is no news
			// about the window the record is of, and record would not
			// write it down, so it would be told on every look.
			continue
		}
		out = append(out, a)
	}
	return out
}

// shown reports whether the record says an alert was shown for its
// window, at its threshold or a higher one.
func (f fired) shown(a Alert) bool {
	all := append([]fired{f}, f.Also...)
	// Two windows under one name can reset within sameWindow of each
	// other, and both records then cover an alert of either. The record
	// whose reset is closest to the alert's is its window's.
	best, _ := closest(all, a)
	for _, o := range all {
		g, ok := o.gap(a)
		if !ok {
			continue
		}
		if a.Resets == "" {
			// A figure with no reset names no window: the first record
			// that could be its window's decides.
			return a.Threshold <= o.Threshold
		}
		// A reported reset can bring two records onto one window (each
		// follows what is said now). The alert was shown when either
		// holds it.
		if g == best && a.Threshold <= o.Threshold {
			return true
		}
	}
	return false
}

// gap is how far a record's reset is from an alert's, for a record that
// covers the alert (false when it doesn't). A record with no reset, or an
// alert with none, is further than any pair of resets: a known reset is
// the better sign of which window an alert is about.
func (f fired) gap(a Alert) (time.Duration, bool) {
	if !f.covers(a) {
		return 0, false
	}
	was, err1 := time.Parse(time.RFC3339, f.Resets)
	is, err2 := time.Parse(time.RFC3339, a.Resets)
	if err1 != nil || err2 != nil {
		return sameWindow + 1, true
	}
	if d := was.Sub(is); d < 0 {
		return -d, true
	} else {
		return d, true
	}
}

// closest is the smallest gap between an alert and the records that
// cover it (false when none does).
func closest(recs []fired, a Alert) (best time.Duration, any bool) {
	for _, o := range recs {
		if g, ok := o.gap(a); ok && (!any || g < best) {
			best, any = g, true
		}
	}
	return best, any
}

// record writes down that alerts were shown on a channel. Every alert
// pending gave is written: one that isn't would be new again on the next
// look, a minute later.
func record(st *state, channel string, shown []Alert, now time.Time) {
	for _, a := range shown {
		if t, err := time.Parse(time.RFC3339, a.Resets); err == nil && !t.After(now) {
			// Asked for a while ago and only shown now, after its
			// window ended. There is nothing left to hold it back for,
			// and the record of the window that began since stays.
			continue
		}
		if l := engine.WindowLength(a.Window); a.Resets == "" && l > 0 && !a.read.IsZero() && now.Sub(a.read) >= l {
			// The same for a figure with no reset: a window's length
			// after it was read, its window is taken to be over.
			continue
		}
		ch := st.Fired[channel]
		if ch == nil {
			ch = map[string]fired{}
			st.Fired[channel] = ch
		}
		f := fired{At: now.UTC().Format(time.RFC3339), Resets: a.Resets, Threshold: a.Threshold}
		if a.Resets == "" && !a.read.IsZero() {
			f.Read = a.read.UTC().Format(time.RFC3339)
		}
		if was, ok := ch[a.key()]; ok {
			if was.older(a) {
				// A figure with no reset, read before the window the
				// record is of began: a line drawn late, about a window
				// that is over. It says nothing about the record's.
				continue
			}
			all := append([]fired{was}, was.Also...)
			all[0].Also = nil
			// Which of the records is of this alert's window: the first
			// for a figure with no reset (it names no window, so it is no
			// word on any other), and for one with a reset the records
			// closest to it, as shown reads them. A record that only
			// lies within sameWindow of the alert, with a closer one
			// there, is of the window beside it and stays as it is.
			best, _ := closest(all, a)
			for i, o := range all {
				mine := i == 0
				if a.Resets != "" {
					g, ok := o.gap(a)
					mine = ok && g == best
				}
				switch {
				case mine:
					f.Threshold = max(f.Threshold, o.Threshold)
					if i > 0 || a.Resets != "" {
						break
					}
					// A figure that leaves the reset out says nothing against
					// the one the record knows: the window still ends then.
					if o.running(now) {
						f.Resets, f.Read = o.Resets, ""
					}
					// A figure with no reset, read inside the span the
					// record stands for: the span stays where it began.
					if first, err := time.Parse(time.RFC3339, o.Read); err == nil && f.Read != "" && o.Resets == "" {
						if l := engine.WindowLength(a.Window); l > 0 && !a.read.Before(first) && a.read.Sub(first) < l {
							f.Read = o.Read
						}
					}
				case o.running(now) && len(f.Also) < maxAlso:
					// Another window under the same name, still running.
					f.Also = append(f.Also, o)
				}
			}
		}
		ch[a.key()] = f
	}
}

// older reports whether an alert is a figure with no reset that was read
// before the window a record is of began: the record's own figure was
// read later, or its window, which resets when the record says, began
// later. A figure whose reading time isn't known is never taken for one.
func (f fired) older(a Alert) bool {
	if a.Resets != "" || a.read.IsZero() {
		return false
	}
	if r, err := time.Parse(time.RFC3339, f.Read); err == nil && f.Resets == "" {
		return a.read.Before(r)
	}
	l := engine.WindowLength(a.Window)
	if t, err := time.Parse(time.RFC3339, f.Resets); err == nil && l > 0 {
		return a.read.Before(t.Add(-l))
	}
	return false
}

// running reports whether a record is of a window with a known reset
// that is still ahead.
func (f fired) running(now time.Time) bool {
	t, err := time.Parse(time.RFC3339, f.Resets)
	return err == nil && t.After(now)
}

// covers reports whether a record was made in the window an alert is
// about.
func (f fired) covers(a Alert) bool {
	was, err1 := time.Parse(time.RFC3339, f.Resets)
	is, err2 := time.Parse(time.RFC3339, a.Resets)
	switch {
	case err1 == nil && err2 == nil:
		d := was.Sub(is)
		if d < 0 {
			d = -d
		}
		return d <= sameWindow
	case err2 == nil:
		// The record has no reset and the alert has one. The window
		// that resets then began one window's length before: a record
		// made earlier than that is of a window that is over.
		l := engine.WindowLength(a.Window)
		at, err := time.Parse(time.RFC3339, f.At)
		// Nor is a reset that had passed when the record's figure was
		// read the reset of the record's window: it is an old answer,
		// looked at late.
		seen := at
		if r, rerr := time.Parse(time.RFC3339, f.Read); rerr == nil {
			seen = r
		}
		if err == nil && !is.After(seen) {
			return false
		}
		// The window began one length before its reset: a figure read
		// before that (or, when that isn't known, a record made before
		// it) is of the window before.
		return l == 0 || (err == nil && seen.After(is.Add(-l)))
	}
	// The alert comes without a reset: a record still there is of the
	// window the figure is for.
	return true
}

// windowOf is the window part of a record's key.
func windowOf(key string) string {
	parts := strings.Split(key, "/")
	if len(parts) < 3 || parts[len(parts)-2] == "limit" {
		return ""
	}
	return parts[len(parts)-2]
}

// prune drops the records whose window is over, after bringing each
// record's reset up to what is reported now.
func prune(st *state, res Result, now time.Time) bool {
	active := map[string]Alert{}
	for _, a := range res.Active {
		active[a.key()] = a
	}
	changed := false
	for chName, ch := range st.Fired {
		for key, f := range ch {
			a, on := active[key]
			// A CLI that reports "resets in N minutes" lands a little
			// differently each time, and a window's reset is only
			// learned when the CLI gives it. The record follows what is
			// said now, so it ends when the window does. Of the records
			// under one name, the one closest to the reset said now is
			// that window's; one further off is of a window beside it
			// and stays where it is.
			follows := func(fired) bool { return false }
			if on && a.Resets != "" {
				if best, any := closest(append([]fired{f}, f.Also...), a); any {
					follows = func(o fired) bool {
						g, ok := o.gap(a)
						return ok && g == best && o.Resets != a.Resets
					}
				}
			}
			// The record's own window follows first: its reset as it was
			// last said may have just passed while the one said now is
			// still ahead.
			if follows(f) {
				f.Resets = a.Resets
				ch[key] = f
				changed = true
			}
			// The other windows the record holds end at their resets.
			// When the record's own window has ended and one of them
			// runs on, that one is the record.
			if len(f.Also) > 0 {
				var keep []fired
				for _, o := range f.Also {
					if follows(o) {
						o.Resets = a.Resets
						changed = true
					}
					if o.running(now) {
						keep = append(keep, o)
					}
				}
				if len(keep) != len(f.Also) {
					changed = true
				}
				f.Also = keep
				if len(keep) > 0 && f.Resets != "" && !f.running(now) {
					f, f.Also = keep[0], keep[1:]
					changed = true
				}
				ch[key] = f
			}
			drop := false
			if f.Resets != "" {
				t, err := time.Parse(time.RFC3339, f.Resets)
				drop = err != nil || !t.After(now)
			} else {
				// No reset is known for this figure, so the figure itself
				// says when the window turned over: it is reported again,
				// well under what the alert was for.
				i := strings.LastIndexByte(key, '/')
				used, seen := res.seen[key[:max(i, 0)]]
				switch {
				case on:
				case strings.HasSuffix(key, "/"+KindSpent):
					drop = true // AFK's own state, and it no longer holds
				case f.Threshold > 0:
					drop = seen && used < float64(f.Threshold-dipMargin)
				default:
					drop = seen
				}
				keep := engine.WindowLength(windowOf(key))
				if keep == 0 {
					keep = forget
				}
				// The window is taken to be over a window's length after
				// the figure was read, which is when Evaluate stops
				// raising it. A figure read after that is a later
				// window's. Without that time, the alert's own is used.
				from := f.At
				if f.Read != "" && engine.WindowLength(windowOf(key)) > 0 {
					from = f.Read
				}
				if at, err := time.Parse(time.RFC3339, from); err != nil || now.Sub(at) >= keep {
					drop = true
					// A figure read inside that span is taken to be the
					// same window's, so while it is the one raised the
					// record holds: the alert was already told.
					if err == nil && from == f.Read && on && a.Resets == "" && !a.read.IsZero() && a.read.Sub(at) < keep {
						drop = false
					}
				}
			}
			if drop {
				delete(ch, key)
				changed = true
			}
		}
		if len(ch) == 0 {
			delete(st.Fired, chName)
			changed = true
		}
	}
	return changed
}

// The two things that can be wrong with desktop notifications.
const (
	NotifierMissing = "missing" // this system has no notifier program
	NotifierBroken  = "failed"  // the program is there and failed
)

// NoteNotifier writes down that a desktop notification could not be
// sent, and why (detail is the notifier's error, for a failure). It
// reports whether this is the first time, which is when a command says
// so on stderr.
func NoteNotifier(path, trouble, detail string) (first bool) {
	_ = update(path, func(st *state) bool {
		switch trouble {
		case NotifierMissing:
			if st.NoNotifierSaid {
				return false
			}
			st.NoNotifierSaid, first = true, true
		case NotifierBroken:
			if st.NotifierFailed {
				return false
			}
			st.NotifierFailed, st.NotifierError, first = true, detail, true
		default:
			return false
		}
		return true
	})
	return first
}

// NotifierUntold is what is wrong with desktop notifications that the
// TUI hasn't said yet: the trouble and its detail, or "" for nothing. A
// status bar's stderr is read by nobody, so what a status bar ran into is
// said once more where someone will see it.
func NotifierUntold(path string) (trouble, detail string) {
	st := readState(path)
	switch {
	case st.NotifierFailed && !st.NotifierFailedTUI:
		return NotifierBroken, st.NotifierError
	case st.NoNotifierSaid && !st.NoNotifierTUI:
		return NotifierMissing, ""
	}
	return "", ""
}

// NotifierTold records that the TUI showed what NotifierUntold gave.
func NotifierTold(path, trouble string) {
	_ = update(path, func(st *state) bool {
		switch {
		case trouble == NotifierBroken && st.NotifierFailed && !st.NotifierFailedTUI:
			st.NotifierFailedTUI = true
		case trouble == NotifierMissing && st.NoNotifierSaid && !st.NoNotifierTUI:
			st.NoNotifierTUI = true
		default:
			return false
		}
		return true
	})
}

// NotifierWorks forgets that the notifier failed, so the next failure is
// said again.
func NotifierWorks(path string) {
	if !readState(path).NotifierFailed {
		return
	}
	_ = update(path, func(st *state) bool {
		if !st.NotifierFailed {
			return false
		}
		st.NotifierFailed, st.NotifierFailedTUI, st.NotifierError = false, false, ""
		return true
	})
}
