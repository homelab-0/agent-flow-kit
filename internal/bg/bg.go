// Package bg keeps AFK's background runs: a task sent off to run on its
// own, in a worktree of its own, while you go on working. Each run is a
// job file; one supervisor process, started on demand and detached from
// the terminal, runs the jobs and writes how each one went, so closing
// AFK doesn't stop them.
package bg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Status is where a job is.
type Status string

const (
	Queued  Status = "queued"
	Running Status = "running"
	Done    Status = "done"
	Failed  Status = "failed"
	Stopped Status = "stopped"
)

// Ended says the job won't run again.
func (s Status) Ended() bool { return s == Done || s == Failed || s == Stopped }

// Recovery identifies a frozen input patch. No provider session is replayed.
type Recovery struct {
	Task   string `json:"task_id"`
	From   string `json:"previous_run"`
	Digest string `json:"patch_sha256"`
	Base   string `json:"base"`
}

// Job is one background run.
type Job struct {
	// ID is the run's id, the same as its run record's and worktree's.
	ID string `json:"id"`
	// Prompt is the task. It is kept here, in a private file, so the run
	// can start after afk bg has gone and so you can see what you asked.
	Prompt string `json:"prompt"`
	// Repo is the folder afk bg was run in, and Dir the run's copy of it
	// in its worktree.
	Repo string `json:"repo"`
	Dir  string `json:"dir"`
	// What afk bg was asked for. ModeGiven is whether --mode was given:
	// without it Mode is afk bg's default, which the repository's
	// permissions.default can tighten.
	Mode      string    `json:"mode"`
	ModeGiven bool      `json:"mode_given,omitempty"`
	Task      string    `json:"task,omitempty"`
	Harness   string    `json:"harness,omitempty"`
	Model     string    `json:"model,omitempty"`
	Effort    string    `json:"effort,omitempty"`
	Recovery  *Recovery `json:"recovery,omitempty"`
	// When is "reset" for a run queued to wait for a plan's window that
	// is about to reset with quota unused (afk queue add --when reset),
	// and "" for one that starts as soon as a plan has room.
	When string `json:"when,omitempty"`

	Status Status `json:"status"`
	// Waiting is why a queued run hasn't started: no plan has room for it
	// under limits.plan, or no window is about to reset.
	Waiting string `json:"waiting,omitempty"`
	// Pool is the plan the run counts against under limits.plan: the one
	// its route draws on. AvoidPools and OnlyPools are what its route was
	// kept to when it started, which a retry on another route keeps to
	// too.
	Pool       string   `json:"pool,omitempty"`
	AvoidPools []string `json:"avoid_pools,omitempty"`
	OnlyPools  []string `json:"only_pools,omitempty"`

	Created string `json:"created"`
	Started string `json:"started,omitempty"`
	Ended   string `json:"ended,omitempty"`
	// PID is the supervisor running the job, and Supervisor its own id:
	// a pid can be handed out again, so the id is what tells one
	// supervisor from the next.
	PID        int    `json:"pid,omitempty"`
	Supervisor string `json:"supervisor,omitempty"`
	// How it went.
	Route  engine.Route `json:"route,omitzero"`
	Exit   int          `json:"exit,omitempty"`
	Error  string       `json:"error,omitempty"`
	Answer string       `json:"answer,omitempty"`
	// Branch is where its changes wait (afk/<id>), and Files the files
	// it changed; both empty when it changed nothing.
	Branch string   `json:"branch,omitempty"`
	Files  []string `json:"files,omitempty"`
}

// Dir is where the jobs are kept: <state>/bg.
func Dir(state string) string { return filepath.Join(state, "bg") }

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func jobPath(dir, id string) string  { return filepath.Join(dir, id+".json") }
func stopPath(dir, id string) string { return filepath.Join(dir, id+".stop") }

