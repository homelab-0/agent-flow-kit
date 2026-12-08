package localsources

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

func find(t *testing.T, list []Source, id string) Source {
	t.Helper()
	s, ok := Find(list, id)
	if !ok {
		t.Fatalf("no source %s in %+v", id, list)
	}
	return s
}

func TestListDefaultsAndSettings(t *testing.T) {
	cache, home := t.TempDir(), t.TempDir()
	list := List(config.LocalSources{}, cache, home)
	if len(list) != 3 || !find(t, list, HuggingFace).On || !find(t, list, Installed).On || find(t, list, Registry).On {
		t.Fatalf("defaults: %+v", list)
	}
	// A catalog kept from before turns the registry on, and says why.
	if err := os.WriteFile(localmodels.CachePath(cache), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := find(t, List(config.LocalSources{}, cache, home), Registry)
	if !reg.On || !strings.Contains(reg.Why, "downloaded here before") || reg.FetchedAt.IsZero() {
		t.Errorf("kept catalog: %+v", reg)
	}
	// The setting wins either way.
	if find(t, List(config.LocalSources{Registry: "off"}, cache, home), Registry).On {
		t.Error("registry = off with a kept catalog is still on")
	}
	if r := find(t, List(config.LocalSources{Registry: "on"}, t.TempDir(), home), Registry); !r.On || r.Why != "" {
		t.Errorf("registry = on: %+v", r)
	}
	no := false
	list = List(config.LocalSources{HuggingFace: "off", Installed: "off", Catalogs: map[string]config.LocalCatalog{
		"b-file": {File: "~/cat.json", Enabled: &no},
		"a-url":  {URL: "https://example.test/c.json", Name: "Team"},
	}}, cache, home)
	if find(t, list, HuggingFace).On || find(t, list, Installed).On {
		t.Error("off settings ignored")
	}
	if len(list) != 5 || list[3].ID != "a-url" || list[4].ID != "b-file" {
		t.Fatalf("catalogs of one's own come last, by id: %+v", list)
	}
	u, f := list[3], list[4]
	if !u.On || u.Name != "Team" || u.Builtin || !u.IsCatalog() || u.Cache != filepath.Join(cache, "local-catalog-a-url.json") || u.Setting != "local.sources.catalogs.a-url.enabled" {
		t.Errorf("url catalog: %+v", u)
	}
	if f.On || f.File != filepath.Join(home, "cat.json") || f.Cache != "" || f.Name != "b-file" {
		t.Errorf("file catalog: %+v", f)
	}
}

func TestLoadCatalog(t *testing.T) {
	cache := t.TempDir()
	reg := find(t, List(config.LocalSources{Registry: "on"}, cache, ""), Registry)
	if _, _, err := LoadCatalog(reg); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("no copy yet: %v", err)
	}
	file := Source{ID: "mine", Kind: KindCatalog, File: filepath.Join(cache, "none.json")}
	if _, _, err := LoadCatalog(file); err == nil || errors.Is(err, ErrNotDownloaded) || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("a missing file is an error of its own: %v", err)
	}
	if _, _, err := LoadCatalog(find(t, List(config.LocalSources{}, cache, ""), HuggingFace)); err == nil {
		t.Error("Hugging Face isn't a catalog")
	}
}

func TestHFList(t *testing.T) {
	sorts := []string{}
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := r.URL.Query().Get("sort")
		sorts = append(sorts, s)
		if refuse && s == "trendingScore" {
			http.Error(w, `{"error":"bad sort"}`, http.StatusBadRequest)
			return
		}
		w.Write([]byte(`[{"id":"o/a-GGUF","downloads":10,"likes":2},{"id":"../x"}]`))
	}))
	defer srv.Close()
	old := localstore.HFBase
	localstore.HFBase = srv.URL
	defer func() { localstore.HFBase = old }()
	cache := t.TempDir()
	if _, err := LoadHFList(cache); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("no list yet: %v", err)
	}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	l, err := FetchHFList(context.Background(), srv.Client(), cache, "", now)
	if err != nil || l.Sort != localstore.SortTrending || len(l.Repos) != 1 || l.Repos[0].ID != "o/a-GGUF" {
		t.Fatalf("fetch: %v %+v", err, l)
	}
	got, err := LoadHFList(cache)
	if err != nil || len(got.Repos) != 1 || !got.FetchedAt.Equal(now) || got.Stale(now.Add(23*time.Hour)) || !got.Stale(now.Add(25*time.Hour)) {
		t.Errorf("kept list: %v %+v", err, got)
	}
	// A Hugging Face that doesn't take the trending order gives the most
	// downloaded, and the list says so.
	refuse, sorts = true, nil
	l, err = FetchHFList(context.Background(), srv.Client(), cache, "", now)
	if err != nil || l.Sort != localstore.SortDownloads || strings.Join(sorts, ",") != "trendingScore,downloads" {
		t.Errorf("fallback: %v %+v %v", err, l, sorts)
	}
	// A kept file that isn't AFK's, or names that aren't repos, never
	// reach the screen.
	os.WriteFile(HFListPath(cache), []byte(`{"schema":"afk-hf-list/1","repos":[{"id":"ok/repo"},{"id":"\u001b[31mx"}]}`), 0o600)
	if got, err := LoadHFList(cache); err != nil || len(got.Repos) != 1 || got.Repos[0].ID != "ok/repo" {
		t.Errorf("unsafe names: %v %+v", err, got)
	}
	os.WriteFile(HFListPath(cache), []byte(`not json`), 0o600)
	if _, err := LoadHFList(cache); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("an unreadable file: %v", err)
	}
}

// A catalog of your own whose address changed isn't read from the copy
// downloaded from the old one.
func TestLoadCatalogOtherAddress(t *testing.T) {
	doc := map[string]any{"schema": "local-ai-registry/catalog/4", "models": map[string]any{}, "builds": map[string]any{}, "cards": map[string]any{}, "recipes": map[string]any{}}
	text, _ := json.Marshal(doc)
	sum := sha256.Sum256(text)
	doc["sha256"] = hex.EncodeToString(sum[:])
	body, _ := json.Marshal(doc)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(append(body, '\n')) }))
	defer srv.Close()
	s := Source{ID: "mine", Kind: KindCatalog, On: true, Cache: filepath.Join(t.TempDir(), "mine.json"), URLs: []string{srv.URL + "/c.json"}}
	if _, _, err := FetchCatalog(context.Background(), srv.Client(), s, time.Now()); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, m, err := LoadCatalog(s); err != nil || m.URL != s.URLs[0] {
		t.Fatalf("the kept copy: %v, from %q", err, m.URL)
	}
	s.URLs = []string{srv.URL + "/other.json"}
	if _, _, err := LoadCatalog(s); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("a copy from another address: %v", err)
	}
	s.Builtin = true
	if _, _, err := LoadCatalog(s); err != nil {
		t.Errorf("a built-in source keeps its copy: %v", err)
	}
	// A copy with no note of where it came from is not known to be this
	// catalog's either.
	s.Builtin, s.URLs = false, []string{srv.URL + "/c.json"}
	metas, _ := filepath.Glob(s.Cache + "*")
	for _, m := range metas {
		if m != s.Cache {
			_ = os.Remove(m)
		}
	}
	if len(metas) < 2 {
		t.Fatalf("no note beside the copy: %v", metas)
	}
	if _, _, err := LoadCatalog(s); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("a copy with no note of its address: %v", err)
	}
}
