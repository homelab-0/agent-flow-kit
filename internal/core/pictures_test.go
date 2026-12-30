package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

const png = "\x89PNG\r\n\x1a\nrest"

func TestPicturesRoute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, nil)
	pick := func(f engine.RouteFlags) (engine.Route, error) {
		f.Pictures = true
		r, _, err := c.PickRoute(context.Background(), f, "fix the failing test")
		return r, err
	}
	if r, err := pick(engine.RouteFlags{}); err != nil || r.Harness != "claude" && r.Harness != "codex" {
		t.Error(r.Harness, err)
	}
	if r, err := pick(engine.RouteFlags{Harness: "claude", Model: "opus"}); err != nil || r.Model != "opus" {
		t.Error(r.Model, err)
	}
	var none *NoRouteError
	var missing *NotInstalledError
	if _, err := pick(engine.RouteFlags{Harness: "grok"}); !errors.As(err, &missing) {
		t.Error(err)
	}
	if _, err := pick(engine.RouteFlags{Harness: "codex", Model: "gpt-unheard-of"}); !errors.As(err, &none) || !strings.Contains(err.Error(), "pictures") {
		t.Error("a named model nobody vouches for:", err)
	}
	// A plan whose only model isn't known to take pictures still serves
	// any other task.
	c.Installed = func(h string) bool { return h == "codex" }
	c.Accounts = func(context.Context, string) (harness.Account, bool) {
		return harness.Account{Models: []string{"gpt-unheard-of"}, ModelsKnown: true, At: 1764158400}, true
	}
	if _, err := pick(engine.RouteFlags{}); !errors.As(err, &none) || !strings.Contains(err.Error(), "is known to take them") {
		t.Error(err)
	}
	if _, _, err := c.PickRoute(context.Background(), engine.RouteFlags{}, "fix the failing test"); err != nil {
		t.Error("without pictures:", err)
	}
	for _, h := range []string{"claude", "codex"} {
		os.Remove(filepath.Join(c.Home, "bin", h))
	}
	if _, err := pick(engine.RouteFlags{}); !errors.As(err, &missing) || !strings.Contains(err.Error(), "pictures") {
		t.Error(err)
	}
}

