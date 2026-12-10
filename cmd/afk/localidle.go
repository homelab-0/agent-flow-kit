package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/lease"
	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const localIdleUsage = `afk local idle [--json]

The local models AFK's runs hold now, the ones waiting out local.idle
before AFK unloads them, and the servers AFK stopped for being idle (a
route to one of their models starts it again).

A run on a local model holds it. When the last run on a model ends, AFK
lets it go after local.idle (10m unless you set it; "off" never): Ollama
unloads it itself (AFK sets its keep_alive), llama.cpp's router and LM
Studio are asked to unload it, and a server AFK started (afk local run)
is stopped. AFK only does this to a model it loaded (it was cold when the
run began) or a server it started; local.idle_others = on lets it unload
a model you loaded too. It never stops a server it didn't start.

local.start_on_route = off routes only to servers that run now; on (the
default), a model on a server AFK stopped, or on an engine AFK installed
that isn't running, can take a route and AFK starts it first.
`

// Tests replace these.
var (
	idleNow  = time.Now
	idleHTTP = &http.Client{Timeout: 10 * time.Second}
	// idleWatch starts the process that unloads idle models.
	idleWatch = startIdleWatch
	// idleSettings are the idle settings in effect.
	idleSettings = func(c *core.Core) (idle time.Duration, others, startOnRoute bool) {
		dir := c.Cwd
		if dir == "" {
			dir, _ = os.Getwd()
		}
		s, err := c.LoadSettings(dir)
		if err != nil {
			return config.DefaultIdle, false, true
		}
		return s.LocalIdle, s.LocalIdleOthers, s.LocalStartOnRoute
	}
)

func init() {
	core.StoppedEngines = stoppedEngines
	core.LocalLease = localLease
	core.CanWake = func(u string) bool {
		_, ok := sleeperAt(idleEnv(), u)
		return ok
	}
	core.WakeNeed = func(u string) int64 {
		rec, _ := sleeperAt(idleEnv(), u)
		return rec.WakeNeed
	}
}

func idleEnv() localengine.Env {
	_, e := engineOps()
	return e
}

// leaseAlive reports whether the AFK process that holds a lease still
// runs. One whose start time couldn't be read (ps timed out on a busy
// Mac) is alive while its pid runs: a reused pid keeps a model a little
// longer, which is safer than letting go of one a run still uses.
func leaseAlive(pid int, ident string) bool {
	if ident == "" {
		return pid == os.Getpid() || localengine.PIDRuns(pid)
	}
	return localengine.ProcessMayRun(pid, ident)
}

// stoppedEngines are the servers AFK stopped for being idle, and the
// engines AFK installed that it saw running before, for routing to pick
// even when they don't run (AFK starts them for the run). The models of
// an installed engine that answers are kept up to date here.
func stoppedEngines(found []router.LocalEngine) []router.LocalEngine {
	e := idleEnv()
	var out []router.LocalEngine
	for _, p := range lease.Read(e.State).Parked {
		if p.Install != "" {
			if i := slices.IndexFunc(found, func(f router.LocalEngine) bool { return router.SameLocalURL(f.URL, p.URL) }); i >= 0 {
				if f := found[i]; len(f.Models) > 0 && !slices.Equal(f.Models, p.Models) {
					p.Models, p.At = f.Models, idleNow().UTC()
					lease.Remember(e.State, p)
				}
				continue
			}
		}
		out = append(out, router.LocalEngine{Engine: p.Engine, URL: p.URL, Models: p.Models})
	}
	return out
}

// rememberEngines keeps the models of the running engines AFK installed,
// so a route can pick one of them after the engine stopped (a reboot, say)
// and AFK starts it.
func rememberEngines(e localengine.Env, infos []localengine.Info) {
	for _, in := range infos {
		if !in.ByAFK || !in.Running || len(in.Models) == 0 || in.Messages == nil || !*in.Messages || in.URL == "" {
			continue
		}
		lease.Remember(e.State, lease.Parked{Engine: in.Engine, URL: in.URL, Models: in.Models, Install: in.Name, At: idleNow().UTC()})
	}
}

// forgetEngine drops what AFK remembered of an engine it no longer has.
func forgetEngine(e localengine.Env, name string) {
	_ = lease.Forget(e.State, func(p lease.Parked) bool { return p.Install == name })
}

