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
// p must be the last document that the action was allowed to load, if it was allowed
// any. If another one was let through before the press, even before the click began,
// nothing is pressed and the click fails with ErrStale.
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
	// An answer can be lost, so the page counts as armed as soon as it is asked, and
	// until it says that it no longer is. Neither command waits for a hold, because
	// the page could be armed during that wait. rest does it before them.
	arm := func() (now point, err error) {
		armed = true
		err = b.ask(turn.WithoutHold(ctx), p, &now, "arm", w)
		return now, err
	}
	disarm := func() error {
		err := b.ask(turn.WithoutHold(ctx), p, new(any), "disarm")
		armed = armed && err != nil
		return err
	}
	// rest returns once no hold is set, with a channel that the next one closes. An
	// armed page drops what the person does elsewhere in it, so it is disarmed first.
	rest := func() (<-chan struct{}, error) {
		for {
			held, next := turn.State(ctx)
			if !held {
				return next, ctx.Err()
			}
			if armed {
				if err := disarm(); err != nil {
					return nil, err
				}
			}
			if err := wait(ctx); err != nil {
				return nil, err
			}
		}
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
		if _, err := rest(); err != nil {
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
		if err := disarm(); err != nil { // the cursor takes a while to follow
			return err
		}
		at = now
	}
	// check looks at everything, and leaves the page armed. A hold can last long enough
	// for anything to change, so after even a short one it looks again. The input that
	// it is for must follow at once, without another wait.
	check := func() error {
		for {
			next, err := rest()
			if err != nil {
				return err
			}
			held := func() bool {
				select {
				case <-next:
					return true
				default:
					return false
				}
			}
			if err := b.visible(ctx); err != nil {
				return err
			}
			if held() {
				continue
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
			case !held():
				return nil
			}
		}
	}
	if err := check(); err != nil {
		return err
	}
	if err := b.call(turn.WithoutHold(ctx), "Input.dispatchMouseEvent", mouse("mouseMoved", at.X, at.Y), nil); err != nil {
		return swapped(err)
	}
	// Check again, because the page may have reacted to the pointer.
	if err := check(); err != nil {
		return err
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
	// Another document can be let through at any moment, and the old page may still
	// answer until it is there. So this is asked again as the press gets its turn in the
	// pipe. A release of a document that comes later is also written later. The check
	// takes only mu, and nothing that holds mu waits for the pipe.
	unreplaced := turn.WithCheck(input, func() error {
		if b.replaced(p) {
			return ErrStale
		}
		return nil
	})
	pressed = true
	switch err := b.call(unreplaced, "Input.dispatchMouseEvent", mouse("mousePressed", at.X, at.Y), nil); {
	case err == denial{ErrStale}: // it was not written, and nobody denied permission
		pressed = false
		return fmt.Errorf("%w: another document was let through before the click", ErrStale)
	case err != nil:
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
		// Before the press there was no other document.
		if w.Kind != "field" && (late(err) || ctx.Err() == nil && errors.Is(err, ErrStale)) && b.replaced(p) {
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

// replaced reports whether the running action was allowed to load a document, and the
// last one is not p. It need not be in the page yet.
func (b *Browser) replaced(p page) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.latest != "" && b.latest != p.loader
}

// letGo releases the button away from any target, so that a press never becomes a
// click, and then disarms the page. It ignores a hold and has its own time limits,
// because the action's may be over.
//
// Both commands keep their place in line, however long the browser reads nothing. A
// busy page gets to them later, in order. An answer to any later command proves that
// they were written. So they cannot outlast an action that fails, which stops the
// page or closes the browser.
func (b *Browser) letGo(p page, pressed bool) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTime)
	defer cancel()
	for again := false; pressed; again = true {
		refused, err := b.leave(ctx, "Input.dispatchMouseEvent", mouse("mouseReleased", -1, -1))
		switch {
		case errors.Is(err, ErrClosed):
			return
		case err == nil && !refused, errors.Is(err, context.DeadlineExceeded) && !again:
			pressed = false
		// Chromium rejects commands caught in a page swap. This one clicks nothing, so it
		// can be repeated. If that does not help, the button may still be down.
		case !refused || sleep(ctx, 10*time.Millisecond) != nil:
			b.Close()
			return
		}
	}
	// A page that did not answer in time must still be disarmed, or it would go on
	// dropping what the person does there. A refusal means that it is gone. This is
	// what ask sends, but ask gives up its place when its time is over.
	limited, done := context.WithTimeout(context.Background(), cleanupTime)
	defer done()
	_, _ = b.leave(limited, "Runtime.evaluate", map[string]any{"contextId": p.world, "returnByValue": true,
		"expression": fmt.Sprintf("(() => { if (globalThis.afk?.token !== %q) throw 0; return afk.disarm(...[]) ?? null })()", p.token)})
}

// leave puts a command in line at once and leaves it there, like a post. Only the
// wait for its answer ends with ctx. It tells whether the browser refused it.
func (b *Browser) leave(ctx context.Context, method string, params any) (refused bool, err error) {
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	reply := make(chan message, 1)
	q, err := b.conn.queue(session, method, params, reply)
	if err != nil {
		return false, err
	}
	go func() { _ = b.conn.send(context.Background(), q) }()
	select {
	case m := <-reply:
		refused = m.Error != nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-b.conn.done:
		err = ErrClosed
	}
	// Like call, forget the answer once nobody waits for it.
	b.conn.mu.Lock()
	delete(b.conn.pending, q.id)
	b.conn.mu.Unlock()
	return refused, err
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
