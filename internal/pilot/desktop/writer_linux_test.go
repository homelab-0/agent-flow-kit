package desktop

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

// Never target the caller's desktop, even when explicitly enabled.
func privateDisplay(t *testing.T) *os.File {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "sway.conf")
	if err := os.WriteFile(conf, []byte("output * resolution 1200x720\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	cmd := exec.CommandContext(ctx, "/usr/bin/sway", "-c", conf)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "XDG_RUNTIME_DIR=" + dir, "WLR_BACKENDS=headless", "WLR_RENDERER=pixman", "WLR_LIBINPUT_NO_DEVICES=1", "PATH=/usr/bin"}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); cmd.Wait() })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("WAYLAND_DISPLAY", "wayland-1")
	for range 100 {
		path, err := writerDisplay()
		if err == nil {
			t.Cleanup(func() { path.Close() })
			return path
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("no private Wayland display")
	return nil
}

func TestWriterNative(t *testing.T) {
	if os.Getenv("AFK_TEST_WRITER") != "1" {
		t.Skip("optional private Writer test")
	}
	privateDisplay(t)
	for _, mode := range []string{"success", "stop", "deny"} {
		t.Run(mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, "activate")
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			var session dbus.ObjectPath
			press := func() {
				if err := c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
					t.Error(err)
				}
			}
			calls := 0
			model := &LocalDraftModel{model: "qwen3:8b", transport: modelTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/show" {
					return modelReply(installed), nil
				}
				calls++
				if calls == 1 {
					return modelReply(complete), nil
				}
				return modelReply(strings.Replace(complete, "set_draft", "preview", 1)), nil
			})}
			var prompts []string
			released := make(chan struct{})
			ui := WriterUI{
				Message: func(s string) {
					if strings.HasPrefix(s, "Press ") {
						select {
						case session = <-bound:
							press()
						case <-ctx.Done():
							t.Error("no binding")
						}
					}
				},
				Confirm: func(ctx context.Context, msg, word string) bool {
					prompts = append(prompts, word)
					switch word {
					case "insert":
						// Let Writer finish laying out the blank page. Its
						// delayed modify events must not count as edits.
						time.Sleep(450 * time.Millisecond)
						return strings.Contains(msg, draft)
					case "preview":
						if mode == "stop" {
							press()
							<-ctx.Done()
							close(released)
							return true // late approval must be inert
						}
						return mode != "deny"
					}
					return true
				},
			}
			result, err := RunWriter(ctx, model, draft, ui)
			want, order := 2, "test open insert preview "
			var failure error
			if mode != "success" {
				want, order, failure = 1, "test open insert preview", ErrDenied
				if mode == "stop" {
					failure = context.Canceled
					select {
					case <-released:
					case <-ctx.Done():
						t.Fatal("approval did not stop")
					}
				}
			}
			if !errors.Is(err, failure) || result != (Receipt{Verified: want}) || calls != 2 || strings.Join(prompts, " ") != order || ctx.Err() != nil {
				t.Fatal(result, err, calls, prompts)
			}
		})
	}
}

func TestWriterStopGate(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("WAYLAND_DISPLAY", "wayland-9")
	listener, err := net.Listen("unix", filepath.Join(dir, "wayland-9"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, mode := range []string{"decline", "deny", "disconnect", "activate"} {
		t.Run(mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, mode)
			var order []string
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			ui := WriterUI{
				Message: func(_ string) {
					order = append(order, "bound")
					if mode == "disconnect" {
						c.Close()
						return
					}
					select {
					case session := <-bound:
						if err := c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
							t.Error(err)
						}
					case <-ctx.Done():
						t.Error("no binding")
					}
				},
				Confirm: func(_ context.Context, _, word string) bool {
					order = append(order, word)
					return word == "test" && mode != "decline"
				},
			}
			r, err := RunWriter(ctx, &LocalDraftModel{}, draft, ui)
			want := map[string]string{"decline": "test", "deny": "test", "disconnect": "test bound", "activate": "test bound open"}[mode]
			if r != (Receipt{}) || err == nil || strings.Join(order, " ") != want || ctx.Err() != nil {
				t.Fatal(r, err, order)
			}
		})
	}
}

func TestWriterDisplay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", filepath.Join(dir, "wayland-1")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wayland-2"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "../wayland-0", "wayland-1", "wayland-2", "/tmp/socket", "wayland-3"} {
		t.Setenv("WAYLAND_DISPLAY", name)
		if f, err := writerDisplay(); err == nil {
			f.Close()
			t.Fatal("accepted", name)
		}
	}
}

func TestWriterReceipt(t *testing.T) {
	for _, reply := range []string{"empty", "set_draft other", "set_draft id extra", "preview id", "set_draft id"} {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fds[0])
		defer unix.Close(fds[1])
		w := writer{fd: fds[0], last: app().s}
		step := Step{ID: "id", Before: w.last, Draft: draft, Action: SetDraft}
		if err := w.TryPost(t.Context(), step); err != nil {
			t.Fatal(err)
		}
		if err := w.TryPost(t.Context(), step); err != ErrTarget {
			t.Fatal("replayed", err)
		}
		if err := unix.Send(fds[1], []byte(reply), 0); err != nil {
			t.Fatal(err)
		}
		got, err := w.Observe(t.Context())
		if (err == nil) != (reply == "set_draft id") || err == nil && (got.Draft != draft || got.Revision != 2) {
			t.Fatal(reply, got, err)
		}
	}
}
