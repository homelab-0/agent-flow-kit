package browser

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSway(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	bodies := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			head := make([]byte, 14)
			_, _ = io.ReadFull(c, head)
			body := make([]byte, binary.NativeEndian.Uint32(head[6:]))
			_, _ = io.ReadFull(c, body)
			bodies <- string(body)
			reply := `[{"success":true}]`
			if head[10] == 4 {
				two := `{"type":"floating_con","app_id":"two","visible":true,"focused":false}`
				reply = swayTree(`{"type":"con","app_id":"me","visible":true,"focused":false}`, two+","+two)
			}
			_, _ = io.WriteString(c, swayReply("i3-ipc", len(reply), binary.NativeEndian.Uint32(head[10:]), reply))
			c.Close()
		}
	}()
	s, ctx := sway(path), context.Background()
	if err := s.quiet(ctx, "me"); err != nil || <-bodies != `no_focus [app_id="^me$"]` {
		t.Fatal(err)
	}
	if w, ok, err := s.find(ctx, "me"); err != nil || !ok || !w.visible || w.focused {
		t.Fatal(w, ok, err)
	}
	if _, ok, err := s.find(ctx, "none"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if _, _, err := s.find(ctx, "two"); !errors.Is(err, ErrAmbiguous) {
		t.Fatal(err)
	}
}

func TestHyprland(t *testing.T) {
	for _, lua := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "h")
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				buf := make([]byte, 4096)
				n, _ := c.Read(buf)
				got = append(got, string(buf[:n]))
				reply := "ok"
				if strings.HasPrefix(got[len(got)-1], "/eval") && !lua {
					reply = "eval needs lua"
				} else if strings.HasPrefix(got[len(got)-1], "j/clients") {
					reply = `[{"class":"me","mapped":true,"visible":true,"focusHistoryID":2},{"class":"other","focusHistoryID":0}]`
				}
				_, _ = io.WriteString(c, reply)
				c.Close()
			}
		}()
		h, ctx := hyprland(path), context.Background()
		if err := h.quiet(ctx, "me"); err != nil {
			t.Fatal(err)
		}
		if w, ok, err := h.find(ctx, "me"); err != nil || !ok || !w.visible || w.focused {
			t.Fatal(w, ok, err)
		}
		h.restore(ctx, "me")
		l.Close()
		<-done
		if want := map[bool]int{true: 3, false: 5}[lua]; len(got) != want || !strings.Contains(got[0], `"^me$"`) || !strings.Contains(got[len(got)-1], "enabled = false") {
			t.Fatalf("%q", got)
		}
		want := []string{
			`/eval hl.window_rule({ name = "me", match = { class = "^me$" }, no_initial_focus = true, focus_on_activate = false })`,
			"/keyword windowrule no_initial_focus on, match:class ^me$",
			"/keyword windowrule focus_on_activate off, match:class ^me$",
			"j/clients",
			`/eval hl.window_rule({ name = "me", enabled = false })`,
		}
		if lua {
			want = slices.Delete(want, 1, 3) // the first request was enough
		}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// privateSession hides this machine's desktop from the test, which then sets
// only values that lead into its own temporary directory.
func privateSession(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"SWAYSOCK", "I3SOCK", "HYPRLAND_INSTANCE_SIGNATURE", "XDG_RUNTIME_DIR",
		"WAYLAND_DISPLAY", "DISPLAY", "DBUS_SESSION_BUS_ADDRESS",
	} {
		t.Setenv(name, "")
	}
}

// desktopPeer plays a compositor on a new socket in a temporary directory. An
// answer of nil says nothing and waits for the client to hang up. After any other
// answer the client must hang up by itself. The returned function closes the
// socket and lists the requests.
func desktopPeer(t *testing.T, answer func(request string) []byte) (string, func() []string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "p")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			n, _ := c.Read(buf)
			got = append(got, string(buf[:n]))
			if reply := answer(string(buf[:n])); reply != nil {
				_, _ = c.Write(reply)
				_ = c.(*net.UnixConn).CloseWrite()
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, err := c.Read(buf); errors.Is(err, os.ErrDeadlineExceeded) {
					t.Error("the client left its connection open")
				}
			} else {
				_, _ = c.Read(buf)
			}
			c.Close()
		}
	}()
	stop := func() []string {
		l.Close()
		<-done
		return got
	}
	t.Cleanup(func() { stop() })
	return path, stop
}

