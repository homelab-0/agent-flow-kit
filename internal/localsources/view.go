package localsources

import (
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// ViewSchema is the schema of View as JSON (afk local models --json).
const ViewSchema = "afk-local-models/2"

// View is what the sources that are on list for this machine: the one
// list the Models view, afk local models and the web UI show.
type View struct {
	Schema  string    `json:"schema"`
	ReadAt  time.Time `json:"read_at"`
	Sources []Source  `json:"sources"`
	// Installed is nil when that source is off, and HuggingFace too.
	Installed   *InstalledView `json:"installed,omitempty"`
	HuggingFace *HFView        `json:"huggingface,omitempty"`
	// LMStudio is nil when that source is off.
	LMStudio *LMSView `json:"lmstudio,omitempty"`
	// Catalogs are the catalogs that are on, each checked against the
	// machine; empty when none is.
	Catalogs []CatalogView `json:"catalogs"`
}

// InstalledView is the models the engines on this machine hold.
type InstalledView struct {
	Engines []InstalledEngine `json:"engines"`
}

// InstalledEngine is one installed engine and its models.
type InstalledEngine struct {
	Name    string `json:"name"`
	Display string `json:"display"`
	Running bool   `json:"running"`
	// Note says why no models are listed (not running, ...).
	Note   string           `json:"note,omitempty"`
	Models []InstalledModel `json:"models"`
}

// InstalledModel is one model an engine holds. Check is AFK's last load
// of it in words, and Speed its last afk local bench; both "" when AFK
// never ran one.
type InstalledModel struct {
	Name      string    `json:"name"`
	Status    string    `json:"status,omitempty"`
	Check     string    `json:"check,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Speed     string    `json:"speed,omitempty"`
	// LoadTime is how long it took to load here, from the loads AFK
	// timed; "" when it never timed one.
	LoadTime string `json:"load_time,omitempty"`
}

// HFView is the kept list of Hugging Face repos.
type HFView struct {
	// Sort is localstore.SortTrending or SortDownloads.
	Sort      string              `json:"sort,omitempty"`
	FetchedAt time.Time           `json:"fetched_at,omitzero"`
	Repos     []localstore.HFRepo `json:"repos"`
	// NotRead is a machine that never read the list; Stale one whose
	// list is older than a day. Error is why the last read failed.
	NotRead bool   `json:"not_read,omitempty"`
	Stale   bool   `json:"stale,omitempty"`
	Error   string `json:"error,omitempty"`
}

// LMSView is the kept list of LM Studio's picks.
type LMSView struct {
	FetchedAt time.Time  `json:"fetched_at,omitzero"`
	Models    []LMSModel `json:"models"`
	// Installed says LM Studio is on this machine, so afk local pull
	// can download a model from the list.
	Installed bool `json:"installed"`
	// MemoryBytes is what LM Studio's least-memory figure is held
	// against: the most this machine could give one model (its GPUs'
	// memory and its RAM together; unified memory counted once). 0 when
	// AFK couldn't read the machine's memory.
	MemoryBytes int64 `json:"memory_bytes,omitempty"`
	// NotRead, Stale and Error are as in HFView.
	NotRead bool   `json:"not_read,omitempty"`
	Stale   bool   `json:"stale,omitempty"`
	Error   string `json:"error,omitempty"`
}

// TooBig says LM Studio's least-memory figure for m is more than this
// machine has in all. It says nothing about a model under that: LM
// Studio's figure is for its smallest download.
func (v *LMSView) TooBig(m LMSModel) bool {
	return v != nil && v.MemoryBytes > 0 && m.MinMemory > v.MemoryBytes
}

// CatalogView is one catalog checked against the machine.
type CatalogView struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	// Report is nil for a catalog that isn't downloaded yet
	// (NotDownloaded) or couldn't be read (Error).
	Report        *localmodels.Report `json:"report,omitempty"`
	NotDownloaded bool                `json:"not_downloaded,omitempty"`
	Error         string              `json:"error,omitempty"`
}

// Fits counts the recipes listed across the catalogs.
func (v *View) Fits() int {
	n := 0
	if v == nil {
		return 0
	}
	for _, c := range v.Catalogs {
		if c.Report == nil {
			continue
		}
		for _, g := range c.Report.Groups {
			n += len(g.Fits)
		}
	}
	return n
}

// Off are the sources that are off, for a hint of what else there is;
// one that goes with a program this machine lacks isn't hinted at.
func (v *View) Off() []Source {
	var out []Source
	if v == nil {
		return nil
	}
	for _, s := range v.Sources {
		if !s.On && !s.Absent {
			out = append(out, s)
		}
	}
	return out
}