// forgetRun drops a stopped server once you stopped or ran it yourself,
// and any wait to stop it: a server you stop or start is yours to stop.
func forgetRun(e localengine.Env, name string) {
	_ = lease.Forget(e.State, func(p lease.Parked) bool { return p.Run == name })
	_ = lease.DropMarks(e.State, func(m lease.Mark) bool { return m.Run == name })
}

func parkedAt(e localengine.Env, u string) (lease.Parked, bool) {
	return lease.Find(e.State, func(p lease.Parked) bool { return router.SameLocalURL(p.URL, u) })
}

// idleAction is what AFK does with r's model once idle, and the run
// record of the server AFK started for it ("" when it didn't).
func idleAction(e localengine.Env, r engine.Route) (action, run string) {
	for _, rec := range localrun.Records(e.State) {
		if router.SameLocalURL(rec.URL(), r.EngineURL) {
			if rec.Keep {
				return "", "" // started with --keep: it stays
			}
			return lease.Stop, rec.Name
		}
	}
	if p, ok := parkedAt(e, r.EngineURL); ok && p.Run != "" {
		return lease.Stop, p.Run
	}
	switch r.Engine {
	case "ollama":
		return lease.Expire, ""
	case "llamacpp", "lmstudio":
		return lease.Unload, ""
	}
	// A server that holds one model, and that AFK didn't start, is left.
	return "", ""
}

// loadedNow asks r's engine whether it has r's model loaded now; ok is
// false when it can't tell.
func loadedNow(ctx context.Context, r engine.Route) (loaded, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	switch r.Engine {
	case "ollama":
		ps, err := (localstore.Ollama{Base: r.EngineURL, Client: idleHTTP}).PS(ctx)
		if err != nil {
			return false, false
		}
		for _, x := range ps {
			if strings.EqualFold(x.Name, r.Model) || strings.EqualFold(x.Model, r.Model) || strings.EqualFold(x.Name, r.Model+":latest") {
				return true, true
			}
		}
		return false, true
	case "llamacpp":
		ms, err := (localstore.LlamaRouter{Base: r.EngineURL, Client: idleHTTP}).Models(ctx)
		if err != nil {
			return false, false
		}
		for _, m := range ms {
			if strings.EqualFold(m.ID, r.Model) {
				return m.Status == "loaded" || m.Status == "loading" || m.Status == "sleeping", true
			}
		}
		return false, true
	case "lmstudio":
		ms, err := (localstore.LMStudio{Base: r.EngineURL, Client: idleHTTP}).Models(ctx)
		if err != nil {
			return false, false
		}
		for _, m := range ms {
			for _, in := range m.Loaded {
				if strings.EqualFold(m.Key, r.Model) || strings.EqualFold(in.ID, r.Model) {
					return true, true
				}
			}
		}
		return false, true
	}
	return false, false
}

// answers reports whether an engine answers at u now.
func answers(ctx context.Context, u string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, found, _ := router.ProbeAt(ctx, idleHTTP, u)
	return found
}

