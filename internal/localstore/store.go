package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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
	// Ref is the branch or tag the recipe named, when it named one
	// rather than a commit; Revision is then the commit it pointed to.
	Ref string `json:"ref,omitempty"`
	// For names the recipes this was pulled for.
	For []string `json:"for,omitempty"`
	// Complete names the recipes whose pull of the whole repository
	// finished: every file in it is in place. A pull that stopped partway,
	// or one of named files only, doesn't add its recipe here.
	Complete []string `json:"complete,omitempty"`
	// Dir is the snapshot folder the files are in.
	Dir string `json:"dir"`
	// Blobs are the blobs (by sha256) and Wrote the snapshot files (by
	// path) AFK itself put there: removing deletes those and nothing else.
	Blobs []string `json:"blobs,omitempty"`
	Wrote []string `json:"wrote,omitempty"`
	// Pending are files whose download started and didn't finish: their
	// part files are AFK's, for the next pull to resume or rm to delete.
	Pending []HFFile `json:"pending,omitempty"`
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
	Set WeightSet `json:"set"`
	// Commit is the commit Set.Revision names.
	Commit string   `json:"commit"`
	Files  []HFFile `json:"files"`
	// Have is the bytes already in place (whole files or parts).
	Have  int64  `json:"have_bytes"`
	Total int64  `json:"total_bytes"`
	Dir   string `json:"dir"`
	// Unlinked is the bytes of hub-kept files with no snapshot file yet:
	// where links can't be made, each is copied there, so it needs room
	// even when its blob is already in the cache.
	Unlinked int64 `json:"unlinked_bytes"`
	// verified is the blobs PlanPull hashed and found right, as they
	// were then, so Pull doesn't read them twice; a blob replaced or
	// written to since is hashed again.
	verified map[string]os.FileInfo
}

// Need is the bytes still to download.
func (p Plan) Need() int64 { return p.Total - p.Have }

// blobPath is where a file's bytes go: blobs/<sha256> for a file kept
// in LFS, as the hub does; a file without one is written straight into
// the snapshot.
func (s Store) blobPath(repo, rev string, f HFFile) string {
	if validSHA256(f.SHA256) {
		return filepath.Join(s.repoDir(repo), "blobs", f.SHA256)
	}
	return filepath.Join(s.SnapshotDir(repo, rev), filepath.FromSlash(f.Path))
}

// PlanPull lists what pulling set needs, from the repo's tree at the
// pinned revision.
func (s Store) PlanPull(ctx context.Context, c *http.Client, set WeightSet, token string) (Plan, error) {
	commit, err := ResolveRevision(ctx, c, set.Repo, set.Revision, token)
	if err != nil {
		return Plan{}, err
	}
	tree, err := Tree(ctx, c, set.Repo, commit, token)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Set: set, Commit: commit, Dir: s.SnapshotDir(set.Repo, commit)}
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
		dest := s.blobPath(set.Repo, commit, f)
		// A blob of the right size counts only if its bytes are right:
		// a corrupt one is downloaded again, and needs the room.
		if st, err := os.Stat(dest); err == nil && st.Size() == f.Size && (f.SHA256 == "" || fileSHA256(dest) == f.SHA256) {
			p.Have += f.Size
			if f.SHA256 != "" {
				if p.verified == nil {
					p.verified = map[string]os.FileInfo{}
				}
				p.verified[dest] = st
			}
		} else if st, err := os.Stat(dest + ".part"); err == nil && st.Size() <= f.Size {
			p.Have += st.Size()
		}
		if validSHA256(f.SHA256) {
			if _, err := os.Lstat(filepath.Join(p.Dir, filepath.FromSlash(f.Path))); err != nil {
				p.Unlinked += f.Size
			}
		}
	}
	return p, nil
}