// Save writes the job, privately (it holds the prompt and the answer).
func Save(dir string, j Job) error {
	if !validID.MatchString(j.ID) {
		return fmt.Errorf("%q is not a run id", j.ID)
	}
	// Older supervisors must never dispatch a job without checking its
	// input and plan. They only start jobs whose disk status is "queued".
	if j.Recovery != nil && j.Status == Queued {
		j.Status = "queued-recovery"
	}
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteFile(jobPath(dir, j.ID), append(b, '\n'))
}

// ErrNoJob is a run id with no background run.
var ErrNoJob = errors.New("no background run")

// Load reads one job.
func Load(dir, id string) (Job, error) {
	if !validID.MatchString(id) {
		return Job{}, fmt.Errorf("%q is not a run id", id)
	}
	b, err := os.ReadFile(jobPath(dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return Job{}, fmt.Errorf("%w %s (afk bg list shows them)", ErrNoJob, id)
	}
	if err != nil {
		return Job{}, err
	}
	var j Job
	if err := json.Unmarshal(b, &j); err != nil {
		return Job{}, fmt.Errorf("the background run %s can't be read: %v", id, err)
	}
	if j.Status == "queued-recovery" {
		if j.Recovery == nil {
			return Job{}, fmt.Errorf("missing recovery details for %s", id)
		}
		j.Status = Queued
	}
	return j, nil
}

// List reads every job, newest first. A job that can't be read is left
// out.
func List(dir string) ([]Job, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() || id == supervisorName {
			continue
		}
		if j, err := Load(dir, id); err == nil {
			out = append(out, j)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Created > out[b].Created })
	return out, nil
}

// RequestStop asks the supervisor to stop a job. It takes effect within
// a second; a job not yet started never starts.
func RequestStop(dir, id string) error {
	if !validID.MatchString(id) {
		return fmt.Errorf("%q is not a run id", id)
	}
	return statefile.WriteFile(stopPath(dir, id), []byte("stop\n"))
}

func stopAsked(dir, id string) bool {
	_, err := os.Stat(stopPath(dir, id))
	return err == nil
}

// Remove forgets an ended job: its file, with the prompt and the answer.
// Its run record and any worktree are left as they are.
func Remove(dir, id string) error {
	j, err := Load(dir, id)
	if err != nil {
		return err
	}
	shown := Shown(dir, j)
	if !shown.Status.Ended() {
		return fmt.Errorf("%s is still %s; afk bg stop %s first", id, shown.Status, id)
	}
	if j.Status == Running {
		// Lost with its supervisor: the next supervisor marks it failed,
		// and one running now may be about to; let it, rather than have
		// it write the file back after this removes it.
		if _, ok := SupervisorPID(dir); ok {
			return fmt.Errorf("%s was lost with its supervisor, and the one running now is putting it away; try again in a moment", id)
		}
	}
	_ = os.Remove(stopPath(dir, id))
	return os.Remove(jobPath(dir, id))
}

// Shown is the job as it is now: a job left running by a supervisor that
// is gone is shown as failed (and marked so the next time a supervisor
// looks).
func Shown(dir string, j Job) Job {
	if j.Status != Running {
		return j
	}
	if _, token, ok := supervisor(dir); !ok || token != j.Supervisor {
		j.Status, j.Error = Failed, lostError
	}
	return j
}

// lostError is a run whose supervisor ended before it did.
const lostError = "AFK's background supervisor stopped while this ran"

// Stamp is the time format of a job's times.
func Stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// --- the supervisor ---

const supervisorName = "supervisor"

func lockPath(dir string) string { return filepath.Join(dir, supervisorName+".lock") }

// SupervisorPID reports the supervisor's pid, when one holds the folder.
// The folder is held by a lock the system drops when the supervisor's
// process ends, so a pid left by a dead one, or reused by another
// process, never counts.
func SupervisorPID(dir string) (int, bool) {
	pid, _, ok := supervisor(dir)
	return pid, ok
}

