package host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheBusKeepsTheLastEvents(t *testing.T) {
	b := NewBus(3)
	for i := 0; i < 5; i++ {
		b.Publish(RunsChanged, "", nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	past, live := b.Follow(ctx, 1)
	if len(past) != 3 || past[0].ID != 3 || past[2].ID != 5 {
		t.Fatalf("%+v", past)
	}
	b.Publish(RunEvent, "r-01", map[string]int{"seq": 1})
	e := <-live
	if e.ID != 6 || e.Run != "r-01" || string(e.Data) != `{"seq":1}` {
		t.Errorf("%+v", e)
	}
	cancel()
	for range live {
	}
}

func TestNextReadComesBeforeAndAfterAReset(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if d := NextRead(now, 10*time.Minute, nil); d != 10*time.Minute {
		t.Errorf("no resets: %v", d)
	}
	r := now.Add(5 * time.Minute)
	if d := NextRead(now, 10*time.Minute, []time.Time{r}); d != 3*time.Minute {
		t.Errorf("before: %v", d)
	}
	// Inside the window before it: the next one is just after it.
	if d := NextRead(now, 10*time.Minute, []time.Time{now.Add(time.Minute)}); d != 2*time.Minute {
		t.Errorf("after: %v", d)
	}
	// Just too near for the reading before it: as soon as allowed.
	if d := NextRead(now, 10*time.Minute, []time.Time{now.Add(2*time.Minute + 10*time.Second)}); d != 30*time.Second {
		t.Errorf("near: %v", d)
	}
	if d := NextRead(now, 10*time.Minute, []time.Time{now.Add(-50 * time.Second)}); d != 10*time.Minute {
		t.Errorf("long past: %v", d)
	}
}

func TestTheAPIChecksLevelsAndAuditsChanges(t *testing.T) {
	dir := t.TempDir()
	a := &API{Bus: NewBus(0), Audit: &Audit{Path: filepath.Join(dir, AuditFile)}, Machine: "box"}
	a.Get("/v1/afk/thing", func(context.Context, *Request) (any, error) { return map[string]int{"n": 1}, nil })
	a.Do(http.MethodPost, "/v1/afk/thing/{id}/poke", "thing.poke", Manage, nil, func(_ context.Context, r *Request) (any, error) {
		if r.PathValue("id") == "bad" {
			return nil, Errorf(http.StatusConflict, "won't")
		}
		return map[string]bool{"ok": true}, nil
	})
	look := httptest.NewServer(a.Handler(Look, "web", nil))
	defer look.Close()
	res, err := http.Post(look.URL+"/v1/afk/thing/x/poke", "application/json", nil)
	if err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("look poked: %v %v", res.StatusCode, err)
	}
	res, _ = http.Get(look.URL + "/v1/afk/thing")
	if res.StatusCode != 200 || res.Header.Get("AFK-Machine") != "box" {
		t.Errorf("read: %d %v", res.StatusCode, res.Header)
	}
	res, _ = http.Get(look.URL + "/v1/afk/nothing")
	if res.StatusCode != 404 {
		t.Errorf("unknown: %d", res.StatusCode)
	}
	sock := httptest.NewServer(a.Handler(StartRuns, "cli", SocketWho))
	defer sock.Close()
	req, _ := http.NewRequest(http.MethodPost, sock.URL+"/v1/afk/thing/bad/poke", nil)
	req.Header.Set(WhoHeader, "tui")
	res, _ = http.DefaultClient.Do(req)
	if res.StatusCode != http.StatusConflict {
		t.Errorf("conflict: %d", res.StatusCode)
	}
	http.Post(sock.URL+"/v1/afk/thing/r-1/poke", "application/json", nil)
	got := a.Audit.Last(10)
	if len(got) != 2 || got[0].Target != "r-1" || !got[0].OK || got[0].Who != "cli" || got[1].Who != "tui" || got[1].OK || got[1].Error != "won't" {
		t.Errorf("%+v", got)
	}
	if fi, err := os.Stat(a.Audit.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("audit file %v %v", fi, err)
	}
}

func TestEventsStreamFromWhereTheClientLeftOff(t *testing.T) {
	a := &API{Bus: NewBus(0)}
	a.Bus.Publish(RunsChanged, "", nil)
	a.Bus.Publish(RunEvent, "r-02", nil)
	srv := httptest.NewServer(a.Handler(Look, "web", nil))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/afk/events?run=r-02", nil)
	req.Header.Set("Last-Event-ID", "0")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(err, res.Header)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Bus.Publish(RunEvent, "r-03", nil)
		a.Bus.Publish(RunEvent, "r-02", map[string]string{"kind": "ended"})
	}()
	sc := bufio.NewScanner(res.Body)
	var ids []string
	for sc.Scan() {
		if l, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			var e Event
			_ = json.Unmarshal([]byte(l), &e)
			ids = append(ids, e.Run)
			if len(ids) == 2 {
				break
			}
		}
	}
	if strings.Join(ids, ",") != "r-02,r-02" {
		t.Errorf("%v", ids)
	}
}

func TestTheSocketIsThisUsersAndOneAtATime(t *testing.T) {
	// Socket paths are short on macOS; a temp dir under /tmp keeps it so.
	dir, err := os.MkdirTemp("", "afkh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "afk", "host.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v %v", fi, err)
	}
	a := &API{Bus: NewBus(0)}
	a.Get("/v1/afk/host", func(context.Context, *Request) (any, error) { return map[string]string{"schema": Schema}, nil })
	srv := &http.Server{Handler: a.Handler(StartRuns, "cli", SocketWho)}
	go srv.Serve(ln)
	if _, err := Listen(path); err != ErrRunning {
		t.Errorf("second host: %v", err)
	}
	c := NewClient(path, "tui")
	if !c.Up(context.Background()) {
		t.Error("client can't reach it")
	}
	srv.Close()
	// A socket left behind is replaced.
	ln2, err := Listen(path)
	if err != nil {
		t.Fatalf("left socket: %v", err)
	}
	ln2.Close()
}

func TestSocketPath(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if p := SocketPath(env(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}), "/s"); p != "/run/user/1000/afk/host.sock" {
		t.Error(p)
	}
	if p := SocketPath(env(nil), "/s"); p != filepath.Join("/s", "host.sock") {
		t.Error(p)
	}
}

// A follower too slow to keep up is let go, and comes back for what it
// missed: none is lost without its knowing.
func TestASlowFollowerIsLetGo(t *testing.T) {
	b := NewBus(2000)
	_, live := b.Follow(context.Background(), 0)
	for i := 0; i < 600; i++ {
		b.Publish(RunsChanged, "", nil)
	}
	n := 0
	for range live {
		n++
	}
	if n == 0 || n >= 600 {
		t.Fatalf("got %d before it was let go", n)
	}
	past, _ := b.Follow(context.Background(), uint64(n))
	if len(past) != 600-n {
		t.Errorf("came back to %d of the %d it missed", len(past), 600-n)
	}
}

func TestOneHostHoldsTheLock(t *testing.T) {
	dir := t.TempDir()
	if Held(dir) {
		t.Fatal("held before anyone took it")
	}
	f, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !Held(dir) {
		t.Error("not held while a host holds it")
	}
	if _, err := Lock(dir); !errors.Is(err, ErrRunning) {
		t.Errorf("a second host took it: %v", err)
	}
	Unlock(f)
	if Held(dir) {
		t.Error("held after it was let go")
	}
}
