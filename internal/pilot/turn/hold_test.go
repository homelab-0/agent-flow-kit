package turn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestSubmitWaitsForTheHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, h := New(t.Context())
		h.Set(true)
		var err error
		returned := false
		go func() { err = Submit(ctx); returned = true }()
		synctest.Wait()
		if returned || !h.Unsent() {
			t.Fatal("left during a hold")
		}
		h.Set(false)
		synctest.Wait()
		if !returned || err != nil || h.Unsent() {
			t.Fatal(returned, err, h.Unsent())
		}
		// It cannot be taken back.
		h.Set(true)
		WillSubmit(ctx)
		if h.Unsent() {
			t.Fatal("a sent request became unsent")
		}
	})
}

func TestCancelledRequestIsNeverSubmitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		ctx, h := New(parent)
		h.Set(true)
		var err error
		go func() { err = Submit(ctx) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if !errors.Is(err, context.Canceled) || !h.Unsent() {
			t.Fatal(err, h.Unsent())
		}
		h.Set(false)
		if err := Submit(ctx); !errors.Is(err, context.Canceled) || !h.Unsent() {
			t.Fatal(err, h.Unsent())
		}
	})
}

func TestUnsentNeedsAPromise(t *testing.T) {
	ctx, h := New(t.Context())
	if !h.Unsent() {
		t.Error("nobody has seen it yet")
	}
	HandOver(ctx)
	if h.Unsent() {
		t.Error("whoever has it said nothing")
	}
	WillSubmit(ctx)
	if !h.Unsent() {
		t.Error("the promise does not count")
	}
	HandOver(ctx)
	if h.Unsent() {
		t.Error("the promise outlived the action")
	}
	if (*Hold)(nil).Unsent() {
		t.Error("no request")
	}
	// Callers outside a conversation have no hold.
	WillSubmit(t.Context())
	HandOver(t.Context())
	if err := Submit(t.Context()); err != nil {
		t.Error(err)
	}
}

// Only the hold is gone. The deadline, the cancellation and all other values still
// apply, and the original context keeps its hold.
func TestWithoutHoldDropsOnlyTheHold(t *testing.T) {
	type other string
	for want, end := range map[error]func(cancel func()){
		context.Canceled:         func(cancel func()) { cancel() },
		context.DeadlineExceeded: func(func()) { time.Sleep(time.Minute) },
	} {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithTimeout(context.WithValue(t.Context(), other("before"), 1), time.Minute)
			defer cancel()
			held, h := New(parent)
			held = context.WithValue(held, other("after"), 2)
			h.Set(true)
			free := WithoutHold(held)
			if paused, changed := State(free); paused || changed != nil || Wait(free) != nil {
				t.Error("still held")
			}
			if free.Value(other("before")) != 1 || free.Value(other("after")) != 2 {
				t.Error("lost another value")
			}
			at, _ := parent.Deadline()
			if got, ok := free.Deadline(); !ok || !got.Equal(at) {
				t.Errorf("the deadline is %v, want %v", got, at)
			}
			HandOver(free)
			if paused, _ := State(held); !paused || !h.Unsent() {
				t.Error("the original hold changed")
			}
			end(cancel)
			synctest.Wait()
			if err := Wait(free); !errors.Is(err, want) {
				t.Errorf("%v, want %v", err, want)
			}
		})
	}
}

// Whatever the order, a request seen as unsent under a hold has not left, and
// does not leave until the hold ends.
func TestHoldAndSubmitAgree(t *testing.T) {
	for range 2000 {
		ctx, cancel := context.WithCancel(t.Context())
		ctx, h := New(ctx)
		var left error
		var all sync.WaitGroup
		all.Go(func() { left = Submit(ctx) })
		h.Set(true)
		unsent := h.Unsent()
		cancel()
		all.Wait()
		if unsent != (left != nil) {
			t.Fatalf("seen as unsent: %v, but Submit returned %v", unsent, left)
		}
	}
}
