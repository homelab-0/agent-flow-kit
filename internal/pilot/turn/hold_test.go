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

// The check comes after the wait and right before the request leaves. It may use
// the hold itself, and a hold that begins meanwhile still counts.
func TestCheckAfterWaiting(t *testing.T) {
	refused := errors.New("refused")
	for _, tc := range []struct {
		name  string
		again bool // hold once more during the first check
		err   error
		wait  func(context.Context) error
	}{
		{"wait", false, nil, Wait},
		{"wait, refused", false, refused, Wait},
		{"wait, held again", true, nil, Wait},
		{"wait, held again and refused", true, refused, Wait},
		{"submit", false, nil, Submit},
		{"submit, refused", false, refused, Submit},
		{"submit, held again", true, nil, Submit},
		{"submit, held again and refused", true, refused, Submit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var h *Hold
				var answer error
				checks := 0
				ctx := WithCheck(t.Context(), func() error {
					if !h.mu.TryLock() {
						t.Error("asked with the hold locked")
					} else {
						h.mu.Unlock()
					}
					if checks++; tc.again && checks == 1 {
						h.Set(true)
					}
					if !h.Unsent() {
						t.Error("left before the check")
					}
					return answer
				})
				ctx, h = New(ctx)
				ctx, cancel := context.WithCancel(ctx) // a child is checked too
				defer cancel()
				h.Set(true)
				returned, err := false, error(nil)
				go func() { err = tc.wait(ctx); returned = true }()
				synctest.Wait()
				if returned || checks != 0 {
					t.Fatal("did not wait", checks)
				}
				want := 1
				if tc.again {
					h.Set(false)
					synctest.Wait()
					if returned || checks != 1 || !h.Unsent() {
						t.Fatal("left during a hold", checks)
					}
					want = 2
				}
				answer = tc.err // only known after the wait
				h.Set(false)
				synctest.Wait()
				if !returned || err != tc.err || checks != want {
					t.Fatal(returned, err, checks)
				}
				if sent := !h.Unsent(); tc.err != nil && sent {
					t.Error("a refused request counts as sent")
				}
			})
		})
	}
}

// errHook calls hook before each look at the error of a context. The first look comes
// after the check has answered. Submit looks once more right before it marks the request.
type errHook struct {
	context.Context
	hook func()
}

func (c errHook) Err() error { c.hook(); return c.Context.Err() }

// A hold can begin and end before the check returns, or right after. Its answer may be
// older than that hold, so it counts for nothing and the check is asked again. While the
// hold stays as it is, the check is asked only once.
func TestBriefHoldAsksAgain(t *testing.T) {
	refused := errors.New("refused")
	for _, tc := range []struct {
		name   string
		holds  int   // the first answers, each with a brief hold
		answer error // what the check says after them
		ends   int   // the check that also ends the request
		want   error
		checks int
	}{
		{"no hold", 0, nil, 0, nil, 1},
		{"then allowed", 1, nil, 0, nil, 2},
		{"then refused", 1, refused, 0, refused, 2},
		{"cancelled at once", 1, nil, 1, context.Canceled, 1},
		{"cancelled when asked again", 1, nil, 2, context.Canceled, 2},
		{"three times, then allowed", 3, nil, 0, nil, 4},
		{"every time until cancelled", 100, nil, 5, context.Canceled, 5},
	} {
		for name, wait := range map[string]func(context.Context) error{"wait": Wait, "submit": Submit} {
			for _, during := range []bool{true, false} {
				when := "after the answer"
				if during {
					when = "during the check"
				}
				t.Run(tc.name+", "+name+", "+when, func(t *testing.T) {
					var h *Hold
					checks, due := 0, false
					brief := func() {
						if !due {
							return
						}
						due = false
						if !h.mu.TryLock() { // or this would hang
							t.Error("the answer came with the hold locked")
							return
						}
						h.mu.Unlock()
						h.Set(true)
						h.Set(false)
					}
					parent, cancel := context.WithCancel(t.Context())
					defer cancel()
					ctx := WithCheck(parent, func() error {
						if !h.Unsent() {
							t.Error("left before the check")
						}
						h.Set(false) // changes nothing
						checks++
						due = checks <= tc.holds
						if checks == tc.ends {
							cancel()
						}
						if during {
							brief()
						}
						if checks > tc.holds {
							return tc.answer
						}
						return nil
					})
					ctx, h = New(ctx)
					if err := wait(errHook{ctx, brief}); err != tc.want || checks != tc.checks {
						t.Errorf("got %v after %d checks, want %v after %d", err, checks, tc.want, tc.checks)
					}
					if sent := !h.Unsent(); sent != (name == "submit" && tc.want == nil) {
						t.Error("counts as sent:", sent)
					}
				})
			}
		}
	}
}

// Every check is asked again after a brief hold, the outer one first. A context without
// the hold does not notice it.
func TestBriefHoldWithNestedChecks(t *testing.T) {
	refused := errors.New("refused")
	for _, wait := range []func(context.Context) error{Wait, Submit} {
		for _, free := range []bool{false, true} {
			var h *Hold
			var answer error
			asked := ""
			ctx := WithCheck(t.Context(), func() error { asked += "outer "; return answer })
			ctx = WithCheck(ctx, func() error {
				asked += "inner "
				h.Set(true)
				answer = refused // the outer check has already allowed it
				h.Set(false)
				return nil
			})
			ctx, h = New(ctx)
			want, order := refused, "outer inner outer "
			if free {
				ctx, want, order = WithoutHold(ctx), nil, "outer inner "
			}
			if err := wait(ctx); err != want || asked != order || !h.Unsent() {
				t.Errorf("without the hold %v: got %v, asked %q, unsent %v", free, err, asked, h.Unsent())
			}
		}
	}
}