// supervisor is the pid and id of the supervisor holding the folder.
func supervisor(dir string) (int, string, bool) {
	f, err := os.OpenFile(lockPath(dir), os.O_RDWR, 0)
	if err != nil {
		return 0, "", false
	}
	defer f.Close()
	if tryLock(f) {
		unlock(f)
		return 0, "", false
	}
	b := make([]byte, 128)
	n, _ := f.ReadAt(b, 0)
	var pid int
	var token string
	_, _ = fmt.Sscan(strings.TrimSpace(string(b[:n])), &pid, &token)
	return pid, token, true
}

// claim makes this process the supervisor, holding the folder's lock
// until release. It returns nil when another supervisor holds it: two
// would start each job twice.
func claim(dir, token string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath(dir), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Someone looking to see whether a supervisor runs holds the lock for
	// a moment; that is no supervisor, so try again briefly.
	locked := tryLock(f)
	for try := 0; !locked && try < 10; try++ {
		time.Sleep(20 * time.Millisecond)
		locked = tryLock(f)
	}
	if !locked {
		f.Close()
		return nil, nil
	}
	// The pid is for people and afk bg's messages; the lock is what
	// counts.
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(fmt.Sprintf("%d %s\n", os.Getpid(), token)), 0)
	return f, nil
}

func release(f *os.File) {
	if f == nil {
		return
	}
	unlock(f)
	f.Close()
}

// Runner runs one job and returns it as it ended. It is given the job
// marked running; ctx ends when the job is asked to stop.
type Runner func(ctx context.Context, j Job) Job

// Abandoner puts away what a job that didn't run to its end left: it is
// given the job as it ended (stopped before it started, lost with a
// supervisor, or failed in AFK itself) and returns it with anything it
// found, such as changes its worktree kept.
type Abandoner func(j Job) Job

// Admitter decides whether a queued job may start now. It is given the
// job, every job there is (the ones it started already marked running),
// and the runs started on each plan in the last hour. It returns the job
// to start, with the plan it counts against and the pools its route is
// kept to, or why it waits.
type Admitter func(ctx context.Context, j Job, jobs []Job, starts []Start) (Job, string)

// Supervisor runs the jobs in a folder.
type Supervisor struct {
	Dir     string
	Run     Runner
	Abandon Abandoner
	// Admit, when set, is asked before each job starts; a job it holds
	// back is asked about again after Recheck (default 30s).
	Admit   Admitter
	Recheck time.Duration
	// Poll is how often the jobs are looked at (default 500ms), and Idle
	// how long the supervisor stays once there is nothing to do (default
	// 2s).
	Poll, Idle time.Duration
	// Stay keeps the supervisor running when there is nothing to do, as
	// afk host does: it lets go of the folder only when ctx ends.
	Stay bool
	Log  func(format string, a ...any)
	Now  func() time.Time
}

