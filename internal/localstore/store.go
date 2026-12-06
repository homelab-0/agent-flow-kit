package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// WeightSet is one Hugging Face repo at a pinned revision that a recipe
// runs from. Files names the files it needs; none means the whole repo.
type WeightSet struct {
	Repo     string   `json:"repo"`
	Revision string   `json:"revision"`
	Files    []string `json:"files,omitempty"`
	// At and Layout are where the recipe's launch expects them; AFK
	// keeps its own layout and only passes them on.
	At     string `json:"at,omitempty"`
	Layout string `json:"layout,omitempty"`
}

// ParseWeights reads a recipe's launch.weights: a list of sets or one
// set, whose files are a list or a comma-separated string.
func ParseWeights(raw json.RawMessage) ([]WeightSet, error) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	type rawSet struct {
		Repo     string          `json:"repo"`
		Revision string          `json:"revision"`
		Files    json.RawMessage `json:"files"`
		At       string          `json:"at"`
		Layout   string          `json:"layout"`
	}
	var sets []rawSet
	if raw[0] == '{' {
		var one rawSet
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		sets = []rawSet{one}
	} else if err := json.Unmarshal(raw, &sets); err != nil {
		return nil, err
	}
	var out []WeightSet
	for _, r := range sets {
		w := WeightSet{Repo: r.Repo, Revision: r.Revision, At: r.At, Layout: r.Layout}
		if f := strings.TrimSpace(string(r.Files)); f != "" && f != "null" {
			var list []string
			var one string
			switch {
			case json.Unmarshal(r.Files, &list) == nil:
			case json.Unmarshal(r.Files, &one) == nil:
				for _, s := range strings.Split(one, ",") {
					if s = strings.TrimSpace(s); s != "" {
						list = append(list, s)
					}
				}
			default:
				return nil, fmt.Errorf("weights for %s: unreadable files %s", r.Repo, f)
			}
			w.Files = list
		}
		if !validRepo(w.Repo) || !validRevision(w.Revision) {
			return nil, fmt.Errorf("weights name %q at %q, which AFK can't download", w.Repo, w.Revision)
		}
		for _, f := range w.Files {
			if !safeRel(f) {
				return nil, fmt.Errorf("weights for %s name a file %q outside the repo", w.Repo, f)
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// Entry is one repo snapshot AFK pulled into the cache.
type Entry struct {
	Repo      string    `json:"repo"`
	Revision  string    `json:"revision"`
	Files     []HFFile  `json:"files"`
	Bytes     int64     `json:"bytes"`
	FetchedAt time.Time `json:"fetched_at"`
	// For names the recipes this was pulled for.
	For []string `json:"for,omitempty"`
	// Dir is the snapshot folder the files are in.
	Dir string `json:"dir"`
}

// Store is a Hugging Face hub cache (models--owner--name/blobs,
// snapshots/<revision>), the layout llama.cpp, vLLM, SGLang and the
// Hugging Face tools all read, so a model AFK pulls is one they find.
// Index is AFK's own record of what it pulled there, kept outside the
// cache: AFK removes only what it pulled.
type Store struct {
	Dir   string
	Index string
}

// HubDir is the hub cache the Hugging Face tools use here, in their
// order: HF_HUB_CACHE (or HUGGINGFACE_HUB_CACHE), HF_HOME/hub,
// XDG_CACHE_HOME/huggingface/hub, ~/.cache/huggingface/hub. llama.cpp
// reads LLAMA_CACHE first; AFK does too, so both find the same files.
func HubDir(home string, getenv func(string) string) string {
	for _, k := range []string{"LLAMA_CACHE", "HF_HUB_CACHE", "HUGGINGFACE_HUB_CACHE"} {
		if v := getenv(k); v != "" && filepath.IsAbs(v) {
			return v
		}
	}
	if v := getenv("HF_HOME"); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, "hub")
	}
	if v := getenv("XDG_CACHE_HOME"); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, "huggingface", "hub")
	}
	return filepath.Join(home, ".cache", "huggingface", "hub")
}

