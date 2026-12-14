// Package modelprice keeps provider-specific price evidence separate from
// model quality. A score may be shared across providers, a price cannot.
package modelprice

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const (
	Free    = "free"
	Metered = "metered"
	Unknown = "unknown"
	MaxAge  = 24 * time.Hour
)

type Snapshot struct {
	Checked time.Time         `json:"checked"`
	Models  map[string]string `json:"models"`
}

// Parse only consumes the exact OpenCode provider. A missing amount isn't
// a zero. Reject unfamiliar pricing structures, including tiered rates.
func Parse(data []byte, now time.Time) Snapshot {
	s := Snapshot{Checked: now.UTC(), Models: map[string]string{}}
	var providers map[string]json.RawMessage
	if json.Unmarshal(data, &providers) != nil {
		return s
	}
	var provider struct {
		ID     string                     `json:"id"`
		Models map[string]json.RawMessage `json:"models"`
	}
	if json.Unmarshal(providers["opencode"], &provider) != nil || provider.ID != "opencode" {
		return s
	}
	for key, raw := range provider.Models {
		var row struct {
			ID     string                     `json:"id"`
			Status string                     `json:"status"`
			Tools  *bool                      `json:"tool_call"`
			Cost   map[string]json.RawMessage `json:"cost"`
		}
		if json.Unmarshal(raw, &row) != nil || row.ID != key || row.Status == "deprecated" || (row.Tools != nil && !*row.Tools) || key == "" || strings.ContainsAny(key, "/\\ \t\r\n") {
			continue
		}
		s.Models["opencode/"+key] = classify(row.Cost)
	}
	return s
}

func classify(cost map[string]json.RawMessage) string {
	if cost["input"] == nil || cost["output"] == nil {
		return Unknown
	}
	status := Free
	for name, val := range cost {
		switch name {
		case "input", "output", "cache_read", "cache_write", "reasoning":
		default:
			return Unknown
		}
		var n *float64
		if json.Unmarshal(val, &n) != nil || n == nil || *n < 0 {
			return Unknown
		}
		if *n > 0 {
			status = Metered
		} else if significand, _, _ := strings.Cut(strings.ToLower(string(val)), "e"); strings.ContainsAny(significand, "123456789") {
			// A tiny nonzero JSON number can round to zero as a float.
			return Unknown
		}
	}
	return status
}

// Keep prices independent of the leaderboard carry window. A price change
// must reach routing even when every scoring source is down.
func (s Snapshot) Save(catalog string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return statefile.WriteJSON(catalog+".prices", b)
}

func Load(home string, getenv func(string) string) Snapshot {
	var s Snapshot
	if home != "" {
		path := filepath.Join(statedir.CacheDir(home, getenv), "benchmarks.json.prices")
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &s) == nil {
			return s
		}
	}
	return Snapshot{}
}

func (s Snapshot) Fresh(now time.Time) bool {
	return s.Models != nil && !s.Checked.IsZero() && !now.Before(s.Checked) && now.Sub(s.Checked) < MaxAge
}

func (s Snapshot) Cost(id string, now time.Time) string {
	if !strings.HasPrefix(id, "opencode/") || !s.Fresh(now) {
		return Unknown
	}
	switch s.Models[id] {
	case Free, Metered:
		return s.Models[id]
	}
	return Unknown
}