func always(reply string) func(string) []byte {
	return func(string) []byte { return []byte(reply) }
}

func swayReply(magic string, size int, kind uint32, body string) string {
	head := binary.NativeEndian.AppendUint32([]byte(magic), uint32(size))
	return string(binary.NativeEndian.AppendUint32(head, kind)) + body
}

func swayBody(body string) string { return swayReply("i3-ipc", len(body), 0, body) }

// swayAlways gives the reply the type of the request, as Sway does.
func swayAlways(reply string) func(string) []byte {
	return func(request string) []byte {
		out := []byte(reply)
		if len(out) >= 14 {
			copy(out[10:14], request[10:])
		}
		return out
	}
}

// swayTree puts windows on the one workspace of a complete tree.
func swayTree(tiled, floating string) string {
	return `{"type":"root","focused":false,"nodes":[{"type":"output","focused":false,"nodes":[{"type":"workspace","focused":false,"nodes":[` +
		tiled + `],"floating_nodes":[` + floating + `]}]}]}`
}

// Only chooses a socket. Nothing here connects to one.
func TestFindCompositor(t *testing.T) {
	const instance = "HYPRLAND_INSTANCE_SIGNATURE"
	run := t.TempDir()
	swaySocket := filepath.Join(run, "sway")
	hyprSocket := hyprland(filepath.Join(run, "hypr", "one", ".socket.sock"))
	for _, tc := range []struct {
		name string
		env  map[string]string
		want compositor // nil for a refusal
	}{
		{"none", nil, nil},
		{"runtime directory only", map[string]string{"XDG_RUNTIME_DIR": run}, nil},
		{"sway", map[string]string{"SWAYSOCK": swaySocket}, sway(swaySocket)},
		{"hyprland", map[string]string{instance: "one", "XDG_RUNTIME_DIR": run}, hyprSocket},
		{"both", map[string]string{"SWAYSOCK": swaySocket, instance: "one", "XDG_RUNTIME_DIR": run}, sway(swaySocket)},
		{"relative sway", map[string]string{"SWAYSOCK": "sway"}, nil},
		{"abstract sway", map[string]string{"SWAYSOCK": "@sway"}, nil},
		{"relative sway beside hyprland", map[string]string{"SWAYSOCK": "./sway", instance: "one", "XDG_RUNTIME_DIR": run}, nil},
		{"no runtime directory", map[string]string{instance: "one"}, nil},
		{"relative runtime directory", map[string]string{instance: "one", "XDG_RUNTIME_DIR": "run"}, nil},
		{"abstract runtime directory", map[string]string{instance: "one", "XDG_RUNTIME_DIR": "@run"}, nil},
		{"instance path", map[string]string{instance: "../one", "XDG_RUNTIME_DIR": run}, nil},
		{"instance parent", map[string]string{instance: "..", "XDG_RUNTIME_DIR": run}, nil},
		{"instance itself", map[string]string{instance: ".", "XDG_RUNTIME_DIR": run}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			privateSession(t)
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			if got, err := findCompositor(); got != tc.want || (err == nil) != (tc.want != nil) {
				t.Errorf("got %T %v, %v, want %v", got, got, err, tc.want)
			}
		})
	}
}