func (s Store) repoDir(repo string) string {
	return filepath.Join(s.Dir, "models--"+strings.ReplaceAll(repo, "/", "--"))
}

// SnapshotDir is where repo@rev's files are.
func (s Store) SnapshotDir(repo, rev string) string {
	return filepath.Join(s.repoDir(repo), "snapshots", rev)
}

// List reads AFK's record of what it pulled.
func (s Store) List() ([]Entry, error) {
	b, err := os.ReadFile(s.Index)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var es []Entry
	if err := json.Unmarshal(b, &es); err != nil {
		return nil, fmt.Errorf("%s: %v", s.Index, err)
	}
	return es, nil
}

func (s Store) save(es []Entry) error {
	sort.Slice(es, func(i, j int) bool { return es[i].Repo+es[i].Revision < es[j].Repo+es[j].Revision })
	b, err := json.MarshalIndent(es, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Index), 0o755); err != nil {
		return err
	}
	return statefile.WriteJSON(s.Index, b)
}

// Plan is what a pull will download.
type Plan struct {
	Set   WeightSet
	Files []HFFile
	// Have is the bytes already in place (whole files or parts).
	Have  int64
	Total int64
	Dir   string
}

// Need is the bytes still to download.
func (p Plan) Need() int64 { return p.Total - p.Have }

// blobPath is where a file's bytes go: blobs/<sha256> for a file kept
// in LFS, as the hub does; a file without one is written straight into
// the snapshot.
func (s Store) blobPath(repo, rev string, f HFFile) string {
	if f.SHA256 != "" {
		return filepath.Join(s.repoDir(repo), "blobs", f.SHA256)
	}
	return filepath.Join(s.SnapshotDir(repo, rev), filepath.FromSlash(f.Path))
}

// PlanPull lists what pulling set needs, from the repo's tree at the
// pinned revision.
func (s Store) PlanPull(ctx context.Context, c *http.Client, set WeightSet, token string) (Plan, error) {
	tree, err := Tree(ctx, c, set.Repo, set.Revision, token)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Set: set, Dir: s.SnapshotDir(set.Repo, set.Revision)}
	byPath := map[string]HFFile{}
	for _, f := range tree {
		byPath[f.Path] = f
	}
	if len(set.Files) == 0 {
		p.Files = tree
	} else {
		for _, want := range set.Files {
			f, ok := byPath[want]
			if !ok {
				return Plan{}, fmt.Errorf("%s@%s has no file %s", set.Repo, set.Revision, want)
			}
			p.Files = append(p.Files, f)
		}
	}
	for _, f := range p.Files {
		p.Total += f.Size
		dest := s.blobPath(set.Repo, set.Revision, f)
		if st, err := os.Stat(dest); err == nil && st.Size() == f.Size {
			p.Have += f.Size
		} else if st, err := os.Stat(dest + ".part"); err == nil && st.Size() <= f.Size {
			p.Have += st.Size()
		}
	}
	return p, nil
}

