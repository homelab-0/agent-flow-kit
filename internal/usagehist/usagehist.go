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
	"strconv"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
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
	// Pool is the entitlement pool (anthropic-max, openai-plus, ...); Plan
	// the plan name the CLI reported with it, when it did.
	Pool string `json:"pool"`
	Plan string `json:"plan,omitempty"`
	// Window is "5h" or "weekly" ("other" for a model's limit of another
	// length).
	Window string `json:"window"`
	// Limit names the models a limit is on, when it is a limit the plan
	// puts on some of its models alone (Claude's weekly Fable limit);
	// empty for the plan's own windows. With WholePlan it is instead the
	// name the vendor gave a limit over the whole plan (a seat's monthly
	// credit cap).
	Limit     string `json:"limit,omitempty"`
	WholePlan bool   `json:"whole_plan,omitempty"`
	// UsedPct is how much of the window was used, ResetsAt when it
	// resets (RFC 3339), and ObservedAt when the CLI reported it.
	UsedPct    float64 `json:"used_pct"`
	ResetsAt   string  `json:"resets_at"`
	ObservedAt string  `json:"observed_at"`
}

// id is one observation of one window: the same id twice is the same
// reading.
func (r Reading) id() string {
	return r.Pool + "\x00" + r.Window + "\x00" + r.Limit + "\x00" + r.ResetsAt + "\x00" + r.ObservedAt + "\x00" + strconv.FormatFloat(r.UsedPct, 'f', -1, 64)
}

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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Several afk processes may read usage at once: one at a time checks
	// what is there, rolls the file over and appends. A lock that can't be
	// had soon leaves the readings out rather than holding up the probe.
	lock, err := statefile.Acquire(path+".lock", 2*time.Second, 10*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	seen, endsLine := kept(path)
	var buf bytes.Buffer
	if !endsLine {
		// A line cut short (a crash mid-write) must not swallow the next.
		buf.WriteByte('\n')
	}
	for _, r := range fresh {
		id := r.id()
		if seen[id] {
			continue
		}
		seen[id] = true
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 || (buf.Len() == 1 && !endsLine) {
		return nil
	}
	if info, err := os.Stat(path); err == nil && info.Size()+int64(buf.Len()) > MaxSize {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
		if !endsLine {
			buf.Next(1) // the new file starts clean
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

// kept is the readings in the last part of the history, by id, and
// whether the file ends with a whole line (true for no file).
func kept(path string) (map[string]bool, bool) {
	out := map[string]bool{}
	f, err := os.Open(path)
	if err != nil {
		return out, true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return out, true
	}
	n := min(info.Size(), tail)
	b := make([]byte, n)
	if _, err := f.ReadAt(b, info.Size()-n); err != nil {
		return out, true
	}
	ends := b[len(b)-1] == '\n'
	if n < info.Size() {
		// Drop the line the window starts in the middle of.
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	for _, rd := range scan(bytes.NewReader(b)) {
		out[rd.id()] = true
	}
	return out, ends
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