// Serve claims the folder and runs its jobs until none is left (unless
// Stay is set), or ctx ends (which stops the running ones). It returns
// false at once when another supervisor holds the folder.
func (s *Supervisor) Serve(ctx context.Context) (bool, error) {
	token := newToken()
	held, err := claim(s.Dir, token)
	if err != nil || held == nil {
		return false, err
	}
	poll, idle := s.Poll, s.Idle
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	if idle <= 0 {
		idle = 2 * time.Second
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	logf := s.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var mu sync.Mutex
	running := map[string]context.CancelFunc{}
	// unsaved are runs that ended but whose end couldn't be written yet:
	// the write is tried again each pass, and until then the jobs are
	// seen as they ended, so a plan they held has room again.
	unsaved := map[string]Job{}
	var wg sync.WaitGroup
	// An admission ends with Serve, however Serve ends.
	actx, endAdmit := context.WithCancel(ctx)
	defer func() {
		endAdmit()
		mu.Lock()
		for _, c := range running {
			c()
		}
		mu.Unlock()
		wg.Wait()
		for _, out := range unsaved {
			if err := Save(s.Dir, out); err != nil {
				logf("%s: how it ended couldn't be saved: %v", out.ID, err)
			}
		}
		release(held)
	}()
	recheck := s.Recheck
	if recheck <= 0 {
		recheck = 30 * time.Second
	}
	starts := loadStarts(s.Dir, now())
	asked := map[string]time.Time{}
	// freed is set when a run ends: the jobs waiting are asked about
	// again at once, since a plan may have room now.
	var freed atomic.Bool
	// One job is asked about at a time, off this loop, so a slow check
	// (the plans' usage is read for it) never holds up a stop.
	type verdict struct {
		j    Job
		wait string
	}
	verdicts := make(chan verdict, 1)
	admitting := false
	quiet := time.Time{}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		// Before the jobs are read: a run that ends after this is seen
		// on the next pass.
		if freed.Swap(false) {
			clear(asked)
		}
		mu.Lock()
		for id, out := range unsaved {
			if err := Save(s.Dir, out); err == nil {
				delete(unsaved, id)
			}
		}
		mu.Unlock()
		jobs, err := List(s.Dir)
		if err != nil {
			logf("can't read the jobs: %v", err)
		}
		mu.Lock()
		for i := range jobs {
			if out, ok := unsaved[jobs[i].ID]; ok {
				jobs[i] = out
			}
		}
		mu.Unlock()
		// A finished admission. admitting stays set until its job has
		// started or been put away, so no other admission is asked about
		// with that job still shown as queued.
		var decided *verdict
		if err == nil {
			select {
			case v := <-verdicts:
				decided = &v
			default:
			}
		}
		// The running jobs first, so a stop is seen before any admission
		// is asked about; then the queued ones oldest first, so a slot
		// that frees goes to the job that has waited longest.
		sort.SliceStable(jobs, func(a, b int) bool {
			qa, qb := jobs[a].Status == Queued, jobs[b].Status == Queued
			if qa != qb {
				return qb
			}
			return qa && jobs[a].Created < jobs[b].Created
		})
		busy := false
		for i, j := range jobs {
			mu.Lock()
			cancel, mine := running[j.ID]
			mu.Unlock()
			switch {
			case mine:
				busy = true
				if stopAsked(s.Dir, j.ID) {
					cancel()
				}
			case j.Status == Queued:
				busy = true
				if stopAsked(s.Dir, j.ID) {
					j.Status, j.Ended, j.Error = Stopped, Stamp(now()), "stopped before it started"
					j = s.abandon(j)
					if err := Save(s.Dir, j); err != nil {
						logf("%s: %v", j.ID, err)
					}
					continue
				}
				if s.Admit != nil {
					if decided == nil || decided.j.ID != j.ID {
						if admitting {
							continue
						}
						if last, ok := asked[j.ID]; ok && now().Sub(last) < recheck {
							continue
						}
						asked[j.ID], admitting = now(), true
						seen := append([]Job(nil), jobs...)
						st := append([]Start(nil), lastHour(starts, now())...)
						wg.Add(1)
						go func(j Job) {
							defer wg.Done()
							out, wait := s.admit(actx, j, seen, st)
							verdicts <- verdict{out, wait}
						}(j)
						continue
					}
					v := *decided
					decided, admitting = nil, false
					if v.wait != "" {
						if j.Waiting != v.wait {
							j.Waiting = v.wait
							if err := Save(s.Dir, j); err != nil {
								logf("%s: %v", j.ID, err)
							}
						}
						continue
					}
					// Asked to stop while it was checked: the stop above
					// has put it away already.
					j = v.j
				}
				delete(asked, j.ID)
				j.Status, j.Started, j.PID, j.Supervisor, j.Waiting = Running, Stamp(now()), os.Getpid(), token, ""
				if err := Save(s.Dir, j); err != nil {
					logf("%s: can't be started: %v", j.ID, err)
					continue
				}
				// The jobs after this one are admitted with it running.
				jobs[i] = j
				if j.Pool != "" {
					starts = append(lastHour(starts, now()), Start{Pool: j.Pool, At: j.Started})
					if err := saveStarts(s.Dir, starts); err != nil {
						logf("the run starts can't be saved: %v", err)
					}
				}
				jctx, cancel := context.WithCancel(ctx)
				mu.Lock()
				running[j.ID] = cancel
				mu.Unlock()
				wg.Add(1)
				go func(j Job) {
					defer wg.Done()
					defer cancel()
					out := s.run(jctx, j)
					out.Ended = Stamp(now())
					// A reader holding the file open can make a replace fail
					// for a moment (Windows); the result is worth a retry.
					var err error
					for try := 0; try < 5; try++ {
						if err = Save(s.Dir, out); err == nil {
							break
						}
						time.Sleep(200 * time.Millisecond)
					}
					_ = os.Remove(stopPath(s.Dir, j.ID))
					mu.Lock()
					if err != nil {
						logf("%s: how it ended couldn't be saved yet: %v", j.ID, err)
						unsaved[j.ID] = out
					}
					delete(running, j.ID)
					mu.Unlock()
					freed.Store(true)
				}(j)
			case j.Status == Running && j.Supervisor != token:
				// Left by a supervisor that is gone: claim() made sure no
				// other one is alive.
				j.Status, j.Ended, j.Error = Failed, Stamp(now()), lostError
				j = s.abandon(j)
				if err := Save(s.Dir, j); err != nil {
					logf("%s: %v", j.ID, err)
				}
			}
		}
		if decided != nil {
			// Its job is gone or no longer queued: ask about it no more.
			delete(asked, decided.j.ID)
			admitting = false
		}
		if busy || s.Stay {
			quiet = time.Time{}
		} else if quiet.IsZero() {
			quiet = now()
		} else if now().Sub(quiet) >= idle {
			// Let go, then look once more: a job queued while this was
			// letting go saw a supervisor and started none.
			release(held)
			held = nil
			if more, _ := List(s.Dir); !queued(more) {
				return true, nil
			}
			if held, err = claim(s.Dir, token); err != nil || held == nil {
				return true, err
			}
			quiet = time.Time{}
		}
		select {
		case <-ctx.Done():
			return true, nil
		case <-tick.C:
		}
	}
}