// A request cancelled between the answer and the moment it would leave stays unsent, and
// nothing is asked again.
func TestCancelledRightBeforeSubmitting(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	checks, looks := 0, 0
	ctx, h := New(WithCheck(parent, func() error { checks++; return nil }))
	err := Submit(errHook{ctx, func() {
		if looks++; looks == 2 {
			cancel()
		}
	}})
	if err != context.Canceled || checks != 1 || !h.Unsent() {
		t.Error(err, checks, h.Unsent())
	}
}

// Check is for a request that is already past the hold. It answers at once, also
// during speech, and for every context made from the one with the check.
func TestCheckIgnoresTheHold(t *testing.T) {
	refused := errors.New("refused")
	var answer error
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	checked, h := New(WithCheck(parent, func() error { return answer }))
	child, done := context.WithCancel(checked)
	defer done()
	h.Set(true)
	for _, answer = range []error{nil, refused, nil} {
		for _, ctx := range []context.Context{checked, child} {
			if err := Check(ctx); err != answer {
				t.Errorf("got %v, want %v", err, answer)
			}
		}
		if err := Check(parent); err != nil {
			t.Error("a context without the check:", err)
		}
	}
	if !h.Unsent() {
		t.Error("asking counts as sending")
	}
	answer = refused
	done()
	if err := Check(child); err != context.Canceled {
		t.Error("ended child:", err)
	}
	if err := Check(checked); err != refused {
		t.Error("its parent:", err)
	}
	cancel()
	for _, ctx := range []context.Context{parent, checked} {
		if err := Check(ctx); err != context.Canceled {
			t.Error("ended:", err)
		}
	}
}

// Callers know what to do with a context that has ended, whatever ended it.
func TestCheckKeepsCancellation(t *testing.T) {
	refused := errors.New("refused")
	for _, wait := range []func(context.Context) error{Wait, Submit, Check} {
		ctx, cancel := context.WithCancel(t.Context())
		ending := WithCheck(ctx, func() error { cancel(); return refused })
		if err := wait(ending); err != context.Canceled {
			t.Error("ended by the check:", err)
		}
		if err := wait(WithCheck(ctx, func() error { return nil })); err != context.Canceled {
			t.Error("ended before the check:", err)
		}
		// Without a hold, the check still counts.
		if err := wait(WithCheck(t.Context(), func() error { return refused })); err != refused {
			t.Error("refused:", err)
		}
	}
}

// Finishing a click may ignore a hold, but still needs permission.
func TestWithoutHoldKeepsTheCheck(t *testing.T) {
	refused := errors.New("refused")
	for _, before := range []bool{true, false} {
		ctx := t.Context()
		check := func() error { return refused }
		if before {
			ctx = WithCheck(ctx, check)
		}
		ctx, h := New(ctx)
		if !before {
			ctx = WithCheck(ctx, check)
		}
		h.Set(true)
		free := WithoutHold(ctx)
		if err := Wait(free); err != refused {
			t.Errorf("wait returned %v, want %v", err, refused)
		}
		if err := Check(free); err != refused {
			t.Errorf("check returned %v, want %v", err, refused)
		}
		if paused, _ := State(ctx); !paused || !h.Unsent() {
			t.Error("the original hold changed")
		}
	}
}

func TestNilCheckIsAMistake(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a missing check would allow everything")
		}
	}()
	WithCheck(t.Context(), nil)
}

// A check that is added later can only refuse more. The first to refuse decides, and
// finishing without the hold changes nothing about that.
func TestEveryCheckMustAllow(t *testing.T) {
	type other string
	outer, inner := errors.New("outer"), errors.New("inner")
	for _, tc := range []struct {
		name         string
		outer, inner error
		ends         string // the check that also ends the request
		want         error
		asked        string
	}{
		{"both allow", nil, nil, "", nil, "outer inner "},
		{"outer refuses", outer, nil, "", outer, "outer "},
		{"inner refuses", nil, inner, "", inner, "outer inner "},
		{"both refuse", outer, inner, "", outer, "outer "},
		{"outer refuses and ends it", outer, nil, "outer ", context.Canceled, "outer "},
		{"outer ends it without an error", nil, inner, "outer ", context.Canceled, "outer inner "},
		{"inner refuses and ends it", nil, inner, "inner ", context.Canceled, "outer inner "},
	} {
		for name, wait := range map[string]func(context.Context) error{"wait": Wait, "submit": Submit, "check": Check} {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				for _, free := range []bool{false, true} {
					parent, cancel := context.WithTimeout(context.WithValue(t.Context(), other("kept"), 1), time.Hour)
					defer cancel()
					asked := ""
					check := func(who string, answer error) func() error {
						return func() error {
							if asked += who; tc.ends == who {
								cancel()
							}
							return answer
						}
					}
					ctx, h := New(WithCheck(parent, check("outer ", tc.outer)))
					ctx = WithCheck(ctx, check("inner ", tc.inner))
					if free {
						h.Set(true)
						ctx = WithoutHold(ctx)
					}
					if err := wait(ctx); err != tc.want || asked != tc.asked {
						t.Errorf("without the hold %v: got %v, want %v, asked %q", free, err, tc.want, asked)
					}
					want, _ := parent.Deadline()
					if at, ok := ctx.Deadline(); !ok || !at.Equal(want) || ctx.Value(other("kept")) != 1 {
						t.Errorf("without the hold %v: lost the deadline or a value", free)
					}
				}
			})
		}
	}
}
