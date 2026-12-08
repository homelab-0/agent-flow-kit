// Package localsources is where AFK's lists of local models come from:
// Hugging Face, the models the installed engines already hold, LM
// Studio's picks, the Local AI registry's catalog of tested recipes, and catalogs of your
// own in the registry's format. Each is a source the user turns on or
// off ([local.sources]); nothing is downloaded from one that is off.
package localsources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// The built-in sources' ids.
const (
	HuggingFace = "huggingface"
	Installed   = "installed"
	Registry    = "registry"
)

// What a source lists.
const (
	// KindRepos is model repos to pick from, each checked when opened.
	KindRepos = "repos"
	// KindInstalled is the models already on this machine.
	KindInstalled = "installed"
	// KindCatalog is recipes: a model, an engine and its settings as run
	// on one GPU card.
	KindCatalog = "catalog"
)

// Source is one place a list of models comes from.
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	On   bool   `json:"on"`
	// Why says what decided On when no setting did.
	Why string `json:"why,omitempty"`
	// Absent is a source that goes with a program this machine doesn't
	// have (LM Studio's picks without LM Studio): off unless turned on,
	// and left out of hints about what else there is.
	Absent bool   `json:"absent,omitempty"`
	About  string `json:"about"`
	// Builtin is a source AFK knows by itself; the others are catalogs
	// config.toml names.
	Builtin bool `json:"builtin"`
	// Setting is the config.toml key that turns it on or off, and
	// SetOn/SetOff the values to write there.
	Setting string `json:"setting"`
	SetOn   string `json:"-"`
	SetOff  string `json:"-"`
	// URLs are where a catalog is downloaded from, the first that
	// answers; File a catalog read from this machine instead.
	URLs []string `json:"urls,omitempty"`
	File string   `json:"file,omitempty"`
	// Cache is where AFK keeps what it downloaded from the source, and
	// FetchedAt when ("" and zero: nothing downloaded).
	Cache     string    `json:"cache,omitempty"`
	FetchedAt time.Time `json:"fetched_at,omitzero"`
}

// IsCatalog reports whether the source lists recipes.
func (s Source) IsCatalog() bool { return s.Kind == KindCatalog }

// List is every source, built-in ones first, with whether each is on.
// cacheDir is where AFK keeps its downloads (statedir.CacheDir) and home
// the user's home folder, for a catalog file under ~.
func List(cfg config.LocalSources, cacheDir, home string) []Source {
	out := []Source{
		{
			ID: HuggingFace, Name: "Hugging Face", Kind: KindRepos, Builtin: true,
			On:      cfg.HuggingFace != "off",
			About:   "GGUF model repos on huggingface.co: what is trending, and what you search for. AFK reads a model's header and checks it against this machine itself; nothing about the machine is sent.",
			Setting: "local.sources.huggingface", SetOn: "on", SetOff: "off",
			URLs:  []string{localstore.HFBase},
			Cache: HFListPath(cacheDir),
		},
		{
			ID: Installed, Name: "On this machine", Kind: KindInstalled, Builtin: true,
			On:      cfg.Installed != "off",
			About:   "The models your installed engines (Ollama, llama.cpp, LM Studio and others) already hold.",
			Setting: "local.sources.installed", SetOn: "on", SetOff: "off",
		},
	}
	lms := Source{
		ID: LMStudio, Name: "LM Studio's picks", Kind: KindPicks, Builtin: true,
		About:   "The models LM Studio's staff picked, as its own app lists them, to download with LM Studio. The figures are LM Studio's; the list isn't a documented one, so it can change. Only the request goes to lmstudio.ai.",
		Setting: "local.sources.lmstudio", SetOn: "on", SetOff: "off",
		URLs:  []string{LMStudioPicksURL},
		Cache: LMSListPath(cacheDir),
	}
	switch cfg.LMStudio {
	case "on":
		lms.On = true
	case "off":
	default:
		// Unset, the list follows LM Studio: there once it is installed.
		if LMStudioInstalled(home) {
			lms.On = true
			lms.Why = "on because LM Studio is installed here; " + lms.Setting + " = off turns it off"
		} else {
			lms.Absent = true
			lms.Why = "off because LM Studio isn't installed here; " + lms.Setting + " = on lists its picks anyway"
		}
	}
	out = append(out, lms)
	reg := Source{
		ID: Registry, Name: "Local AI registry", Kind: KindCatalog, Builtin: true,
		About:   "Recipes tested on real GPU cards, with pinned images and launch settings: another project's catalog (MIT, by Sybil Solutions).",
		Setting: "local.sources.registry", SetOn: "on", SetOff: "off",
		URLs:  append([]string{}, localmodels.Sources...),
		Cache: localmodels.CachePath(cacheDir),
	}
	switch cfg.Registry {
	case "on":
		reg.On = true
	case "off":
	default:
		// A machine that used the catalog before sources could be chosen
		// keeps it; a new one starts without it.
		if _, err := os.Stat(reg.Cache); err == nil {
			reg.On = true
			reg.Why = "on because its catalog was downloaded here before; " + reg.Setting + " = off turns it off"
		}
	}
	out = append(out, reg)
	ids := make([]string, 0, len(cfg.Catalogs))
	for id := range cfg.Catalogs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := cfg.Catalogs[id]
		s := Source{
			ID: id, Name: c.Name, Kind: KindCatalog,
			On:      c.Enabled == nil || *c.Enabled,
			Setting: "local.sources.catalogs." + id + ".enabled", SetOn: "true", SetOff: "false",
		}
		if s.Name == "" {
			s.Name = id
		}
		switch {
		case c.File != "":
			s.File = c.File
			if rest, ok := strings.CutPrefix(c.File, "~/"); ok && home != "" {
				s.File = filepath.Join(home, rest)
			}
			s.About = "Your own catalog of recipes, read from " + s.File + "."
		default:
			s.URLs = []string{c.URL}
			s.Cache = filepath.Join(cacheDir, "local-catalog-"+id+".json")
			s.About = "Your own catalog of recipes, from " + c.URL + "."
		}
		out = append(out, s)
	}
	for i := range out {
		if out[i].Cache == "" {
			continue
		}
		if fi, err := os.Stat(out[i].Cache); err == nil {
			out[i].FetchedAt = fi.ModTime().UTC()
		}
	}
	return out
}

