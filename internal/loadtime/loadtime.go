// Package loadtime keeps how long models took to load on this machine,
// as AFK timed them (afk local load, bench, run). Routing reads them to
// weigh a cold load; nothing here is a guess: a model AFK never timed
// has no figure.
package loadtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// FileName is the file in AFK's local-engines state folder.
const FileName = "local-loads.json"

// keep is how many timings are kept for one engine's model.
const keep = 5

// Record is one timed load.
type Record struct {
	// Engine is the engine as routing names it: ollama, llamacpp,
	// lmstudio, vllm, sglang, ...
	Engine string `json:"engine"`
	Model  string `json:"model"`
	// Ctx is the context the model was loaded at (0: the engine's own).
	Ctx int `json:"ctx,omitempty"`
	// Seconds is from asking for the load to the model being ready.
	Seconds float64 `json:"seconds"`
	// Source is what timed it: load (afk local load), bench, or run
	// (afk local run, start to ready).
	Source string    `json:"source"`
	At     time.Time `json:"at"`
}

// Estimate is what the kept timings say about one engine's model.
type Estimate struct {
	// Seconds is the median of the latest timings.
	Seconds float64 `json:"seconds"`
	// N is how many timings it comes from.
	N  int       `json:"n"`
	At time.Time `json:"at"`
}

// Key names one engine's model.
type Key struct{ Engine, Model string }

// Path is the file in the local-engines state folder dir.
func Path(dir string) string { return filepath.Join(dir, FileName) }

// Read is every kept timing; none when the file is missing or unreadable.
func Read(dir string) []Record {
	b, err := os.ReadFile(Path(dir))
	if err != nil {
		return nil
	}
	var rs []Record
	if json.Unmarshal(b, &rs) != nil {
		return nil
	}
	return rs
}

// Add keeps r, dropping the oldest timings of that engine's model past
// the last few. A load under a second is kept too: a model already in
// the page cache loads that fast, and that is what the next load costs.
func Add(dir string, r Record) error {
	if r.Engine == "" || r.Model == "" || r.Seconds < 0 {
		return fmt.Errorf("loadtime: incomplete record")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	l, err := statefile.FileLock(dir, Path(dir))
	if err != nil {
		return err
	}
	defer l.Release()
	var rs []Record
	if b, err := os.ReadFile(Path(dir)); err == nil {
		if json.Unmarshal(b, &rs) != nil {
			rs = nil // AFK's own cache of timings: start it again
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	rs = append(rs, r)
	rs = trim(rs)
	b, _ := json.MarshalIndent(rs, "", "  ")
	return statefile.WriteJSON(Path(dir), b)
}

// Forget drops an engine's model's timings (afk local rm).
func Forget(dir, engine, model string) error {
	rs := Read(dir)
	if rs == nil {
		return nil
	}
	l, err := statefile.FileLock(dir, Path(dir))
	if err != nil {
		return err
	}
	defer l.Release()
	rs = Read(dir)
	kept := rs[:0]
	for _, x := range rs {
		if !same(x, engine, model) {
			kept = append(kept, x)
		}
	}
	b, _ := json.MarshalIndent(kept, "", "  ")
	return statefile.WriteJSON(Path(dir), b)
}

func same(x Record, engine, model string) bool {
	return x.Engine == engine && strings.EqualFold(x.Model, model)
}

func trim(rs []Record) []Record {
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].At.Before(rs[j].At) })
	count := map[Key]int{}
	for _, x := range rs {
		count[Key{x.Engine, strings.ToLower(x.Model)}]++
	}
	var out []Record
	for _, x := range rs {
		k := Key{x.Engine, strings.ToLower(x.Model)}
		if count[k] > keep {
			count[k]--
			continue
		}
		out = append(out, x)
	}
	return out
}

// Of is what the timings say about engine's model: the median of the
// latest three. False when AFK never timed it.
func Of(rs []Record, engine, model string) (Estimate, bool) {
	var xs []Record
	for _, x := range rs {
		if same(x, engine, model) {
			xs = append(xs, x)
		}
	}
	if len(xs) == 0 {
		return Estimate{}, false
	}
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].At.Before(xs[j].At) })
	if len(xs) > 3 {
		xs = xs[len(xs)-3:]
	}
	s := make([]float64, len(xs))
	for i, x := range xs {
		s[i] = x.Seconds
	}
	sort.Float64s(s)
	med := s[len(s)/2]
	if len(s)%2 == 0 {
		med = (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return Estimate{Seconds: med, N: len(xs), At: xs[len(xs)-1].At}, true
}

// All is every engine's model's estimate.
func All(rs []Record) map[Key]Estimate {
	out := map[Key]Estimate{}
	for _, x := range rs {
		k := Key{x.Engine, strings.ToLower(x.Model)}
		if _, done := out[k]; done {
			continue
		}
		if e, ok := Of(rs, x.Engine, x.Model); ok {
			out[k] = e
		}
	}
	return out
}

// Text says a load time in words: "about 8 s", "about 2 min".
func Text(seconds float64) string {
	switch {
	case seconds < 1:
		return "under a second"
	case seconds < 90:
		return fmt.Sprintf("about %.0f s", seconds)
	default:
		return fmt.Sprintf("about %.0f min", seconds/60)
	}
}

// Wake is the engine name a wake from sleep is kept under (vLLM's sleep
// mode): a wake takes seconds where a start takes minutes, so the two
// are never mixed.
func Wake(engine string) string { return engine + "+wake" }
