package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var target = Target{"pid:17/start:99", "window:20", "entry:2", "preview:5"}

const draft = "Team review ✓"

type fixture struct {
	s     Snapshot
	seen  int
	posts []Step
	read  func(*fixture) error
	post  func(*fixture, Step) error
}

func app() *fixture {
	return &fixture{s: Snapshot{Target: target, Eligible: true, Revision: 1}}
}

func (f *fixture) Observe(context.Context) (Snapshot, error) {
	f.seen++
	if f.read != nil {
		if err := f.read(f); err != nil {
			return Snapshot{}, err
		}
	}
	return f.s, nil
}

func (f *fixture) TryPost(_ context.Context, step Step) error {
	f.posts = append(f.posts, step)
	if f.post != nil {
		return f.post(f, step)
	}
	if step.Before != f.s {
		return ErrTarget
	}
	f.s.Revision++
	f.s.AppliedID = step.ID
	switch step.Action {
	case SetDraft:
		f.s.Draft = step.Draft
	case Preview:
		f.s.Preview = f.s.Draft
	default:
		panic("unknown action posted")
	}
	return nil
}

func next(_ context.Context, v View) (Proposal, error) {
	if v.DraftReady {
		return Proposal{v.ID, Preview}, nil
	}
	return Proposal{v.ID, SetDraft}, nil
}

func allow(context.Context, Step) bool { return true }

func TestVerifiedDraft(t *testing.T) {
	for _, ready := range []bool{true, false} {
		var task Task
		f := app()
		want := 2
		if ready {
			f.s.Draft, want = draft, 1
		}
		var reviews []Step
		r, err := task.Run(t.Context(), target, draft, f, next, func(_ context.Context, s Step) bool {
			reviews = append(reviews, s)
			return true
		})
		if err != nil || r != (Receipt{Verified: want}) || len(f.posts) != want || len(reviews) != want || f.s.Preview != draft {
			t.Fatal(err, r, f.posts, reviews)
		}
		ids := map[string]bool{}
		for i, step := range f.posts {
			if step != reviews[i] || step.ID == "" || ids[step.ID] || step.Before.Target != target || step.Draft != draft {
				t.Fatal("mismatched approval", step)
			}
			ids[step.ID] = true
		}
		if _, err := task.Run(t.Context(), target, draft, f, next, allow); !errors.Is(err, ErrUsed) || len(f.posts) != want {
			t.Fatal("reused task", err)
		}
	}
}

func TestRejectInvalidInput(t *testing.T) {
	for _, text := range []string{"", " \t", "a\x00", "a\n", "abc\u202e", "a\u2028", strings.Repeat("a", 513), "\xff"} {
		f := app()
		if _, err := new(Task).Run(t.Context(), target, text, f, next, allow); !errors.Is(err, ErrTarget) || f.seen != 0 {
			t.Fatal("invalid draft reached device", err)
		}
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Revision = 0 },
		func(s *Snapshot) { s.Eligible = false },
		func(s *Snapshot) { s.Target.Process = "pid:17/start:100" },
		func(s *Snapshot) { s.Draft = "existing work" },
		func(s *Snapshot) { s.Preview = "old result" },
	} {
		f := app()
		change(&f.s)
		if _, err := new(Task).Run(t.Context(), target, draft, f, next, allow); !errors.Is(err, ErrTarget) || len(f.posts) != 0 {
			t.Fatal(err)
		}
	}
}

func TestPlannerCannotEscalate(t *testing.T) {
	for _, bad := range []Planner{
		func(_ context.Context, v View) (Proposal, error) { return Proposal{v.ID, "send"}, nil },
		func(_ context.Context, v View) (Proposal, error) { return Proposal{v.ID, Preview}, nil },
		func(_ context.Context, v View) (Proposal, error) { return Proposal{"stale", SetDraft}, nil },
		func(_ context.Context, v View) (Proposal, error) {
			return Proposal{v.ID, SetDraft}, errors.New("sensitive details")
		},
	} {
		f := app()
		_, err := new(Task).Run(t.Context(), target, draft, f, bad, allow)
		if err != ErrProposal || len(f.posts) != 0 {
			t.Fatal(err, f.posts)
		}
	}
	f := app()
	var old string
	plan := func(ctx context.Context, v View) (Proposal, error) {
		if old == "" {
			old = v.ID
		} else {
			v.ID = old
		}
		return next(ctx, v)
	}
	r, err := new(Task).Run(t.Context(), target, draft, f, plan, allow)
	if err != ErrProposal || len(f.posts) != 1 || r.Verified != 1 {
		t.Fatal(err, r)
	}
}

func TestApprovalBoundToFreshObservation(t *testing.T) {
	for name, change := range map[string]func(*Snapshot){
		"window":            func(s *Snapshot) { s.Target.Window = "decoy" },
		"field":             func(s *Snapshot) { s.Target.Field = "new" },
		"button":            func(s *Snapshot) { s.Target.Button = "hidden" },
		"permission":        func(s *Snapshot) { s.Eligible = false },
		"edit then restore": func(s *Snapshot) { s.Revision++ },
		"intervening edit":  func(s *Snapshot) { s.Draft = "manual" },
	} {
		t.Run(name, func(t *testing.T) {
			f := app()
			_, err := new(Task).Run(t.Context(), target, draft, f, next, func(context.Context, Step) bool { change(&f.s); return true })
			if err != ErrTarget || len(f.posts) != 0 {
				t.Fatal(err, f.posts)
			}
		})
	}
	f := app()
	r, err := new(Task).Run(t.Context(), target, draft, f, next, func(_ context.Context, s Step) bool { return s.Action == SetDraft })
	if err != ErrDenied || len(f.posts) != 1 || r != (Receipt{Verified: 1}) {
		t.Fatal(err, r)
	}
}

