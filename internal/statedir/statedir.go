// Package statedir is AFK's one state folder: run records, sign-in and
// account answers, plan usage, background runs, worktrees, the separate
// Claude config for gateway routes, and what AFK installs. It is
// AFK_STATE_DIR when set, else $XDG_STATE_HOME/afk, else
// ~/.local/state/afk.
//
// Older versions kept state in three places: ~/.config/afk/state (or
// under XDG_CONFIG_HOME), ~/.local/state/agent-flow-kit, and
// ~/.local/state/afk. Migrate moves the first two into the one folder.
package statedir

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Dir is the state folder for a home directory and environment.
func Dir(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if d := getenv("AFK_STATE_DIR"); d != "" && filepath.IsAbs(d) {
		return d
	}
	state := getenv("XDG_STATE_HOME")
	if state == "" || !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "afk")
}

// Old is every folder an older AFK kept state in, for the same home and
// environment: the state folder under the config folder (AFK_CONFIG's,
// XDG_CONFIG_HOME's and ~/.config's, which are usually one), and
// ~/.local/state/agent-flow-kit (or under XDG_STATE_HOME). A folder that
// is the state folder itself, or inside it, is left out.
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
	dst := filepath.Clean(Dir(home, getenv))
	kept := out[:0]
	for _, p := range out {
		if p == dst || strings.HasPrefix(p+string(filepath.Separator), dst+string(filepath.Separator)) || strings.HasPrefix(dst+string(filepath.Separator), p+string(filepath.Separator)) {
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
	// because the state folder already had a file by that name.
	Kept []string
	// Err is why some of it couldn't be moved; what could stays moved and
	// the rest stays where it was, so nothing is lost.
	Err error
}

// lockName is the file that keeps two afk processes from moving the
// same folder at once.
const lockName = ".migrating"

// Migrate moves every old state folder into the state folder. A file
// already in the state folder is never replaced: the old one is kept
// beside it as <name>.old (or .old-2, ...). A folder that is in both is
// merged. An old folder left empty is removed. It does nothing when no
// old folder exists, so it is cheap to call on every start.
func Migrate(home string, getenv func(string) string) []Moved {
	var olds []string
	for _, o := range Old(home, getenv) {
		if fi, err := os.Lstat(o); err == nil && fi.IsDir() {
			olds = append(olds, o)
		}
	}
	if len(olds) == 0 {
		return nil
	}
	dst := Dir(home, getenv)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return []Moved{{From: olds[0], Err: err}}
	}
	unlock, ok := lock(filepath.Join(dst, lockName))
	if !ok {
		// Another afk is moving them now.
		return nil
	}
	defer unlock()
	var out []Moved
	for _, o := range olds {
		m := Moved{From: o}
		m.Err = merge(o, dst, &m)
		if m.Err == nil {
			_ = os.Remove(o) // only when empty
		}
		if m.Entries > 0 || m.Err != nil || len(m.Kept) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// lock takes path with O_EXCL. A lock older than ten minutes belongs to
// an afk that was killed while moving, and is taken over.
func lock(path string) (func(), bool) {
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
		if serr != nil || time.Since(fi.ModTime()) < 10*time.Minute {
			return nil, false
		}
		_ = os.Remove(path)
	}
	return nil, false
}

// merge moves every entry of src into dst.
func merge(src, dst string, m *Moved) error {
	ents, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		if e.Name() == lockName {
			continue
		}
		if err := move(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// move puts one file or folder at dst: renamed when dst is free, merged
// when both are folders, else kept beside dst under a free name.
func move(src, dst string, m *Moved) error {
	si, err := os.Lstat(src)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // another afk moved it
		}
		return err
	}
	di, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := rename(src, dst, si); err != nil {
			return err
		}
		m.Entries++
		return nil
	case err != nil:
		return err
	case si.IsDir() && di.IsDir():
		if err := merge(src, dst, m); err != nil {
			return err
		}
		_ = os.Remove(src)
		return nil
	}
	free := ""
	for i := 1; i < 1000; i++ {
		c := dst + ".old"
		if i > 1 {
			c = fmt.Sprintf("%s.old-%d", dst, i)
		}
		if _, err := os.Lstat(c); errors.Is(err, fs.ErrNotExist) {
			free = c
			break
		}
	}
	if free == "" {
		return fmt.Errorf("%s: no free name beside %s", src, dst)
	}
	if err := rename(src, free, si); err != nil {
		return err
	}
	m.Entries++
	m.Kept = append(m.Kept, free)
	return nil
}

// rename moves src to dst, copying when they are on different file
// systems. The copy is complete before the original is removed.
func rename(src, dst string, si fs.FileInfo) error {
	err := os.Rename(src, dst)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := copyTree(src, dst, si); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return os.RemoveAll(src)
}

func copyTree(src, dst string, si fs.FileInfo) error {
	switch {
	case si.Mode()&fs.ModeSymlink != 0:
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(t, dst)
	case si.IsDir():
		if err := os.Mkdir(dst, si.Mode().Perm()); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			ei, err := os.Lstat(filepath.Join(src, e.Name()))
			if err != nil {
				return err
			}
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), ei); err != nil {
				return err
			}
		}
		return nil
	case si.Mode().IsRegular():
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, si.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}
	return fmt.Errorf("%s: not a file, folder or link", src)
}
