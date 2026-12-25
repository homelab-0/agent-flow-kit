package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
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
	for _, loss := range []struct {
		name  string
		press bool // PressStop still reaches this session.
		cause func(t *testing.T, sock string) (check func())
	}{
		{"socket-gone", false, remove("")},
		{"lock-gone", true, remove(".lock")},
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
