package desktop

import (
	"context"
	"errors"
	"time"
)

// Guard runs a session only after a test press, under the same portal
// binding. A second press, portal loss or timeout cancels even a busy
// session. No shortcut registration survives this call.
func Guard(parent context.Context, prompt func(string), run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	task := Task{cancel: cancel}
	ready, tested := make(chan string, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- task.watchShortcut(ctx, ready, tested) }()
	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	var err error
	select {
	case trigger := <-ready:
		if trigger == "" {
			err = errors.New("No Stop key assigned. Bind afk-pilot-stop in your desktop shortcut settings, then retry.")
		} else {
			prompt("Press " + trigger + " to test emergency Stop. Press it again to end this session.")
			select {
			case <-tested:
				if ctx.Err() == nil {
					err = run(ctx)
				}
			case <-ctx.Done():
			case <-timer.C:
				err = errors.New("Stop key not tested. Retry and press the assigned shortcut.")
			}
		}
	case <-ctx.Done():
	case <-timer.C:
		err = errors.New("Stop shortcut request timed out. Retry in a desktop with global shortcuts.")
	}
	interrupted := ctx.Err() != nil
	cancel()
	portalErr := <-done
	if parent.Err() != nil {
		return parent.Err()
	}
	if interrupted {
		if portalErr != nil {
			return portalErr
		}
		return context.Canceled
	}
	return err
}
