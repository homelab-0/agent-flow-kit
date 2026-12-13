package bg

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Reservations are shared by headless AFK processes using one state directory.
// Keep unfinished attempts even past an hour. Losing the parent does not prove
// its CLI has exited. Never reclaim an uncertain slot just because it is old.
type Reservation struct {
	ID   string    `json:"id"`
	Pool string    `json:"pool"`
	At   time.Time `json:"at"`
	PID  int       `json:"pid"` // AFK owner, zero once finished
	// Ident is the owner's start time as the OS reports it. It tells the
	// owner from a later process given the same PID (after a reboot, say).
	Ident string `json:"ident,omitempty"`
}

// processIdent is swapped in tests.
var processIdent = localengine.ProcessIdent

// OwnerAlive reports whether the slot's AFK owner still runs. With an
// identity it must match, so a reused PID doesn't keep a slot forever;
// a slot written before identities were kept has only pidAlive.
func OwnerAlive(r Reservation, pidAlive func(int) bool) bool {
	if r.PID <= 0 || !pidAlive(r.PID) {
		return false
	}
	if r.Ident == "" {
		return true
	}
	// A start time that can't be read now (ps timed out on macOS, say)
	// proves nothing: keep the owner alive rather than free its slot.
	cur := processIdent(r.PID)
	return cur == "" || cur == r.Ident
}

// selfIdent is this process's own start time, read once: reservations
// are taken under the state file's lock, and on macOS each read is a ps.
var selfIdent = sync.OnceValue(func() string { return processIdent(os.Getpid()) })

// inHour is whether a start at at counts in the hour before now. A start
// stamped in the future (the clock was ahead when it was written) counts
// only within a small allowance, so a skewed clock can't hold a plan's
// hourly cap for as long as the skew.
func inHour(now, at time.Time) bool {
	d := now.Sub(at)
	return d < time.Hour && d > -5*time.Minute
}

type sharedState struct {
	Attempts []Reservation `json:"attempts"`
}

func readShared(path string, now time.Time) (sharedState, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return sharedState{Attempts: []Reservation{}}, nil
	}
	if err != nil {
		return sharedState{}, err
	}
	var s sharedState
	if json.Unmarshal(data, &s) != nil || s.Attempts == nil {
		return sharedState{}, errors.New("invalid shared plan history")
	}
	keep := s.Attempts[:0]
	for _, a := range s.Attempts {
		if a.ID == "" || a.Pool == "" || a.At.IsZero() || a.PID < 0 {
			return sharedState{}, errors.New("invalid shared plan entry")
		}
		if a.PID != 0 || inHour(now, a.At) {
			keep = append(keep, a)
		}
	}
	s.Attempts = keep
	return s, nil
}

func (s sharedState) blocked(l Limits, now time.Time) map[string]string {
	active, starts := map[string]int{}, map[string]int{}
	denied := map[string]string{}
	for _, a := range s.Attempts {
		if a.PID != 0 {
			active[a.Pool]++
		}
		if inHour(now, a.At) {
			starts[a.Pool]++
		}
	}
	for pool, n := range starts {
		if l.PerHour > 0 && n >= l.PerHour {
			denied[pool] = fmt.Sprintf("%s has used all %d shared starts this hour (limits.plan.per_hour)", pool, l.PerHour)
		}
	}
	for pool, n := range active {
		if l.Concurrent > 0 && n >= l.Concurrent {
			denied[pool] = fmt.Sprintf("%s has %d active shared attempts (limits.plan.concurrent is %d)", pool, n, l.Concurrent)
		}
	}
	return denied
}

const sharedFile = "plan-attempts.json"

// SharedBlocked lets the background scheduler wait or choose another plan.
// Only ReservePlan below actually admits an attempt.
func SharedBlocked(dir string, l Limits, now time.Time) (map[string]string, error) {
	s, err := readShared(filepath.Join(dir, sharedFile), now)
	if err != nil {
		return nil, err
	}
	return s.blocked(l, now), nil
}

func changeShared(dir string, clock func() time.Time, change func(*sharedState, time.Time) error) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, sharedFile)
	lock, err := statefile.Acquire(path+".lock", 5*time.Second, 30*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	now := clock().UTC()
	s, err := readShared(path, now)
	if err != nil {
		return err
	}
	if err := change(&s, now); err != nil {
		return err
	}
	doc, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return statefile.WriteFile(path, doc)
}

// ReservePlan checks both counters and records a single tentative start in
// one locked update. Finish(false) refunds only a CLI that never launched.
func ReservePlan(dir, pool string, l Limits, clock func() time.Time) (finish func(bool) error, err error) {
	if pool == "" || (l.Concurrent == 0 && l.PerHour == 0) {
		return func(bool) error { return nil }, nil
	}
	id := rand.Text()
	err = changeShared(dir, clock, func(s *sharedState, now time.Time) error {
		if msg := s.blocked(l, now)[pool]; msg != "" {
			return errors.New(msg)
		}
		s.Attempts = append(s.Attempts, Reservation{ID: id, Pool: pool, At: now, PID: os.Getpid(), Ident: selfIdent()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func(started bool) error {
		// A writer killed while holding the lock leaves it in place until
		// it counts as stale (30 s): keep trying past that, or the slot
		// stays held under this live process and no one can release it.
		var err error
		for deadline := time.Now().Add(settleWait); ; {
			err = settle(dir, clock, id, started, l)
			if err == nil || !errors.Is(err, statefile.ErrBusy) || time.Now().After(deadline) {
				return err
			}
		}
	}, nil
}

// settleWait is how long a finished attempt keeps trying to record itself.
var settleWait = 45 * time.Second

func settle(dir string, clock func() time.Time, id string, started bool, l Limits) error {
	return changeShared(dir, clock, func(s *sharedState, now time.Time) error {
		for i, a := range s.Attempts {
			if a.ID != id || a.PID == 0 {
				continue
			}
			if started && inHour(now, a.At) && l.PerHour > 0 {
				s.Attempts[i].PID = 0
			} else {
				s.Attempts = append(s.Attempts[:i], s.Attempts[i+1:]...)
			}
			return nil
		}
		return nil
	})
}

// ActiveSlots returns the attempts that have not reported a final result.
func ActiveSlots(dir string) ([]Reservation, error) {
	s, err := readShared(filepath.Join(dir, sharedFile), time.Now())
	if err != nil {
		return nil, err
	}
	active := []Reservation{}
	for _, a := range s.Attempts {
		if a.PID != 0 {
			active = append(active, a)
		}
	}
	return active, nil
}

// ReleaseStopped is for manually reconciled attempts only. Keep the start
// in the hourly history even if the AFK process died before recording it.
func ReleaseStopped(dir, id string, pidAlive func(int) bool) error {
	return changeShared(dir, time.Now, func(s *sharedState, now time.Time) error {
		for i, a := range s.Attempts {
			if a.ID != id || a.PID == 0 {
				continue
			}
			if OwnerAlive(a, pidAlive) {
				return fmt.Errorf("AFK owner PID %d is still running", a.PID)
			}
			s.Attempts[i].PID = 0
			return nil
		}
		return errors.New("no active shared plan attempt with that ID")
	})
}
