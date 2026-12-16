// Package statedir is AFK's one state folder: run records, sign-in and
// account answers, plan usage, background runs, worktrees, the separate
// Claude config for gateway routes, and what AFK installs. It is
// AFK_STATE_DIR when set (an absolute path), else $XDG_STATE_HOME/afk,
// else ~/.local/state/afk.
//
// Older versions kept state in three places: ~/.config/afk/state (or
// under XDG_CONFIG_HOME), ~/.local/state/agent-flow-kit, and
// ~/.local/state/afk. Migrate moves the others into the one folder on
// every start, but only while AFK_STATE_DIR isn't set: a state folder of
// your choosing starts empty, and MoveHere moves your state into it when
// you ask (afk state move).
package statedir

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CacheDir is where AFK keeps the caches it has always kept beside
// config.toml that depend on its settings (the synced benchmark catalog):
// ~/.config/afk, or the folder of the file AFK_CONFIG names (a relative
// one from the current folder, as config.toml itself is read), so an AFK
// run with a config of its own doesn't rewrite another one's caches. A
// folder AFK can't write to (a read-only mount) keeps ~/.config/afk, so
// the catalog is still refreshed.
func CacheDir(home string, getenv func(string) string) string {
	def := filepath.Join(home, ".config", "afk")
	if getenv == nil {
		return def
	}
	p := getenv("AFK_CONFIG")
	if p == "" {
		return def
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return def
	}
	dir := filepath.Dir(abs)
	if !writable(dir) {
		return def
	}
	return dir
}

var writableDirs sync.Map // dir -> bool, once per process

// writable is whether AFK can make a file in dir, asked once per process.
func writable(dir string) bool {
	if v, ok := writableDirs.Load(dir); ok {
		return v.(bool)
	}
	ok := false
	if f, err := os.CreateTemp(dir, ".afk-write-check-*"); err == nil {
		name := f.Name()
		f.Close()
		os.Remove(name)
		ok = true
	}
	writableDirs.Store(dir, ok)
	return ok
}

// Dir is the state folder for a home directory and environment.
func Dir(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if d := getenv("AFK_STATE_DIR"); d != "" && filepath.IsAbs(d) {
		return d
	}
	return xdgDir(home, getenv)
}

// xdgDir is the state folder without AFK_STATE_DIR.
func xdgDir(home string, getenv func(string) string) string {
	state := getenv("XDG_STATE_HOME")
	if state == "" || !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "afk")
}

// Old is every folder an older AFK kept state in, for the same home and
// environment: the state folder under the config folder (AFK_CONFIG's,
// XDG_CONFIG_HOME's and ~/.config's, which are usually one),
// ~/.local/state/agent-flow-kit (or under XDG_STATE_HOME), and, when
// AFK_STATE_DIR moves the state folder elsewhere, the folder it would
// otherwise be. A path that is the state folder, or inside it, or holds
// it, is left out; Migrate also leaves out one that is the same folder
// under another name (a symlink).
func Old(home string, getenv func(string) string) []string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var out []string
	add := func(p string) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		p = filepath.Clean(p)
		for _, o := range out {
			if o == p {
				return
			}
		}
		out = append(out, p)
	}
	if c := getenv("AFK_CONFIG"); c != "" {
		add(filepath.Join(filepath.Dir(c), "state"))
	}
	if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		add(filepath.Join(x, "afk", "state"))
	}
	add(filepath.Join(home, ".config", "afk", "state"))
	xs := getenv("XDG_STATE_HOME")
	if xs == "" || !filepath.IsAbs(xs) {
		xs = filepath.Join(home, ".local", "state")
	}
	add(filepath.Join(xs, "agent-flow-kit"))
	add(filepath.Join(home, ".local", "state", "agent-flow-kit"))
	add(xdgDir(home, getenv))
	if s := getenv("AFK_STATE_DIR"); s != "" && filepath.IsAbs(s) {
		// The default, when AFK_STATE_DIR moves the state folder away.
		add(filepath.Join(home, ".local", "state", "afk"))
	}
	dst := filepath.Clean(Dir(home, getenv))
	sep := string(filepath.Separator)
	kept := out[:0]
	for _, p := range out {
		if p == dst || strings.HasPrefix(p+sep, dst+sep) || strings.HasPrefix(dst+sep, p+sep) {
			continue
		}
		kept = append(kept, p)
	}
	return kept
}

