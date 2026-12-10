package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/lease"
	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// setupIdle points the idle code at a temp state, with local.idle at
// 10 minutes, and counts the idle watchers started.
func setupIdle(t *testing.T, f *fakeEngines) (*int, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	watches := 0
	oldNow, oldWatch, oldSet := idleNow, idleWatch, idleSettings
	idleNow = func() time.Time { return now }
	idleWatch = func() error { watches++; return nil }
	idleSettings = func(*core.Core) (time.Duration, bool, bool) { return 10 * time.Minute, false, true }
	t.Cleanup(func() { idleNow, idleWatch, idleSettings = oldNow, oldWatch, oldSet })
	return &watches, &now
}

func localRoute(eng, url, model, state string) engine.Route {
	return engine.Route{Harness: "claude", LaunchClass: router.LocalLaunch, Engine: eng, EngineURL: url, Model: model, ModelState: state}
}

func noteTo(buf *bytes.Buffer) func(string) {
	return func(s string) { buf.WriteString(s + "\n") }
}

// A model AFK loaded for a run is let go after local.idle: Ollama is
// told how long to keep it when the run ends. A model you loaded is
// left as it is.
func TestIdleOllamaKeepAlive(t *testing.T) {
	fo, url := newFakeOllama(t)
	fo.have["qwen3:8b"] = true
	f := setupEngines(t)
	watches, _ := setupIdle(t, f)
	var notes bytes.Buffer
	release, err := localLease(context.Background(), nil, localRoute("ollama", url, "qwen3:8b", "cold"), noteTo(&notes))
	if err != nil {
		t.Fatal(err)
	}
	fo.loaded["qwen3:8b"] = true // the run loaded it
	if live := lease.Live(f.e.State, leaseAlive); len(live) != 1 || !live[0].Owned || live[0].Action != lease.Expire {
		t.Fatalf("leases = %+v", live)
	}
	release()
	if len(fo.gens) != 1 || fo.gens[0]["keep_alive"] != "10m0s" || fo.gens[0]["prompt"] != "" {
		t.Fatalf("generate calls = %+v", fo.gens)
	}
	// Only while the run held it, to see it end if it were killed: the
	// wait after is Ollama's own.
	if *watches != 1 {
		t.Fatalf("watchers started: %d", *watches)
	}
	// Warm and never loaded by AFK: nothing is sent.
	release, _ = localLease(context.Background(), nil, localRoute("ollama", url, "qwen3:8b", "warm"), noteTo(&notes))
	// The mark from the first run says AFK loaded it, so this run owns it.
	release()
	if len(fo.gens) != 2 {
		t.Fatalf("a model AFK loaded (and still has its mark) is AFK's: %+v", fo.gens)
	}
	fo.have["mine:1b"], fo.loaded["mine:1b"] = true, true
	release, _ = localLease(context.Background(), nil, localRoute("ollama", url, "mine:1b", "warm"), noteTo(&notes))
	release()
	if len(fo.gens) != 2 {
		t.Fatalf("touched a model you loaded: %+v", fo.gens[2:])
	}
	// A card that said cold, while you loaded it since: yours.
	fo.have["late:1b"], fo.loaded["late:1b"] = true, true
	release, _ = localLease(context.Background(), nil, localRoute("ollama", url, "late:1b", "cold"), noteTo(&notes))
	release()
	if len(fo.gens) != 2 {
		t.Fatalf("touched a model you loaded after the card: %+v", fo.gens[2:])
	}
	// One Ollama unloaded meanwhile isn't loaded again by the keep_alive.
	delete(fo.loaded, "qwen3:8b")
	release, _ = localLease(context.Background(), nil, localRoute("ollama", url, "qwen3:8b", "cold"), noteTo(&notes))
	release()
	if len(fo.gens) != 2 {
		t.Fatalf("loaded an unloaded model: %+v", fo.gens[2:])
	}
	if notes.Len() != 0 {
		t.Fatalf("notes: %s", notes.String())
	}
}