// localLease holds r's model for one run: it starts the server first
// when AFK stopped it (or the engine AFK installed isn't running), and
// lets the model go after local.idle once the run ends.
func localLease(ctx context.Context, c *core.Core, r engine.Route, note func(string)) (func(), error) {
	e := idleEnv()
	idle, others, startOnRoute := idleSettings(c)
	action, run := idleAction(e, r)
	// Cold means AFK's run loads it: asked of the engine now, since the
	// route card may be minutes old (you may have loaded it meanwhile).
	// An engine that can't say is taken for holding it already: AFK lets
	// go only of what it knows it loaded (a server AFK starts for this run
	// is owned below, once started).
	cold := r.ModelState == "cold"
	if cold {
		if loaded, ok := loadedNow(ctx, r); !ok || loaded {
			cold = false
		}
	}
	owned := cold || run != "" || others
	l, err := lease.Acquire(e.State, lease.Lease{Engine: r.Engine, URL: r.EngineURL, Model: r.Model,
		PID: os.Getpid(), Ident: localengine.ProcessIdent(os.Getpid()), Owned: owned, Action: action, Run: run}, idleNow(), idle, leaseAlive)
	held := err == nil
	if err != nil {
		note("afk: AFK can't keep track of " + r.Model + " for this run (" + err.Error() + "), so it won't unload it afterwards")
	}
	release := func() {
		if held {
			releaseLease(e, l, idle, note)
		}
	}
	// A run that ended without letting go (AFK was killed) was let go
	// just now: its model may need the watcher.
	if held && (lease.Pending(e.State) || l.Owned && l.Action != "") {
		_ = idleWatch()
	}
	// A server AFK put to sleep wakes for the run.
	if err := wakeSleeper(ctx, e, r, note); err != nil {
		if held {
			_, _, _ = lease.Release(e.State, l.ID, idleNow(), 0, leaseAlive)
		}
		return nil, err
	}
	// Read after the lease: AFK may have stopped the server while this
	// run waited for it.
	p, parked := parkedAt(e, r.EngineURL)
	if !parked || answers(ctx, r.EngineURL) {
		return release, nil
	}
	drop := func() {
		if held {
			// Nothing ran: no wait to let anything go.
			_, _, _ = lease.Release(e.State, l.ID, idleNow(), 0, leaseAlive)
		}
	}
	if !startOnRoute {
		drop()
		return nil, errors.New("AFK stopped " + r.EngineURL + " after it sat idle, and local.start_on_route is off; afk local idle lists it")
	}
	started, err := startParked(ctx, e, p, note)
	if err != nil {
		drop()
		return nil, err
	}
	if started && held {
		// This run started it: AFK lets it go once idle.
		action, run = idleAction(e, r)
		if action != "" {
			if lease.Own(e.State, l.ID, action, run) == nil {
				l.Owned, l.Action, l.Run = true, action, run
				// Watched while this run lasts, in case it is killed.
				_ = idleWatch()
			}
		}
	}
	return release, nil
}

// releaseLease ends a run's hold on its model. The last run on a model
// AFK owns leaves it to go after idle: Ollama is told now (keep_alive),
// anything else is left to the idle watcher.
func releaseLease(e localengine.Env, l lease.Lease, idle time.Duration, note func(string)) {
	m, ok, err := lease.Release(e.State, l.ID, idleNow(), idle, leaseAlive)
	if err != nil || !ok {
		return
	}
	switch m.Action {
	case lease.Expire:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ollamaExpire(ctx, m, idle)
	case lease.Unload, lease.Stop:
		if err := idleWatch(); err != nil {
			note("afk: AFK couldn't start its idle watcher (" + err.Error() + "), so " + m.Model + " stays loaded")
		}
	}
}

// ollamaExpire sets how long Ollama keeps m's model now that no run
// needs it. Only a model Ollama still has loaded is touched: asking for
// one that isn't would load it.
func ollamaExpire(ctx context.Context, m lease.Mark, idle time.Duration) {
	o := localstore.Ollama{Base: m.URL, Client: idleHTTP}
	ps, err := o.PS(ctx)
	if err != nil {
		return
	}
	for _, x := range ps {
		if strings.EqualFold(x.Name, m.Model) || strings.EqualFold(x.Model, m.Model) || strings.EqualFold(x.Name, m.Model+":latest") {
			_, _ = o.Load(ctx, x.Name, 0, idle.String())
			return
		}
	}
}

// startLock is held while AFK starts or wakes the server at u, so two
// runs that pick it start it once. It is held as long as afk local run
// waits for a server, and a little more.
func startLock(ctx context.Context, e localengine.Env, u string) (*statefile.Lock, error) {
	lockDir := filepath.Join(e.State, "locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, err
	}
	id := strings.TrimRight(u, "/")
	if c, ok := router.CanonLocalURL(u); ok {
		id = c
	}
	h := sha256.Sum256([]byte(id))
	return acquireCtx(ctx, filepath.Join(lockDir, "start-"+hex.EncodeToString(h[:6])+".lock"), 35*time.Minute, 35*time.Minute)
}

// sleeperAt is the vLLM server AFK put to sleep at u.
func sleeperAt(e localengine.Env, u string) (localrun.Record, bool) {
	for _, rec := range localrun.Records(e.State) {
		if rec.Sleep && !rec.SleptAt.IsZero() && router.SameLocalURL(rec.URL(), u) {
			return rec, true
		}
	}
	return localrun.Record{}, false
}

// vllmHTTP asks vLLM to sleep or wake: either can take a while for a
// big model (its weights move between GPU and system memory), so the
// callers give each a deadline of its own (vllmWakeWait for a wake).
var vllmHTTP = &http.Client{}

// vllmWakeWait bounds a wake: vLLM measured seconds for big models, so
// a server still waking after this is stuck.
var vllmWakeWait = 5 * time.Minute

