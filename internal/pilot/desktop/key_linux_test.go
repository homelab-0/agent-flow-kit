package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestKeyGuard(t *testing.T) {
	testKeyGuard(t, func(ctx context.Context) error { return ctx.Err() })
}

func TestKeyGuardStoppedTaskReturnsNil(t *testing.T) {
	testKeyGuard(t, func(context.Context) error { return nil })
}

func testKeyGuard(t *testing.T, result func(context.Context) error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if PressStop() == nil {
		t.Fatal("no listener")
	}
	addr, _ := stopAddress()
	stale, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	ready, started := make(chan struct{}), make(chan struct{})
	parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- KeyGuard(parent, func(string) { close(ready) }, func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return result(ctx)
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	if err := KeyGuard(parent, func(string) { t.Fatal("replaced a live listener") }, nil); err == nil {
		t.Fatal("second listener")
	}
	time.Sleep(promptGap)
	select {
	case <-started:
		t.Fatal("ran before test")
	default:
	}
	if err := PressStop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-parent.Done():
		t.Fatal(parent.Err())
	}
	if err := PressStop(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if PressStop() == nil {
		t.Fatal("listener left behind")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := stopAddress(); err == nil {
		t.Fatal("shared runtime directory accepted")
	}
}

// privateRuntime returns the socket path in a runtime directory that the
// test may rename or open up.
func privateRuntime(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "rt")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	return filepath.Join(dir, "afk-pilot-stop.sock")
}

func TestKeyGuardLosesPath(t *testing.T) {
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	remove := func(name string) func(*testing.T, string) func() {
		return func(t *testing.T, sock string) func() {
			must(t, os.Remove(sock+name))
			return func() {}
		}
	}
	flip := func(name string, bit os.FileMode) func(*testing.T, string) func() {
		return func(t *testing.T, sock string) func() {
			info, err := os.Lstat(sock + name)
			must(t, err)
			must(t, os.Chmod(sock+name, info.Mode().Perm()^bit))
			return func() {}
		}
	}
	for _, loss := range []struct {
		name  string
		press bool // PressStop still reaches this session.
		cause func(t *testing.T, sock string) (check func())
	}{
		{"socket-gone", false, remove("")},
		{"lock-gone", true, remove(".lock")},
		{"socket-shut", false, flip("", 0200)},
		{"socket-mode", true, flip("", 0002)},
		{"lock-mode", true, flip(".lock", 0002)},
		{"socket-swap", false, func(t *testing.T, sock string) func() {
			next, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: sock + "2"})
			must(t, err)
			t.Cleanup(func() { next.Close() })
			want, err := os.Lstat(sock + "2")
			must(t, err)
			must(t, os.Rename(sock+"2", sock))
			return func() {
				if got, err := os.Lstat(sock); err != nil || !os.SameFile(got, want) {
					t.Fatal("removed a replacement socket", err)
				}
				must(t, next.SetDeadline(time.Now().Add(20*time.Millisecond)))
				if _, err := next.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal("connected to a replacement socket", err)
				}
			}
		}},
		{"lock-swap", true, func(t *testing.T, sock string) func() {
			must(t, os.WriteFile(sock+"2", []byte("keep"), 0600))
			must(t, os.Rename(sock+"2", sock+".lock"))
			return func() {
				if b, err := os.ReadFile(sock + ".lock"); string(b) != "keep" {
					t.Fatal("changed a replacement lock", err)
				}
			}
		}},
		{"dir-gone", false, func(t *testing.T, sock string) func() {
			must(t, os.Rename(filepath.Dir(sock), filepath.Dir(sock)+"2"))
			return func() {}
		}},
		// One atomic exchange, so no poll can see a missing path. Only the
		// directory differs. Its socket and lock are the originals.
		{"dir-swap", true, func(t *testing.T, sock string) func() {
			dir := filepath.Dir(sock)
			must(t, os.Mkdir(dir+"2", 0700))
			for _, name := range []string{"", ".lock"} {
				must(t, os.Link(sock+name, filepath.Join(dir+"2", filepath.Base(sock)+name)))
			}
			must(t, unix.Renameat2(unix.AT_FDCWD, dir+"2", unix.AT_FDCWD, dir, unix.RENAME_EXCHANGE))
			return func() {
				if _, err := os.Lstat(sock); err != nil {
					t.Fatal("removed a socket from a replacement directory", err)
				}
			}
		}},
		{"dir-shared", false, func(t *testing.T, sock string) func() {
			must(t, os.Chmod(filepath.Dir(sock), 0755))
			return func() {}
		}},
	} {
		for _, phase := range []string{"setup", "work"} {
			t.Run(phase+"/"+loss.name, func(t *testing.T) {
				sock := privateRuntime(t)
				started := make(chan struct{})
				done := begin(t, KeyGuard, func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				})
				if phase == "work" {
					must(t, PressStop())
					running(t, started)
				}
				check := loss.cause(t, sock)
				if phase == "setup" && loss.press {
					must(t, PressStop())
				}
				if err := finish(t, done); !errors.Is(err, errLost) {
					t.Fatal(err)
				}
				check()
				if phase == "setup" {
					select {
					case <-started:
						t.Fatal("ran without a reachable Stop")
					default:
					}
				}
			})
		}
	}
}

