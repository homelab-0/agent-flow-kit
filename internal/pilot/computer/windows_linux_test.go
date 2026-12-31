package computer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRefocus(t *testing.T) {
	s := &standIn{windows: []bool{true, false}}
	ctx, c := openStandIn(t, s)
	first, err := c.Focused(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 20000 { // far more title changes than an unread socket holds
		s.window(2, 0, "another title, and another, and another, and another")
	}
	s.focus(1, false)
	s.focus(2, true)
	second, err := c.Focused(ctx)
	if err != nil || second.of == first.of {
		t.Fatal("the focus did not move:", err)
	}
	for _, w := range []*Window{first, second, first} {
		if err := c.Refocus(ctx, w); err != nil {
			t.Fatal(err)
		}
		if now, err := c.Focused(ctx); err != nil || now.of != w.of {
			t.Fatal("not given back:", err)
		}
	}
	for _, foreign := range []*Window{nil, {}, {of: first.of, from: &windows{}}} {
		if err := c.Refocus(ctx, foreign); !errors.Is(err, ErrWindowGone) {
			t.Error("a window from elsewhere:", err)
		}
	}

	// It closes, and another window then gets the same number.
	s.window(1, 6)
	if err := c.Refocus(ctx, first); !errors.Is(err, ErrWindowGone) {
		t.Error("a closed window:", err)
	}
	s.announce(1, false)
	if err := c.Refocus(ctx, first); !errors.Is(err, ErrWindowGone) {
		t.Error("its number's next owner:", err)
	}
	for i := 3; i < 50; i++ {
		s.announce(i, false)
		s.window(i, 6)
	}
	// The list lets go of a closed window when it reads of that, which can be after
	// it asked for the news. So the desktop has seen them all only the second time.
	for range 2 {
		if _, err := c.Focused(ctx); !errors.Is(err, ErrNoFocus) {
			t.Error("nothing focused:", err)
		}
	}
	c.windows.mu.Lock()
	open, handlers := len(c.windows.open), len(c.windows.wl.handlers)
	c.windows.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if open != 2 || handlers > 10 || s.destroyed != 48 {
		t.Errorf("%d windows, %d handlers, %d destroyed; want 2, few, 48", open, handlers, s.destroyed)
	}
}

func TestRefocusRefused(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{})
	if _, err := c.Focused(ctx); !errors.Is(err, ErrNoFocusControl) {
		t.Error("not offered:", err)
	}
	if err := c.Refocus(ctx, nil); !errors.Is(err, ErrNoFocusControl) {
		t.Error("not offered:", err)
	}

	s := &standIn{windows: []bool{true, false}, stubborn: true, hyprland: true, upright: true}
	ctx, c = openStandIn(t, s)
	first, err := c.Focused(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.focus(1, false)
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err := c.Refocus(short, first); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a desktop that does not answer:", err)
	}
	stopped := make(chan error)
	go func() { stopped <- c.Refocus(ctx, first) }()
	time.Sleep(100 * time.Millisecond)
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Error("release:", err)
	}
	s.lock(true)
	if _, err := c.Focused(ctx); !errors.Is(err, ErrLocked) {
		t.Error("locked:", err)
	}
	if err := c.Refocus(ctx, first); !errors.Is(err, ErrLocked) {
		t.Error("locked:", err)
	}
}

func TestFocusTakenDuringRefocus(t *testing.T) {
	s := &standIn{windows: []bool{true, false}}
	ctx, c := openStandIn(t, s)
	first, err := c.Focused(ctx)
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Focused(ctx)
	if err != nil || first == again || *first != *again {
		t.Fatal("two calls for one window:", err)
	}
	s.then(func() { s.focus(1, false); s.focus(2, true) })
	if err := c.Refocus(ctx, first); err == nil || !strings.Contains(err.Error(), "taken from the window") {
		t.Error("the focus was taken:", err)
	}
	if other, err := c.Focused(ctx); err != nil || *other == *first {
		t.Error("it was activated again:", err)
	}
	s.then(func() { s.window(1, 6) })
	if err := c.Refocus(ctx, first); !errors.Is(err, ErrWindowGone) {
		t.Error("the window closed:", err)
	}
}

func TestWindowListReconnects(t *testing.T) {
	s := &standIn{windows: []bool{true}}
	ctx, c := openStandIn(t, s)
	old, err := c.Focused(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_ = s.list.Close()
	s.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	now, err := c.Focused(ctx)
	if err != nil || *now == *old {
		t.Fatal("not read anew:", err)
	}
	if err := c.Refocus(ctx, old); !errors.Is(err, ErrWindowGone) {
		t.Error("a window from the lost list:", err)
	}
	if err := c.Refocus(ctx, now); err != nil {
		t.Error(err)
	}
}
