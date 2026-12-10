package lease

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// alive says the pids in live run.
func alive(live ...int) Alive {
	return func(pid int, _ string) bool {
		for _, p := range live {
			if p == pid {
				return true
			}
		}
		return false
	}
}

func TestReleaseMarksOwnedModel(t *testing.T) {
	st := t.TempDir()
	l, err := Acquire(st, Lease{Engine: "llamacpp", URL: "http://127.0.0.1:9931", Model: "qwen", PID: 1, Owned: true, Action: Unload}, t0, 10*time.Minute, alive(1))
	if err != nil {
		t.Fatal(err)
	}
	if got := Live(st, alive(1)); len(got) != 1 || got[0].ID != l.ID {
		t.Fatalf("live = %+v", got)
	}
	m, ok, err := Release(st, l.ID, t0.Add(time.Minute), 10*time.Minute, alive())
	if err != nil || !ok {
		t.Fatalf("release: %v %v", ok, err)
	}
	if m.Action != Unload || !m.Due.Equal(t0.Add(11*time.Minute)) {
		t.Fatalf("mark = %+v", m)
	}
	if !Pending(st) {
		t.Fatal("a due unload should be pending")
	}
	if len(Leases(st)) != 0 {
		t.Fatal("the lease file stayed")
	}
}

func TestNotOwnedOrOffLeavesNoMark(t *testing.T) {
	st := t.TempDir()
	for _, c := range []struct {
		owned  bool
		action string
		idle   time.Duration
	}{{false, Unload, time.Minute}, {true, "", time.Minute}, {true, Unload, 0}} {
		l, _ := Acquire(st, Lease{URL: "http://127.0.0.1:1", Model: "m", PID: 1, Owned: c.owned, Action: c.action}, t0, c.idle, alive(1))
		if _, ok, _ := Release(st, l.ID, t0, c.idle, alive()); ok {
			t.Fatalf("%+v left a mark", c)
		}
	}
	if Pending(st) {
		t.Fatal("nothing should be pending")
	}
}

func TestOtherRunKeepsModel(t *testing.T) {
	st := t.TempDir()
	base := Lease{Engine: "lmstudio", URL: "http://127.0.0.1:1234", Model: "Qwen", PID: 1, Owned: true, Action: Unload}
	a, _ := Acquire(st, base, t0, time.Minute, alive(1, 2))
	b := base
	b.PID, b.Model = 2, "qwen" // the same model, named in another case
	b, _ = Acquire(st, b, t0, time.Minute, alive(1, 2))
	if _, ok, _ := Release(st, a.ID, t0, time.Minute, alive(2)); ok {
		t.Fatal("marked while another run holds the model")
	}
	if _, ok, _ := Release(st, b.ID, t0, time.Minute, alive()); !ok {
		t.Fatal("the last run should mark it")
	}
}

func TestMarkMakesNextRunOwnIt(t *testing.T) {
	st := t.TempDir()
	l, _ := Acquire(st, Lease{Engine: "ollama", URL: "http://127.0.0.1:11434", Model: "m", PID: 1, Owned: true, Action: Expire}, t0, time.Minute, alive(1))
	Release(st, l.ID, t0, time.Minute, alive())
	// Warm now, so the next run alone wouldn't own it: the mark says AFK
	// loaded it.
	l2, err := Acquire(st, Lease{Engine: "ollama", URL: "http://127.0.0.1:11434/", Model: "M", PID: 2}, t0.Add(30*time.Second), time.Minute, alive(2))
	if err != nil {
		t.Fatal(err)
	}
	if !l2.Owned || l2.Action != Expire {
		t.Fatalf("lease = %+v", l2)
	}
	if len(Read(st).Marks) != 0 {
		t.Fatal("the mark should go while the model is in use")
	}
}

func TestExpireMarkDropsWhenDue(t *testing.T) {
	st := t.TempDir()
	l, _ := Acquire(st, Lease{URL: "http://127.0.0.1:11434", Model: "m", PID: 1, Owned: true, Action: Expire}, t0, time.Minute, alive(1))
	Release(st, l.ID, t0, time.Minute, alive())
	if Pending(st) {
		t.Fatal("Ollama's own expiry needs no watcher")
	}
	l2, _ := Acquire(st, Lease{URL: "http://127.0.0.1:11434", Model: "m", PID: 2}, t0.Add(2*time.Minute), time.Minute, alive(2))
	if l2.Owned {
		t.Fatal("a mark past due is gone: Ollama unloaded it, so a warm model now is someone else's")
	}
}