// A Sway that is gone is an error, even with a working Hyprland to turn to.
func TestUnavailable(t *testing.T) {
	privateSession(t)
	path, stop := desktopPeer(t, always("ok"))
	run := filepath.Dir(path)
	t.Setenv("SWAYSOCK", filepath.Join(run, "gone"))
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "one")
	chosen, err := findCompositor()
	if err != nil {
		t.Fatal(err)
	}
	for _, desk := range []compositor{chosen, hyprland(filepath.Join(run, "gone"))} {
		if err := desk.quiet(t.Context(), "me"); err == nil {
			t.Errorf("%T accepted a rule", desk)
		}
		if w, ok, err := desk.find(t.Context(), "me"); err == nil || ok || w != (window{}) {
			t.Errorf("%T found %v %v %v", desk, w, ok, err)
		}
		desk.restore(t.Context(), "me")
	}
	if got := stop(); len(got) != 0 {
		t.Errorf("asked another compositor: %q", got)
	}
}

func TestSwayWindow(t *testing.T) {
	for _, tc := range []struct {
		name, tree string
		want       window
		found      bool
	}{
		{"visible", swayTree(`{"type":"con","app_id":"me","visible":true,"focused":false}`, ""), window{visible: true}, true},
		{"nested", swayTree(`{"type":"con","focused":false,"nodes":[{"type":"con","app_id":"me","visible":true,"focused":false}]}`, ""), window{visible: true}, true},
		{"focused", swayTree(`{"type":"con","app_id":"me","visible":true,"focused":true}`, ""), window{focused: true, visible: true}, true},
		{"floating", swayTree("", `{"type":"floating_con","app_id":"me","visible":true,"focused":false}`), window{visible: true}, true},
		{"hidden", swayTree(`{"type":"con","app_id":"me","visible":false,"focused":false}`, ""), window{}, true},
		{"another app", swayTree(`{"type":"con","app_id":"me2","name":"me","visible":true,"focused":true},{"type":"con","app_id":null}`, ""), window{}, false},
		{"no windows", swayTree("", ""), window{}, false},
		{"no outputs", `{"type":"root","focused":false,"nodes":[]}`, window{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, _ := desktopPeer(t, swayAlways(swayBody(tc.tree)))
			if w, ok, err := sway(path).find(t.Context(), "me"); err != nil || ok != tc.found || w != tc.want {
				t.Errorf("got %+v %v %v", w, ok, err)
			}
		})
	}
}

// Neither compositor may turn a reply it can't judge into "no such window" or
// into a window without focus.
func TestUnusableReplies(t *testing.T) {
	me := func(fields string) string { return swayTree(`{"type":"con","app_id":"me"`+fields+`}`, "") }
	for name, tree := range map[string]string{
		"focus missing":         me(`,"visible":true`),
		"focus null":            me(`,"visible":true,"focused":null`),
		"visibility missing":    me(`,"focused":false`),
		"visibility null":       me(`,"visible":null,"focused":false`),
		"floating focus absent": swayTree("", `{"type":"floating_con","app_id":"me","visible":true}`),
		"null":                  "null",
		"empty object":          "{}",
		"error":                 `{"success":false,"error":"x"}`,
		"root without nodes":    `{"type":"root","focused":false}`,
		"root with null nodes":  `{"type":"root","focused":false,"nodes":null}`,
		"root without type":     `{"nodes":[]}`,
		"window as root":        `{"type":"con","app_id":"me","visible":true,"focused":false,"nodes":[]}`,
		"root as child":         swayTree(`{"type":"root","nodes":[]}`, ""),
		"null child":            swayTree("null", ""),
		"child without type":    swayTree("", `{"app_id":"other"}`),
	} {
		t.Run("sway "+name, func(t *testing.T) {
			path, _ := desktopPeer(t, swayAlways(swayBody(tree)))
			if w, ok, err := sway(path).find(t.Context(), "me"); err == nil || ok || w != (window{}) {
				t.Errorf("got %+v %v %v", w, ok, err)
			}
		})
	}
	for clients, usable := range map[string]bool{"null": false, "[]": true} {
		t.Run("hyprland "+clients, func(t *testing.T) {
			path, _ := desktopPeer(t, always(clients))
			if w, ok, err := hyprland(path).find(t.Context(), "me"); (err == nil) != usable || ok || w != (window{}) {
				t.Errorf("got %+v %v %v", w, ok, err)
			}
		})
	}
}