// llama.cpp's router: the watcher unloads the model once due, and not
// while another run holds it.
func TestIdleLlamaUnload(t *testing.T) {
	var mu sync.Mutex
	var unloads []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/unload" {
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			unloads = append(unloads, b["model"])
			mu.Unlock()
			_, _ = io.WriteString(w, `{"success":true}`)
			return
		}
		if r.URL.Path == "/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen","status":{"value":"unloaded"}}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	f := setupEngines(t)
	watches, now := setupIdle(t, f)
	ctx := context.Background()
	r := localRoute("llamacpp", srv.URL, "qwen", "cold")
	release, err := localLease(ctx, nil, r, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	release()
	// One while the run held it (to see it end if it is killed), one
	// for the wait after.
	if *watches != 2 {
		t.Fatalf("watchers started: %d", *watches)
	}
	var logs bytes.Buffer
	logf := func(format string, a ...any) { logs.WriteString(strings.TrimSpace(format) + "\n") }
	act := func() time.Time {
		next, err := lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
			return idleDo(ctx, f.e, m, logf)
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	if next := act(); len(unloads) != 0 || !next.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("unloaded before due: %v next %v", unloads, next)
	}
	*now = now.Add(10 * time.Minute)
	if next := act(); len(unloads) != 1 || unloads[0] != "qwen" || !next.IsZero() {
		t.Fatalf("unloads %v next %v", unloads, next)
	}
}

// A server AFK started is stopped once idle and kept as stopped: routing
// still finds its model, and the next run on it starts it again the
// same way.
func TestIdleStopAndStartOnRoute(t *testing.T) {
	f, c := setupRun(t)
	_, now := setupIdle(t, f)
	markPulled(t, f)
	if _, errb, code := runLocal("run", "model-vllm", "-y", "--port", "18123"); code != 0 {
		t.Fatalf("run: %s", errb)
	}
	recs := localrun.Records(f.e.State)
	if len(recs) != 1 || strings.Join(recs[0].Again, " ") != "--port 18123 --runtime docker" {
		t.Fatalf("records = %+v", recs)
	}
	ctx := context.Background()
	r := localRoute("vllm", recs[0].URL(), "model-afk", "warm")
	release, err := localLease(ctx, nil, r, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if l := lease.Live(f.e.State, leaseAlive); len(l) != 1 || !l[0].Owned || l[0].Action != lease.Stop || l[0].Run != recs[0].Name {
		t.Fatalf("lease = %+v", l)
	}
	release()
	*now = now.Add(11 * time.Minute)
	if _, err := lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
		return idleDo(ctx, f.e, m, func(string, ...any) {})
	}, func(_ lease.Mark, err error) { t.Error(err) }); err != nil {
		t.Fatal(err)
	}
	if c.called("rm") == nil || len(localrun.Records(f.e.State)) != 0 {
		t.Fatalf("not stopped: %v", c.calls)
	}
	stopped := stoppedEngines(nil)
	if len(stopped) != 1 || stopped[0].Engine != "vllm" || stopped[0].Models[0] != "model-afk" {
		t.Fatalf("stopped = %+v", stopped)
	}
	// The next route to it starts it again, on the same port.
	r.EngineState, r.ModelState = "stopped", "cold"
	var notes bytes.Buffer
	release, err = localLease(ctx, nil, r, noteTo(&notes))
	if err != nil {
		t.Fatalf("%v: %s", err, notes.String())
	}
	defer release()
	recs = localrun.Records(f.e.State)
	if len(recs) != 1 || recs[0].Port != 18123 {
		t.Fatalf("not started again: %+v", recs)
	}
	if !strings.Contains(notes.String(), "starting model-vllm again") || !strings.Contains(notes.String(), "up after") {
		t.Fatalf("notes: %s", notes.String())
	}
	if len(stoppedEngines(nil)) != 0 {
		t.Fatal("still kept as stopped")
	}
}