func TestActUnloadsDueAndParksStopped(t *testing.T) {
	st := t.TempDir()
	mk := func(model, action string, pid int) string {
		l, _ := Acquire(st, Lease{Engine: "vllm", URL: "http://127.0.0.1:8000", Model: model, PID: pid, Owned: true, Action: action, Run: "afk-r"}, t0, 10*time.Minute, alive(pid))
		return l.ID
	}
	id := mk("a", Stop, 1)
	Release(st, id, t0, 10*time.Minute, alive())
	id = mk("b", Unload, 2)
	Release(st, id, t0.Add(5*time.Minute), 10*time.Minute, alive())
	var done []string
	do := func(m Mark) (*Parked, error) {
		done = append(done, m.Model)
		if m.Action == Stop {
			return &Parked{Engine: m.Engine, URL: m.URL, Models: []string{m.Model}, Run: m.Run, Recipe: "r", Again: []string{"--port", "8000"}}, nil
		}
		return nil, nil
	}
	next, err := Act(st, t0.Add(10*time.Minute), 10*time.Minute, alive(), do, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 1 || done[0] != "a" {
		t.Fatalf("acted on %v", done)
	}
	if !next.Equal(t0.Add(15 * time.Minute)) {
		t.Fatalf("next = %v", next)
	}
	p, ok := Find(st, func(p Parked) bool { return p.Run == "afk-r" })
	if !ok || p.Recipe != "r" {
		t.Fatalf("parked = %+v %v", p, ok)
	}
	// A failed action drops its mark and says why.
	var failed error
	next, _ = Act(st, t0.Add(16*time.Minute), 10*time.Minute, alive(), func(Mark) (*Parked, error) { return nil, errors.New("gone") }, func(_ Mark, err error) { failed = err })
	if failed == nil || !next.IsZero() || Pending(st) {
		t.Fatalf("failed=%v next=%v pending=%v", failed, next, Pending(st))
	}
	if err := Forget(st, func(p Parked) bool { return p.Run == "afk-r" }); err != nil {
		t.Fatal(err)
	}
	if _, ok := Find(st, func(Parked) bool { return true }); ok {
		t.Fatal("forgotten")
	}
}

func TestActSkipsModelInUseAndSweepsDeadRuns(t *testing.T) {
	st := t.TempDir()
	l, _ := Acquire(st, Lease{URL: "http://127.0.0.1:9931", Model: "m", PID: 1, Owned: true, Action: Unload}, t0, time.Minute, alive(1))
	// The run died without releasing: the watcher's sweep releases it.
	called := 0
	next, err := Act(st, t0.Add(30*time.Second), time.Minute, alive(), func(Mark) (*Parked, error) { called++; return nil, nil }, nil)
	if err != nil || called != 0 || !next.Equal(t0.Add(90*time.Second)) {
		t.Fatalf("called=%d next=%v err=%v", called, next, err)
	}
	if len(Leases(st)) != 0 {
		t.Fatalf("dead lease %s kept", l.ID)
	}
	// Used again before it was due: the mark goes, nothing is unloaded.
	Acquire(st, Lease{URL: "http://127.0.0.1:9931", Model: "m", PID: 2}, t0.Add(40*time.Second), time.Minute, alive(2))
	Act(st, t0.Add(5*time.Minute), time.Minute, alive(2), func(Mark) (*Parked, error) { called++; return nil, nil }, nil)
	if called != 0 {
		t.Fatal("unloaded a model in use")
	}
}

func TestSavePark(t *testing.T) {
	st := t.TempDir()
	p := Parked{Engine: "ollama", URL: "http://127.0.0.1:11434", Models: []string{"a"}, Install: "ollama", At: t0}
	if err := SavePark(st, p); err != nil {
		t.Fatal(err)
	}
	p.Models = []string{"a", "b"}
	SavePark(st, p)
	if d := Read(st); len(d.Parked) != 1 || len(d.Parked[0].Models) != 2 {
		t.Fatalf("parked = %+v", d.Parked)
	}
}

// Overlapping runs: the run that loaded the model ends first, and the
// one that found it warm lets it go when it ends.
func TestOwnershipPassesToRunStillOnIt(t *testing.T) {
	st := t.TempDir()
	a, _ := Acquire(st, Lease{Engine: "llamacpp", URL: "http://127.0.0.1:9931", Model: "m", PID: 1, Owned: true, Action: Unload}, t0, time.Minute, alive(1))
	b, _ := Acquire(st, Lease{Engine: "llamacpp", URL: "http://127.0.0.1:9931", Model: "m", PID: 2}, t0, time.Minute, alive(1, 2))
	if !b.Owned || b.Action != Unload {
		t.Fatalf("second run's lease = %+v", b)
	}
	// Even one that came in owned by nobody takes it over on the hand-off.
	c, _ := Acquire(st, Lease{URL: "http://127.0.0.1:1", Model: "x", PID: 3}, t0, time.Minute, alive(1, 2, 3))
	d, _ := Acquire(st, Lease{URL: "http://127.0.0.1:1", Model: "x", PID: 4, Owned: true, Action: Unload}, t0, time.Minute, alive(1, 2, 3, 4))
	if _, ok, _ := Release(st, d.ID, t0, time.Minute, alive(1, 2, 3)); ok {
		t.Fatal("marked while run 3 holds it")
	}
	if _, ok, _ := Release(st, c.ID, t0, time.Minute, alive(1, 2)); !ok {
		t.Fatal("run 3 ended last and should let it go")
	}
	if _, ok, _ := Release(st, a.ID, t0, time.Minute, alive(2)); ok {
		t.Fatal("marked while run 2 holds it")
	}
	if m, ok, _ := Release(st, b.ID, t0, time.Minute, alive()); !ok || m.Action != Unload {
		t.Fatalf("last run: %+v %v", m, ok)
	}
}

// A server is stopped only when no run uses it under any name.
func TestStopWaitsForEveryNameOnServer(t *testing.T) {
	st := t.TempDir()
	a, _ := Acquire(st, Lease{URL: "http://127.0.0.1:8000", Model: "org/model", PID: 1, Owned: true, Action: Stop, Run: "r"}, t0, time.Minute, alive(1))
	Acquire(st, Lease{URL: "http://127.0.0.1:8000", Model: "model-afk", PID: 2, Owned: true, Action: Stop, Run: "r"}, t0, time.Minute, alive(1, 2))
	if _, ok, _ := Release(st, a.ID, t0, time.Minute, alive(2)); ok {
		t.Fatal("marked a server another run uses")
	}
	DropMarks(st, func(Mark) bool { return true })
	if Pending(st) {
		t.Fatal("dropped")
	}
}

func TestRememberNeverWaits(t *testing.T) {
	st := t.TempDir()
	Remember(st, Parked{URL: "http://127.0.0.1:11434", Models: []string{"a"}, Install: "ollama"})
	if d := Read(st); len(d.Parked) != 1 {
		t.Fatalf("parked = %+v", d.Parked)
	}
}
