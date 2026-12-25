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
// The function must be non-nil and safe for concurrent calls. It can use the
// hold, but must not block or send a request itself.
func WithCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, checkKey{}, check)
}

// Check reports whether a request may still go on at this moment. It returns the
// error of ctx or else that of its check, which can itself end ctx. Unlike Wait
// it ignores the hold and never waits, so it is for a request that has passed
// Wait or Submit and then had to wait for something else, such as its place in
// a pipe.
func Check(ctx context.Context) error {
	var err error
	if check, ok := ctx.Value(checkKey{}).(func() error); ok {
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

// Submit waits like Wait. If it returns nil, the request counts as sent, and no
// hold came first.
func Submit(ctx context.Context) error {
	h, _ := ctx.Value(key{}).(*Hold)
	for {
		if err := Wait(ctx); err != nil || h == nil {
			return err
		}
		h.mu.Lock()
		if !h.paused && ctx.Err() == nil {
			h.sent, h.unsent = true, false
			h.mu.Unlock()
			return nil
		}
		h.mu.Unlock()
	}
}

func Wait(ctx context.Context) error {
	for {
		paused, changed := State(ctx)
		if !paused {
			return Check(ctx)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