func TestStartOnRouteOffAndFailure(t *testing.T) {
	f := setupEngines(t)
	setupIdle(t, f)
	p := lease.Parked{Engine: "vllm", URL: "http://127.0.0.1:1", Models: []string{"m"}, Run: "afk-x", Recipe: "x", Again: []string{"--port", "1"}}
	if err := lease.SavePark(f.e.State, p); err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	oldRun := idleRun
	idleRun = func(_ context.Context, args []string, _, stderr io.Writer) int {
		ran = append(ran, args)
		io.WriteString(stderr, "Pulling...\nafk local run: not enough GPU memory free\n")
		return 1
	}
	t.Cleanup(func() { idleRun = oldRun })
	r := localRoute("vllm", p.URL, "m", "cold")
	r.EngineState = "stopped"
	_, err := localLease(context.Background(), nil, r, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "not enough GPU memory free") {
		t.Fatalf("err = %v", err)
	}
	if len(ran) != 1 || strings.Join(ran[0], " ") != "x -y --port 1" {
		t.Fatalf("ran %v", ran)
	}
	if len(lease.Live(f.e.State, leaseAlive)) != 0 {
		t.Fatal("a run that didn't start kept its lease")
	}
	if len(stoppedEngines(nil)) != 0 {
		t.Fatal("a server that won't start still routes")
	}
	_ = lease.SavePark(f.e.State, p)
	idleSettings = func(*core.Core) (time.Duration, bool, bool) { return 10 * time.Minute, false, false }
	if _, err := localLease(context.Background(), nil, r, func(string) {}); err == nil || !strings.Contains(err.Error(), "start_on_route is off") {
		t.Fatalf("err = %v", err)
	}
}

// An engine AFK installed is remembered with its models while it runs;
// routing sees it as stopped only when it doesn't answer.
func TestRememberInstalledEngine(t *testing.T) {
	f := setupEngines(t)
	setupIdle(t, f)
	yes := true
	rememberEngines(f.e, []localengine.Info{
		{Name: "ollama", Engine: "ollama", URL: "http://127.0.0.1:11434", Running: true, ByAFK: true, Messages: &yes, Models: []string{"a"}},
		{Name: "lmstudio", Engine: "lmstudio", URL: "http://127.0.0.1:1234", Running: true, Messages: &yes, Models: []string{"b"}}, // not AFK's
	})
	found := []router.LocalEngine{{Engine: "ollama", URL: "http://localhost:11434/", Models: []string{"a", "c"}}}
	if got := stoppedEngines(found); len(got) != 0 {
		t.Fatalf("a running engine is not stopped: %+v", got)
	}
	got := stoppedEngines(nil)
	if len(got) != 1 || strings.Join(got[0].Models, ",") != "a,c" {
		t.Fatalf("stopped = %+v", got)
	}
	forgetEngine(f.e, "ollama")
	if len(stoppedEngines(nil)) != 0 {
		t.Fatal("forgotten engine still routes")
	}
}

func TestLocalIdleCmd(t *testing.T) {
	f := setupEngines(t)
	setupIdle(t, f)
	_ = lease.SavePark(f.e.State, lease.Parked{Engine: "vllm", URL: "http://127.0.0.1:8000", Models: []string{"m"}, Run: "afk-x", Recipe: "x"})
	out, errb, code := runLocal("idle")
	if code != 0 || !strings.Contains(out, "go after 10m with no run") || !strings.Contains(out, "afk local run x") {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	out, _, code = runLocal("idle", "--json")
	var doc map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil || doc["schema"] != "afk-local-idle/1" || doc["idle_seconds"] != 600.0 {
		t.Fatalf("json: %s", out)
	}
}

// A server you stop and start again yourself is yours: the wait AFK's
// run left on it goes, and nothing stops it later.
func TestIdleLeavesServerYouRestarted(t *testing.T) {
	f, c := setupRun(t)
	_, now := setupIdle(t, f)
	markPulled(t, f)
	if _, errb, code := runLocal("run", "model-vllm", "-y", "--port", "18124"); code != 0 {
		t.Fatalf("run: %s", errb)
	}
	rec := localrun.Records(f.e.State)[0]
	release, err := localLease(context.Background(), nil, localRoute("vllm", rec.URL(), "model-afk", "warm"), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !lease.Pending(f.e.State) {
		t.Fatal("no stop pending")
	}
	if _, errb, code := runLocal("stop", "model-vllm"); code != 0 {
		t.Fatal(errb)
	}
	if _, errb, code := runLocal("run", "model-vllm", "-y", "--port", "18124"); code != 0 {
		t.Fatal(errb)
	}
	if lease.Pending(f.e.State) {
		t.Fatal("the stop AFK's run left still waits on the server you started")
	}
	*now = now.Add(time.Hour)
	rms := 0
	for _, x := range c.calls {
		if len(x) > 1 && x[1] == "rm" {
			rms++
		}
	}
	lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
		return idleDo(context.Background(), f.e, m, func(string, ...any) {})
	}, nil)
	after := 0
	for _, x := range c.calls {
		if len(x) > 1 && x[1] == "rm" {
			after++
		}
	}
	if after != rms || len(localrun.Records(f.e.State)) != 1 {
		t.Fatal("stopped the server you started")
	}
}