func TestKeyGuardLeavesSuccessor(t *testing.T) {
	sock := privateRuntime(t)
	wait := func(ctx context.Context) error { <-ctx.Done(); return nil }
	first := begin(t, KeyGuard, wait)
	if err := errors.Join(PressStop(), os.Remove(sock), os.Remove(sock+".lock")); err != nil {
		t.Fatal(err)
	}
	second := begin(t, KeyGuard, wait)
	if err := finish(t, first); !errors.Is(err, errLost) {
		t.Fatal(err)
	}
	if err := errors.Join(PressStop(), PressStop()); err != nil {
		t.Fatal("successor lost its socket", err)
	}
	if err := finish(t, second); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket left behind", err)
	}
}

func TestKeyGuardUnsafePaths(t *testing.T) {
	for name, plant := range map[string]func(sock string) error{
		"file":    func(sock string) error { return os.WriteFile(sock, nil, 0600) },
		"symlink": func(sock string) error { return os.Symlink(sock+"2", sock+".lock") },
		"fifo":    func(sock string) error { return syscall.Mkfifo(sock+".lock", 0600) },
	} {
		t.Run(name, func(t *testing.T) {
			if err := plant(privateRuntime(t)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			if err := KeyGuard(ctx, func(string) { cancel() }, nil); err == nil || ctx.Err() != nil {
				t.Fatal("prompted on an unsafe path", err)
			}
			cancel()
		})
	}
}

func TestKeyGuardRuntimeSpelling(t *testing.T) {
	sock := privateRuntime(t)
	rt := filepath.Dir(sock)
	base := filepath.Dir(rt)
	// in/../rt opens far/rt, although its cleaned form names rt.
	if err := errors.Join(os.MkdirAll(base+"/far/in", 0700), os.Mkdir(base+"/far/rt", 0700),
		os.Symlink("far/in", base+"/in"), os.Symlink("rt", base+"/link"), os.Symlink(".", base+"/up")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(rt)
	for _, dir := range []string{
		"", ".", "./", "../rt", base + "/link", base + "/link/", base + "/link//", base + "/link/.", base + "/link/./",
		base + "/link/../link/", rt + "/../link/", base + "/up/link/", base + "/in/../rt", base + "/in/../rt/", rt + "/gone/..",
	} {
		t.Run("refuse:"+strings.TrimPrefix(dir, base), func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", dir)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := KeyGuard(ctx, func(string) { cancel() }, nil); err == nil || ctx.Err() != nil {
				t.Error("prompted in an unsafe runtime directory", err)
			}
			if _, err := stopAddress(); err == nil {
				t.Error("press accepts an unsafe runtime directory")
			}
			for _, d := range []string{rt, base + "/far/rt"} {
				files, err := os.ReadDir(d)
				if err != nil {
					t.Error(err)
				}
				for _, f := range files {
					t.Error("left behind", f.Name(), os.Remove(filepath.Join(d, f.Name())))
				}
			}
		})
	}
	for _, dir := range []string{rt, rt + "/", rt + "//", rt + "/.", rt + "/../rt", base + "//./rt/", base + "/up/rt/"} {
		t.Run("allow:"+strings.TrimPrefix(dir, base), func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", dir)
			done := begin(t, KeyGuard, func(ctx context.Context) error { <-ctx.Done(); return nil })
			t.Setenv("XDG_RUNTIME_DIR", rt)
			if err := errors.Join(PressStop(), PressStop()); err != nil {
				t.Fatal(err)
			}
			if err := finish(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("socket left behind", err)
			}
		})
	}
}

// A session can open the lock just before another replaces it. It must then
// leave the newer session's socket alone.
func TestKeyGuardReplacedLock(t *testing.T) {
	sock := privateRuntime(t)
	old, err := os.OpenFile(sock+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	// The lease blocks KeyGuard's open once it has found the old file. With
	// no owner to signal, nothing interrupts and restarts that open.
	if _, err := unix.FcntlInt(old.Fd(), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		t.Skip("file leases unavailable", err)
	}
	fcntl := func(cmd, arg int) int {
		n, err := unix.FcntlInt(old.Fd(), cmd, arg)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	fcntl(unix.F_SETOWN, 0)
	live, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: sock})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	want, err := os.Lstat(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- KeyGuard(ctx, func(string) { cancel() }, nil) }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for fcntl(unix.F_GETLEASE, 0) == unix.F_WRLCK {
		select {
		case <-tick.C:
		case err := <-done:
			t.Fatal("did not wait for the lock file", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := errors.Join(os.WriteFile(sock+"2", nil, 0600), os.Rename(sock+"2", sock+".lock")); err != nil {
		t.Fatal(err)
	}
	fcntl(unix.F_SETLEASE, unix.F_UNLCK)
	if err := finish(t, done); err == nil || ctx.Err() != nil {
		t.Error("prompted on a replaced lock", err)
	}
	if got, err := os.Lstat(sock); err != nil || !os.SameFile(got, want) {
		t.Error("removed a live socket", err)
	}
}

func TestKeyGuardPromptPanic(t *testing.T) {
	sock := privateRuntime(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("no panic")
			}
		}()
		_ = KeyGuard(t.Context(), func(string) { panic("prompt") }, nil)
	}()
	if PressStop() == nil {
		t.Fatal("listener left behind")
	}
	if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket left behind", err)
	}
}

func TestKeyGuardCancelledParent(t *testing.T) {
	privateRuntime(t)
	ctx, cancel := context.WithCancel(t.Context())
	never := func(context.Context) error { t.Error("ran"); return nil }
	// Cancelled while it waits for the test press.
	if err := KeyGuard(ctx, func(string) { cancel() }, never); err != context.Canceled {
		t.Fatal(err)
	}
	if err := KeyGuard(ctx, func(string) { t.Error("prompted") }, never); err != context.Canceled {
		t.Fatal(err)
	}
}
