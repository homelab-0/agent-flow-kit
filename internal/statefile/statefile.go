// Package statefile reads and writes AFK's small state files (pool
// signals, the benchmark catalog): a mkdir lock around a read-modify-write,
// and an atomic rename into place. The lock is the one the old bash engine
// took, so an older install sharing the files still respects it.
package statefile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Lock is a held mkdir lock.
type Lock struct {
	dir   string
	token string
}

// ErrBusy is a lock another writer still holds after the wait.
var ErrBusy = errors.New("the state file is locked by another writer")

// Acquire takes the mkdir lock at dir (the bash engine's _afk_router_lock).
// Writers hold it for milliseconds, so a lock older than stale belongs to a
// killed writer and is taken over; taking over is itself serialized through
// dir+".reap", so two waiters never both remove it. It waits up to wait.
func Acquire(dir string, wait, stale time.Duration) (*Lock, error) {
	return AcquireContext(context.Background(), dir, wait, stale)
}

// AcquireContext is Acquire with a cancellable wait between lock attempts.
func AcquireContext(ctx context.Context, dir string, wait, stale time.Duration) (*Lock, error) {
	deadline := time.Now().Add(wait)
	token := newToken()
	// A failed RemoveAll may have removed the owner file and updated the
	// directory timestamp. Retry only that same, still untouched directory.
	var partial os.FileInfo
	reapable := func(fi os.FileInfo) bool {
		if old(fi.ModTime(), stale) {
			return true
		}
		if partial == nil || !os.SameFile(partial, fi) || !partial.ModTime().Equal(fi.ModTime()) {
			return false
		}
		_, err := os.Lstat(filepath.Join(dir, "owner"))
		return os.IsNotExist(err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, "owner"), []byte(token+"\n"), 0o644)
			return &Lock{dir: dir, token: token}, nil
		}
		if !os.IsExist(err) {
			// A missing or read-only parent: there is no lock to wait for.
			return nil, err
		}
		var reapErr error
		if fi, serr := os.Stat(dir); serr == nil && reapable(fi) {
			if os.Mkdir(dir+".reap", 0o755) == nil {
				if current, err := os.Stat(dir); err == nil && os.SameFile(fi, current) && reapable(current) {
					reapErr = os.RemoveAll(dir)
					if reapErr != nil {
						if left, err := os.Stat(dir); err == nil && os.SameFile(current, left) {
							partial = left
						}
					}
				}
				_ = os.Remove(dir + ".reap")
				if reapErr == nil {
					continue
				}
				// A temporary failure gets the same bounded wait as a busy lock.
			} else if fi, err := os.Stat(dir + ".reap"); err == nil && old(fi.ModTime(), stale) {
				// Clear a stale reap lock left by a killed waiter.
				_ = os.Remove(dir + ".reap")
			}
		}
		left := time.Until(deadline)
		if left <= 0 {
			if reapErr != nil {
				return nil, reapErr
			}
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(left, 100*time.Millisecond)):
		}
	}
}

// old: older than stale, or dated more than a minute in the future (a lock
// from a skewed clock must not hold the file for good).
func old(t time.Time, stale time.Duration) bool {
	now := time.Now()
	return now.Sub(t) >= stale || t.After(now.Add(time.Minute))
}

// Touch dates the lock now, so a writer that holds it for long (one
// waiting on a keychain prompt) isn't taken for a killed one.
func (l *Lock) Touch() {
	if l == nil {
		return
	}
	now := time.Now()
	_ = os.Chtimes(l.dir, now, now)
}

// Release drops the lock, only if this writer still holds it.
func (l *Lock) Release() {
	if l == nil {
		return
	}
	held, _ := os.ReadFile(filepath.Join(l.dir, "owner"))
	h := string(bytes.TrimSpace(held))
	if h == "" || h == l.token {
		_ = os.Remove(filepath.Join(l.dir, "owner"))
		_ = os.Remove(l.dir)
	}
}

func newToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// WriteJSON writes a JSON document to dest through a uniquely named temp
// file beside it and renames it into place, keeping dest's mode (0644 for
// a new file). Invalid or empty JSON never replaces dest and leaves no temp
// file.
func WriteJSON(dest string, doc []byte) error {
	if len(bytes.TrimSpace(doc)) == 0 || !json.Valid(doc) {
		return errors.New("refusing to write invalid JSON to " + dest)
	}
	return WriteFile(dest, doc)
}

// WriteFile writes doc to dest through a uniquely named temp file beside
// it and renames it into place, keeping dest's mode (0600 for a new file, in a 0700 directory when it
// has to make one: state can quote prompts and error text).
// dest is either the old or the new document, never a mix.
func WriteFile(dest string, doc []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(dest); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".tmp.*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(doc)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp, mode)
	}
	if werr == nil {
		werr = os.Rename(tmp, dest)
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

// FileLock takes the lock for one CLI config file that more than one part
// of AFK writes (MCP sync and the settings editor both write Codex's
// config.toml). The lock lives in AFK's state folder, never beside the
// CLI's file, and is named after the file's real path.
func FileLock(stateDir, file string) (*Lock, error) {
	h := sha256.Sum256([]byte(RealPath(file)))
	dir := filepath.Join(stateDir, "locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return Acquire(filepath.Join(dir, hex.EncodeToString(h[:8])+".lock"), 10*time.Second, 5*time.Minute)
}

// RealPath is the file a path writes to: a symlink's target (dotfiles),
// even one whose target doesn't exist yet, so writing it keeps the link.
// A path that isn't a link is itself.
func RealPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return p
	}
	cur := p
	for range 40 {
		t, err := os.Readlink(cur)
		if err != nil {
			return cur
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(cur), t)
		}
		fi, err := os.Lstat(t)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return t
		}
		cur = t
	}
	return cur
}