func TestIdleText(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Minute: "10m", time.Hour: "1h", 90 * time.Second: "1m30s", 2*time.Hour + 30*time.Minute: "2h30m"} {
		if got := idleText(d); got != want {
			t.Errorf("idleText(%v) = %q", d, got)
		}
	}
}

// A run killed mid-task: the watcher sees it gone and, once idle, tells
// Ollama to let the model go a minute later (your own use would reset
// that), since nobody set its keep_alive.
func TestIdleKilledRunOllama(t *testing.T) {
	fo, url := newFakeOllama(t)
	fo.have["m:1b"], fo.loaded["m:1b"] = true, true
	f := setupEngines(t)
	_, now := setupIdle(t, f)
	_, err := lease.Acquire(f.e.State, lease.Lease{Engine: "ollama", URL: url, Model: "m:1b", PID: 999999, Ident: "ticks:1", Owned: true, Action: lease.Expire}, idleNow(), 10*time.Minute, func(int, string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if !lease.Watching(f.e.State, func(int, string) bool { return true }) {
		t.Fatal("the watcher has a run to watch")
	}
	act := func() {
		lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
			return idleDo(context.Background(), f.e, m, func(string, ...any) {})
		}, func(_ lease.Mark, err error) { t.Error(err) })
	}
	act() // pid 999999 is gone: the run ended now
	*now = now.Add(11 * time.Minute)
	act()
	if len(fo.gens) != 1 || fo.gens[0]["keep_alive"] != "1m0s" {
		t.Fatalf("keep_alive not set: %+v", fo.gens)
	}
}

// A lease whose holder's start time couldn't be read stays while its pid
// runs.
func TestLeaseAliveNoIdent(t *testing.T) {
	if !leaseAlive(os.Getppid(), "") {
		t.Error("a running pid with no ident was taken for gone")
	}
	if leaseAlive(0, "") {
		t.Error("pid 0 alive")
	}
}

// A cold card for an engine that can't say what it holds now: AFK
// doesn't take the model for its own.
func TestIdleUnreadableNotOwned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	f := setupEngines(t)
	setupIdle(t, f)
	var notes bytes.Buffer
	release, err := localLease(context.Background(), nil, localRoute("ollama", srv.URL, "m:1b", "cold"), noteTo(&notes))
	if err != nil {
		t.Fatal(err)
	}
	ls := lease.Leases(f.e.State)
	if len(ls) != 1 || ls[0].Owned {
		t.Errorf("leases %+v", ls)
	}
	release()
}