// Sway answers with the type of the request: 0 for a command and 4 for the tree.
// The others here are workspaces and a window event.
func TestSwayReplyType(t *testing.T) {
	const rule = `[{"success":true}]`
	tree := swayTree("", "")
	for _, kind := range []uint32{0, 1, 4, 1<<31 | 3} {
		path, _ := desktopPeer(t, always(swayReply("i3-ipc", len(rule), kind, rule)))
		if err := sway(path).quiet(t.Context(), "me"); (err == nil) != (kind == 0) {
			t.Errorf("rule answered with type %#x: %v", kind, err)
		}
		path, _ = desktopPeer(t, always(swayReply("i3-ipc", len(tree), kind, tree)))
		if _, ok, err := sway(path).find(t.Context(), "me"); (err == nil) != (kind == 4) || ok {
			t.Errorf("tree answered with type %#x: %v %v", kind, ok, err)
		}
	}
}

func TestSwayEmptyFocus(t *testing.T) {
	yes := true
	for _, tc := range []struct {
		name string
		tree swayNode
		want bool
	}{
		{"empty workspace", swayNode{Type: "workspace", Focused: &yes}, true},
		{"empty workspace without focus", swayNode{Type: "workspace"}, false},
		{"tiled window beside", swayNode{Type: "workspace", Focused: &yes, Nodes: []swayNode{{App: "a"}}}, false},
		{"floating window beside", swayNode{Type: "workspace", Focused: &yes, Floating: []swayNode{{App: "a"}}}, false},
		{"focused window", swayNode{Type: "workspace", Nodes: []swayNode{{Type: "con", Focused: &yes}}}, false},
	} {
		root := swayNode{Type: "root", Nodes: []swayNode{{Type: "output"}, {Type: "output", Nodes: []swayNode{tc.tree}}}}
		if got := root.emptyFocus(); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// A window that Hyprland reports as hidden is not one whose visibility it leaves
// out. The first can be brought into view. The second needs another compositor.
func TestHyprlandReportsVisibility(t *testing.T) {
	const other = `{"class":"other","focusHistoryID":0}`
	for _, tc := range []struct {
		name, clients string
		want          window
		found         bool
		err           error
	}{
		{"shown", `{"class":"me","mapped":true,"visible":true,"hidden":false,"focusHistoryID":1}`, window{visible: true}, true, nil},
		{"focused", `{"class":"me","mapped":true,"visible":true,"hidden":false,"focusHistoryID":0}`, window{focused: true, visible: true}, true, nil},
		{"not visible", `{"class":"me","mapped":true,"visible":false,"hidden":false,"focusHistoryID":1}`, window{}, true, nil},
		{"not mapped", `{"class":"me","mapped":false,"visible":true,"hidden":false,"focusHistoryID":1}`, window{}, true, nil},
		{"hidden", `{"class":"me","mapped":true,"visible":true,"hidden":true,"focusHistoryID":1}`, window{}, true, nil},
		{"no visible", `{"class":"me","mapped":true,"hidden":false,"focusHistoryID":1}`, window{}, false, errNoVisibility},
		{"null visible", `{"class":"me","mapped":true,"visible":null,"hidden":false,"focusHistoryID":1}`, window{}, false, errNoVisibility},
		{"no mapped", `{"class":"me","visible":true,"hidden":false,"focusHistoryID":1}`, window{}, false, errNoVisibility},
		{"two", `{"class":"me","mapped":true,"visible":true},{"class":"me","mapped":true,"visible":false}`, window{}, false, ErrAmbiguous},
		{"another app", `{"class":"me2","title":"me","mapped":true,"visible":true}`, window{}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, _ := desktopPeer(t, always("["+other+","+tc.clients+"]"))
			w, ok, err := hyprland(path).find(t.Context(), "me")
			if w != tc.want || ok != tc.found || !errors.Is(err, tc.err) {
				t.Errorf("got %+v %v %v", w, ok, err)
			}
		})
	}
	if errors.Is(errNoVisibility, ErrHidden) || !strings.Contains(errNoVisibility.Error(), "Hyprland") || !strings.Contains(errNoVisibility.Error(), "afk pilot --text") {
		t.Error(errNoVisibility)
	}
}

func TestRefusedReplies(t *testing.T) {
	type refusal struct {
		name, reply string
		rule        bool // the reply is well formed, so only the rule is refused
	}
	try := func(t *testing.T, desk compositor, rule bool) {
		t.Helper()
		if err := desk.quiet(t.Context(), "me"); err == nil {
			t.Error("accepted the rule")
		}
		if _, ok, err := desk.find(t.Context(), "me"); !rule && (ok || err == nil) {
			t.Errorf("found a window: %v %v", ok, err)
		}
	}
	tree := swayTree("", "") // usable, so only what the case names is wrong
	for _, tc := range []refusal{
		{"rule refused", swayBody(`[{"success":false,"error":"no"}]`), true},
		{"no result", swayBody(`[]`), true},
		{"two results", swayBody(`[{"success":true},{"success":true}]`), true},
		{"hung up", "", false},
		{"short header", "i3-ipc", false},
		{"another protocol", swayReply("i4-ipc", len(tree), 0, tree), false},
		{"too large", swayReply("i3-ipc", 16<<20+1, 0, tree+strings.Repeat(" ", 16<<20+1-len(tree))), false},
		{"short body", swayReply("i3-ipc", 20, 0, "{}"), false},
		{"not JSON", swayBody("no"), false},
	} {
		t.Run("sway "+tc.name, func(t *testing.T) {
			path, _ := desktopPeer(t, swayAlways(tc.reply))
			try(t, sway(path), tc.rule)
		})
	}
	for _, tc := range []refusal{
		{"rule refused", "[]", true},
		{"hung up", "", false},
		{"not JSON", "unknown request", false},
		{"cut short", `[{"class":"me","mapped":true,"visible":true}`, false},
	} {
		t.Run("hyprland "+tc.name, func(t *testing.T) {
			path, _ := desktopPeer(t, always(tc.reply))
			try(t, hyprland(path), tc.rule)
		})
	}
	t.Run("hyprland second keyword", func(t *testing.T) {
		path, stop := desktopPeer(t, func(request string) []byte {
			if strings.Contains(request, "no_initial_focus on") {
				return []byte("ok")
			}
			return []byte("no")
		})
		if err := hyprland(path).quiet(t.Context(), appPrefix+"1"); err == nil {
			t.Error("accepted half of the rule")
		}
		if got := stop(); len(got) != 3 || !slices.Contains(got, "/keyword windowrule focus_on_activate off, match:class ^afk-pilot-1$") {
			t.Errorf("%q", got)
		}
	})
}

func TestCancel(t *testing.T) {
	for name, desk := range map[string]func(string) compositor{
		"sway":     func(path string) compositor { return sway(path) },
		"hyprland": func(path string) compositor { return hyprland(path) },
	} {
		t.Run(name+" before", func(t *testing.T) {
			path, stop := desktopPeer(t, always("ok"))
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := desk(path).quiet(ctx, "me"); err == nil {
				t.Error("no error")
			}
			if got := stop(); len(got) != 0 {
				t.Errorf("sent %q", got)
			}
		})
		// The compositor has the request and never answers.
		t.Run(name+" during", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			path, _ := desktopPeer(t, func(string) []byte { cancel(); return nil })
			done := make(chan error, 1)
			go func() {
				_, _, err := desk(path).find(ctx, "me")
				done <- err
			}()
			<-ctx.Done()
			select {
			case err := <-done:
				if err == nil {
					t.Error("no error")
				}
			case <-time.After(time.Second):
				t.Error("still waiting for the compositor")
			}
		})
		// Nobody cancels, so only the time limit can end this one.
		t.Run(name+" never", func(t *testing.T) {
			t.Parallel()
			path, _ := desktopPeer(t, func(string) []byte { return nil })
			done := make(chan error, 1)
			go func() {
				_, _, err := desk(path).find(t.Context(), "me")
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Error("no time limit")
			}
		})
	}
}
