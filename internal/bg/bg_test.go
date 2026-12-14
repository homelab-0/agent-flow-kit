package bg

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"
)

func TestRecoveryNeedsNewSupervisor(t *testing.T) {
	dir := t.TempDir()
	held, err := claim(dir, "legacy")
	if err != nil || held == nil {
		t.Fatal(err)
	}
	defer release(held)
	if CanRecover(dir) {
		t.Fatal("legacy supervisor accepted")
	}
	j := Job{ID: "r-next", Status: Queued, Recovery: &Recovery{From: "r-parent"}}
	if err = Save(dir, j); err != nil {
		t.Fatal(err)
	}
	var old Job
	data, err := os.ReadFile(jobPath(dir, j.ID))
	if err != nil || json.Unmarshal(data, &old) != nil || old.Status == Queued {
		t.Fatal("old supervisor could dispatch recovery")
	}
	got, err := Load(dir, j.ID)
	if err != nil || got.Status != Queued || got.Recovery.From != "r-parent" {
		t.Fatal(got, err)
	}
}

func queue(t *testing.T, dir, id string) {
	t.Helper()
	if err := Save(dir, Job{ID: id, Prompt: "p " + id, Status: Queued, Created: Stamp(time.Now())}); err != nil {
		t.Fatal(err)
	}
}

func serve(t *testing.T, s *Supervisor) chan bool {
	t.Helper()
	if s.Poll == 0 {
		s.Poll = 10 * time.Millisecond
	}
	if s.Idle == 0 {
		s.Idle = 50 * time.Millisecond
	}
	done := make(chan bool, 1)
	go func() {
		ok, err := s.Serve(context.Background())
		if err != nil {
			t.Error(err)
		}
		done <- ok
	}()
	return done
}

func wait(t *testing.T, done chan bool) bool {
	t.Helper()
	select {
	case ok := <-done:
		return ok
	case <-time.After(10 * time.Second):
		t.Fatal("the supervisor didn't end")
		return false
	}
}

func TestTheSupervisorRunsEachJobOnceAndLeaves(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	queue(t, dir, "r-2")
	var mu sync.Mutex
	ran := map[string]int{}
	s := &Supervisor{Dir: dir, Run: func(_ context.Context, j Job) Job {
		mu.Lock()
		ran[j.ID]++
		mu.Unlock()
		if j.Status != Running || j.PID != os.Getpid() || j.Started == "" {
			t.Errorf("given %+v", j)
		}
		j.Status, j.Answer = Done, "did "+j.Prompt
		return j
	}}
	if !wait(t, serve(t, s)) {
		t.Fatal("it didn't claim the folder")
	}
	for _, id := range []string{"r-1", "r-2"} {
		j, err := Load(dir, id)
		if err != nil || j.Status != Done || j.Answer != "did p "+id || j.Ended == "" || ran[id] != 1 {
			t.Errorf("%s: %+v %v ran %d", id, j, err, ran[id])
		}
	}
	if _, ok := SupervisorPID(dir); ok {
		t.Error("the supervisor's file outlived it")
	}
}

func TestStopEndsARunningJobAndSkipsAQueuedOne(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	started := make(chan struct{})
	s := &Supervisor{Dir: dir, Run: func(ctx context.Context, j Job) Job {
		close(started)
		<-ctx.Done()
		j.Status = Stopped
		return j
	}}
	done := serve(t, s)
	<-started
	if err := RequestStop(dir, "r-1"); err != nil {
		t.Fatal(err)
	}
	wait(t, done)
	if j, _ := Load(dir, "r-1"); j.Status != Stopped {
		t.Errorf("running job: %+v", j)
	}

	queue(t, dir, "r-2")
	if err := RequestStop(dir, "r-2"); err != nil {
		t.Fatal(err)
	}
	s.Run = func(_ context.Context, j Job) Job { t.Error("a stopped job started"); return j }
	wait(t, serve(t, s))
	if j, _ := Load(dir, "r-2"); j.Status != Stopped {
		t.Errorf("queued job: %+v", j)
	}
}

