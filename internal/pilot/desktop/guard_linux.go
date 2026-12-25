package desktop

import (
	"context"
	"errors"
	"time"
)

var errEarly = errors.New("Stop was pressed before its test was ready. Retry and wait for the prompt.")

// sessionError reports why a session ended without hiding a real task error.
func sessionError(stop, task error) error {
	switch {
	case stop == nil:
		return task
	case task == nil || task == stop || task == context.Canceled:
		return stop
	}
	return errors.Join(stop, task)
}

// Guard runs a session only after a test press, under the same portal
// binding. A second press, portal loss or timeout cancels even a busy
// session. No shortcut registration survives this call. prompt must return
// once its text is visible. A press that the bus sent here before then is
// refused, and so is one sent before the bus answers a query made right after.
// One still on its way to the bus by then cannot be told from a later press.
func Guard(parent context.Context, prompt func(string), run func(context.Context) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	task := Task{cancel: cancel}
	ready, shown, tested := make(chan string, 1), make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- task.watchPrompted(ctx, ready, shown, tested) }()
	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	var err error
	select {
	case trigger := <-ready:
		if trigger == "" {
			err = errors.New("No Stop key assigned. Bind afk-pilot-stop in your desktop shortcut settings, then retry.")
		} else {
			prompt("Press " + trigger + " to test emergency Stop. Press it again to end this session.")
			close(shown)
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
	switch {
	case parent.Err() != nil:
		return sessionError(parent.Err(), err)
	case interrupted && portalErr != nil:
		return sessionError(portalErr, err)
	case interrupted:
		return sessionError(context.Canceled, err)
	}
	return err
}