func TestPrintGivesPictures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, nil)
	c.Headless = nil
	stub := func(h, body string) string {
		p := filepath.Join(c.Home, "bin", h)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n[ \"$1\" = --version ] && { echo 1.0.0; exit; }\necho \"$*\" >\"$0.args\"\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	p := stub("claude", `n=0
while read -r line; do n=$((n+1)); echo "$line" >>"$0.in"
echo '{"type":"rate_limit_event","turn":'$n'}'; echo '{"type":"result","is_error":false,"result":"answer '$n'"}'; done
`)
	turns, ended := make(chan Turn), 0
	req := PrintRequest{Prompt: "first words", Pictures: [][]byte{[]byte(png)}, Turns: turns, Flags: engine.RouteFlags{Harness: "claude"}}
	req.Line = func(_ engine.Route, line []byte) {
		if strings.Contains(string(line), `"result"`) {
			if ended++; ended == 1 {
				go func() { turns <- Turn{Text: "second words"}; close(turns) }()
			}
		}
	}
	res, err := c.Print(context.Background(), req, nil)
	if err != nil || !res.OK || res.Output != "answer 2" || ended != 2 {
		t.Fatalf("%+v %v, %d turns", res, err, ended)
	}
	in := strings.Split(strings.TrimSpace(read(p+".in")), "\n")
	if len(in) != 2 || !strings.Contains(in[0], `"data":"iVBORw0KGgpyZXN0"`) || !strings.Contains(in[0], "first words") || !strings.Contains(in[1], "second words") {
		t.Error(in)
	}
	if args := read(p + ".args"); strings.Contains(args, "first words") || !strings.Contains(args, "--input-format stream-json") {
		t.Error(args)
	}

	p = stub("codex", `for a; do case "$a" in -i=*) f=${a#-i=} ;; esac; done
ls -l "$f" | cut -c1-10 >"$0.mode"; echo "$f" >"$0.path"; cat "$f" >"$0.pic"
echo '{"type":"item.completed","item":{"type":"agent_message","text":"seen"}}'
`)
	req = PrintRequest{Prompt: "look", Pictures: [][]byte{[]byte(png)}, Flags: engine.RouteFlags{Harness: "codex"}}
	if res, err := c.Print(context.Background(), req, nil); err != nil || !res.OK || res.Output != "seen" {
		t.Fatalf("%+v %v", res, err)
	}
	if read(p+".pic") != png || strings.TrimSpace(read(p+".mode")) != "-rw-------" {
		t.Errorf("picture %q %q", read(p+".pic"), read(p+".mode"))
	}
	if _, err := os.Stat(filepath.Dir(strings.TrimSpace(read(p + ".path")))); !os.IsNotExist(err) {
		t.Error("the picture's folder stayed", err)
	}
	req.Turns = make(chan Turn)
	if res, err := c.Print(context.Background(), req, nil); err != nil || res.OK || !strings.Contains(res.Error, "stay open") {
		t.Errorf("%+v %v", res, err)
	}
	req.Turns, req.Pictures = nil, [][]byte{[]byte("not a picture")}
	var usage *UsageError
	if _, err := c.Print(context.Background(), req, nil); !errors.As(err, &usage) {
		t.Error(err)
	}
}

// Stopping a run that never read its picture ends it at once, and so does
// a CLI that quits between turns.
func TestOpenRunEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, nil)
	c.Headless = nil
	big := append([]byte(png), make([]byte, 1<<20)...)
	for name, body := range map[string]string{"stopped": "echo '{}'\nexec sleep 60\n", "quits": "echo '{}'\nexit 3\n"} {
		script := "#!/bin/sh\n[ \"$1\" = --version ] && { echo 1.0.0; exit; }\n" + body
		if err := os.WriteFile(filepath.Join(c.Home, "bin", "claude"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		req := PrintRequest{Prompt: "look", Pictures: [][]byte{big}, Turns: make(chan Turn), Flags: engine.RouteFlags{Harness: "claude"}}
		req.Line = func(engine.Route, []byte) {
			if name == "stopped" {
				cancel()
			}
		}
		res, err := c.Print(ctx, req, nil)
		if err != nil || res.OK || res.Interrupted != (name == "stopped") || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		cancel()
	}
}

// Codex's -i takes every word up to the next flag as a file, so a
// follow-up's "resume" and session id must not come after a bare one.
func TestPicturesInAFollowUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	for n := 1; n <= 3; n++ {
		c, ran, _ := printCore(t, talks)
		cv := first(t, c, "codex")
		req := PrintRequest{Prompt: "and these", Continue: cv, Pictures: slices.Repeat([][]byte{[]byte(png)}, n)}
		if res, err := c.Print(context.Background(), req, nil); err != nil || !res.OK || !res.Continued {
			t.Fatalf("%+v %v", res, err)
		}
		argv := (*ran)[len(*ran)-1]
		at := slices.IndexFunc(argv, func(a string) bool { return strings.HasPrefix(a, "-i") })
		if at < 0 {
			t.Fatal(argv)
		}
		dir := filepath.Dir(strings.TrimPrefix(argv[at], "-i="))
		var want []string
		for i := range n {
			want = append(want, fmt.Sprintf("-i=%s/%d.png", dir, i+1))
		}
		want = append(want, "resume", cv.Session, "--", "and these")
		if !filepath.IsAbs(dir) || !slices.Equal(argv[at:], want) {
			t.Errorf("%d pictures: %q, want %q", n, argv[at:], want)
		}
	}
}

func TestOpenRunChecksLaterPictures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, nil)
	c.Headless = nil
	p := filepath.Join(c.Home, "bin", "claude")
	script := `#!/bin/sh
[ "$1" = --version ] && { echo 1.0.0; exit; }
while read -r line; do echo "$line" >>"$0.in"; echo '{"type":"result","is_error":false,"result":"answer"}'; done
`
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, []byte("not a picture")} {
		turns := make(chan Turn)
		req := PrintRequest{Prompt: "look", Pictures: [][]byte{[]byte(png)}, Turns: turns, Flags: engine.RouteFlags{Harness: "claude"}}
		req.Line = func(engine.Route, []byte) {
			go func() { turns <- Turn{Text: "and here", Pictures: [][]byte{[]byte(png), bad}} }()
		}
		res, err := c.Print(context.Background(), req, nil)
		if err != nil || res.OK || res.Output != "" || !res.Launched || !strings.Contains(res.Error, "picture 2 is not a PNG") {
			t.Errorf("%+v %v", res, err)
		}
	}
	if in, _ := os.ReadFile(p + ".in"); strings.Contains(string(in), "and here") {
		t.Error("the turn was sent")
	}
}
