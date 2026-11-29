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
	// Threshold is the highest share shown, for a used alert.
	Threshold int `json:"threshold,omitempty"`
}

// state is alerts.json: which alerts were shown where, for which window.
// A record's key is "<pool>/<window>/<kind>".
type state struct {
	Schema string                      `json:"schema"`
	Fired  map[string]map[string]fired `json:"fired"`
	// NoNotifierSaid records that the person was told this system has no
	// desktop notifier, so it is said once. NotifierFailed is the same
	// for a notifier that is there and fails.
	NoNotifierSaid bool `json:"no_notifier_said,omitempty"`
	NotifierFailed bool `json:"notifier_failed_said,omitempty"`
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
		if f, ok := ch[a.key()]; ok && f.covers(a) && a.Threshold <= f.Threshold {
			continue
		}
		out = append(out, a)
	}
	return out
}

// record writes down that alerts were shown on a channel.
func record(st *state, channel string, shown []Alert, now time.Time) {
	for _, a := range shown {
		ch := st.Fired[channel]
		if ch == nil {
			ch = map[string]fired{}
			st.Fired[channel] = ch
		}
		f := fired{At: now.UTC().Format(time.RFC3339), Resets: a.Resets, Threshold: a.Threshold}
		if was, ok := ch[a.key()]; ok && was.covers(a) && was.Threshold > f.Threshold {
			f.Threshold = was.Threshold
		}
		ch[a.key()] = f
	}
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
		return l == 0 || (err == nil && at.After(is.Add(-l)))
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
			// said now, so it ends when the window does.
			if on && a.Resets != "" && a.Resets != f.Resets && f.covers(a) {
				f.Resets = a.Resets
				ch[key] = f
				changed = true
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
				if at, err := time.Parse(time.RFC3339, f.At); err != nil || now.Sub(at) > keep {
					drop = true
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

// SayNoNotifier reports whether to tell the person now that this system
// has no desktop notifier: true the first time, false after.
func SayNoNotifier(path string) bool {
	say := false
	_ = update(path, func(st *state) bool {
		if st.NoNotifierSaid {
			return false
		}
		st.NoNotifierSaid, say = true, true
		return true
	})
	return say
}

// SayNotifierFailed reports whether to tell the person now that the
// desktop notifier failed: true the first time, false until one works
// again (NotifierWorks).
func SayNotifierFailed(path string) bool {
	say := false
	_ = update(path, func(st *state) bool {
		if st.NotifierFailed {
			return false
		}
		st.NotifierFailed, say = true, true
		return true
	})
	return say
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
		st.NotifierFailed = false
		return true
	})
}