func TestNoReplayAfterUncertainPost(t *testing.T) {
	for name, post := range map[string]func(*fixture, Step) error{
		"manual match": func(f *fixture, s Step) error {
			f.s.Draft = s.Draft
			f.s.Revision++
			return nil
		},
		"edit restored before readback": func(f *fixture, s Step) error {
			f.s.Draft = s.Draft
			f.s.Revision += 3
			f.s.AppliedID = s.ID
			return nil
		},
		"lost ack":          func(f *fixture, s Step) error { f.s.Draft = s.Draft; return errors.New("details") },
		"false ack":         func(f *fixture, s Step) error { f.s.Revision++; return nil },
		"old revision":      func(f *fixture, s Step) error { f.s.Draft = s.Draft; return nil },
		"unexpected effect": func(f *fixture, s Step) error { f.s.Draft = s.Draft; f.s.Revision++; f.s.Preview = s.Draft; return nil },
		"lost window":       func(f *fixture, s Step) error { f.s.Eligible = false; return nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := app()
			f.post = post
			r, err := new(Task).Run(t.Context(), target, draft, f, next, allow)
			if err != ErrUnverified || r != (Receipt{Unverified: SetDraft}) || len(f.posts) != 1 {
				t.Fatal(err, r, f.posts)
			}
		})
	}
}

func TestDelayedReadbackDoesNotRepost(t *testing.T) {
	f := app()
	f.s.Draft = draft
	f.post = func(*fixture, Step) error { return nil }
	f.read = func(f *fixture) error {
		if f.seen == 4 {
			f.s.Preview = draft
			f.s.AppliedID = f.posts[0].ID
			f.s.Revision++
		}
		return nil
	}
	r, err := new(Task).Run(t.Context(), target, draft, f, next, allow)
	if err != nil || len(f.posts) != 1 || r.Verified != 1 {
		t.Fatal(err, r)
	}
}

func TestStopOnEitherSideOfDispatch(t *testing.T) {
	for _, at := range []int{0, 2, 3, 4} {
		task, f := new(Task), app()
		if at == 0 {
			task.Stop()
		}
		f.read = func(f *fixture) error {
			if f.seen == at {
				task.Stop()
			}
			return nil
		}
		r, err := task.Run(t.Context(), target, draft, f, next, allow)
		if !errors.Is(err, context.Canceled) || (at <= 2 && len(f.posts) != 0) || (at > 2 && len(f.posts) != 1) ||
			(at == 3 && r.Unverified != SetDraft) || (at == 4 && r.Verified != 1) {
			t.Fatal(at, err, r, f.posts)
		}
	}
}

func TestStopDuringStalledCallback(t *testing.T) {
	for _, stalledPlan := range []bool{true, false} {
		f, task := app(), new(Task)
		entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
		stall := func() { close(entered); <-release; close(returned) }
		plan := func(ctx context.Context, v View) (Proposal, error) {
			if stalledPlan {
				stall()
			}
			return next(ctx, v)
		}
		approve := func(context.Context, Step) bool {
			if !stalledPlan {
				stall()
			}
			return true
		}
		done := make(chan error, 1)
		go func() { _, err := task.Run(t.Context(), target, draft, f, plan, approve); done <- err }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("never entered")
		}
		if _, err := task.Run(t.Context(), target, draft, f, next, allow); err != ErrUsed {
			t.Fatal(err)
		}
		task.Stop()
		task.Stop()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("stop blocked")
		}
		close(release)
		<-returned
		if len(f.posts) != 0 {
			t.Fatal(f.posts)
		}
	}
}

func TestDesktopTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := app()
		f.post = func(*fixture, Step) error { return nil }
		r, err := new(Task).Run(t.Context(), target, draft, f, next, allow)
		if err != ErrUnverified || r != (Receipt{Unverified: SetDraft}) || len(f.posts) != 1 {
			t.Fatalf("accepted a no-op or repeated it: %v %+v", err, r)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		f := app()
		approve := func(ctx context.Context, _ Step) bool {
			<-ctx.Done()
			return true // Too late, even if approval arrives with expiry.
		}
		_, err := new(Task).Run(t.Context(), target, draft, f, next, approve)
		if err != context.DeadlineExceeded || len(f.posts) != 0 {
			t.Fatal("expired approval", err, f.posts)
		}
	})
}

func TestRevocationAtDispatch(t *testing.T) {
	f := app()
	task := new(Task)
	step := Step{ID: "approved", Before: f.s, Action: SetDraft, Draft: draft}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := task.post(ctx, f, step); err != context.Canceled {
		t.Fatal(err)
	}
	task.Stop()
	if err := task.post(t.Context(), f, step); err != context.Canceled || len(f.posts) != 0 {
		t.Fatal(err, f.posts)
	}
}