// vllmPost POSTs to one of vLLM's sleep endpoints.
func vllmPost(ctx context.Context, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := vllmHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, rerr := io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", u, resp.Status)
	}
	// vLLM answers once the move is done: an answer cut short (or past
	// the deadline) may not be.
	if rerr != nil {
		return fmt.Errorf("%s: %v", u, rerr)
	}
	return nil
}

// vllmSleeping asks a vLLM server whether it is asleep.
func vllmSleeping(ctx context.Context, base string) (asleep, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/is_sleeping", nil)
	if err != nil {
		return false, false
	}
	resp, err := idleHTTP.Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	var st struct {
		IsSleeping *bool `json:"is_sleeping"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st) != nil || st.IsSleeping == nil {
		return false, false
	}
	return *st.IsSleeping, true
}

// wakeSleeper wakes the vLLM server AFK put to sleep at r's engine, if
// it sleeps, and keeps how long that took for routing.
func wakeSleeper(ctx context.Context, e localengine.Env, r engine.Route, note func(string)) error {
	rec, ok := sleeperAt(e, r.EngineURL)
	if !ok {
		return nil
	}
	// Asleep or not known (a failed read): only a server that says it is
	// awake isn't woken. Waking an awake server changes nothing.
	if asleep, ok := vllmSleeping(ctx, rec.URL()); ok && !asleep {
		forgetSlept(e, rec)
		return nil
	}
	lk, err := startLock(ctx, e, rec.URL())
	if err != nil {
		return fmt.Errorf("another AFK run is waking %s: %v", rec.URL(), err)
	}
	defer lk.Release()
	if asleep, ok := vllmSleeping(ctx, rec.URL()); ok && !asleep {
		forgetSlept(e, rec)
		return nil // another run woke it meanwhile
	}
	// Waking takes back the memory sleeping freed: with other programs
	// holding it, vLLM fails (CUDA out of memory). Routing passes such a
	// server over; picked anyway (nothing else could take the run), AFK
	// says so and still tries, since the figure may count memory another
	// program let go of while the server went to sleep.
	if why := wakeRoom(ctx, rec); why != "" {
		note("afk: " + why + ", so waking " + rec.Recipe + " may fail")
	}
	note("afk: waking " + rec.Recipe + " (AFK put it to sleep after it sat idle)")
	start := time.Now()
	wctx, wcancel := context.WithTimeout(ctx, vllmWakeWait)
	err = vllmPost(wctx, strings.TrimRight(rec.URL(), "/")+"/wake_up")
	wcancel()
	if err != nil {
		if why := wakeRoom(ctx, rec); why != "" {
			err = fmt.Errorf("%v (%s)", err, why)
		}
		return fmt.Errorf("AFK couldn't wake %s: %v", rec.Recipe, err)
	}
	// It took the wake: only a server that still says it sleeps failed.
	// One that doesn't answer keeps its mark, and the next run wakes it.
	if asleep, ok := vllmSleeping(ctx, rec.URL()); ok && asleep {
		return fmt.Errorf("AFK asked %s to wake, but it says it still sleeps", rec.Recipe)
	} else if ok {
		forgetSlept(e, rec)
	}
	took := time.Since(start)
	_ = loadtime.Add(e.State, loadtime.Record{Engine: loadtime.Wake("vllm"), Model: r.Model, Seconds: loadSecs(took), Source: "wake", At: time.Now().UTC()})
	note("afk: " + rec.Recipe + " awake after " + loadtime.Text(took.Seconds()))
	return nil
}

// gpuFreed is the GPU memory, in bytes, freed between two nvidia-smi
// reads (0 when either is missing or the GPUs differ).
func gpuFreed(before, after []localrun.GPUMem) int64 {
	if len(before) == 0 || len(before) != len(after) {
		return 0
	}
	var freed int64
	for i := range before {
		if before[i].Index != after[i].Index {
			return 0
		}
		if d := after[i].FreeMiB - before[i].FreeMiB; d > 0 {
			freed += int64(d) << 20
		}
	}
	return freed
}

// wakeRoom says why rec can't wake now: the GPUs together lack the
// memory sleeping freed ("" when they have it, or nothing is known). A
// server across several GPUs takes back a share on each, so the sum is
// the lenient side: it never refuses a wake that would fit.
func wakeRoom(ctx context.Context, rec localrun.Record) string {
	if rec.WakeNeed <= 0 {
		return ""
	}
	gs := localrun.GPUMemory(ctx, runRunner, runLookPath)
	if len(gs) == 0 {
		return ""
	}
	free := 0
	for _, g := range gs {
		free += g.FreeMiB
	}
	if int64(free)<<20 >= rec.WakeNeed {
		return ""
	}
	return fmt.Sprintf("waking it takes back %.1f GB of GPU memory and other programs leave %.1f GB", float64(rec.WakeNeed)/(1<<30), float64(free)/1024)
}

// forgetSlept clears the mark that AFK put rec to sleep, once it is
// awake, if the record is still that server's.
func forgetSlept(e localengine.Env, rec localrun.Record) {
	// Under the record's claim, so an idle stop in another AFK can't
	// forget it between the read and the write.
	release, err := localrun.Claim(e.State, rec.Name)
	if err != nil {
		return
	}
	defer release()
	cur, ok := localrun.Find(e.State, rec.Name)
	if !ok || !cur.StartedAt.Equal(rec.StartedAt) || cur.SleptAt.IsZero() {
		return
	}
	cur.SleptAt, cur.WakeNeed = time.Time{}, 0
	_ = localrun.Save(e.State, cur)
}

// startParked starts the server AFK stopped (or the engine AFK
// installed) and waits for it, saying so. One start of a server runs at
// a time: a run that waited for another's start finds it up and starts
// nothing (started false).
func startParked(ctx context.Context, e localengine.Env, p lease.Parked, note func(string)) (started bool, err error) {
	lk, err := startLock(ctx, e, p.URL)
	if err != nil {
		return false, fmt.Errorf("another AFK run is starting %s: %v", p.URL, err)
	}
	defer lk.Release()
	if answers(ctx, p.URL) {
		return false, nil
	}
	// afk local stop may have forgotten it while this run waited.
	if p.Run != "" {
		q, ok := lease.Find(e.State, func(q lease.Parked) bool { return q.Run == p.Run && router.SameLocalURL(q.URL, p.URL) })
		if !ok {
			return false, fmt.Errorf("AFK no longer starts %s for routes (afk local stop forgot it, a start failed, or it now runs on another port); afk local run %s starts it", p.Recipe, p.Recipe)
		}
		p = q
	}
	var buf bytes.Buffer
	start := idleNow()
	switch {
	case p.Run != "":
		note("afk: starting " + p.Recipe + " again (AFK stopped it after it sat idle); loading it can take a few minutes")
		args := append([]string{p.Recipe, "-y"}, p.Again...)
		if code := idleRun(ctx, args, io.Discard, &buf); code != 0 && !answers(ctx, p.URL) {
			if ctx.Err() != nil {
				// The run gave up (its route was cancelled): the server is
				// still AFK's to start next time, unless it runs now.
				if _, ok := localrun.Find(e.State, p.Run); !ok {
					_ = lease.SavePark(e.State, p)
				}
				if l := lastLine(buf.String()); strings.Contains(l, "couldn't remove") {
					return false, fmt.Errorf("%w (%s)", ctx.Err(), l)
				}
				return false, ctx.Err()
			}
			// Routing would pick it again and again: it is left to you.
			forgetRun(e, p.Run)
			return false, fmt.Errorf("AFK couldn't start %s again (%s), so routing leaves it out until you start it (afk local run %s)", p.Recipe, lastLine(buf.String()), p.Recipe)
		}
		forgetRun(e, p.Run)
	case p.Install != "":
		if err := ctx.Err(); err != nil {
			return false, err
		}
		note("afk: starting " + p.Install + " (AFK installed it and it wasn't running)")
		if code := idleEngineStart(p.Install, &buf); code != 0 && !answers(ctx, p.URL) {
			forgetEngine(e, p.Install)
			return false, fmt.Errorf("AFK couldn't start %s (%s), so routing leaves it out until it runs again (afk local engine start %s)", p.Install, lastLine(buf.String()), p.Install)
		}
		wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		for !answers(wctx, p.URL) {
			select {
			case <-wctx.Done():
				return true, fmt.Errorf("%s didn't answer at %s within 2 minutes of starting", p.Install, p.URL)
			case <-time.After(time.Second):
			}
		}
	default:
		return false, errors.New("AFK doesn't know how to start the server at " + p.URL)
	}
	note("afk: up after " + idleNow().Sub(start).Round(time.Second).String())
	return true, nil
}

// acquireCtx takes the lock at path, waiting up to wait, unless ctx ends
// first.
func acquireCtx(ctx context.Context, path string, wait, stale time.Duration) (*statefile.Lock, error) {
	end := time.Now().Add(wait)
	for {
		lk, err := statefile.Acquire(path, 0, stale)
		if err == nil || time.Now().After(end) {
			return lk, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Tests replace these.
var (
	idleRun = func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		return localRunCmdCtx(ctx, "run", args, stdout, stderr)
	}
	idleEngineStart = func(name string, w io.Writer) int { return localEngineCmd([]string{"start", name}, w, w) }
)

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	l = strings.TrimPrefix(l, "afk local run: ")
	l = strings.TrimPrefix(l, "afk local engine start: ")
	if l == "" {
		return "it said nothing"
	}
	return l
}

// startIdleWatch starts the idle watcher in the background; one already
// running keeps the job and the new one leaves at once.
func startIdleWatch() error {
	exe, err := bgExe()
	if err != nil {
		return err
	}
	e := idleEnv()
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(e.State, "idle-watch.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 1<<20 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	logf, err := os.OpenFile(logPath, flags, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(exe, "local", "idle", "_watch")
	cmd.Stdout, cmd.Stderr = logf, logf
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func localIdleCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range argv {
		switch a {
		case "_watch":
			return idleWatchCmd(stderr)
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Fprint(stdout, localIdleUsage)
			return 0
		default:
			fmt.Fprintf(stderr, "afk local idle: unknown option %q\n\n%s", a, localIdleUsage)
			return 2
		}
	}
	e := idleEnv()
	idle, others, startOnRoute := idleSettings(core.New())
	live := lease.Live(e.State, leaseAlive)
	d := lease.Read(e.State)
	// The vLLM servers AFK put to sleep (local.vllm_sleep).
	asleep := []string{}
	for _, rec := range localrun.Records(e.State) {
		if !rec.Sleep || rec.SleptAt.IsZero() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if s, _ := vllmSleeping(ctx, rec.URL()); s {
			asleep = append(asleep, rec.Recipe)
		}
		cancel()
	}
	if asJSON {
		if live == nil {
			live = []lease.Lease{}
		}
		if d.Marks == nil {
			d.Marks = []lease.Mark{}
		}
		if d.Parked == nil {
			d.Parked = []lease.Parked{}
		}
		return printHJSON(stdout, stderr, map[string]any{"schema": "afk-local-idle/1", "idle_seconds": idle.Seconds(), "idle_others": others,
			"start_on_route": startOnRoute, "held": live, "idle": d.Marks, "stopped": d.Parked, "asleep": asleep})
	}
	if idle == 0 {
		fmt.Fprintln(stdout, "local.idle = off: AFK leaves every model loaded after its runs.")
	} else {
		who := "the models AFK loaded and the servers it started"
		if others {
			who = "every model it ran on, and the servers it started"
		}
		fmt.Fprintf(stdout, "AFK lets %s go after %s with no run on them.\n", who, idleText(idle))
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "In use now:")
	if len(live) == 0 {
		fmt.Fprintln(stdout, "  nothing")
	}
	for _, l := range live {
		mine := "you loaded it, so AFK leaves it"
		if l.Owned && l.Action != "" {
			mine = "AFK lets it go " + idleText(idle) + " after the last run on it"
		} else if l.Owned {
			mine = "AFK can't unload this engine's model"
		}
		fmt.Fprintf(stdout, "  %s on %s (%s), since %s · %s\n", l.Model, engineLabel(l.Engine), l.URL, l.At.Local().Format("15:04"), mine)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Idle:")
	if len(d.Marks) == 0 {
		fmt.Fprintln(stdout, "  nothing")
	}
	now := idleNow()
	for _, m := range d.Marks {
		what := map[string]string{lease.Expire: "Ollama unloads it", lease.Unload: "AFK unloads it", lease.Stop: "AFK stops its server"}[m.Action]
		if rec, ok := localrun.Find(e.State, m.Run); ok && m.Action == lease.Stop && rec.Sleep {
			what = "AFK puts its server to sleep"
		}
		when := "in " + m.Due.Sub(now).Round(time.Second).String()
		if !now.Before(m.Due) {
			when = "now"
		}
		fmt.Fprintf(stdout, "  %s on %s, idle since %s · %s %s\n", m.Model, engineLabel(m.Engine), m.Since.Local().Format("15:04"), what, when)
	}
	if len(asleep) > 0 {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Asleep (a route to its model wakes it):")
		for _, n := range asleep {
			fmt.Fprintf(stdout, "  %s · vLLM, its weights in system memory\n", n)
		}
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Stopped (a route to one of their models starts it):")
	if len(d.Parked) == 0 {
		fmt.Fprintln(stdout, "  nothing")
	}
	for _, p := range d.Parked {
		how := ""
		switch {
		case p.Run != "":
			how = "afk local run " + p.Recipe + ", stopped by AFK at " + p.At.Local().Format("15:04")
		case p.Install != "":
			how = "the " + p.Install + " AFK installed, if it isn't running"
		}
		fmt.Fprintf(stdout, "  %s at %s · %s · %s\n", strings.Join(p.Models, ", "), p.URL, engineLabel(p.Engine), how)
	}
	if !startOnRoute {
		fmt.Fprintln(stdout, "\nlocal.start_on_route = off: routing leaves these out.")
	}
	return 0
}

func engineLabel(e string) string {
	if e == "" {
		return "an engine"
	}
	return e
}

// idleWatchCmd is the idle watcher: it acts on each idle mark once due,
// and leaves when none is left. Only one runs.
func idleWatchCmd(stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	e := idleEnv()
	logf := func(format string, a ...any) {
		fmt.Fprintln(stderr, time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
	}
	lockPath := filepath.Join(e.State, "locks", "idle-watch.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		logf("afk local idle: %v", err)
		return 1
	}
	for {
		lk, err := statefile.Acquire(lockPath, 0, 2*time.Minute)
		if err != nil {
			return 0 // another watcher has it
		}
		code := watchIdle(ctx, e, lk, logf)
		lk.Release()
		// A mark left just as this watcher was leaving, whose own watcher
		// found the lock taken: take it up.
		if code != 0 || ctx.Err() != nil || !lease.Watching(e.State, leaseAlive) {
			return code
		}
	}
}

func watchIdle(ctx context.Context, e localengine.Env, lk *statefile.Lock, logf func(string, ...any)) int {
	for {
		idle, _, _ := idleSettings(core.New())
		next, err := lease.Act(e.State, idleNow(), idle, leaseAlive, func(m lease.Mark) (*lease.Parked, error) {
			return idleDo(ctx, e, m, logf)
		}, func(m lease.Mark, err error) {
			logf("%s on %s: %v", m.Model, m.URL, err)
		})
		if err != nil {
			logf("afk local idle: %v", err)
			return 1
		}
		if next.IsZero() && !lease.Watching(e.State, leaseAlive) {
			return 0
		}
		wait := 30 * time.Second
		if !next.IsZero() {
			if d := time.Until(next) + time.Second; d < wait {
				wait = max(d, time.Second)
			}
		}
		lk.Touch()
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(wait):
		}
	}
}

// idleDo unloads an idle model, or stops the idle server AFK started.
// killedGrace is how long Ollama keeps a model of a killed run once
// AFK's idle wait is over.
const killedGrace = time.Minute

func idleDo(ctx context.Context, e localengine.Env, m lease.Mark, logf func(string, ...any)) (*lease.Parked, error) {
	// Each is bounded: the idle file is locked while AFK acts.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	if m.Action == lease.Stop {
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), 150*time.Second)
	}
	defer cancel()
	switch {
	case m.Action == lease.Stop:
		return idleStop(ctx, e, m, logf)
	case m.Engine == "ollama":
		// A run that was killed: nobody told Ollama when to let it go.
		// It goes a minute from now, unless something asks for it
		// meanwhile (your own use resets that, as on any release): a hard
		// unload could pull it from under you. Asking for one Ollama
		// doesn't have would load it, so only a listed one is told.
		o := localstore.Ollama{Base: m.URL, Client: idleHTTP}
		ps, err := o.PS(ctx)
		if err != nil {
			return nil, err
		}
		for _, x := range ps {
			if strings.EqualFold(x.Name, m.Model) || strings.EqualFold(x.Model, m.Model) || strings.EqualFold(x.Name, m.Model+":latest") {
				if _, err := o.Load(ctx, x.Name, 0, killedGrace.String()); err != nil {
					return nil, err
				}
				logf("told Ollama at %s to let %s go in %s (the run on it ended without letting go; idle since %s)", m.URL, m.Model, killedGrace, m.Since.Format(time.RFC3339))
			}
		}
		return nil, nil
	case m.Engine == "llamacpp":
		if err := (localstore.LlamaRouter{Base: m.URL, Client: idleHTTP}).Unload(ctx, m.Model); err != nil {
			return nil, err
		}
		logf("unloaded %s from llama.cpp at %s after it sat idle since %s", m.Model, m.URL, m.Since.Format(time.RFC3339))
		return nil, nil
	case m.Engine == "lmstudio":
		l := localstore.LMStudio{Base: m.URL, Client: idleHTTP}
		ms, err := l.Models(ctx)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, x := range ms {
			for _, in := range x.Loaded {
				if strings.EqualFold(x.Key, m.Model) || strings.EqualFold(in.ID, m.Model) {
					if err := l.Unload(ctx, in.ID); err != nil {
						return nil, err
					}
					n++
				}
			}
		}
		logf("unloaded %d copies of %s from LM Studio at %s after it sat idle since %s", n, m.Model, m.URL, m.Since.Format(time.RFC3339))
		return nil, nil
	}
	return nil, fmt.Errorf("AFK doesn't unload models from %s", engineLabel(m.Engine))
}

// idleStop stops the server AFK started for m's model and keeps it as
// stopped, with the options that start it the same way.
func idleStop(ctx context.Context, e localengine.Env, m lease.Mark, logf func(string, ...any)) (*lease.Parked, error) {
	release, err := localrun.Claim(e.State, m.Run)
	if err != nil {
		return nil, err
	}
	defer release()
	r, ok := localrun.Find(e.State, m.Run)
	if !ok || !router.SameLocalURL(r.URL(), m.URL) || r.StartedAt.After(m.Since) || r.Keep {
		return nil, nil // stopped, started again (by you) meanwhile, or kept
	}
	if r.Sleep {
		// Asleep, not stopped: its weights go to system memory and its GPU
		// memory is freed; the next run wakes it in seconds. One that
		// won't sleep (an older vLLM, no room in system memory) is
		// stopped as any other.
		// A minute at most, so the stop still has time.
		sctx, scancel := context.WithTimeout(ctx, time.Minute)
		before := localrun.GPUMemory(ctx, runRunner, runLookPath)
		err := vllmPost(sctx, strings.TrimRight(r.URL(), "/")+"/sleep?level=1")
		scancel()
		if err == nil {
			if asleep, _ := vllmSleeping(ctx, r.URL()); asleep {
				// Marked, so routing and the next run know AFK may wake it,
				// and what waking takes back.
				r.SleptAt = idleNow().UTC()
				r.WakeNeed = gpuFreed(before, localrun.GPUMemory(ctx, runRunner, runLookPath))
				if err := localrun.Save(e.State, r); err != nil {
					logf("couldn't note that %s sleeps (%v)", r.Name, err)
				}
				logf("put %s (%s) at %s to sleep after it sat idle since %s", r.Recipe, r.Name, r.URL(), m.Since.Format(time.RFC3339))
				return nil, nil
			}
			err = errors.New("it doesn't say it is asleep")
		}
		logf("couldn't put %s (%s) to sleep (%v), so AFK stops it", r.Recipe, r.Name, err)
	}
	if _, err := localrun.StopRecord(ctx, runRunner, r); err != nil {
		return nil, err
	}
	_ = localrun.Forget(e.State, r.Name)
	_ = os.RemoveAll(filepath.Join(localrun.Dir(e.State), "files", r.Name))
	again := r.Again
	if len(again) == 0 {
		// Started before AFK kept the options: the same port, and the
		// same way.
		again = []string{"--port", strconv.Itoa(r.Port)}
		if r.Runtime.Name == localrun.Native {
			again = append(again, "--native")
		} else if r.Runtime.Name != "" {
			again = append(again, "--runtime", r.Runtime.Name)
		}
	}
	models := []string{m.Model}
	if r.Served != "" && !strings.EqualFold(r.Served, m.Model) {
		models = append(models, r.Served)
	}
	logf("stopped %s (%s) at %s after it sat idle since %s", r.Recipe, r.Name, r.URL(), m.Since.Format(time.RFC3339))
	return &lease.Parked{Engine: m.Engine, URL: r.URL(), Models: models, Run: r.Name, Recipe: r.Recipe, Again: again, At: idleNow().UTC()}, nil
}
