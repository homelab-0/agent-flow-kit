package alerts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Schema is the version of the alerts state file.
const Schema = "afk-alerts/1"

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

// forget is how long a record without a reset time is kept when nothing
// reports that plan any more.
const forget = 8 * 24 * time.Hour

// fired is one alert that was shown.
type fired struct {
	At     string `json:"at"`
	Resets string `json:"resets_at,omitempty"`
}

// state is alerts.json: which alerts were shown where, for which window.
type state struct {
	Schema string                      `json:"schema"`
	Fired  map[string]map[string]fired `json:"fired"`
	// NoNotifierSaid records that the person was told this system has no
	// desktop notifier, so it is said once.
	NoNotifierSaid bool `json:"no_notifier_said,omitempty"`
}

func readState(path string) state {
	st := state{Schema: Schema, Fired: map[string]map[string]fired{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	var got state
	if json.Unmarshal(b, &got) != nil || got.Schema != Schema {
		return st // unreadable or from another version: start over
	}
	if got.Fired == nil {
		got.Fired = map[string]map[string]fired{}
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
// when the figure is back under the threshold.
//
// When the state file can't be locked or written nothing is returned, so
// a broken state directory never repeats the same alert every minute.
func Fresh(path, channel string, res Result, now time.Time) ([]Alert, error) {
	var out []Alert
	err := update(path, func(st *state) bool {
		changed := prune(st, res, now)
		ch := st.Fired[channel]
		for _, a := range res.Active {
			if f, ok := ch[a.ID]; ok && sameReset(f.Resets, a.Resets) {
				// A reset time learned since (the window became the
				// pool's main figure) is kept, so the record ends with it.
				if f.Resets == "" && a.Resets != "" {
					f.Resets = a.Resets
					ch[a.ID] = f
					changed = true
				}
				continue
			}
			if ch == nil {
				ch = map[string]fired{}
				st.Fired[channel] = ch
			}
			ch[a.ID] = fired{At: now.UTC().Format(time.RFC3339), Resets: a.Resets}
			out = append(out, a)
			changed = true
		}
		return changed
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sameReset says whether a recorded reset and the one reported now are
// the same window's. A missing one settles nothing: the figure for a
// window is reported with its reset only while it is the pool's fullest.
func sameReset(was, is string) bool {
	if was == "" || is == "" {
		return true
	}
	a, err1 := time.Parse(time.RFC3339, was)
	b, err2 := time.Parse(time.RFC3339, is)
	if err1 != nil || err2 != nil {
		return false
	}
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d <= sameWindow
}

// prune drops the records whose window is over.
func prune(st *state, res Result, now time.Time) bool {
	active := map[string]bool{}
	for _, a := range res.Active {
		active[a.ID] = true
	}
	changed := false
	for chName, ch := range st.Fired {
		for id, f := range ch {
			drop := false
			if f.Resets != "" {
				t, err := time.Parse(time.RFC3339, f.Resets)
				drop = err != nil || !t.After(now)
			} else {
				// No reset is known for this figure, so the figure itself
				// says when the window turned over: it is reported again
				// and the alert no longer holds.
				i := strings.LastIndexByte(id, '/')
				drop = i > 0 && res.seen[id[:i]] && !active[id]
				if at, err := time.Parse(time.RFC3339, f.At); err != nil || now.Sub(at) > forget {
					drop = true
				}
			}
			if drop {
				delete(ch, id)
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
