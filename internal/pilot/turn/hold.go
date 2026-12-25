// Package turn suspends new work while speech recognition distinguishes
// an interruption from noise. Only the session changes the hold. It can also
// learn whether the request it holds has left yet.
package turn

import (
	"context"
	"sync"
)

type (
	key      struct{}
	checkKey struct{}
)

// WithCheck adds a permission check to ctx. Wait and Submit call it after any
// hold ends, even if they never had to wait. Check calls it without waiting.
// A check that ctx already has still counts. It is asked first, and its refusal
// is final.
//
// The function must be non-nil and safe for concurrent calls. It can use the
// hold, but must not block or send a request itself. It can run while a pipe is
// locked for writing, and closing that pipe waits for it. So it deadlocks if it
// closes the pipe or its owner, or waits for a lock held by whoever does.
//
// Wait and Submit ask again whenever the hold changed after they asked. A check
// that changes it every time keeps them from returning until it refuses or ctx ends.
//
// A check that refuses for good should also cancel ctx, which ends the waits that
// don't ask again. Unless it does, its error must not be a context's own, because
// callers take that for the end of ctx.
func WithCheck(ctx context.Context, check func() error) context.Context {
	if check == nil { // or it would allow everything
		panic("turn: nil check")
	}
	if outer := checkOf(ctx); outer != nil {
		inner := check
		check = func() error {
			if err := outer(); err != nil {
				return err
			}
			return inner()
		}
	}
	return context.WithValue(ctx, checkKey{}, check)
}

func checkOf(ctx context.Context) func() error {
	check, _ := ctx.Value(checkKey{}).(func() error)
	return check
}

// Check reports whether a request may still go on at this moment. It returns the
// error of ctx or else that of its check, which can itself end ctx. Unlike Wait
// it ignores the hold and never waits, so it is for a request that has passed
// Wait or Submit and then had to wait for something else, such as its place in
// a pipe.
func Check(ctx context.Context) error { return ask(ctx, checkOf(ctx)) }

func ask(ctx context.Context, check func() error) error {
	var err error
	if check != nil {
		err = check()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type Hold struct {
	mu      sync.Mutex
	paused  bool
	changed chan struct{}
	// Nobody has sent the request, and nobody can without calling Submit.
	unsent, sent bool
}

// New returns a hold for a request that nobody else has seen yet.
func New(ctx context.Context) (context.Context, *Hold) {
	h := &Hold{changed: make(chan struct{}), unsent: true}
	return context.WithValue(ctx, key{}, h), h
}

// WithoutHold returns ctx without its hold. Everything else still applies: the
// deadline, the cancellation and every other value, such as what a check of the
// person's permission needs. ctx itself keeps its hold.
//
// Use it only to finish an operation that is already authorized and that must not
// stop halfway. Never use it to submit a request, to authorize a new action, or to
// skip the wait for a hold before the operation starts.
func WithoutHold(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, (*Hold)(nil))
}

func (h *Hold) Set(paused bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.paused != paused {
		h.paused = paused
		close(h.changed)
		h.changed = make(chan struct{})
	}
}

// State returns the current value and a notification of the next change.
// A non-conversational caller is always runnable.
func State(ctx context.Context) (bool, <-chan struct{}) {
	h, _ := ctx.Value(key{}).(*Hold)
	if h == nil {
		return false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.paused, h.changed
}

// Unsent reports whether the request is known not to have left. Not knowing
// counts as sent. The answer can only be relied on while the hold is set, when
// Submit has to wait.
func (h *Hold) Unsent() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.unsent
}

// HandOver gives the request to code that may send it without saying so.
func HandOver(ctx context.Context) { mark(ctx, false) }

// WillSubmit promises that this request leaves only after Submit returns nil.
func WillSubmit(ctx context.Context) { mark(ctx, true) }

func mark(ctx context.Context, unsent bool) {
	if h, _ := ctx.Value(key{}).(*Hold); h != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.unsent = unsent && !h.sent
	}
}

// Submit waits like Wait. If it returns nil, the request counts as sent, and no hold
// has begun since the check was last asked. It can't know whether permission has ended
// since the check answered, so a request that has to wait after this needs Check.
func Submit(ctx context.Context) error {
	h, _ := ctx.Value(key{}).(*Hold)
	for {
		seen, err := askOnce(ctx)
		if err != nil || h == nil {
			return err
		}
		h.mu.Lock()
		err = ctx.Err()
		same := h.changed == seen // so it is still not set
		if err == nil && same {
			h.sent, h.unsent = true, false
		}
		h.mu.Unlock()
		if err != nil || same {
			return err
		}
	}
}

// Wait returns once no hold is set and the check of ctx, if any, allows the request.
// A hold that begins during the check counts even if it also ends there, and the check
// is asked again after it. One that begins later does not. Only Submit also rules that
// out until the request counts as sent.
func Wait(ctx context.Context) error {
	for {
		seen, err := askOnce(ctx)
		if err != nil {
			return err
		}
		if _, changed := State(ctx); changed == seen {
			return nil
		}
	}
}

// askOnce waits until no hold is set and then asks the check of ctx, if any. The answer
// is good only while State still returns the same notification, because every change of
// the hold replaces it. Once ctx has ended, the answer is always an error, so callers that
// ask again stop then.
func askOnce(ctx context.Context) (<-chan struct{}, error) {
	for {
		paused, changed := State(ctx)
		if !paused {
			return changed, Check(ctx)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}