// local.vllm_sleep: a vLLM server AFK started in sleep mode is put to
// sleep once idle, not stopped, and the next run wakes it.
func TestVLLMSleepAndWake(t *testing.T) {
	f, c := setupRun(t)
	_, now := setupIdle(t, f)
	var mu sync.Mutex
	asleep := false
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/sleep":
			asleep = true
		case "/wake_up":
			asleep = false
		case "/is_sleeping":
			_, _ = io.WriteString(w, `{"is_sleeping":`+strconv.FormatBool(asleep)+`}`)
		}
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	rec := localrun.Record{Recipe: "model-vllm", Name: "afk-model-vllm", Runtime: localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}, ID: "c0ffee", Port: port, Served: "model-afk", StartedAt: idleNow().Add(-time.Hour), Sleep: true}
	if err := localrun.Save(f.e.State, rec); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := localRoute("vllm", rec.URL(), "model-afk", "warm")
	release, err := localLease(ctx, nil, r, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	release()
	*now = now.Add(11 * time.Minute)
	if _, err := lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
		return idleDo(ctx, f.e, m, func(string, ...any) {})
	}, func(_ lease.Mark, err error) { t.Error(err) }); err != nil {
		t.Fatal(err)
	}
	if !asleep || c.called("rm") != nil || len(localrun.Records(f.e.State)) != 1 || len(stoppedEngines(nil)) != 0 {
		t.Fatalf("not put to sleep: asleep %v calls %v", asleep, calls)
	}
	if got, _ := localrun.Find(f.e.State, rec.Name); got.SleptAt.IsZero() {
		t.Fatal("no mark that AFK put it to sleep")
	}
	var out bytes.Buffer
	if localIdleCmd(nil, &out, io.Discard) != 0 || !strings.Contains(out.String(), "Asleep (a route to its model wakes it):\n  model-vllm") {
		t.Errorf("idle: %s", out.String())
	}
	// The next run wakes it, and the wake is kept as its load time.
	r.EngineState, r.ModelState = "sleeping", "cold"
	var notes bytes.Buffer
	release, err = localLease(ctx, nil, r, noteTo(&notes))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if asleep || !strings.Contains(notes.String(), "waking model-vllm") || !strings.Contains(notes.String(), "awake after") {
		t.Fatalf("not woken: %s %v", notes.String(), calls)
	}
	if lt, ok := loadtime.Of(loadtime.Read(f.e.State), loadtime.Wake("vllm"), "model-afk"); !ok || lt.N != 1 {
		t.Errorf("wake not timed: %+v", lt)
	}
	if got, _ := localrun.Find(f.e.State, rec.Name); !got.SleptAt.IsZero() {
		t.Error("mark kept after the wake")
	}
	// Put to sleep some other way: AFK leaves it alone.
	asleep = true
	if _, ok := sleeperAt(f.e, rec.URL()); ok {
		t.Error("a server AFK didn't put to sleep counts as AFK's")
	}
	var quiet bytes.Buffer
	if err := wakeSleeper(ctx, f.e, r, noteTo(&quiet)); err != nil || !asleep || quiet.Len() != 0 {
		t.Errorf("woke a server AFK didn't put to sleep: %v %q", err, quiet.String())
	}
}

// A vLLM server that won't go to sleep is stopped as any other.
func TestVLLMSleepFailsStops(t *testing.T) {
	f, c := setupRun(t)
	_, now := setupIdle(t, f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sleep" {
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	rec := localrun.Record{Recipe: "model-vllm", Name: "afk-model-vllm", Runtime: localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}, ID: "afk-model-vllm", Port: port, Served: "model-afk", StartedAt: idleNow().Add(-time.Hour), Sleep: true}
	if err := localrun.Save(f.e.State, rec); err != nil {
		t.Fatal(err)
	}
	c.running["afk-model-vllm"] = true
	ctx := context.Background()
	release, err := localLease(ctx, nil, localRoute("vllm", rec.URL(), "model-afk", "warm"), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	release()
	*now = now.Add(11 * time.Minute)
	if _, err := lease.Act(f.e.State, idleNow(), 10*time.Minute, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
		return idleDo(ctx, f.e, m, func(string, ...any) {})
	}, func(_ lease.Mark, err error) { t.Error(err) }); err != nil {
		t.Fatal(err)
	}
	if c.called("rm") == nil || len(localrun.Records(f.e.State)) != 0 || len(stoppedEngines(nil)) != 1 {
		t.Fatalf("not stopped: %v", c.calls)
	}
}

