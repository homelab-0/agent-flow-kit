// Package usagehist keeps a small history of the usage readings each
// plan's CLI reported, in ~/.local/state/afk/usage-history.ndjson, so a
// report can say how much of a window was used by the time it reset.
//
// Only measured readings are kept: a figure the plan's own CLI reported,
// with the time it reported it. Nothing is estimated.
package usagehist

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Schema is the version of each line.
const Schema = "afk-usage-reading/1"

// File is the history's name in AFK's state directory.
const File = "usage-history.ndjson"

// MaxSize is how big the history may grow before it is moved to File+".1"
// (replacing the one before) and a new one started.
const MaxSize = 8 << 20

// Reading is one window of one pool, as its CLI reported it.
type Reading struct {
	Schema string `json:"schema"`
	// Pool is the entitlement pool (claude-plan, codex-plan, ...); Plan
	// the plan name the CLI reported with it, when it did.
	Pool string `json:"pool"`
	Plan string `json:"plan,omitempty"`
	// Window is "5h" or "weekly".
	Window string `json:"window"`
	// UsedPct is how much of the window was used, ResetsAt when it
	// resets (RFC 3339), and ObservedAt when the CLI reported it.
	UsedPct    float64 `json:"used_pct"`
	ResetsAt   string  `json:"resets_at"`
	ObservedAt string  `json:"observed_at"`
}

func (r Reading) key() string { return r.Pool + "\x00" + r.Window }

// Path is the history's path in the state directory.
func Path(stateDir string) string { return filepath.Join(stateDir, File) }

// tail is how much of the end of the history Add reads to find the last
// reading of each window.
const tail = 256 << 10

// Add appends the readings that are new: a reading the same as the last
// one kept for its pool and window (the same observation) is left out.
// Readings without a reset or observation time are left out too.
func Add(path string, rs []Reading) error {
	var fresh []Reading
	for _, r := range rs {
		if r.Pool == "" || r.Window == "" || r.ResetsAt == "" || r.ObservedAt == "" {
			continue
		}
		r.Schema = Schema
		fresh = append(fresh, r)
	}
	if len(fresh) == 0 {
		return nil
	}
	last := lastOf(path)
	var buf bytes.Buffer
	for _, r := range fresh {
		if l, ok := last[r.key()]; ok && l.ObservedAt == r.ObservedAt && l.UsedPct == r.UsedPct && l.ResetsAt == r.ResetsAt {
			continue
		}
		last[r.key()] = r
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil && info.Size()+int64(buf.Len()) > MaxSize {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// lastOf is the newest reading kept for each pool and window, from the
// end of the history.
func lastOf(path string) map[string]Reading {
	out := map[string]Reading{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	var r io.Reader = f
	if info, err := f.Stat(); err == nil && info.Size() > tail {
		b := make([]byte, tail)
		if _, err := f.ReadAt(b, info.Size()-tail); err != nil {
			return out
		}
		// Drop the line the window starts in the middle of.
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
		r = bytes.NewReader(b)
	}
	for _, rd := range scan(r) {
		out[rd.key()] = rd
	}
	return out
}

func scan(r io.Reader) []Reading {
	var out []Reading
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var rd Reading
		if json.Unmarshal(sc.Bytes(), &rd) != nil || rd.Schema != Schema || rd.Pool == "" || rd.Window == "" {
			continue
		}
		out = append(out, rd)
	}
	return out
}

// Load reads the history (the older file first, then the current one),
// keeping the readings observed in [from, to). They come back in the
// order they were observed. A missing history is no readings.
func Load(path string, from, to time.Time) ([]Reading, error) {
	var out []Reading
	found := false
	for _, p := range []string{path + ".1", path} {
		f, err := os.Open(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = true
		for _, r := range scan(f) {
			at, err := time.Parse(time.RFC3339, r.ObservedAt)
			if err != nil || at.Before(from) || !at.Before(to) {
				continue
			}
			out = append(out, r)
		}
		f.Close()
	}
	if !found {
		return nil, nil
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ObservedAt < out[j].ObservedAt })
	return out, nil
}