func (s *Supervisor) run(ctx context.Context, j Job) (out Job) {
	out = j
	defer func() {
		if r := recover(); r != nil {
			out = j
			out.Status, out.Error = Failed, fmt.Sprintf("AFK failed running it: %v", r)
			out = s.abandon(out)
		}
	}()
	return s.Run(ctx, j)
}

// admit asks Admit about j. A panic in it holds the job back: the limits
// couldn't be checked.
func (s *Supervisor) admit(ctx context.Context, j Job, jobs []Job, starts []Start) (out Job, wait string) {
	defer func() {
		if r := recover(); r != nil {
			out, wait = j, fmt.Sprintf("AFK failed checking the plan limits (%v); it tries again shortly", r)
		}
	}()
	out, wait = s.Admit(ctx, j, jobs, starts)
	if wait == "" {
		// Admit decides the route's limits, never which job this is.
		out.ID, out.Prompt, out.Repo, out.Dir, out.Status = j.ID, j.Prompt, j.Repo, j.Dir, j.Status
	}
	return out, wait
}

func (s *Supervisor) abandon(j Job) (out Job) {
	if s.Abandon == nil {
		return j
	}
	defer func() {
		if r := recover(); r != nil {
			out = j
		}
	}()
	return s.Abandon(j)
}

func queued(jobs []Job) bool {
	for _, j := range jobs {
		if j.Status == Queued {
			return true
		}
	}
	return false
}

// CanRecover reports whether the active supervisor understands recovery.
func CanRecover(dir string) bool {
	_, token, held := supervisor(dir)
	return !held || strings.HasPrefix(token, "v2-")
}

func newToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "v2-" + hex.EncodeToString(b)
}
