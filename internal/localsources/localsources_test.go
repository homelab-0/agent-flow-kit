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
	"runtime"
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
	if lms := find(t, list, LMStudio); lms.On || !lms.Absent || !strings.Contains(lms.Why, "isn't installed") {
		t.Errorf("LM Studio's picks without LM Studio: %+v", lms)
	}
	if len(list) != 4 || !find(t, list, HuggingFace).On || !find(t, list, Installed).On || find(t, list, Registry).On {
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
	if len(list) != 6 || list[4].ID != "a-url" || list[5].ID != "b-file" {
		t.Fatalf("catalogs of one's own come last, by id: %+v", list)
	}
	u, f := list[4], list[5]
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

func TestLMStudioSource(t *testing.T) {
	cache, home := t.TempDir(), t.TempDir()
	if LMStudioInstalled(home) || LMStudioInstalled("") {
		t.Fatal("LM Studio found in an empty home")
	}
	// A setting wins either way.
	if s := find(t, List(config.LocalSources{LMStudio: "on"}, cache, home), LMStudio); !s.On || s.Absent || s.Why != "" {
		t.Errorf("on without LM Studio: %+v", s)
	}
	lms := "lms"
	if runtime.GOOS == "windows" {
		lms = "lms.exe"
	}
	// Its folder is where the pointer file says.
	other := filepath.Join(t.TempDir(), "lmhome")
	if err := os.MkdirAll(filepath.Join(other, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "bin", lms), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".lmstudio-home-pointer"), []byte(other+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !LMStudioInstalled(home) {
		t.Fatal("LM Studio not found through its pointer file")
	}
	if s := find(t, List(config.LocalSources{}, cache, home), LMStudio); !s.On || s.Absent || !strings.Contains(s.Why, "is installed") || s.Kind != KindPicks {
		t.Errorf("with LM Studio: %+v", s)
	}
	if s := find(t, List(config.LocalSources{LMStudio: "off"}, cache, home), LMStudio); s.On || s.Absent {
		t.Errorf("off with LM Studio: %+v", s)
	}
}

func TestLMSListFetchAndLoad(t *testing.T) {
	cache := t.TempDir()
	if _, err := LoadLMSList(cache); !errors.Is(err, ErrNotDownloaded) {
		t.Fatalf("no list: %v", err)
	}
	body := `[{"owner":"qwen","name":"qwen3-8b","description":"ok","downloads":12,"likeCount":3,"metadata":{"compatibilityTypes":["gguf","mlx","exe"],"paramsStrings":["8B"],"minMemoryUsageBytes":4294967296,"trainedForToolUse":true,"vision":true,"contextLengths":[4096,"x",32768]}},
	 {"owner":"qwen","name":"QWEN3-8B","metadata":{}},
	 {"owner":"a/b","name":"c","metadata":{}},
	 {"owner":"x","name":"..","metadata":{}},
	 {"owner":"emb","name":"embed-1","metadata":{"type":"embedding"}},
	 {"owner":"priv","name":"secret","isPrivate":true,"metadata":{"type":"llm"}},
	 {"owner":"neg","name":"m","updatedAt":1796582973433,"downloads":-4,"metadata":{"minMemoryUsageBytes":1.5,"vision":"mixed","reasoning":"yes"}}]`
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/list":
			w.Write([]byte(body))
		case "/wrapped":
			w.Write([]byte(`{"models":` + body + `}`))
		case "/empty":
			w.Write([]byte(`[]`))
		case "/html":
			w.Write([]byte(`<html>`))
		case "/big":
			w.Write([]byte(`["` + strings.Repeat("a", lmsBodyMax) + `"]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, bad := range []string{"/empty", "/html", "/big", "/none"} {
		if _, err := FetchLMSList(context.Background(), srv.Client(), srv.URL+bad, cache, now); err == nil {
			t.Errorf("%s was kept", bad)
		}
	}
	if _, err := LoadLMSList(cache); !errors.Is(err, ErrNotDownloaded) {
		t.Fatalf("a bad answer left a list: %v", err)
	}
	for _, path := range []string{"/list", "/wrapped"} {
		l, err := FetchLMSList(context.Background(), srv.Client(), srv.URL+path, cache, now)
		if err != nil || len(l.Models) != 2 {
			t.Fatalf("%s: %v %+v", path, err, l)
		}
		m := l.Models[0]
		if m.Key != "qwen/qwen3-8b" || m.Downloads != 12 || m.Likes != 3 || strings.Join(m.Formats, ",") != "gguf,mlx" || m.MinMemory != 4<<30 || !m.ToolUse || m.Vision != "yes" || m.MaxContext != 32768 {
			t.Errorf("%s: %+v", path, m)
		}
		if n := l.Models[1]; n.Key != "neg/m" || n.Updated.Format("2006-01-02") != "2026-12-06" || n.Downloads != 0 || n.MinMemory != 0 || n.Vision != "some" || n.Reasoning {
			t.Errorf("%s: %+v", path, n)
		}
	}
	l, err := LoadLMSList(cache)
	if err != nil || len(l.Models) != 2 || l.Stale(now.Add(time.Hour)) || !l.Stale(now.Add(25*time.Hour)) || !l.Stale(now.Add(-2*time.Hour)) {
		t.Fatalf("kept list: %v %+v", err, l)
	}
	// A kept file someone else wrote is cleaned like the network's answer.
	doc := `{"schema":"afk-lmstudio-list/1","fetched_at":"2026-12-08T12:00:00Z","models":[{"key":"a/b","description":"x\u001b]0;t\u0007y","vision":"<b>","min_memory_bytes":-1},{"key":"../../etc"},{"key":"-rf/x"}]}`
	if err := os.WriteFile(LMSListPath(cache), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err = LoadLMSList(cache)
	if err != nil || len(l.Models) != 1 || l.Models[0].Description != "x]0;ty" || l.Models[0].Vision != "" || l.Models[0].MinMemory != 0 {
		t.Fatalf("cleaned list: %v %+v", err, l)
	}
	if err := os.WriteFile(LMSListPath(cache), []byte(`{"schema":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLMSList(cache); !errors.Is(err, ErrNotDownloaded) {
		t.Errorf("another schema's file: %v", err)
	}
}
