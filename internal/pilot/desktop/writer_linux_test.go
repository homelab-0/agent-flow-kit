package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"golang.org/x/sys/unix"
)

// Never target the caller's desktop, even when explicitly enabled.
func privateDisplay(t *testing.T) (string, context.CancelFunc) {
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
		matches, _ := filepath.Glob(filepath.Join(dir, "sway-ipc.*.sock"))
		if path, err := writerDisplay(); err == nil {
			path.Close()
			if len(matches) == 1 {
				return matches[0], cancel
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("no private Wayland display")
	return "", nil
}

// Check the test compositor independently of UNO and Pilot receipts.
func mappedWriters(ctx context.Context, sock string, want int) bool {
	type node struct {
		App      string `json:"app_id"`
		Visible  bool
		Nodes    []node
		Floating []node `json:"floating_nodes"`
	}
	var count func(node) int
	count = func(n node) int {
		sum := 0
		if n.Visible && n.App == "libreoffice-writer" {
			sum++
		}
		for _, child := range append(n.Nodes, n.Floating...) {
			sum += count(child)
		}
		return sum
	}
	for range 30 {
		cmd := exec.CommandContext(ctx, "/usr/bin/swaymsg", "-s", sock, "-t", "get_tree", "-r")
		cmd.Env = []string{"PATH=/usr/bin"}
		data, err := cmd.Output()
		var root node
		if err != nil || json.Unmarshal(data, &root) != nil {
			return false
		}
		if count(root) == want {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func TestWriterNative(t *testing.T) {
	if os.Getenv("AFK_TEST_WRITER") != "1" {
		t.Skip("optional private Writer test")
	}
	t.Run("view", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-I", "testdata/writer_view.py")
		cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin", "LANG=C.UTF-8"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Writer view checks: %v\n%s", err, out)
		}
	})
	for _, mode := range []string{"success", "compose", "exact", "auto", "stop", "deny", "loss", "close"} {
		t.Run(mode, func(t *testing.T) {
			sock, disconnect := privateDisplay(t)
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
			composed := false
			model := &LocalDraftModel{model: "qwen3:8b", transport: modelTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/show" {
					return modelReply(installed), nil
				}
				data, err := io.ReadAll(r.Body)
				r.Body.Close()
				if err != nil {
					return nil, err
				}
				if mode == "compose" && !composed {
					if !strings.Contains(string(data), composeRequest) || !mappedWriters(ctx, sock, 0) {
						return nil, errAnswer
					}
					composed = true
					return modelReply(noteReply(draft)), nil
				}
				if !matchesChat(data, calls == 1) {
					return nil, errAnswer
				}
				calls++
				if calls == 1 {
					return modelReply(complete), nil
				}
				return modelReply(strings.Replace(complete, "set_draft", "preview", 1)), nil
			})}
			var prompts []string
			var insertCode string
			released := make(chan struct{})
			ui := WriterUI{
				Message: func(_ context.Context, s string) bool {
					if strings.HasPrefix(s, "Press ") {
						select {
						case session = <-bound:
							press()
						case <-ctx.Done():
							t.Error("no binding")
						}
					}
					return true
				},
				Confirm: func(ctx context.Context, msg, word, code string) bool {
					prompts = append(prompts, word)
					if word == "send" {
						name := "qwen3:8b"
						if mode == "auto" {
							name = "stub-model"
						}
						return !composed && strings.Contains(msg, composeRequest) && strings.Contains(msg, name)
					}
					if word == "open" && (mode == "compose" || mode == "auto") {
						return composed && strings.Contains(msg, draft) && !strings.Contains(msg, composeRequest)
					}
					if word != "test" && word != "open" && !mappedWriters(ctx, sock, 1) {
						t.Error("expected one visible Writer window at", word)
						return false
					}
					switch word {
					case "":
						if mode == "close" {
							// Closing after observed success should dismiss
							// the hold prompt without revoking the receipt.
							disconnect()
							select {
							case <-ctx.Done():
							case <-time.After(2 * time.Second):
								t.Error("stale preview prompt")
							}
							return false
						}
					case "insert":
						if len(code) != 4 {
							t.Error("missing in-window insert code")
						}
						insertCode = code
						// Let Writer finish laying out the blank page. Its
						// delayed modify events must not count as edits.
						time.Sleep(450 * time.Millisecond)
						if mode == "loss" {
							disconnect()
							<-ctx.Done()
							close(released)
						}
						return strings.Contains(msg, draft)
					case "preview":
						if mode == "success" {
							// Exercise the transition after Writer has laid out
							// the inserted text, as with a human approval.
							time.Sleep(950 * time.Millisecond)
						}
						if len(code) != 4 || code == insertCode {
							t.Error("expected a fresh in-window preview code")
						}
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
			var result Receipt
			var err error
			wantCalls := 2
			switch mode {
			case "exact":
				wantCalls = 0
				result, err = RunWriter(ctx, nil, draft, ui)
			case "auto":
				wantCalls = 1
				review := func(ctx context.Context, prompt string, local bool) (pilot.Offer, error) {
					if local || !strings.Contains(prompt, composeRequest) || strings.Contains(prompt, draft) {
						t.Fatal("unexpected prompt")
					}
					return pilot.Offer{Harness: "stub", Model: "stub-model", Destination: "stub · own sign-in", Cost: "Plan",
						Run: func(ctx context.Context) (string, error) {
							calls++
							if strings.Join(prompts, " ") != "test send" || !mappedWriters(ctx, sock, 0) {
								t.Fatal("drafting outside approval or after Writer opened")
							}
							composed = true
							return draft, nil
						}}, nil
				}
				result, err = ComposeWriterAFK(ctx, review, composeRequest, ui)
			case "compose":
				result, err = ComposeWriter(ctx, model, composeRequest, ui)
			default:
				result, err = RunWriter(ctx, model, draft, ui)
			}
			if mode == "loss" {
				select {
				case <-released:
				case <-ctx.Done():
					t.Fatal("approval remained live after compositor loss")
				}
				if err != ErrTarget || result != (Receipt{}) || calls != 1 {
					t.Fatal(result, err, calls)
				}
				return
			}
			if mode != "close" && !mappedWriters(ctx, sock, 0) {
				t.Fatal("Writer was not removed")
			}
			want, order := 2, "test open insert preview "
			var failure error
			if mode == "compose" || mode == "auto" {
				order = "test send open insert preview "
			} else if mode != "success" && mode != "close" && mode != "exact" {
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
			if !errors.Is(err, failure) || result != (Receipt{Verified: want}) || calls != wantCalls || strings.Join(prompts, " ") != order || ctx.Err() != nil {
				t.Fatal(result, err, calls, prompts)
			}
		})
	}
}

func stubWriterDisplay(t *testing.T) {
	t.Helper()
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
	t.Cleanup(func() { listener.Close() })
}

func TestWriterStopGate(t *testing.T) {
	stubWriterDisplay(t)
	for _, mode := range []string{"decline", "deny", "disconnect", "activate"} {
		t.Run(mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, mode)
			var order []string
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			ui := WriterUI{
				Message: func(context.Context, string) bool {
					order = append(order, "bound")
					if mode == "disconnect" {
						c.Close()
						return true
					}
					select {
					case session := <-bound:
						if err := c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
							t.Error(err)
						}
					case <-ctx.Done():
						t.Error("no binding")
					}
					return true
				},
				Confirm: func(_ context.Context, _, word, _ string) bool {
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

func TestWriterTextReview(t *testing.T) {
	for input, want := range map[string]string{
		"Go\U000e0100": `"Go\U000e0100"`,
		"☕\ufe0f":      `"☕\ufe0f"`,
		"試\u034f":      `"試\u034f"`,
		"Go\\u034f":    `"Go\\u034f"`,
		"Cafe\u0301":   "\"Cafe\u0301\"",
	} {
		if got := quoteWriterText(input); got != want {
			t.Errorf("%+q rendered as %+q, want %+q", input, got, want)
		}
	}
}

func TestComposeWriterGate(t *testing.T) {
	stubWriterDisplay(t)
	for _, tc := range []struct {
		mode, order string
		calls       int
	}{
		{"no-test", "test", 0},
		{"no-press", "test", 0},
		{"decline", "test send", 0},
		{"stop-show", "test send", 1},
		{"stop-chat", "test send", 2},
		{"remote", "test send", 1},
		{"invalid", "test send", 2},
		{"reject-draft", "test send open", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, "activate")
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var session dbus.ObjectPath
			press := func() {
				if err := c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
					t.Fatal(err)
				}
			}
			var order []string
			calls := 0
			m, _ := NewLocalDraftModel("qwen3:8b")
			m.transport = modelTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if strings.Join(order, " ") != "test send" {
					t.Fatal("request outside send approval", order)
				}
				if tc.mode == "stop-show" || tc.mode == "stop-chat" && r.URL.Path == "/api/chat" {
					press()
					<-r.Context().Done()
					// A late successful reply must not advance the task.
				}
				if r.URL.Path == "/api/show" {
					if tc.mode == "remote" {
						return modelReply(`{"remote_model":"cloud",` + installed[1:]), nil
					}
					return modelReply(installed), nil
				}
				if tc.mode == "invalid" {
					return modelReply(noteReply("two\nlines")), nil
				}
				return modelReply(noteReply(draft)), nil
			})
			ui := WriterUI{
				Message: func(_ context.Context, msg string) bool {
					if strings.HasPrefix(msg, "Press ") {
						select {
						case session = <-bound:
							if tc.mode == "no-press" {
								time.AfterFunc(100*time.Millisecond, cancel)
							} else {
								press()
							}
						case <-ctx.Done():
							t.Fatal("no binding")
						}
					}
					return true
				},
				Confirm: func(_ context.Context, msg, word, code string) bool {
					order = append(order, word)
					switch word {
					case "test":
						return tc.mode != "no-test"
					case "send":
						return tc.mode != "decline" && strings.Contains(msg, composeRequest) && strings.Contains(msg, m.model)
					case "open":
						if !strings.Contains(msg, draft) {
							t.Error("missing proposed note")
						}
					}
					return false
				},
			}
			r, err := ComposeWriter(ctx, m, composeRequest, ui)
			if tc.mode == "no-press" && (!errors.Is(err, context.Canceled) || ctx.Err() != context.Canceled) {
				t.Fatal("continued without proof", err, ctx.Err())
			}
			if r != (Receipt{}) || err == nil || tc.mode != "no-press" && ctx.Err() != nil || calls != tc.calls || strings.Join(order, " ") != tc.order {
				t.Fatal(r, err, ctx.Err(), calls, order)
			}
			if strings.HasPrefix(tc.mode, "stop-") && !errors.Is(err, context.Canceled) {
				t.Fatal("shortcut failed to cancel", err)
			}
		})
	}
}

func TestWriterAFKApproval(t *testing.T) {
	stubWriterDisplay(t)
	for _, tc := range []struct {
		mode, cost, approvals string
		reviews, runs         int
	}{
		{"no-press", "Plan", "test", 0, 0},
		{"stop-review", "Plan", "test", 1, 0},
		{"review-error", "Plan", "test", 1, 0},
		{"metered", "Metered", "test", 1, 0},
		{"decline", "Gateway plan", "test send", 1, 0},
		{"stop-send", "Free", "test send", 1, 0},
		{"stop-run", "Plan", "test send", 1, 1},
		{"provider-error", "Free", "test send", 1, 1},
		{"invisible", "Local", "test send", 1, 1},
		{"multiline", "Plan", "test send", 1, 1},
		{"reject-draft", "Plan", "test send open", 1, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, "activate")
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var session dbus.ObjectPath
			press := func() {
				if err := c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
					t.Fatal(err)
				}
			}
			var approvals []string
			var reviews, runs int
			const prompt = "Draft a short note. Return only the note in one line of plain text, at most 512 UTF-8 bytes. No commentary or markup.\nRequest: " + composeRequest
			private := errors.New("private provider detail\x1b[2J")
			review := func(ctx context.Context, text string, local bool) (pilot.Offer, error) {
				reviews++
				if local || text != prompt || strings.Join(approvals, " ") != "test" {
					t.Fatal("unexpected review", text, approvals)
				}
				switch tc.mode {
				case "stop-review":
					press()
					<-ctx.Done()
				case "review-error":
					return pilot.Offer{}, private
				}
				return pilot.Offer{
					Harness: "stub", Model: "model\x1b[2J", Effort: "high", Destination: "stub.example", Cost: tc.cost,
					Run: func(ctx context.Context) (string, error) {
						runs++
						if strings.Join(approvals, " ") != "test send" {
							t.Fatal("unapproved generation")
						}
						switch tc.mode {
						case "stop-run":
							press()
							<-ctx.Done()
						case "provider-error":
							return "", private
						case "invisible":
							return "\u3164", nil
						case "multiline":
							return "private\nsecond line", nil
						}
						return draft, nil
					},
				}, nil
			}
			ui := WriterUI{
				Message: func(_ context.Context, msg string) bool {
					if strings.HasPrefix(msg, "Press ") {
						select {
						case session = <-bound:
							if tc.mode == "no-press" {
								cancel()
							} else {
								press()
							}
						case <-ctx.Done():
							t.Fatal("no binding")
						}
					}
					return true
				},
				Confirm: func(ctx context.Context, msg, word, code string) bool {
					approvals = append(approvals, word)
					switch word {
					case "test":
						return true
					case "send":
						for _, want := range []string{"stub", "model\\x1b[2J", `Effort: "high"`, "stub.example", tc.cost, quoteWriterText(prompt)} {
							if !strings.Contains(msg, want) || strings.Contains(msg, "\x1b") {
								t.Fatal("unsafe or incomplete review", msg)
							}
						}
						if (tc.cost == "Plan" || tc.cost == "Gateway plan") && !strings.Contains(msg, "subscription allowance") {
							t.Fatal("missing quota disclosure")
						}
						if tc.mode == "stop-send" {
							press()
							<-ctx.Done()
						}
						return tc.mode != "decline"
					case "open":
						if !strings.Contains(msg, draft) || strings.Contains(msg, composeRequest) {
							t.Fatal("incorrect draft review")
						}
					}
					return false
				},
			}
			r, err := ComposeWriterAFK(ctx, review, composeRequest, ui)
			if err == nil || strings.Contains(err.Error(), "private") || r != (Receipt{}) || reviews != tc.reviews ||
				runs != tc.runs || strings.Join(approvals, " ") != tc.approvals || ctx.Err() == context.DeadlineExceeded {
				t.Fatal(r, err, reviews, runs, approvals, ctx.Err())
			}
			if strings.HasPrefix(tc.mode, "stop-") && !errors.Is(err, context.Canceled) {
				t.Fatal("Stop failed", err)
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
	for _, action := range []Action{SetDraft, Preview} {
		t.Run(string(action), func(t *testing.T) { testWriterReceipt(t, action) })
	}
}

func testWriterReceipt(t *testing.T, action Action) {
	before := app().s
	view, otherView, otherAction := "Default", "PrintPreview", Preview
	stale := "empty\nDefault\n"
	if action == Preview {
		before.Draft, before.Revision, before.AppliedID = draft, 2, "edit"
		view, otherView, otherAction = otherView, view, SetDraft
		stale = "set_draft edit\nDefault\n" + draft
	}
	want := before
	want.Draft, want.AppliedID, want.Revision = draft, "id", before.Revision+1
	if action == Preview {
		want.Preview = draft
	}
	header := string(action) + " id\n"
	body := view + "\n" + draft
	exact := header + body
	for _, reply := range []string{
		stale, string(otherAction) + " id\n" + body, string(action) + " other\n" + body,
		header + otherView + "\n" + draft, header + view + "\nwrong",
		header, exact[:len(exact)-1], exact + " extra", exact,
	} {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fds[0])
		defer unix.Close(fds[1])
		w := writer{fd: fds[0], last: before}
		step := Step{ID: "id", Before: before, Draft: draft, Action: action}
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
		if reply == exact {
			if err != nil || got != want {
				t.Fatalf("valid receipt %q: got %+v, %v", reply, got, err)
			}
		} else if err != ErrTarget {
			t.Fatalf("invalid receipt %q: got %+v, %v", reply, got, err)
		}
	}
}