// Pull downloads what p lists, links each file into its snapshot and
// records it. A blob already in the cache under its sha256 name is
// hashed first and used only if it matches; one that doesn't is
// downloaded again over it.
func (s Store) Pull(ctx context.Context, c *http.Client, p Plan, token, forKey string, now time.Time, progress Progress) (Entry, error) {
	if !IsCommit(p.Commit) {
		return Entry{}, fmt.Errorf("%s@%s isn't pinned to a commit", p.Set.Repo, p.Set.Revision)
	}
	// Checked before anything is made here, so a refused pull leaves no
	// empty snapshot folder behind for an offline loader to trip on.
	if err := s.CheckCache(p); err != nil {
		return Entry{}, err
	}
	if afterFirstCheck != nil {
		afterFirstCheck()
	}
	// Pulls of one repo are taken in turn across every cache that shares
	// this record (the lock is beside the record), then within the cache
	// (for another AFK state using the same cache).
	own, err := lockFresh(filepath.Join(filepath.Dir(s.Index), "pull-locks", strings.ReplaceAll(p.Set.Repo, "/", "--")+".lock"), p.Set.Repo)
	if err != nil {
		// The other pull records each file as it lands: one into another
		// cache shows by now, and that is the better reason to give.
		if cerr := s.CheckCache(p); cerr != nil {
			return Entry{}, cerr
		}
		return Entry{}, err
	}
	defer own.release()
	// Again under the lock, for a pull into another cache that raced
	// this one: it has recorded by now.
	if err := s.CheckCache(p); err != nil {
		return Entry{}, err
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return Entry{}, err
	}
	lock, err := s.lockRepo(p.Set.Repo)
	if err != nil {
		return Entry{}, err
	}
	defer lock.release()
	// Each file is recorded as soon as it is in place, so a pull that
	// stops halfway still owns what it finished, and rm can take it.
	for _, f := range p.Files {
		f := f
		blob := s.blobPath(p.Set.Repo, p.Commit, f)
		have := false
		if st, err := os.Stat(blob); err == nil && st.Size() == f.Size {
			was, ok := p.verified[blob]
			same := ok && os.SameFile(was, st) && was.ModTime().Equal(st.ModTime())
			have = f.SHA256 == "" || same || fileSHA256(blob) == f.SHA256
		}
		if !have {
			// Recorded before the first byte, so a pull stopped in its
			// first file is still the recipe's, and rm can take its part.
			if _, err := s.record(p, forKey, now, recordIn{Pending: &f}); err != nil {
				return Entry{}, err
			}
			if err := Download(ctx, c, p.Set.Repo, p.Commit, token, f, blob, progress); err != nil {
				return Entry{}, err
			}
			// The bytes are AFK's the moment they land, whatever the
			// snapshot link below then makes of them.
			in := recordIn{Landed: &f}
			if f.SHA256 != "" {
				in.Blobs = []string{f.SHA256}
			} else {
				in.Wrote = []string{f.Path}
			}
			if _, err := s.record(p, forKey, now, in); err != nil {
				return Entry{}, err
			}
		}
		var wrote []string
		if f.SHA256 != "" {
			made, err := linkInto(blob, filepath.Join(p.Dir, filepath.FromSlash(f.Path)), f.SHA256)
			if err != nil {
				return Entry{}, err
			}
			if made {
				wrote = append(wrote, f.Path)
			}
		}
		if _, err := s.record(p, forKey, now, recordIn{Files: []HFFile{f}, Wrote: wrote}); err != nil {
			return Entry{}, err
		}
	}
	if p.Set.Revision != p.Commit {
		ref := filepath.Join(s.repoDir(p.Set.Repo), "refs", filepath.FromSlash(p.Set.Revision))
		if err := os.MkdirAll(filepath.Dir(ref), 0o755); err == nil {
			_ = os.WriteFile(ref, []byte(p.Commit), 0o644)
		}
	}
	return s.record(p, forKey, now, recordIn{Files: p.Files, Done: len(p.Set.Files) == 0})
}

// recordIn is what one step of a pull adds to its entry: Files are in
// place in the snapshot; Blobs and Wrote AFK put in the cache; Pending
// is a file whose download starts now, Landed one whose download ended.
type recordIn struct {
	Files           []HFFile
	Blobs, Wrote    []string
	Pending, Landed *HFFile
	// Done says a pull of the whole repository for forKey finished.
	Done bool
}

