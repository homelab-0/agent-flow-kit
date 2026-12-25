package browser

import (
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

// do runs one action at a time. When it returns, no release under the action's
// permit can still be written. After a failure the page has also been told to stop
// loading, or the browser is closed. ErrClosed leaves the action's result unknown.
//
// No action runs under a handoff. One that takes over ends it first, and any other
// is refused with ErrHandoff. A new handoff is the only permit that do can leave
// behind. ErrHandoff without a verified challenge gives no permission.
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
		b.replace(nil)
		err = b.settle(ctx, fn(ctx))
	}

	var left error
	if b.ended() {
		left = b.Cleanup()
		b.replace(nil) // a handoff may have come after the one in Close
		err = ErrClosed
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

// settle ends the action's permit and returns the action's final result. A
// cancellation that comes before the permit has ended still makes it a failure.
func (b *Browser) settle(ctx context.Context, err error) error {
	var c *challenge
	if errors.As(err, &c) {
		if err = b.handOff(ctx, c.page); err == nil {
			return c
		}
	}
	b.replace(nil)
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

// handOff gives the challenge on p to the person until an action takes over, if p is
// still in place. After an error the caller must end the permit.
func (b *Browser) handOff(ctx context.Context, p page) error {
	f, err := b.frame(ctx)
	if err != nil {
		return err
	}
	asked, err := url.Parse(p.url)
	if err != nil || !b.scope.site(asked) {
		return ErrBlocked
	}
	now, err := url.Parse(f.URL)
	same := err == nil && f.Loader == p.loader && sameOrigin(now, asked)
	if (!same || !b.entrust(ctx, p.loader, asked)) && ctx.Err() == nil {
		return ErrStale
	}
	return ctx.Err()
}

// entrust replaces the action's permit with the person's, unless ctx is over or the
// action let another document through after the one that asked. The new permit
// covers the site that asked and the search site, and is never held for speech.
func (b *Browser) entrust(ctx context.Context, loader string, asked *url.URL) bool {
	p := &permit{handoff: true, allow: func(u *url.URL) bool {
		return sameOrigin(u, asked) || b.scope.gate(u) || sameOrigin(u, b.scope.search)
	}}
	p.ctx, p.end = context.WithCancel(context.Background())
	return b.replaceIf(p, func(old *permit) bool {
		return ctx.Err() == nil && (old == nil || old.loader == "" || old.loader == loader)
	})
}

// paused reports whether the page is the person's.
func (b *Browser) paused() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.permit != nil && b.permit.handoff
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

// call sends a command to the page once no hold is set.
func (b *Browser) call(ctx context.Context, method string, params, out any) error {
	if err := turn.Wait(ctx); err != nil {
		return err
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session == "" { // it would go to the browser itself
		return fmt.Errorf("%w: no page is attached", ErrUnverified)
	}
	err := b.conn.call(ctx, session, method, params, out)
	if err == nil || ctx.Err() != nil || errors.Is(err, errProtocol) || errors.Is(err, ErrClosed) {
		return err
	}
	return fmt.Errorf("%w: the browser gave an unusable answer", ErrUnverified)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return ctx.Err()
}
