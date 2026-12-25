package browser

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	glide       = 180 * time.Millisecond // a little longer than the cursor takes to move
	clickTime   = 2 * time.Second        // from the press until it is known where the click landed
	cleanupTime = 250 * time.Millisecond
)

// want names one target for page.js: the search field, or a result exactly as
// it was read.
type want struct {
	Kind  string `json:"kind"` // field or result
	Index int    `json:"index"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// point is where a target is. It is clear if nothing covers it there.
type point struct {
	Found, Clear bool
	X, Y         float64
}

func mouse(kind string, x, y float64) map[string]any {
	m := map[string]any{"type": kind, "x": x, "y": y}
	if kind != "mouseMoved" {
		m["button"], m["clickCount"] = "left", 1
	}
	return m
}

// click moves the drawn cursor to the target, checks both, and clicks once. After an
// error the action must fail with that error, because do then stops the page, and
// nothing may repeat the click. It may have reached the page.
//
// Without an error, a click on the field has landed there. Whether the field has
// focus is for the caller to read. A click on a result has landed, or the page went
// away or stopped answering after a document was let through since the press. That
// says nothing about which one, so the caller still needs its grant just before this
// and arrive after it.
func (b *Browser) click(ctx context.Context, p page, w want) error {
	pressed, armed := false, false
	defer func() {
		if pressed || armed {
			b.letGo(p, pressed)
		}
	}()
	// An answer can be lost, so the page counts as armed as soon as it is asked.
	arm := func() (now point, err error) {
		armed = true
		err = b.ask(ctx, p, &now, "arm", w)
		return now, err
	}

	var at point
	if err := b.ask(ctx, p, &at, "aim", w, true); err != nil {
		return err
	}
	for try := 0; ; try++ {
		if !at.Found {
			return ErrStale
		}
		if err := b.glide(ctx, p, at.X, at.Y); err != nil {
			return err
		}
		now, err := arm()
		if err != nil {
			return err
		}
		if now.Found && now.X == at.X && now.Y == at.Y {
			break
		}
		if try == 3 {
			return fmt.Errorf("%w: the target keeps moving", ErrStale)
		}
		at = now
	}
	check := func() error {
		if err := turn.Wait(ctx); err != nil {
			return err
		}
		if err := b.visible(ctx); err != nil {
			return err
		}
		now, err := arm()
		switch {
		case err != nil:
			return err
		case !now.Found:
			return ErrStale
		case now.X != at.X || now.Y != at.Y:
			return fmt.Errorf("%w: the target moved", ErrStale)
		case !now.Clear:
			return fmt.Errorf("%w: something covers the target", ErrHandoff)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := b.call(ctx, "Input.dispatchMouseEvent", mouse("mouseMoved", at.X, at.Y), nil); err != nil {
		return swapped(err)
	}
	// Check again, because the page may have reacted to the pointer. A hold can last
	// long enough for anything to change, so none may come between this and the press.
	for held := true; held; held, _ = turn.State(ctx) {
		if err := check(); err != nil {
			return err
		}
	}

	limited, cancel := context.WithTimeout(ctx, clickTime)
	defer cancel()
	// No hold may stop the click halfway, or keep it unknown where it landed.
	input := turn.WithoutHold(limited)
	late := func(err error) bool { return ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) }
	lost := func(err error) error {
		if late(err) {
			return fmt.Errorf("%w: the page did not answer the click", ErrUnverified)
		}
		return swapped(err)
	}
	before := b.lastAllowed()
	pressed = true
	if err := b.call(input, "Input.dispatchMouseEvent", mouse("mousePressed", at.X, at.Y), nil); err != nil {
		return lost(err)
	}
	// The button must not stay down until a hold ends. A result is let go off target,
	// because the person may be asking for something else. The field only gets focus,
	// so that click is finished.
	if held, _ := turn.State(ctx); held && w.Kind != "field" {
		return fmt.Errorf("%w: speech interrupted the click", ErrUnverified)
	}
	if err := b.call(input, "Input.dispatchMouseEvent", mouse("mouseReleased", at.X, at.Y), nil); err != nil {
		return lost(err)
	}
	pressed = false
	var landed struct{ Hit bool }
	if err := b.ask(input, p, &landed, "disarm"); err != nil {
		if w.Kind != "field" && (late(err) || ctx.Err() == nil && errors.Is(err, ErrStale)) && b.lastAllowed() != before {
			return nil
		}
		return lost(err)
	}
	armed = false
	if !landed.Hit {
		return fmt.Errorf("%w: the click did not land on the target", ErrStale)
	}
	return nil
}

// lastAllowed is the last document that the running action was allowed to load.
func (b *Browser) lastAllowed() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.latest
}

// letGo releases the button away from any target, so that a press never becomes a
// click, and then disarms the page. It ignores a hold and has its own time limits,
// because the action's may be over.
//
// The release takes its place in line at once and keeps it, like a post, but here a
// refusal is seen. A busy page gets to it later, in order. An answer to any later
// command proves that it was written. So it cannot outlast an action that fails,
// which stops the page or closes the browser.
func (b *Browser) letGo(p page, pressed bool) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTime)
	defer cancel()
	for refused := false; pressed; {
		b.mu.Lock()
		session := b.session
		b.mu.Unlock()
		reply := make(chan message, 1)
		q, err := b.conn.queue(session, "Input.dispatchMouseEvent", mouse("mouseReleased", -1, -1), reply)
		if err != nil {
			b.Close()
			return
		}
		go func() { _ = b.conn.send(context.Background(), q) }()
		closed := false
		select {
		case m := <-reply:
			refused = m.Error != nil
		case <-ctx.Done():
		case <-b.conn.done:
			closed = true
		}
		// Like call, forget the answer once nobody waits for it. The release itself
		// keeps its place.
		b.conn.mu.Lock()
		delete(b.conn.pending, q.id)
		b.conn.mu.Unlock()
		if closed {
			return
		}
		if !refused {
			break
		}
		// Chromium rejects commands caught in a page swap. This one clicks nothing,
		// so it can be repeated. If that does not help, the button may still be down.
		if sleep(ctx, 10*time.Millisecond) != nil {
			b.Close()
			return
		}
	}
	// A page that did not answer in time must still be disarmed, or it would go on
	// dropping what the person does there.
	limited, done := context.WithTimeout(context.Background(), cleanupTime)
	defer done()
	_ = b.ask(limited, p, new(any), "disarm")
}

// glide moves the drawn cursor and waits until the page shows it there.
func (b *Browser) glide(ctx context.Context, p page, x, y float64) error {
	if err := b.ask(ctx, p, new(any), "cursor", x, y); err != nil {
		return err
	}
	for range 10 {
		if err := sleep(ctx, glide); err != nil {
			return err
		}
		var at *struct{ X, Y float64 }
		if err := b.ask(ctx, p, &at, "at"); err != nil {
			return err
		}
		if at != nil && max(at.X-x, x-at.X, at.Y-y, y-at.Y) < 1 {
			return nil
		}
	}
	return fmt.Errorf("%w: the cursor could not be shown on the target", ErrUnverified)
}