func TestOneSupervisorAtATime(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	release := make(chan struct{})
	s := &Supervisor{Dir: dir, Run: func(_ context.Context, j Job) Job { <-release; j.Status = Done; return j }}
	done := serve(t, s)
	for i := 0; i < 200; i++ {
		if j, _ := Load(dir, "r-1"); j.Status == Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	other := &Supervisor{Dir: dir, Run: func(_ context.Context, j Job) Job { t.Error("ran twice"); return j }}
	if ok, err := other.Serve(context.Background()); ok || err != nil {
		t.Errorf("a second supervisor took the folder: %v %v", ok, err)
	}
	close(release)
	wait(t, done)
}

func TestARunLeftByADeadSupervisorIsFailed(t *testing.T) {
	dir := t.TempDir()
	// Its supervisor is gone: no process holds the folder's lock, whatever
	// pid the files name (this one's own, even).
	if err := Save(dir, Job{ID: "r-1", Status: Running, PID: os.Getpid(), Created: Stamp(time.Now())}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath(dir), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := SupervisorPID(dir); ok {
		t.Error("a pid in an unlocked file counted as a supervisor")
	}
	if j := Shown(dir, mustLoad(t, dir, "r-1")); j.Status != Failed {
		t.Errorf("shown as %s", j.Status)
	}
	// It can be forgotten before any supervisor has looked again.
	if err := Remove(dir, "r-1"); err != nil {
		t.Errorf("a lost run can't be removed: %v", err)
	}
	if err := Save(dir, Job{ID: "r-2", Status: Running, PID: os.Getpid(), Supervisor: "gone", Created: Stamp(time.Now())}); err != nil {
		t.Fatal(err)
	}
	abandoned := ""
	s := &Supervisor{Dir: dir, Run: func(_ context.Context, j Job) Job { t.Error("it ran again"); return j },
		Abandon: func(j Job) Job { abandoned = j.ID; j.Branch = "afk/" + j.ID; return j }}
	if !wait(t, serve(t, s)) {
		t.Fatal("a dead supervisor's file kept the folder")
	}
	if j := mustLoad(t, dir, "r-2"); j.Status != Failed || j.Error == "" || j.Branch != "afk/r-2" || abandoned != "r-2" {
		t.Errorf("%+v", j)
	}
}

func TestSupervisorPIDWhileServing(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	release := make(chan struct{})
	seen := make(chan int, 1)
	s := &Supervisor{Dir: dir, Run: func(_ context.Context, j Job) Job {
		pid, _ := SupervisorPID(dir)
		seen <- pid
		if got := Shown(dir, j); got.Status != Running {
			t.Errorf("a live run shown as %s", got.Status)
		}
		<-release
		j.Status = Done
		return j
	}}
	done := serve(t, s)
	if pid := <-seen; pid != os.Getpid() {
		t.Errorf("pid %d", pid)
	}
	close(release)
	wait(t, done)
}

func TestAPanickingRunFailsItsJobOnly(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	s := &Supervisor{Dir: dir, Run: func(context.Context, Job) Job { panic("boom") }}
	wait(t, serve(t, s))
	if j := mustLoad(t, dir, "r-1"); j.Status != Failed {
		t.Errorf("%+v", j)
	}
}

func TestRemoveOnlyWhatEnded(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	if err := Remove(dir, "r-1"); err == nil {
		t.Error("removed a queued job")
	}
	j := mustLoad(t, dir, "r-1")
	j.Status = Done
	if err := Save(dir, j); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir, "r-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, "r-1"); err == nil {
		t.Error("still there")
	}
	if _, err := Load(dir, "../x"); err == nil {
		t.Error("a path as an id")
	}
	queue(t, dir, "r-2")
	if fi, err := os.Stat(jobPath(dir, "r-2")); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("a job holds the prompt, so it is private: %v %v", fi.Mode(), err)
	}
}

func mustLoad(t *testing.T, dir, id string) Job {
	t.Helper()
	j, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestAStayingSupervisorTakesJobsQueuedLater(t *testing.T) {
	dir := t.TempDir()
	ran := make(chan string, 2)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Supervisor{Dir: dir, Stay: true, Poll: 10 * time.Millisecond, Idle: 20 * time.Millisecond, Run: func(_ context.Context, j Job) Job {
		ran <- j.ID
		j.Status = Done
		return j
	}}
	done := make(chan bool, 1)
	go func() {
		ok, _ := s.Serve(ctx)
		done <- ok
	}()
	// Well past Idle with nothing to do: it is still there.
	time.Sleep(100 * time.Millisecond)
	if _, ok := SupervisorPID(dir); !ok {
		t.Fatal("it left while idle")
	}
	queue(t, dir, "r-1")
	select {
	case id := <-ran:
		if id != "r-1" {
			t.Errorf("ran %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job queued later never ran")
	}
	cancel()
	if !wait(t, done) {
		t.Error("it didn't hold the folder")
	}
}