// Moved is what Migrate did with one old folder.
type Moved struct {
	From string
	// Entries is how many files and folders were moved.
	Entries int
	// Kept are old files left beside the new ones under a new name,
	// because the state folder already had a different file by that name.
	Kept []string
	// Postponed says some of it was left for a later start: those files
	// were written moments ago (an older afk may still be using them).
	Postponed bool
	// cutoff is when a file must have last changed by to be moved now.
	cutoff time.Time
	// Err is why some of it couldn't be moved; what could stays moved and
	// the rest stays where it was, so nothing is lost.
	Err error
}

const (
	// lockName is the file that keeps two afk processes from moving the
	// same folders at once.
	lockName = ".migrating"
	// tmpMark is in the name of a file being copied into place.
	tmpMark = ".afk-moving-"
	// worktrees holds git worktrees, which git finds by their full path,
	// so they are never moved: they stay where afk worktree looks.
	worktrees = "worktrees"
	// busy is how recently an old folder may have been written to and
	// still be moved now.
	busy = 2 * time.Minute
	// maxOld is how many older copies of one file are kept beside it.
	maxOld = 20
)

// errNoNoReplace says the system has no rename that refuses to replace.
var errNoNoReplace = errors.New("no no-replace rename here")

// farFuture is a cutoff no file is newer than.
var farFuture = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// records are the top-level entries that hold your decisions (which MCP
// servers and skills AFK manages, and account answers). Only short
// commands write them, so they never wait for a busy folder.
var records = map[string]bool{
	"project-memory": true, // includes the decision to stop recording
	"mcp.json":       true, "mcp-projects": true, "skills.json": true, "skills-projects": true, "accounts.json": true,
}

// Migrate moves every old state folder into the state folder. A file is
// never replaced: when the state folder already has a different one by
// that name, the old one is kept beside it as <name>.old (or .old-2, ...),
// and an old file identical to the one there (or to a kept copy) is
// dropped. Folders in both are merged. An old folder left empty is
// removed. A file written to in the last two minutes is left for a later
// start, and so is the folder holding it. It does nothing when no old folder exists, so it is cheap
// to call on every start.
//
// With AFK_STATE_DIR set it moves nothing: that folder may be a scratch
// one (a test, a throwaway run), and moving your state into it could
// lose it with the folder. MoveHere moves it when you ask.
func Migrate(home string, getenv func(string) string) []Moved {
	return migrate(home, getenv, time.Now())
}

// MoveHere moves every old folder, and the default state folder when
// AFK_STATE_DIR moves the state folder elsewhere, into the state folder
// now, as Migrate would: for afk state move.
func MoveHere(home string, getenv func(string) string) []Moved {
	return moveFrom(home, getenv, time.Now(), Old(home, getenv))
}

// Custom reports whether AFK_STATE_DIR names a state folder other than
// the default one (the same folder by another name, or through a link,
// is the default).
func Custom(home string, getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	d := getenv("AFK_STATE_DIR")
	if d == "" || !filepath.IsAbs(d) {
		return false
	}
	for _, def := range []string{xdgDir(home, getenv), filepath.Join(home, ".local", "state", "afk")} {
		if filepath.Clean(d) == filepath.Clean(def) || same(d, def) {
			return false
		}
	}
	return true
}

// same reports whether a and b are one folder on disk.
func same(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// Waiting are the old folders that still hold something a move would
// take: what MoveHere would move. What never moves (worktrees, the
// install receipt) doesn't count.
func Waiting(home string, getenv func(string) string) []string {
	dst := Dir(home, getenv)
	var out []string
	for _, o := range Old(home, getenv) {
		if related(o, dst) {
			continue
		}
		ents, err := os.ReadDir(o)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !stays(e) {
				out = append(out, o)
				break
			}
		}
	}
	return out
}

// stays is an entry at the top of an old folder that is never moved.
func stays(e fs.DirEntry) bool {
	name := e.Name()
	return name == lockName || name == worktrees || strings.Contains(name, tmpMark) || (name == "install" && !e.IsDir())
}

func migrate(home string, getenv func(string) string, now time.Time) []Moved {
	if Custom(home, getenv) {
		return nil
	}
	return moveFrom(home, getenv, now, Old(home, getenv))
}

func moveFrom(home string, getenv func(string) string, now time.Time, from []string) []Moved {
	dst := Dir(home, getenv)
	var olds []string
	for _, o := range from {
		fi, err := os.Stat(o) // an old folder that is a link is followed
		if err != nil || !fi.IsDir() || related(o, dst) {
			continue
		}
		olds = append(olds, o)
	}
	if len(olds) == 0 {
		return nil
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return []Moved{{From: olds[0], Err: err}}
	}
	unlock, ok := lock(filepath.Join(dst, lockName), now)
	if !ok {
		// Another afk is moving them now.
		return nil
	}
	defer unlock()
	var out []Moved
	for _, o := range olds {
		m := Moved{From: o, cutoff: now.Add(-busy)}
		m.Err = merge(o, dst, true, &m)
		if m.Err == nil {
			removeIfEmpty(o)
		}
		if m.Entries > 0 || m.Err != nil || len(m.Kept) > 0 || m.Postponed {
			out = append(out, m)
		}
	}
	return out
}

