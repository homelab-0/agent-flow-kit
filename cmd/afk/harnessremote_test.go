//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/signin"
)

// A stand-in claude: its sign-in prints the claude.ai link, then waits
// for the code (with its #) and saves a login; auth status reads it.
const fakeClaude = `#!/bin/sh
if [ "$1 $2" = "auth status" ]; then
  [ -f "$HOME/signed" ] && exit 0
  exit 1
fi
if [ "$1 $2 $3" = "auth login --claudeai" ]; then
  echo "Opening browser to sign in…"
  echo "If the browser didn't open, visit:"
  echo "https://claude.ai/oauth/authorize?abc123"
  printf "Paste code here if prompted > "
  read code
  case "$code" in *"#"*) touch "$HOME/signed"; exit 0;; esac
  exit 1
fi
exit 9
`

// httpCaller calls an httptest host the way host.Client calls the socket.
type httpCaller struct{ base string }

func (h httpCaller) Call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, h.base+path, rd)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		var e struct{ Error string }
		json.Unmarshal(b, &e)
		return &host.Error{Status: res.StatusCode, Msg: e.Error}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func remoteHost(t *testing.T) (httpCaller, string) {
	home := shortTemp(t)
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755)
	os.WriteFile(filepath.Join(bin, "codex"), []byte(fakeCodex), 0o755)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "s"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "c"))
	t.Setenv("AFK_HARNESS_BIN_DIR", bin)
	api := &host.API{Audit: &host.Audit{Path: filepath.Join(home, "audit.ndjson")}}
	relay := signin.New()
	t.Cleanup(relay.Stop)
	signinRoutes(api, &hostDeps{home: home}, relay)
	srv := httptest.NewServer(api.Handler(host.StartRuns, "cli", nil))
	t.Cleanup(srv.Close)
	return httpCaller{srv.URL}, home
}

func TestLoginRemotePaste(t *testing.T) {
	old := remotePoll
	remotePoll = 20 * time.Millisecond
	defer func() { remotePoll = old }()
	c, _ := remoteHost(t)
	lines := []string{"abc", "abc#def"}
	o := hops{
		host: func(context.Context) hostCaller { return c },
		line: func() (string, error) {
			time.Sleep(50 * time.Millisecond)
			if len(lines) == 0 {
				return "", io.EOF
			}
			l := lines[0]
			lines = lines[1:]
			return l, nil
		},
	}
	a, _ := harness.Lookup("claude")
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), o, a, &out, &errb); code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "https://claude.ai/oauth/authorize?abc123") || !strings.Contains(out.String(), "Claude Code is signed in") {
		t.Errorf("out:\n%s", out.String())
	}
	if !strings.Contains(errb.String(), "# in the middle") {
		t.Errorf("the part code wasn't refused with a hint:\n%s", errb.String())
	}
}

func TestLoginRemoteDevice(t *testing.T) {
	old := remotePoll
	remotePoll = 20 * time.Millisecond
	defer func() { remotePoll = old }()
	c, _ := remoteHost(t)
	o := hops{host: func(context.Context) hostCaller { return c }}
	a, _ := harness.Lookup("codex")
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), o, a, &out, &errb); code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "ABCD-EFGH2") || !strings.Contains(out.String(), "is signed in") {
		t.Errorf("out:\n%s", out.String())
	}
}

func TestLoginRemoteNeedsTheHost(t *testing.T) {
	a, _ := harness.Lookup("codex")
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), hops{host: func(context.Context) hostCaller { return nil }}, a, &out, &errb); code != 1 || !strings.Contains(errb.String(), "afk host start") {
		t.Errorf("%d %s", code, errb.String())
	}
	p, _ := harness.Lookup("pi")
	if code := loginRemote(context.Background(), hops{}, p, &out, &errb); code != 2 {
		t.Errorf("pi: %d", code)
	}
}

// Input closing before a code is a failure, and the host's sign-in is
// cancelled, so the next one isn't refused.
func TestLoginRemoteInputClosed(t *testing.T) {
	old := remotePoll
	remotePoll = 20 * time.Millisecond
	defer func() { remotePoll = old }()
	c, _ := remoteHost(t)
	o := hops{host: func(context.Context) hostCaller { return c }, line: func() (string, error) { return "", io.EOF }}
	a, _ := harness.Lookup("claude")
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), o, a, &out, &errb); code != 1 || !strings.Contains(errb.String(), "input closed") || !strings.Contains(out.String(), "Sign-in cancelled") {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	var list struct {
		Current *signin.Flow `json:"current"`
	}
	if err := c.Call(context.Background(), "GET", "/v1/afk/signin", nil, &list); err != nil || list.Current != nil {
		t.Fatalf("still going: %+v %v", list.Current, err)
	}
}

// A host that lost the sign-in (it restarted) is said so, not waited on.
func TestLoginRemoteHostForgot(t *testing.T) {
	old := remotePoll
	remotePoll = 20 * time.Millisecond
	defer func() { remotePoll = old }()
	c, _ := remoteHost(t)
	gone := goneCaller{c}
	a, _ := harness.Lookup("codex")
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), hops{host: func(context.Context) hostCaller { return gone }}, a, &out, &errb); code != 1 || !strings.Contains(errb.String(), "did it restart") {
		t.Fatalf("exit %d\n%s\n%s", code, out.String(), errb.String())
	}
}

// goneCaller starts sign-ins, then answers 404 for them.
type goneCaller struct{ httpCaller }

func (g goneCaller) Call(ctx context.Context, method, path string, body, out any) error {
	if method == "GET" {
		return &host.Error{Status: 404, Msg: "no such sign-in"}
	}
	return g.httpCaller.Call(ctx, method, path, body, out)
}

// flakyCaller fails its first n GETs the way a stopped host does.
type flakyCaller struct {
	httpCaller
	n *int32
}

func (f flakyCaller) Call(ctx context.Context, method, path string, body, out any) error {
	if method == "GET" && atomic.AddInt32(f.n, -1) >= 0 {
		return errors.New("dial unix host.sock: connect: no such file or directory")
	}
	return f.httpCaller.Call(ctx, method, path, body, out)
}

func TestLoginRemoteHostAway(t *testing.T) {
	oldP, oldG := remotePoll, remoteGrace
	remotePoll = 20 * time.Millisecond
	defer func() { remotePoll, remoteGrace = oldP, oldG }()
	a, _ := harness.Lookup("codex")

	// Away for a few reads: waited out, the sign-in still finishes.
	remoteGrace = 5 * time.Second
	c, _ := remoteHost(t)
	n := int32(3)
	var out, errb bytes.Buffer
	if code := loginRemote(context.Background(), hops{host: func(context.Context) hostCaller { return flakyCaller{c, &n} }}, a, &out, &errb); code != 0 {
		t.Fatalf("brief: exit %d\n%s\n%s", code, out.String(), errb.String())
	}
	if strings.Count(errb.String(), "trying again") != 1 || !strings.Contains(errb.String(), "answers again") {
		t.Errorf("brief: stderr:\n%s", errb.String())
	}

	// Away for good: given up on after the grace, exit 1.
	remoteGrace = 100 * time.Millisecond
	n = 1 << 30
	out.Reset()
	errb.Reset()
	if code := loginRemote(context.Background(), hops{host: func(context.Context) hostCaller { return flakyCaller{c, &n} }}, a, &out, &errb); code != 1 || !strings.Contains(errb.String(), "can't reach afk host") {
		t.Fatalf("gone: exit %d\n%s\n%s", code, out.String(), errb.String())
	}
}
