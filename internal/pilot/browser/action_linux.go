package browser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	actionTime = 25 * time.Second
	poll       = 40 * time.Millisecond
)

// denial marks the error of a context's own check, so that do still reports it if the
// browser has closed too.
type denial struct{ error }

func (d denial) Unwrap() error { return d.error }

// do runs one action at a time. When it returns, no permit is left and no release
// can still be written. After a failure the page has also been told to stop loading,
// or the browser is closed. ErrClosed leaves the action's result unknown. It comes
// with the refusal if a command was refused first, which closes the browser when part
// of the command had left. The end of parent hides both.
//
// An action may load several documents, one after another. Each needs its own grant,
// just before the input that causes it, and its own arrive. Success means that the
// last document let through is also the last that arrive accepted, and that it is
// still in the page. An action that loads none says nothing about the page.
//
// A verified challenge pauses Pilot. Then only an action that takes over can run,
// and any other is refused with ErrHandoff. An action that ends with an ErrHandoff
// of its own fails as with any other error, and pauses nothing.
func (b *Browser) do(parent context.Context, takeOver bool, fn func(context.Context) error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	select {
	case b.turn <- struct{}{}:
		defer func() { <-b.turn }()
	case <-parent.Done():
		return parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, actionTime)
	defer cancel()
	go func() { // an action ends with the browser, even during a hold
		select {
		case <-b.exited:
			b.conn.shut() // a descendant may keep the pipes open
		case <-b.conn.done:
		case <-ctx.Done():
		}
		cancel()
	}()

	err := b.visible(ctx)
	switch {
	case err != nil || b.ended():
	case !takeOver && b.paused():
		err = ErrHandoff
	default:
		b.begin()
		err = b.settle(ctx, fn(ctx))
	}

	var left error
	if b.ended() {
		left = b.Cleanup()
		var why denial
		if errors.As(err, &why) {
			err = fmt.Errorf("%w: %w", ErrClosed, why)
		} else {
			err = ErrClosed
		}
	}
	switch {
	case err == nil:
		return nil // settle has already looked for a cancellation
	case errors.Is(err, ErrHandoff) && b.paused():
		return err
	case parent.Err() != nil:
		err = parent.Err()
	case errors.Is(err, context.DeadlineExceeded):
		err = fmt.Errorf("%w in time", ErrUnverified)
	}
	if left != nil {
		return fmt.Errorf("%w: %w", err, left)
	}
	return err
}

func (b *Browser) ended() bool {
	select {
	case <-b.exited:
	case <-b.conn.done:
	default:
		return false
	}
	return true
}

// begin gives the page to an action. Whatever an earlier one left no longer counts.
func (b *Browser) begin() {
	b.replace(nil)
	b.mu.Lock()
	b.pause, b.latest, b.accepted = false, "", ""
	b.mu.Unlock()
}

// settle ends the action's permit, waits for its releases, and only then decides the
// action's final result. A cancellation before that still makes it a failure.
func (b *Browser) settle(ctx context.Context, err error) error {
	b.replace(nil) // so nothing changes latest and accepted any more
	var c *challenge
	switch {
	case errors.As(err, &c):
		if err = b.handOff(ctx, c.page); errors.As(err, &c) {
			return err
		}
	case err == nil && b.latest != b.accepted:
		err = ErrStale // even if the page does not show the other document yet
	case err == nil && b.accepted != "":
		var f document
		if f, err = b.frame(ctx); err == nil && f.Loader != b.accepted {
			err = ErrStale
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		b.stopLoading()
	}
	return err
}

// stopLoading has its own time limit, because the action's may be over. Chromium
// rejects commands caught in a page swap, and repeating this one is harmless.
// Without an answer the browser is stuck, so it is closed.
func (b *Browser) stopLoading() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		err := b.call(ctx, "Page.stopLoading", nil, nil)
		if err == nil {
			return
		}
		if !errors.Is(err, errProtocol) || sleep(ctx, 10*time.Millisecond) != nil {
			b.Close()
			return
		}
	}
}

// handOff pauses Pilot if p still shows a challenge, and returns that challenge. Any
// other error pauses nothing. The action's permit must be over already.
func (b *Browser) handOff(ctx context.Context, p page) error {
	asked, err := url.Parse(p.url)
	if err != nil || !b.scope.site(asked) {
		return ErrBlocked
	}
	if b.latest != "" && b.latest != p.loader {
		return ErrStale
	}
	var c *challenge
	if _, err = b.state(ctx, p); !errors.As(err, &c) {
		return cmp.Or(err, ErrStale) // without an error, the challenge is gone
	}
	f, err := b.frame(ctx)
	if err != nil {
		return err
	}
	now, err := url.Parse(f.URL)
	if err != nil || f.Loader != p.loader || !sameOrigin(now, asked) {
		return ErrStale
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil || b.ended() {
		return cmp.Or(err, ErrClosed)
	}
	b.pause = true
	return c
}

// paused reports whether a challenge has the page. That permits no document.
func (b *Browser) paused() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pause
}

func (b *Browser) visible(ctx context.Context) error {
	w, ok, err := b.desk.find(ctx, b.app)
	switch {
	case ctx.Err() != nil:
		return ctx.Err() // err would only say that the socket is closed
	case err != nil:
		return err
	case !ok || !w.visible:
		return ErrHidden
	}
	return nil
}

// wait is turn.Wait, but a refusal by the check of ctx is a denial.
func wait(ctx context.Context) error {
	err := turn.Wait(ctx)
	if err == nil || err == ctx.Err() {
		return err
	}
	return denial{err}
}

// call sends a command to the page once no hold is set. If the check of ctx refuses it,
// before or during the write, the error is a denial.
func (b *Browser) call(ctx context.Context, method string, params, out any) error {
	if err := wait(ctx); err != nil {
		return err
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session == "" { // it would go to the browser itself
		return fmt.Errorf("%w: no page is attached", ErrUnverified)
	}
	err := b.conn.call(ctx, session, method, params, out)
	// An encoder's error may wrap another error and still quote the data.
	if _, bad := err.(unusable); bad {
		return fmt.Errorf("%w: the browser gave an unusable answer", ErrUnverified)
	}
	if err == nil || err == ctx.Err() || errors.Is(err, errProtocol) || errors.Is(err, ErrClosed) {
		return err
	}
	return denial{err} // conn.call has no other error
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return ctx.Err()
}