// Find is the source with id among list.
func Find(list []Source, id string) (Source, bool) {
	for _, s := range list {
		if s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}

// ErrNotDownloaded is a catalog that is on but was never downloaded.
var ErrNotDownloaded = errors.New("not downloaded yet")

// LoadCatalog reads a catalog source's recipes as kept on this machine:
// its file, or the copy AFK downloaded (ErrNotDownloaded when none).
func LoadCatalog(s Source) (*localmodels.Catalog, localmodels.Meta, error) {
	if !s.IsCatalog() {
		return nil, localmodels.Meta{}, fmt.Errorf("%s isn't a catalog", s.ID)
	}
	path := s.Cache
	if s.File != "" {
		path = s.File
	}
	c, meta, err := localmodels.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		if s.File != "" {
			return nil, localmodels.Meta{}, fmt.Errorf("%s: no such file", s.File)
		}
		return nil, localmodels.Meta{}, ErrNotDownloaded
	}
	if err == nil && s.File != "" && meta.URL == "" {
		meta.URL = s.File
	}
	// A copy of your own catalog downloaded from an address it no longer
	// has is another catalog's, and so may be one whose address AFK has
	// no note of: it isn't read, and the next fetch replaces it. (A
	// built-in source's addresses aren't yours to change.)
	if err == nil && !s.Builtin && s.File == "" && len(s.URLs) > 0 && !slices.Contains(s.URLs, meta.URL) {
		return nil, localmodels.Meta{}, ErrNotDownloaded
	}
	return c, meta, err
}

// FetchCatalog downloads a catalog source again and keeps it; a catalog
// in a file is just read again. One that fails its checks never replaces
// the copy kept.
func FetchCatalog(ctx context.Context, client *http.Client, s Source, now time.Time) (*localmodels.Catalog, localmodels.Meta, error) {
	if !s.IsCatalog() {
		return nil, localmodels.Meta{}, fmt.Errorf("%s isn't a catalog", s.ID)
	}
	if s.File != "" {
		return LoadCatalog(s)
	}
	return localmodels.Fetch(ctx, client, s.URLs, s.Cache, now)
}

// HFList is the list of Hugging Face repos AFK keeps: what was trending
// (or most downloaded) when it was read.
type HFList struct {
	Schema    string              `json:"schema"`
	Sort      string              `json:"sort"`
	FetchedAt time.Time           `json:"fetched_at"`
	Repos     []localstore.HFRepo `json:"repos"`
}

const (
	hfListSchema = "afk-hf-list/1"
	// HFListAge is how long a kept list is shown before AFK reads
	// Hugging Face again.
	HFListAge = 24 * time.Hour
	// HFListSize is how many repos the list holds.
	HFListSize = 30
)

// HFListPath is where the list is kept.
func HFListPath(cacheDir string) string { return filepath.Join(cacheDir, "hf-gguf-list.json") }

// Stale reports whether the list is old enough to read again.
func (l HFList) Stale(now time.Time) bool {
	return l.FetchedAt.IsZero() || now.Sub(l.FetchedAt) > HFListAge || l.FetchedAt.After(now.Add(time.Hour))
}

// LoadHFList reads the kept list; ErrNotDownloaded when there is none.
func LoadHFList(cacheDir string) (HFList, error) {
	b, err := os.ReadFile(HFListPath(cacheDir))
	if errors.Is(err, os.ErrNotExist) {
		return HFList{}, ErrNotDownloaded
	}
	if err != nil {
		return HFList{}, err
	}
	var l HFList
	if err := json.Unmarshal(b, &l); err != nil || l.Schema != hfListSchema {
		// A file AFK can't read is as good as none: the next read
		// replaces it.
		return HFList{}, ErrNotDownloaded
	}
	keep := l.Repos[:0]
	for _, r := range l.Repos {
		// The file sits in a cache anyone with the account can write:
		// only names that are repos reach a terminal.
		if localstore.ValidRepo(r.ID) {
			keep = append(keep, r)
		}
	}
	l.Repos = keep
	return l, nil
}

// FetchHFList reads Hugging Face's list of GGUF repos and keeps it.
func FetchHFList(ctx context.Context, client *http.Client, cacheDir, token string, now time.Time) (HFList, error) {
	rs, sorted, err := localstore.ListGGUF(ctx, client, HFListSize, token)
	if err != nil {
		return HFList{}, err
	}
	if len(rs) == 0 {
		// Not kept: an empty answer would hide the list for a day.
		return HFList{}, errors.New("Hugging Face listed no GGUF repos")
	}
	l := HFList{Schema: hfListSchema, Sort: sorted, FetchedAt: now.UTC(), Repos: rs}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return HFList{}, err
	}
	if err := statefile.WriteJSON(HFListPath(cacheDir), b); err != nil {
		return HFList{}, err
	}
	return l, nil
}
