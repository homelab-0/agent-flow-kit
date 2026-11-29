// Package bg keeps AFK's background runs: a task sent off to run on its
// own, in a worktree of its own, while you go on working. Each run is a
// job file; one supervisor process, started on demand and detached from
// the terminal, runs the jobs and writes how each one went, so closing
// AFK doesn't stop them.
package bg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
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
	// What afk bg was asked for.
	Mode    string `json:"mode"`
	Task    string `json:"task,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`

	Status  Status `json:"status"`
	Created string `json:"created"`
	Started string `json:"started,omitempty"`
	Ended   string `json:"ended,omitempty"`
	// PID is the supervisor running the job.
	PID int `json:"pid,omitempty"`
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
	if !j.Status.Ended() {
		return fmt.Errorf("%s is still %s; afk bg stop %s first", id, j.Status, id)
	}
	_ = os.Remove(stopPath(dir, id))
	return os.Remove(jobPath(dir, id))
}

// Shown is the job as it is now: a job left running by a supervisor that
// is gone is shown as failed (and marked so the next time a supervisor
// looks).
func Shown(j Job) Job {
	if (j.Status == Running || j.Status == Queued) && j.PID > 0 && !alive(j.PID) {
		j.Status = Failed
		j.Error = "AFK's background supervisor stopped while this ran"
	}
	return j
}

// Stamp is the time format of a job's times.
func Stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// --- the supervisor ---

const supervisorName = "supervisor"

// supervisorFile records the supervisor that holds the jobs.
type supervisorFile struct {
	PID     int    `json:"pid"`
	Started string `json:"started"`
}

func supervisorPath(dir string) string { return filepath.Join(dir, supervisorName+".json") }

// SupervisorPID reports the supervisor's pid, when one is alive.
func SupervisorPID(dir string) (int, bool) {
	b, err := os.ReadFile(supervisorPath(dir))
	if err != nil {
		return 0, false
	}
	var s supervisorFile
	if json.Unmarshal(b, &s) != nil || s.PID <= 0 || !alive(s.PID) {
		return 0, false
	}
	return s.PID, true
}

// claim makes this process the supervisor. It fails when another live one
// is: two would start each job twice.
func claim(dir string) (bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	for range 3 {
		f, err := os.OpenFile(supervisorPath(dir), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			b, _ := json.Marshal(supervisorFile{PID: os.Getpid(), Started: Stamp(time.Now())})
			_, werr := f.Write(b)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(supervisorPath(dir))
				return false, errors.Join(werr, cerr)
			}
			return true, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return false, err
		}
		if _, ok := SupervisorPID(dir); ok {
			return false, nil
		}
		// A supervisor that died left its file: take its place.
		_ = os.Remove(supervisorPath(dir))
	}
	return false, nil
}

func release(dir string) {
	b, err := os.ReadFile(supervisorPath(dir))
	if err != nil {
		return
	}
	var s supervisorFile
	if json.Unmarshal(b, &s) == nil && s.PID == os.Getpid() {
		_ = os.Remove(supervisorPath(dir))
	}
}

// Runner runs one job and returns it as it ended. It is given the job
// marked running; ctx ends when the job is asked to stop.
type Runner func(ctx context.Context, j Job) Job

// Supervisor runs the jobs in a folder.
type Supervisor struct {
	Dir string
	Run Runner
	// Poll is how often the jobs are looked at (default 500ms), and Idle
	// how long the supervisor stays once there is nothing to do (default
	// 2s).
	Poll, Idle time.Duration
	Log        func(format string, a ...any)
	Now        func() time.Time
}

// Serve claims the folder and runs its jobs until none is left, or ctx
// ends (which stops the running ones). It returns false at once when
// another supervisor holds the folder.
func (s *Supervisor) Serve(ctx context.Context) (bool, error) {
	ok, err := claim(s.Dir)
	if err != nil || !ok {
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
	var wg sync.WaitGroup
	defer func() {
		mu.Lock()
		for _, c := range running {
			c()
		}
		mu.Unlock()
		wg.Wait()
		release(s.Dir)
	}()
	quiet := time.Time{}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		jobs, err := List(s.Dir)
		if err != nil {
			logf("can't read the jobs: %v", err)
		}
		busy := false
		for _, j := range jobs {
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
					if err := Save(s.Dir, j); err != nil {
						logf("%s: %v", j.ID, err)
					}
					continue
				}
				j.Status, j.Started, j.PID = Running, Stamp(now()), os.Getpid()
				if err := Save(s.Dir, j); err != nil {
					logf("%s: can't be started: %v", j.ID, err)
					continue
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
					if err := Save(s.Dir, out); err != nil {
						logf("%s: how it ended couldn't be saved: %v", j.ID, err)
					}
					_ = os.Remove(stopPath(s.Dir, j.ID))
					mu.Lock()
					delete(running, j.ID)
					mu.Unlock()
				}(j)
			case j.Status == Running && j.PID != os.Getpid():
				// Left by a supervisor that is gone: claim() made sure no
				// other one is alive.
				j.Status, j.Ended, j.Error = Failed, Stamp(now()), "AFK's background supervisor stopped while this ran"
				if err := Save(s.Dir, j); err != nil {
					logf("%s: %v", j.ID, err)
				}
			}
		}
		if busy {
			quiet = time.Time{}
		} else if quiet.IsZero() {
			quiet = now()
		} else if now().Sub(quiet) >= idle {
			// Let go, then look once more: a job queued while this was
			// letting go saw a supervisor and started none.
			release(s.Dir)
			if more, _ := List(s.Dir); !queued(more) {
				return true, nil
			}
			if ok, err := claim(s.Dir); err != nil || !ok {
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
		}
	}()
	return s.Run(ctx, j)
}

func queued(jobs []Job) bool {
	for _, j := range jobs {
		if j.Status == Queued {
			return true
		}
	}
	return false
}