// Pull downloads what p lists, links each file into its snapshot and
// records it. A blob already in place at its size is kept: the hub
// names blobs by their sha256, and AFK checked its own when it wrote
// them.
func (s Store) Pull(ctx context.Context, c *http.Client, p Plan, token, forKey string, now time.Time, progress Progress) (Entry, error) {
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return Entry{}, err
	}
	// The lock is touched as bytes arrive, so a pull that died leaves a
	// lock that goes stale in minutes.
	lock, err := statefile.Acquire(filepath.Join(s.repoDir(p.Set.Repo), ".afk-pull.lock"), 5*time.Second, 10*time.Minute)
	if err != nil {
		return Entry{}, fmt.Errorf("another pull of %s is running: %v", p.Set.Repo, err)
	}
	defer lock.Release()
	inner := progress
	progress = func(file string, done, total int64) {
		lock.Touch()
		if inner != nil {
			inner(file, done, total)
		}
	}
	for _, f := range p.Files {
		blob := s.blobPath(p.Set.Repo, p.Set.Revision, f)
		if st, err := os.Stat(blob); !(err == nil && st.Size() == f.Size) {
			if err := Download(ctx, c, p.Set.Repo, p.Set.Revision, token, f, blob, progress); err != nil {
				return Entry{}, err
			}
		}
		if f.SHA256 != "" {
			if err := linkInto(blob, filepath.Join(p.Dir, filepath.FromSlash(f.Path))); err != nil {
				return Entry{}, err
			}
		}
	}
	es, err := s.List()
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Repo: p.Set.Repo, Revision: p.Set.Revision, Files: p.Files, FetchedAt: now.UTC(), Dir: p.Dir}
	kept := es[:0]
	for _, old := range es {
		if old.Repo == e.Repo && old.Revision == e.Revision {
			e.For = old.For
			e.Files = mergeFiles(old.Files, e.Files)
			continue
		}
		kept = append(kept, old)
	}
	if forKey != "" && !contains(e.For, forKey) {
		e.For = append(e.For, forKey)
	}
	for _, f := range e.Files {
		e.Bytes += f.Size
	}
	if err := s.save(append(kept, e)); err != nil {
		return Entry{}, err
	}
	return e, nil
}

// linkInto puts blob at dest as the hub does: a relative symbolic link,
// or, where links can't be made (Windows without the right), a copy.
func linkInto(blob, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if t, err := os.Readlink(dest); err == nil {
		if filepath.Clean(filepath.Join(filepath.Dir(dest), t)) == filepath.Clean(blob) {
			return nil
		}
		_ = os.Remove(dest)
	} else if st, err := os.Stat(dest); err == nil {
		if bst, berr := os.Stat(blob); berr == nil && st.Size() == bst.Size() {
			return nil
		}
		_ = os.Remove(dest)
	}
	rel, err := filepath.Rel(filepath.Dir(dest), blob)
	if err != nil {
		return err
	}
	if err := os.Symlink(rel, dest); err == nil {
		return nil
	}
	return copyFile(blob, dest)
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest + ".part")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(dest+".part", dest)
}

func mergeFiles(a, b []HFFile) []HFFile {
	seen := map[string]bool{}
	var out []HFFile
	for _, f := range append(append([]HFFile{}, b...), a...) {
		if !seen[f.Path] {
			seen[f.Path] = true
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Remove deletes a snapshot AFK pulled, and each blob no other snapshot
// of the repo still links to. A repo AFK has no record of is left
// alone: other tools share the cache.
func (s Store) Remove(repo, rev string) (Entry, error) {
	es, err := s.List()
	if err != nil {
		return Entry{}, err
	}
	for i, e := range es {
		if e.Repo != repo || (rev != "" && e.Revision != rev) {
			continue
		}
		snap := s.SnapshotDir(e.Repo, e.Revision)
		if err := os.RemoveAll(snap); err != nil {
			return Entry{}, err
		}
		used := s.linkedBlobs(e.Repo)
		for _, f := range e.Files {
			if f.SHA256 == "" || used[f.SHA256] {
				continue
			}
			_ = os.Remove(s.blobPath(e.Repo, e.Revision, f))
		}
		if err := s.save(append(es[:i:i], es[i+1:]...)); err != nil {
			return Entry{}, err
		}
		return e, nil
	}
	return Entry{}, fmt.Errorf("AFK didn't pull %s, so it leaves it in the cache (%s)", repo, s.Dir)
}

// linkedBlobs are the blobs some snapshot of repo still uses.
func (s Store) linkedBlobs(repo string) map[string]bool {
	used := map[string]bool{}
	root := filepath.Join(s.repoDir(repo), "snapshots")
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if t, err := os.Readlink(p); err == nil {
			used[filepath.Base(t)] = true
		}
		return nil
	})
	return used
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
