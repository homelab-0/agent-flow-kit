package hotkey

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"
	"time"
)

// desktop is a compositor that AFK can ask for keys.
type desktop interface {
	// taken names what uses k already, AFK's own keys aside.
	taken(ctx context.Context, k Key) (string, error)
	// claim looks at all keys first and then takes all or none. What an earlier AFK left is replaced.
	claim(ctx context.Context, actions []Action) error
	release(ctx context.Context, actions []Action) error
	// listen connects to the desktop's events. The function waits until the configuration was loaded again.
	listen(ctx context.Context) (net.Conn, func(*bufio.Reader) error, error)
}

// Taken says what already uses k, or "" if nothing does. It is ErrUnknown if this desktop can't tell.
func Taken(ctx context.Context, k Key) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	d, err := running()
	if err != nil {
		return "", err
	}
	return d.taken(ctx, k)
}

// Claim gives AFK the keys until Close. It never changes a file. A key that is taken is
// an error that names it, and then AFK gets none of them. One AFK at a time can have keys.
func Claim(ctx context.Context, actions ...Action) (*Claimed, error) {
	if err := usable(actions); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	d, err := running()
	if err != nil {
		return nil, err
	}
	conn, next, err := d.listen(ctx) // before the claim, so that no reload is missed
	if err != nil {
		return nil, err
	} else if err = d.claim(ctx, actions); err != nil {
		_ = conn.Close()
		return nil, err
	}
	c := &Claimed{lost: make(chan error, 1)}
	stopped, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := follow(stopped, d, actions, conn, next); err != nil && stopped.Err() == nil {
			c.lost <- err
		}
	}()
	c.close = sync.OnceValue(func() error {
		stop()
		ctx, cancel := context.WithTimeout(context.Background(), patience)
		defer cancel()
		select {
		case <-done: // a claim under way must not come after the release
		case <-ctx.Done():
		}
		return d.release(ctx, actions)
	})
	return c, nil
}

// watch tells of every reload, until the connection is gone.
func watch(conn net.Conn, next func(*bufio.Reader) error) (loaded, gone chan struct{}) {
	loaded, gone = make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(gone)
		defer conn.Close()
		for in := bufio.NewReader(conn); next(in) == nil; {
			select {
			case loaded <- struct{}{}:
			default: // one is waiting already
			}
		}
	}()
	return loaded, gone
}

// follow claims the keys again each time the desktop has loaded its configuration. A
// desktop that is busy or refuses gets more time, which starts anew with another reload.
func follow(stopped context.Context, d desktop, actions []Action, conn net.Conn, next func(*bufio.Reader) error) error {
	loaded, gone := watch(conn, next)
	defer func() { _ = conn.Close() }()
	var until time.Time
	var retry <-chan time.Time // nil while AFK has its keys
	for alone := false; ; {
		select {
		case <-stopped.Done():
			return nil
		case <-loaded:
			until = time.Now().Add(stamina)
		case <-gone: // the desktop has ended, or dropped a listener that was too slow
			if retry == nil {
				until = time.Now().Add(stamina)
			}
			alone, gone, retry = true, nil, time.After(stamina/40)
			continue
		case <-retry:
		}
		// Not cut short by Close, because the desktop could act on it after the release.
		ctx, cancel := context.WithTimeout(context.Background(), patience/3)
		var err error
		if alone { // first, because a reload may have been missed
			var fresh net.Conn
			if fresh, next, err = d.listen(ctx); err == nil {
				conn, alone = fresh, false
				loaded, gone = watch(conn, next)
			}
		}
		if err == nil {
			err = d.claim(ctx, actions)
		}
		cancel()
		if retry = nil; err == nil {
			continue
		}
		if (errors.As(err, new(inUse)) || time.Now().After(until)) && len(loaded) == 0 {
			return err
		}
		retry = time.After(stamina / 40)
	}
}

// dial connects to a socket. Everything on it ends with the context, until the function is called.
func dial(ctx context.Context, path string) (net.Conn, func() bool, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	for errors.Is(err, syscall.EAGAIN) && ctx.Err() == nil { // too many others are waiting for the desktop
		time.Sleep(10 * time.Millisecond)
		conn, err = new(net.Dialer).DialContext(ctx, "unix", path)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("AFK can't reach the desktop: %w", err)
	}
	return conn, context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) }), nil
}

// late turns the error of a read or write into a sentence.
func late(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return errors.New("the desktop gave no answer")
	}
	return fmt.Errorf("the desktop didn't answer: %w", err)
}