// A wake whose answer is cut short isn't taken as done.
func TestVLLMPostCutShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, "{")
		if hj, ok := w.(http.Hijacker); ok {
			c, _, _ := hj.Hijack()
			_ = c.Close()
		}
	}))
	defer srv.Close()
	if err := vllmPost(context.Background(), srv.URL+"/wake_up"); err == nil {
		t.Fatal("a cut-short answer passed")
	}
}

// What sleeping freed is what waking takes back: with less free, AFK
// says so before trying.
func TestWakeRoom(t *testing.T) {
	gs := func(free ...int) []localrun.GPUMem {
		var out []localrun.GPUMem
		for i, f := range free {
			out = append(out, localrun.GPUMem{Index: i, TotalMiB: 32768, FreeMiB: f})
		}
		return out
	}
	if n := gpuFreed(gs(20000), gs(27168)); n != 7168<<20 {
		t.Errorf("freed %d", n>>20)
	}
	if gpuFreed(nil, gs(1)) != 0 || gpuFreed(gs(5, 5), gs(6)) != 0 {
		t.Error("freed from reads that don't match")
	}
	free := "3000"
	oldR, oldL := runRunner, runLookPath
	t.Cleanup(func() { runRunner, runLookPath = oldR, oldL })
	runLookPath = func(n string) (string, error) { return "/usr/bin/" + n, nil }
	runRunner = localrun.Runner{Out: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("0, 32768, " + free + "\n"), nil
	}}
	rec := localrun.Record{WakeNeed: 7168 << 20}
	if why := wakeRoom(context.Background(), rec); !strings.Contains(why, "takes back 7.0 GB of GPU memory and other programs leave 2.9 GB") {
		t.Errorf("short: %q", why)
	}
	free = "9000"
	if why := wakeRoom(context.Background(), rec); why != "" {
		t.Errorf("room: %q", why)
	}
	if wakeRoom(context.Background(), localrun.Record{}) != "" {
		t.Error("judged without a figure")
	}
}

// AFK stopped it for being idle: afk local stop forgets it, so no route
// starts it again.
func TestStopParked(t *testing.T) {
	f, _ := setupRun(t)
	setupIdle(t, f)
	if err := lease.Park(f.e.State, lease.Parked{Engine: "vllm", URL: "http://127.0.0.1:18123", Models: []string{"model-afk"}, Run: "afk-model-vllm", Recipe: "model-vllm"}); err != nil {
		t.Fatal(err)
	}
	out, errb, code := runLocal("stop", "model-vllm")
	if code != 0 || !strings.Contains(out, "stopped already") {
		t.Fatalf("stop: %d %s %s", code, out, errb)
	}
	if _, ok := lease.Find(f.e.State, func(lease.Parked) bool { return true }); ok {
		t.Error("still parked")
	}
}

// A stop while a route starts the server again waits for that start
// (which holds the run's claim until the server answers) and then stops it.
func TestStopWaitsForStartAgain(t *testing.T) {
	f, _ := setupRun(t)
	setupIdle(t, f)
	markPulled(t, f)
	if _, errb, code := runLocal("run", "model-vllm", "-y", "--port", "18125"); code != 0 {
		t.Fatalf("run: %s", errb)
	}
	rec := localrun.Records(f.e.State)[0]
	lk, err := startLock(context.Background(), f.e, rec.URL())
	if err != nil {
		t.Fatal(err)
	}
	release, err := localrun.Claim(f.e.State, rec.Name)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		release()
		lk.Release()
	}()
	start := time.Now()
	out, errb, code := runLocal("stop", "model-vllm")
	if code != 0 || !strings.Contains(out, "Stopped") {
		t.Fatalf("stop: %d %s %s", code, out, errb)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Error("stop didn't wait for the start")
	}
	if len(localrun.Records(f.e.State)) != 0 {
		t.Error("record kept")
	}
}
