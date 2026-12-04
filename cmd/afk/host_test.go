package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
)

func TestIsHostCommand(t *testing.T) {
	for _, argv := range [][]string{{"host"}, {"host", "start"}, {"host", "status", "--json"}, {"host", "--help"}, {"host", "install"}} {
		if !isHostCommand(argv) {
			t.Errorf("%q is a prompt", argv)
		}
	}
	for _, argv := range [][]string{{"host", "the", "docs"}, {"host", "--json", "start"}, {"hosting"}, {"host", "start", "it", "now"}} {
		if isHostCommand(argv) {
			t.Errorf("%q is the command", argv)
		}
	}
}

func TestTheHostServiceIsWrittenAndStarted(t *testing.T) {
	home := t.TempDir()
	paths := config.Paths{State: filepath.Join(home, "state")}
	var ran []string
	env := map[string]string{"PATH": `/opt/my "tools"/bin:/usr/bin:/100%`}
	svc := hostService{goos: "linux", home: home, paths: paths, getenv: func(k string) string { return env[k] },
		exe: func() (string, error) { return "/opt/afk dir/afk", nil },
		run: func(name string, args ...string) error {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return nil
		}}
	if svc.installed() {
		t.Fatal("installed before install")
	}
	if _, err := svc.install(); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", hostUnit))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="/opt/afk dir/afk" host`, `Environment="PATH=/opt/my \"tools\"/bin:/usr/bin:/100%%"`, "WantedBy=default.target", "Restart=on-failure"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit lacks %s:\n%s", want, unit)
		}
	}
	if strings.Join(ran, "|") != "systemctl --user daemon-reload|systemctl --user enable --now afk-host.service" {
		t.Errorf("ran %q", ran)
	}
	ran = nil
	if _, err := svc.uninstall(); err != nil || svc.installed() {
		t.Fatal(err)
	}
	if ran[0] != "systemctl --user disable --now afk-host.service" {
		t.Errorf("ran %q", ran)
	}

	mac := svc
	mac.goos = "darwin"
	ran = nil
	if _, err := mac.install(); err != nil {
		t.Fatal(err)
	}
	plist, _ := os.ReadFile(mac.file())
	if !strings.Contains(string(plist), "<string>/opt/my &#34;tools&#34;/bin:/usr/bin:/100%</string>") || !strings.Contains(string(plist), "<key>Label</key><string>dev.afk.host</string>") {
		t.Errorf("plist:\n%s", plist)
	}
	if !strings.HasPrefix(ran[len(ran)-1], "launchctl bootstrap gui/") {
		t.Errorf("ran %q", ran)
	}

	other := svc
	other.goos = "windows"
	if _, err := other.install(); err == nil || other.file() != "" {
		t.Error("installed a service on windows")
	}
}

// shortTemp is a temporary folder with a short path: a unix socket's path
// must stay under about 100 bytes.
func shortTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "afk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// The host answers on its socket, lists a run going on in AFK from its
// events, streams the events as they come, and leaves nothing behind.
func TestTheHostServesItsAPI(t *testing.T) {
	home := shortTemp(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "s"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "c"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "r"))
	t.Setenv("AFK_CONFIG", "")
	paths := config.PathsFor(home, os.Getenv)
	if _, err := config.SetKey(paths, "host.usage_every", "off", false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var logs bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- hostRun(ctx, &logs) }()
	var st hostState
	for i := 0; i < 200; i++ {
		var ok bool
		if st, ok = readHostState(paths); ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.PID != os.Getpid() || st.Socket != filepath.Join(home, "r", "afk", "host.sock") {
		t.Fatalf("state %+v\n%s", st, logs.String())
	}
	c := host.NewClient(st.Socket, "tui")
	var info map[string]any
	if err := c.Call(ctx, http.MethodGet, "/v1/afk/host", nil, &info); err != nil || info["schema"] != host.Schema {
		t.Fatalf("%v %v", info, err)
	}

	// A run in AFK, going on.
	w, err := runevents.Open(eventsDir(), "r-0f1e")
	if err != nil {
		t.Fatal(err)
	}
	w.Add(runevents.Event{Kind: runevents.Started, Where: "here"})
	w.Add(runevents.Event{Kind: runevents.Route, Harness: "claude", Model: "opus"})
	var runs struct {
		Runs []runItem `json:"runs"`
	}
	if err := c.Call(ctx, http.MethodGet, "/v1/afk/runs", nil, &runs); err != nil || len(runs.Runs) != 1 {
		t.Fatalf("%+v %v", runs, err)
	}
	if r := runs.Runs[0]; r.ID != "r-0f1e" || r.Status != "running" || r.Where != "here" || r.Harness != "claude" || !r.Events {
		t.Errorf("%+v", r)
	}

	// Its next events arrive on the stream.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://afk-host/v1/afk/events?run=r-0f1e", nil)
	res, err := hostHTTP(st.Socket).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got := make(chan runevents.Event, 4)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if l, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var e host.Event
				var re runevents.Event
				// The first two may come too, if the host saw the file
				// only once the stream was open.
				if json.Unmarshal([]byte(l), &e) == nil && json.Unmarshal(e.Data, &re) == nil && re.Seq > 2 {
					got <- re
				}
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	w.Add(runevents.Event{Kind: runevents.Step, Step: &runevents.StepInfo{Name: "Bash", Detail: "go test ./...", Status: "done"}})
	w.End(runevents.Done, 0, "")
	for _, want := range []string{runevents.Step, runevents.Ended} {
		select {
		case e := <-got:
			if e.Kind != want || e.Run != "r-0f1e" {
				t.Errorf("got %+v, want %s", e, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s event on the stream\n%s", want, logs.String())
		}
	}
	var one runView
	if err := c.Call(ctx, http.MethodGet, "/v1/afk/runs/r-0f1e", nil, &one); err != nil || one.Run.Status != "done" {
		t.Errorf("%+v %v", one, err)
	}
	if err := c.Call(ctx, http.MethodPost, "/v1/afk/runs/r-0f1e/stop", nil, nil); err == nil || !strings.Contains(err.Error(), "not a background run") {
		t.Errorf("stop: %v", err)
	}
	var audit struct {
		Entries []host.Entry `json:"entries"`
	}
	if err := c.Call(ctx, http.MethodGet, "/v1/afk/audit", nil, &audit); err != nil || len(audit.Entries) != 1 || audit.Entries[0].Who != "tui" || audit.Entries[0].Action != "run.stop" || audit.Entries[0].OK {
		t.Errorf("%+v %v", audit, err)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d\n%s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the host didn't stop")
	}
	if _, ok := readHostState(paths); ok {
		t.Error("host.json outlived it")
	}
	if _, err := os.Stat(st.Socket); err == nil {
		t.Error("the socket outlived it")
	}
}

func hostHTTP(sock string) *http.Client {
	c := host.NewClient(sock, "")
	return c.HTTP()
}

// A host.json left by a host that was killed says nothing runs, even when
// its pid now belongs to a live process: only the host's lock says one
// runs.
func TestAStaleHostFileIsNotAHost(t *testing.T) {
	state := t.TempDir()
	paths := config.Paths{State: state}
	b, _ := json.Marshal(hostState{PID: os.Getpid(), Socket: filepath.Join(state, "host.sock")})
	if err := os.WriteFile(hostStatePath(paths), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readHostState(paths); ok {
		t.Fatal("a stale host.json read as a running host")
	}
	if _, err := os.Stat(hostStatePath(paths)); err == nil {
		t.Error("the stale file was left")
	}
	lock, err := host.Lock(state)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Unlock(lock)
	_ = os.WriteFile(hostStatePath(paths), b, 0o600)
	if st, ok := readHostState(paths); !ok || st.PID != os.Getpid() {
		t.Error("a host holding its lock didn't read as running")
	}
}