// related reports whether a and b are one folder, or one holds the
// other, by what they are on disk and not only by name.
func related(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err == nil && os.SameFile(ai, bi) {
		return true
	}
	// b inside a: one of b's folders is a.
	for p := filepath.Dir(b); ; p = filepath.Dir(p) {
		if pi, err := os.Stat(p); err == nil && os.SameFile(ai, pi) {
			return true
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	// a inside b.
	if bi != nil {
		for p := filepath.Dir(a); ; p = filepath.Dir(p) {
			if pi, err := os.Stat(p); err == nil && os.SameFile(bi, pi) {
				return true
			}
			if filepath.Dir(p) == p {
				break
			}
		}
	}
	return false
}

// writtenSince reports whether anything in dir changed after t. It looks
// at no more than a few thousand entries, and a folder with more counts
// as changed.
func writtenSince(dir string, t time.Time) bool {
	n, found := 0, false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if d.IsDir() && d.Name() == worktrees && filepath.Dir(p) == dir {
			return filepath.SkipDir
		}
		if n++; n > 5000 {
			// Too much to look through: count it as in use, so it
			// waits rather than moving under a running afk.
			found = true
			return filepath.SkipAll
		}
		// The old folder's own time changes when its worktrees folder
		// does; what is in it says whether it is in use.
		if p == dir {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(t) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// removeIfEmpty removes an old folder once nothing is left in it; for a
// folder reached through a link, the folder and then the link.
func removeIfEmpty(o string) {
	if ents, err := os.ReadDir(o); err != nil || len(ents) > 0 {
		return
	}
	if li, err := os.Lstat(o); err == nil && li.Mode()&fs.ModeSymlink != 0 {
		if real, err := filepath.EvalSymlinks(o); err == nil && os.Remove(real) == nil {
			_ = os.Remove(o)
		}
		return
	}
	_ = os.Remove(o)
}

// lock takes path with O_EXCL. A lock older than ten minutes belongs to
// an afk that was killed while moving, and is taken over. Every step of
// a move is safe to repeat or to run twice at once, so the lock only
// keeps two afk processes from doing the same work.
func lock(path string, now time.Time) (func(), bool) {
	for try := 0; try < 2; try++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, true
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, false
		}
		fi, serr := os.Stat(path)
		if serr != nil || now.Sub(fi.ModTime()) < 10*time.Minute {
			return nil, false
		}
		_ = os.Remove(path)
	}
	return nil, false
}

// merge moves every entry of src into dst. At the top, a folder named
// install is the vendor install scripts (in the old
// ~/.local/state/agent-flow-kit) and goes to install-scripts: in the
// state folder, install is the install script's receipt.
func merge(src, dst string, top bool, m *Moved) error {
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		name := e.Name()
		// The install script's receipt stays where afk update reads it
		// (~/.local/state/afk, whatever AFK_STATE_DIR says).
		if (top && stays(e)) || strings.Contains(name, tmpMark) {
			continue
		}
		if top && records[name] {
			// A record of your decisions moves now, written lately or not:
			// AFK reads it only from the state folder, and one left behind
			// would be shadowed by a new one.
			keep := m.cutoff
			m.cutoff = farFuture
			err := move(filepath.Join(src, name), filepath.Join(dst, name), m)
			m.cutoff = keep
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		to := name
		if top && name == "install" && e.IsDir() {
			to = "install-scripts"
		}
		if err := move(filepath.Join(src, name), filepath.Join(dst, to), m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// move puts one file or folder at dst without ever replacing anything
// there: a folder is renamed when dst is free, else merged into it; a
// file is linked (or copied) into place and only then removed, and kept
// beside dst under a free name when dst has a different file.
func move(src, dst string, m *Moved) error {
	si, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // another afk moved it
	}
	if err != nil {
		return err
	}
	if si.IsDir() {
		return moveDir(src, dst, si, m)
	}
	if si.ModTime().After(m.cutoff) {
		// Written moments ago: perhaps by an older afk still running. It
		// moves on a later start.
		m.Postponed = true
		return nil
	}
	for tries := 0; tries < 3; tries++ {
		di, err := os.Lstat(dst)
		if err == nil {
			if same, _ := sameContent(src, si, dst, di); same {
				return os.Remove(src)
			}
			free, dup := freeName(dst, src, si)
			if dup {
				return os.Remove(src)
			}
			if free == "" {
				return fmt.Errorf("%s: already %d older copies beside %s; left where it is", src, maxOld, dst)
			}
			if err := place(src, free, si); err != nil {
				if errors.Is(err, fs.ErrExist) {
					continue
				}
				return err
			}
			m.Entries++
			m.Kept = append(m.Kept, free)
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := place(src, dst, si); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue // something made dst just now: look again
			}
			return err
		}
		m.Entries++
		return nil
	}
	return fmt.Errorf("%s: %s keeps changing; left where it is", src, dst)
}

func moveDir(src, dst string, si fs.FileInfo, m *Moved) error {
	di, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A folder with nothing written in it lately moves whole; one in
		// use is merged file by file, so what is in use stays behind.
		if !writtenSince(src, m.cutoff) && os.Rename(src, dst) == nil {
			m.Entries++
			return nil
		}
		// Another file system, or dst appeared: merge it in, file by file.
		if err := os.MkdirAll(dst, si.Mode().Perm()); err != nil {
			return err
		}
	case err != nil:
		return err
	case !di.IsDir():
		free, _ := freeName(dst, "", nil)
		if free == "" {
			return fmt.Errorf("%s: no free name beside %s", src, dst)
		}
		m.Kept = append(m.Kept, free)
		return moveDir(src, free, si, m)
	}
	if err := merge(src, dst, false, m); err != nil {
		return err
	}
	_ = os.Remove(src) // only once empty
	return nil
}

// place puts the file src at dst only if dst doesn't exist (fs.ErrExist
// otherwise), then removes src. A hard link is atomic and keeps the file
// as it was; where one can't be made (another file system), the file is
// copied beside dst with its mode and time, synced, and linked from there.
func place(src, dst string, si fs.FileInfo) error {
	if si.Mode()&fs.ModeSymlink != 0 {
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(t, dst); err != nil {
			return err
		}
		return os.Remove(src)
	}
	if !si.Mode().IsRegular() {
		return fmt.Errorf("%s: not a file, folder or link; left where it is", src)
	}
	err := os.Link(src, dst)
	if err == nil {
		return os.Remove(src)
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	tmp, err := copyBeside(src, dst, si)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return err
		}
		// No hard links here at all: publish the whole, synced copy with
		// a rename that refuses to replace anything. Only where the system
		// has no such rename is it copied into a file created only if dst
		// doesn't exist.
		if err := renameNoReplace(tmp, dst); err != nil {
			if !errors.Is(err, errNoNoReplace) {
				return err
			}
			if err := copyExclusive(tmp, dst, si); err != nil {
				return err
			}
		}
	}
	return os.Remove(src)
}

// copyBeside copies src to a new file in dst's folder and returns its
// name. The copy has src's mode and modification time and is synced to
// disk before it is used.
func copyBeside(src, dst string, si fs.FileInfo) (string, error) {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+tmpMark+hex.EncodeToString(rnd[:]))
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, si.Mode().Perm())
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chtimes(tmp, si.ModTime(), si.ModTime())
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// freeName is the first free <dst>.old, <dst>.old-2, ... name, and
// whether one of those already holds a copy of src (so src can go).
func freeName(dst, src string, si fs.FileInfo) (string, bool) {
	for i := 1; i <= maxOld; i++ {
		c := dst + ".old"
		if i > 1 {
			c = fmt.Sprintf("%s.old-%d", dst, i)
		}
		ci, err := os.Lstat(c)
		if errors.Is(err, fs.ErrNotExist) {
			return c, false
		}
		if err == nil && src != "" {
			if same, _ := sameContent(src, si, c, ci); same {
				return "", true
			}
		}
	}
	return "", false
}

// sameContent reports whether two regular files hold the same bytes.
func sameContent(a string, ai fs.FileInfo, b string, bi fs.FileInfo) (bool, error) {
	if ai == nil || bi == nil || !ai.Mode().IsRegular() || !bi.Mode().IsRegular() || ai.Size() != bi.Size() {
		return false, nil
	}
	if os.SameFile(ai, bi) {
		return true, nil
	}
	if ai.Size() > 64<<20 {
		return false, nil
	}
	x, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	y, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

// copyExclusive copies src to dst, which it creates and which must not
// exist yet (fs.ErrExist then), with src's mode and time, synced. A copy
// that fails part way is removed.
func copyExclusive(src, dst string, si fs.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, si.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	return os.Chtimes(dst, si.ModTime(), si.ModTime())
}