// record merges files, and the blobs and snapshot files AFK wrote for
// them, into p's entry in AFK's record.
func (s Store) record(p Plan, forKey string, now time.Time, in recordIn) (Entry, error) {
	var out Entry
	err := s.update(func(es []Entry) ([]Entry, error) {
		e := Entry{Repo: p.Set.Repo, Revision: p.Commit, Files: in.Files, FetchedAt: now.UTC(), Dir: realDir(p.Dir), Blobs: in.Blobs, Wrote: in.Wrote}
		if p.Set.Revision != p.Commit {
			e.Ref = p.Set.Revision
		}
		if err := sameCache(es, p); err != nil {
			return nil, err
		}
		kept := es[:0]
		for _, old := range es {
			if old.Repo == e.Repo && old.Revision == e.Revision {
				e.For = old.For
				e.Complete = old.Complete
				e.Files = mergeFiles(old.Files, e.Files)
				e.Blobs = union(old.Blobs, e.Blobs)
				e.Wrote = union(old.Wrote, e.Wrote)
				e.Pending = old.Pending
				if e.Ref == "" {
					e.Ref = old.Ref
				}
				continue
			}
			kept = append(kept, old)
		}
		if forKey != "" && !contains(e.For, forKey) {
			e.For = append(e.For, forKey)
		}
		if in.Done && forKey != "" && !contains(e.Complete, forKey) {
			e.Complete = append(e.Complete, forKey)
		}
		done := append([]HFFile{}, in.Files...)
		if in.Landed != nil {
			done = append(done, *in.Landed)
		}
		e.Pending = slices.DeleteFunc(e.Pending, func(x HFFile) bool {
			return slices.ContainsFunc(done, func(d HFFile) bool { return d.Path == x.Path })
		})
		if in.Pending != nil && !slices.ContainsFunc(e.Pending, func(x HFFile) bool { return x.Path == in.Pending.Path }) {
			e.Pending = append(e.Pending, *in.Pending)
		}
		for _, f := range e.Files {
			e.Bytes += f.Size
		}
		out = e
		return append(kept, e), nil
	})
	return out, err
}

// CheckCache refuses a pull of a revision AFK's record already has in
// another cache folder. There is one record per repo and revision: a
// pull of it into a second cache would merge two caches' files into one
// entry, and rm would then delete in the wrong place.
func (s Store) CheckCache(p Plan) error {
	es, err := s.List()
	if err != nil {
		return err
	}
	return sameCache(es, p)
}

func sameCache(es []Entry, p Plan) error {
	for _, old := range es {
		if old.Repo == p.Set.Repo && old.Revision == p.Commit && old.Dir != "" && !sameDir(old.Dir, p.Dir) {
			how := "afk local rm"
			if len(old.For) > 0 {
				how += " " + old.For[0]
			}
			return fmt.Errorf("%s@%s is already pulled into %s, another cache than this one (%s); keep using that cache, or point the cache back there and run %s first", p.Set.Repo, shortSHA(p.Commit), old.Dir, p.Dir, how)
		}
	}
	return nil
}

// realDir is dir with its links resolved, so a cache reached through a
// link is recorded where it really is and stays removable once the
// link is gone.
func realDir(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return dir
}

// Owns is whether e was pulled into this cache, so rm can delete it
// from here.
func (s Store) Owns(e Entry) bool {
	return e.Dir == "" || sameDir(e.Dir, s.SnapshotDir(e.Repo, e.Revision))
}

// sameDir is whether a and b are one folder: the same path, or two
// paths to it (a link, another letter case) once both exist.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(sa, sb)
}

func shortSHA(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

type repoLock struct {
	l    *statefile.Lock
	stop chan struct{}
}

func (r repoLock) release() {
	close(r.stop)
	r.l.Release()
}

// lockRepo takes the repo's pull lock and keeps it fresh while held, so
// a long hash or a slow download never lets a second pull in; one left
// by a pull that died goes stale in minutes.
func (s Store) lockRepo(repo string) (repoLock, error) {
	return lockFresh(filepath.Join(s.repoDir(repo), ".afk-pull.lock"), repo)
}

func lockFresh(path, repo string) (repoLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return repoLock{}, err
	}
	l, err := statefile.Acquire(path, pullWait, 10*time.Minute)
	if err != nil {
		return repoLock{}, fmt.Errorf("another pull of %s is running: %v", repo, err)
	}
	r := repoLock{l: l, stop: make(chan struct{})}
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-t.C:
				l.Touch()
			}
		}
	}()
	return r, nil
}

// indexStale is when another update may take an index lock that wasn't
// touched; indexTouch is how often a held one is touched.
var indexStale, indexTouch = 2 * time.Minute, 30 * time.Second

// afterFirstCheck runs between a pull's first record check and its
// lock; tests set it to line two pulls up there.
var afterFirstCheck func()

// pullWait is how long a pull waits for another pull of the same repo.
var pullWait = 5 * time.Second

