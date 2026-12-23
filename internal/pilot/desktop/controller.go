// Package desktop provides read-only window discovery and a separate
// controller for a single, explicitly selected scratch draft.
package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Action string

const (
	SetDraft Action = "set_draft"
	Preview  Action = "preview"
)

var (
	ErrUsed       = errors.New("this desktop task has already run")
	ErrTarget     = errors.New("scratch controls unavailable or changed")
	ErrProposal   = errors.New("unsupported or stale proposal")
	ErrDenied     = errors.New("action not approved")
	ErrUnverified = errors.New("could not verify the effect, check the draft before trying again")
)

// Target identifiers come only from the trusted native adapter. Process must
// include the process lifetime. The other IDs identify objects, never labels.
type Target struct {
	Process, Window, Field, Button string
}

// Snapshot is local. Eligible means the adapter still has permission, a
// functioning stop path and unique, non-sensitive, disposable controls.
// Revision increments once per relevant effect, including each manual
// edit. AppliedID is the adapter's attribution of this revision to a
// dispatched step, empty on manual or ambiguous changes.
type Snapshot struct {
	Target         Target
	Revision       uint64
	AppliedID      string
	Eligible       bool
	Draft, Preview string
}

// View is the entire planner input. Fresh, single-use IDs distinguish two
// observations even across tasks. No app data or input capabilities leave here.
type View struct {
	ID         string
	DraftReady bool
}

type Proposal struct {
	ID     string
	Action Action
}

type Planner func(context.Context, View) (Proposal, error)

// Step binds the exact local effect to the snapshot shown for approval.
// The caller fixes the draft before planning. A planner cannot change it.
type Step struct {
	ID     string
	Before Snapshot
	Action Action
	Draft  string
}

type Approve func(context.Context, Step) bool

// Adapter is bound exclusively to one target. Observe must respect cancellation.
// TryPost is the local dispatch boundary, serialized with Stop. It must only
// attempt an immediate, nonblocking conditional post against Before. Never
// wait for a reply here. The native side must reject drift, revoked requests
// and duplicates. A successful post is not evidence of a completed action.
type Adapter interface {
	Observe(context.Context) (Snapshot, error)
	TryPost(context.Context, Step) error
}

// Receipt is safe to show without logging any window or draft content.
// Unverified means an effect may have occurred. Never automatically resend it.
type Receipt struct {
	Verified   int
	Unverified Action
}

// Task is single-use, including when stopped before Run. A new task requires
// a new binding and approvals. Only a verified edit may precede a preview.
type Task struct {
	mu               sync.Mutex
	started, stopped bool
	cancel           context.CancelFunc
}

// Stop latches locally before waiting for any model or device response.
// An action already posted cannot be recalled.
func (t *Task) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	if t.cancel != nil {
		t.cancel()
	}
}

func (t *Task) post(ctx context.Context, a Adapter, step Step) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.TryPost(ctx, step); err != nil {
		return ErrUnverified
	}
	return nil
}

func validDraft(s string) bool {
	if len(s) > 512 || !utf8.ValidString(s) {
		return false
	}
	visible := false
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return false
		}
		// Printable marks, selectors and blank fillers alone are not a note.
		if !visible && unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && !invisibleDraftRune(r) {
			visible = true
		}
	}
	return visible
}

func invisibleDraftRune(r rune) bool {
	return r == '\u2800' || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// Run allows at most two planned actions. Only an empty field or the exact
// requested text is eligible. No retry, chained commands or model "done".
func (t *Task) Run(parent context.Context, target Target, draft string, a Adapter, plan Planner, approve Approve) (receipt Receipt, err error) {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return receipt, ErrUsed
	}
	if t.stopped {
		t.mu.Unlock()
		return receipt, context.Canceled
	}
	t.started = true
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	t.cancel = cancel
	t.mu.Unlock()
	defer cancel()

	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	if a == nil || plan == nil || approve == nil || target.Process == "" || target.Window == "" ||
		target.Field == "" || target.Button == "" || target.Field == target.Button || !validDraft(draft) {
		return receipt, ErrTarget
	}
	current, err := observe(ctx, a, target)
	if err != nil {
		return receipt, err
	}
	if current.Preview != "" || current.Draft != "" && current.Draft != draft {
		return receipt, ErrTarget
	}
	for receipt.Verified < 2 {
		view := View{ID: rand.Text(), DraftReady: current.Draft == draft}
		want := SetDraft
		if view.DraftReady {
			want = Preview
		}
		p, err := wait(ctx, func() Proposal {
			p, err := plan(ctx, view)
			if err != nil {
				return Proposal{}
			}
			return p
		})
		if err != nil {
			return receipt, err
		}
		if p.ID != view.ID || p.Action != want {
			return receipt, ErrProposal
		}
		step := Step{ID: view.ID, Before: current, Action: want, Draft: draft}
		allowed, err := wait(ctx, func() bool { return approve(ctx, step) })
		if err != nil {
			return receipt, err
		}
		if !allowed {
			return receipt, ErrDenied
		}
		// Consent never covers a changed window or an intervening edit.
		fresh, err := observe(ctx, a, target)
		if err != nil {
			return receipt, err
		}
		if fresh != current {
			return receipt, ErrTarget
		}
		err = t.post(ctx, a, step)
		if err != nil && !errors.Is(err, ErrUnverified) {
			return receipt, err
		}
		receipt.Unverified = want
		if err != nil {
			return receipt, err
		}
		current, err = verify(ctx, a, step)
		if err != nil {
			return receipt, err
		}
		receipt.Unverified = ""
		receipt.Verified++
		if want == Preview {
			return receipt, nil
		}
	}
	return receipt, ErrUnverified
}

// Callbacks must honor cancellation to release their resources. Even a
// stalled callback cannot block Stop or dispatch its own late reply.
func wait[T any](ctx context.Context, f func() T) (value T, err error) {
	if ctx.Err() != nil {
		return value, ctx.Err()
	}
	result := make(chan T, 1)
	go func() { result <- f() }()
	select {
	case v := <-result:
		return v, ctx.Err()
	case <-ctx.Done():
		return value, ctx.Err()
	}
}

func observe(ctx context.Context, a Adapter, target Target) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	s, err := a.Observe(ctx)
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if err != nil || s.Target != target || !s.Eligible || s.Revision == 0 {
		return Snapshot{}, ErrTarget
	}
	return s, nil
}

func verify(parent context.Context, a Adapter, step Step) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	want := step.Before
	want.Revision++
	want.AppliedID = step.ID
	if step.Action == SetDraft {
		want.Draft = step.Draft
	} else {
		want.Preview = step.Draft
	}
	for {
		next, err := observe(ctx, a, step.Before.Target)
		if parent.Err() != nil {
			return Snapshot{}, parent.Err()
		}
		if err != nil {
			return Snapshot{}, ErrUnverified
		}
		if next != step.Before {
			if next == want {
				return next, nil
			}
			return Snapshot{}, ErrUnverified
		}
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return Snapshot{}, parent.Err()
			}
			return Snapshot{}, ErrUnverified
		case <-tick.C:
		}
	}
}
