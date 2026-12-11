//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/signin"
)

// A stand-in codex: the device sign-in prints Codex's link and code;
// login status says signed in once the sign-in ran.
const fakeCodex = `#!/bin/sh
if [ "$1 $2" = "login status" ]; then
  [ -f "$HOME/signed" ] && { echo "Logged in using ChatGPT"; exit 0; }
  echo "Not logged in"; exit 1
fi
if [ "$1 $2" = "login --device-auth" ]; then
  printf '1. Open this link in your browser\n   \033[94mhttps://auth.openai.com/codex/device\033[0m\n2. Enter this one-time code (expires in 15 minutes)\n   ABCD-EFGH2\n'
  [ "$BROWSER" = "true" ] && [ -z "$DISPLAY" ] || { echo "a browser could open here"; exit 3; }
  sleep 0.3
  touch "$HOME/signed"
  exit 0
fi
exit 9
`

func TestSignInRelayAPI(t *testing.T) {
	home := shortTemp(t)
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o755)
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(fakeCodex), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "s"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "c"))
	t.Setenv("AFK_HARNESS_BIN_DIR", bin)
	t.Setenv("DISPLAY", ":0")
	t.Setenv("BROWSER", "firefox")

	api := &host.API{Audit: &host.Audit{Path: filepath.Join(home, "audit.ndjson")}, Machine: "m"}
	relay := signin.New()
	defer relay.Stop()
	signinRoutes(api, &hostDeps{home: home, machine: "m"}, relay)
	full := httptest.NewServer(api.Handler(host.StartRuns, "web", nil))
	defer full.Close()
	manage := httptest.NewServer(api.Handler(host.Manage, "web", nil))
	defer manage.Close()

	call := func(base, method, path string, body any, out any) int {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, base+path, rd)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if out != nil {
			json.NewDecoder(res.Body).Decode(out)
		}
		return res.StatusCode
	}

	// Lower control levels can't see or start a sign-in.
	if s := call(manage.URL, "GET", "/v1/afk/signin", nil, nil); s != http.StatusForbidden {
		t.Errorf("list at manage: %d", s)
	}
	if s := call(manage.URL, "POST", "/v1/afk/signin/codex/start", nil, nil); s != http.StatusForbidden {
		t.Errorf("start at manage: %d", s)
	}

	var list struct {
		CLIs []signinCLI `json:"clis"`
	}
	call(full.URL, "GET", "/v1/afk/signin", nil, &list)
	found := false
	for _, c := range list.CLIs {
		if c.CLI == "codex" {
			found = c.Installed && c.Kind == "device"
		}
		if c.CLI == "claude" && c.Kind != "paste" {
			t.Errorf("claude: %+v", c)
		}
	}
	if !found {
		t.Fatalf("codex not offered: %+v", list)
	}
	if s := call(full.URL, "POST", "/v1/afk/signin/pi/start", nil, nil); s != http.StatusBadRequest {
		t.Errorf("pi: %d", s)
	}

	var f signin.Flow
	if s := call(full.URL, "POST", "/v1/afk/signin/codex/start", nil, &f); s != 200 || f.ID == "" {
		t.Fatalf("start: %d %+v", s, f)
	}
	if s := call(full.URL, "POST", "/v1/afk/signin/codex/start", nil, nil); s != http.StatusConflict {
		t.Errorf("second start: %d", s)
	}
	deadline := time.Now().Add(5 * time.Second)
	sawCode := false
	for !f.State.Done() && time.Now().Before(deadline) {
		call(full.URL, "GET", "/v1/afk/signin/"+f.ID, nil, &f)
		if f.State == signin.Waiting {
			sawCode = f.Code == "ABCD-EFGH2" && f.Link == "https://auth.openai.com/codex/device"
			if s := call(full.URL, "POST", "/v1/afk/signin/"+f.ID+"/code", map[string]string{"code": "x"}, nil); s != http.StatusBadRequest {
				t.Errorf("code on a device sign-in: %d", s)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawCode || f.State != signin.SignedIn {
		t.Fatalf("end: %+v (saw code %v)", f, sawCode)
	}

	time.Sleep(50 * time.Millisecond)
	b, _ := os.ReadFile(filepath.Join(home, "audit.ndjson"))
	log := string(b)
	for _, want := range []string{`"signin.start"`, `"signin.end"`, "codex " + f.ID + " signed_in"} {
		if !strings.Contains(log, want) {
			t.Errorf("audit lacks %s:\n%s", want, log)
		}
	}
	if strings.Contains(log, "ABCD-EFGH2") || strings.Contains(log, "openai.com") {
		t.Errorf("the audit log holds the code or link:\n%s", log)
	}
}