// update changes AFK's record under its own lock, so two pulls at once
// don't lose each other's entries.
func (s Store) update(change func([]Entry) ([]Entry, error)) error {
	if err := os.MkdirAll(filepath.Dir(s.Index), 0o755); err != nil {
		return err
	}
	l, err := statefile.Acquire(s.Index+".lock", 30*time.Second, indexStale)
	if err != nil {
		return err
	}
	defer l.Release()
	// Removing files under the lock can take a while on a slow disk:
	// keep it fresh so it never looks stale to another update.
	stop := make(chan struct{})
	defer close(stop)
	every := indexTouch
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				l.Touch()
			}
		}
	}()
	es, err := s.List()
	if err != nil {
		return err
	}
	es, err = change(es)
	if err != nil {
		return err
	}
	return s.save(es)
}

func union(a, b []string) []string {
	out := append([]string{}, a...)
	for _, x := range b {
		if !contains(out, x) {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// linkInto puts blob at dest as the hub does: a relative symbolic link,
// or, where links can't be made (Windows without the right), a copy.
// It reports whether it put something there; a file already in place
// is someone's and stays, but only if its contents hash to sha.
func linkInto(blob, dest, sha string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, err
	}
	if t, err := os.Readlink(dest); err == nil {
		if filepath.Clean(filepath.Join(filepath.Dir(dest), t)) == filepath.Clean(blob) {
			return false, nil
		}
		return false, fmt.Errorf("%s already links to something else; AFK leaves it", dest)
	} else if st, err := os.Stat(dest); err == nil {
		if !st.Mode().IsRegular() {
			return false, fmt.Errorf("%s is already there and isn't a file; AFK leaves it", dest)
		}
		got, err := hashFile(dest)
		if err != nil {
			return false, fmt.Errorf("%s is already there and AFK couldn't read it to check it: %v", dest, err)
		}
		if got == sha {
			return false, nil
		}
		return false, fmt.Errorf("%s is already there with other contents; AFK leaves it (delete it to pull again)", dest)
	} else if !os.IsNotExist(err) {
		return false, err
	}
	rel, err := filepath.Rel(filepath.Dir(dest), blob)
	if err != nil {
		return false, err
	}
	if err := os.Symlink(rel, dest); err == nil {
		return true, nil
	}
	return true, copyFile(blob, dest)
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

// Remove takes forKey off repo@rev's record (rev may be the commit or
// the branch the recipe named) and, when no recipe still needs it,
// deletes the snapshot files and blobs AFK itself put there, keeping a
// blob some other snapshot file still links to. Files other tools put in
// the cache stay. kept says other recipes still use it; gone is false
// when AFK has no record of it.
func (s Store) Remove(repo, rev, forKey string) (e Entry, kept, gone bool, err error) {
	lock, err := s.lockRepo(repo)
	if err != nil {
		return Entry{}, false, false, err
	}
	defer lock.release()
	err = s.update(func(es []Entry) ([]Entry, error) {
		for i, x := range es {
			if x.Repo != repo || (rev != "" && x.Revision != rev && x.Ref != rev) {
				continue
			}
			e, gone = x, true
			// Checked first: a removal through another cache changes
			// nothing, not even which recipes the entry is for.
			if !s.Owns(x) {
				return nil, fmt.Errorf("AFK pulled %s into %s, not this cache (%s); set the cache back to remove it", repo, x.Dir, s.Dir)
			}
			if forKey != "" {
				var left []string
				for _, k := range x.For {
					if k != forKey {
						left = append(left, k)
					}
				}
				if len(left) > 0 {
					es[i].Complete = slices.DeleteFunc(slices.Clone(x.Complete), func(k string) bool { return k == forKey })
					es[i].For, kept = left, true
					return es, nil
				}
			}
			snap := s.SnapshotDir(x.Repo, x.Revision)
			var errs []string
			for _, p := range x.Wrote {
				if !safeRel(p) {
					continue
				}
				if err := os.Remove(filepath.Join(snap, filepath.FromSlash(p))); err != nil && !errors.Is(err, os.ErrNotExist) {
					errs = append(errs, err.Error())
				}
			}
			removeEmptyDirs(snap)
			used, scanErr := s.linkedBlobs(x.Repo)
			if scanErr != nil {
				// Not sure what still links to them: keep every blob.
				errs = append(errs, "couldn't read the other snapshots, so the blobs stay: "+scanErr.Error())
			}
			for _, b := range x.Blobs {
				if scanErr != nil {
					break
				}
				if !validSHA256(b) {
					continue
				}
				if used[b] {
					// Another snapshot AFK pulled still uses it: that
					// one owns it now, so removing it takes the blob.
					for j := range es {
						if j != i && es[j].Repo == x.Repo && s.Owns(es[j]) && hasBlob(es[j].Files, b) && !contains(es[j].Blobs, b) {
							es[j].Blobs = append(es[j].Blobs, b)
						}
					}
					continue
				}
				if err := os.Remove(filepath.Join(s.repoDir(x.Repo), "blobs", b)); err != nil && !errors.Is(err, os.ErrNotExist) {
					errs = append(errs, err.Error())
				}
			}
			// The part files of downloads this entry started and didn't
			// finish, unless another pull AFK recorded in this cache is
			// waiting to resume the same one. No pull runs here while rm
			// holds the repo's lock.
			for _, f := range x.Pending {
				if !safeRel(f.Path) {
					continue
				}
				shared := false
				for j := range es {
					if j != i && es[j].Repo == x.Repo && s.Owns(es[j]) && slices.ContainsFunc(es[j].Pending, func(o HFFile) bool {
						return s.blobPath(x.Repo, es[j].Revision, o) == s.blobPath(x.Repo, x.Revision, f)
					}) {
						shared = true
					}
				}
				if shared {
					continue
				}
				if err := os.Remove(s.blobPath(x.Repo, x.Revision, f) + ".part"); err != nil && !errors.Is(err, os.ErrNotExist) {
					errs = append(errs, err.Error())
				}
			}
			removeEmptyDirs(snap)
			if x.Ref != "" && safeRel(x.Ref) {
				ref := filepath.Join(s.repoDir(x.Repo), "refs", filepath.FromSlash(x.Ref))
				if b, err := os.ReadFile(ref); err == nil && strings.TrimSpace(string(b)) == x.Revision {
					_ = os.Remove(ref)
				}
			}
			// Empty folders left in the repo's cache folder go too.
			for _, d := range []string{"snapshots", "blobs", "refs"} {
				_ = os.Remove(filepath.Join(s.repoDir(x.Repo), d))
			}
			if len(errs) > 0 {
				return nil, fmt.Errorf("some of %s's files couldn't be deleted (an engine may have them open); run it again once it's stopped: %s", repo, strings.Join(errs, "; "))
			}
			return append(es[:i:i], es[i+1:]...), nil
		}
		return es, nil
	})
	return e, kept, gone, err
}

func hasBlob(fs []HFFile, sha string) bool {
	for _, f := range fs {
		if f.SHA256 == sha {
			return true
		}
	}
	return false
}

// removeEmptyDirs removes dir and the folders under it that are empty
// now, and nothing else.
func removeEmptyDirs(dir string) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // fails, and so stays, unless empty
	}
}

// linkedBlobs are the blobs some snapshot of repo still uses.
func (s Store) linkedBlobs(repo string) (map[string]bool, error) {
	used := map[string]bool{}
	root := filepath.Join(s.repoDir(repo), "snapshots")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		if t, err := os.Readlink(p); err == nil {
			used[filepath.Base(t)] = true
		}
		return nil
	})
	return used, err
}

// hashFile is a file's sha256 in hex.
func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fileSHA256 is a file's sha256 in hex, or "" when it can't be read.
func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CanLink says whether dir (or the folder it will be made in) takes
// symbolic links; where it doesn't, each file is copied into its
// snapshot, which takes its size again.
//
// A cache that doesn't answer within a few seconds (a stale network
// mount) counts as one without links, so the free-space check budgets
// for copies rather than assume links work.
func CanLink(dir string) bool {
	res := make(chan bool, 1)
	go func() { res <- canLink(dir) }()
	select {
	case ok := <-res:
		return ok
	case <-time.After(linkProbeWait):
		return false
	}
}

// linkProbeWait is how long CanLink waits for the cache's disk.
var linkProbeWait = 3 * time.Second

func canLink(dir string) bool {
	p := dir
	for {
		_, err := os.Stat(p)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(p) == p {
			return false
		}
		p = filepath.Dir(p)
	}
	name := filepath.Join(p, ".afk-link-test-"+strconv.Itoa(os.Getpid()))
	if err := os.Symlink("target", name); err != nil {
		return false
	}
	_ = os.Remove(name)
	return true
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
