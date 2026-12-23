package desktop

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// WriterUI is the local terminal. Confirm must honor cancellation, accept
// only a fresh answer, and never approve on timeout or EOF.
type WriterUI struct {
	Message func(context.Context, string) bool
	// For insert and preview, compare against the supplied code without
	// printing it. Only the new Writer window should display that code.
	Confirm func(ctx context.Context, message, word, windowCode string) bool
}

// RunWriter owns the portal and the private app for a single interactive run.
// No existing window, saved grant, automatic approval or remote model option.
func RunWriter(parent context.Context, model *LocalDraftModel, note string, ui WriterUI) (result Receipt, err error) {
	if !validDraft(note) {
		return result, errors.New("enter one non-empty line of plain text up to 512 bytes")
	}
	if model == nil || ui.Message == nil || ui.Confirm == nil {
		return result, ErrDenied
	}
	display, err := writerDisplay()
	if err != nil {
		return result, err
	}
	defer display.Close()
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if !ui.Confirm(ctx, "Test a temporary global Stop shortcut? Your desktop may remember the binding.", "test", "") {
		return result, ErrDenied
	}

	var task Task
	ready, tested := make(chan string, 1), make(chan struct{})
	done := make(chan struct{})
	var portalErr error
	go func() {
		defer close(done)
		defer cancel()
		portalErr = task.watchShortcut(ctx, ready, tested)
	}()
	defer func() {
		interrupted := ctx.Err()
		cancel()
		<-done
		if interrupted != nil {
			switch {
			case parent.Err() != nil:
				err = parent.Err()
			case interrupted == context.DeadlineExceeded:
				err = interrupted
			case portalErr != nil:
				err = portalErr
			default:
				err = context.Canceled
			}
		}
	}()
	select {
	case trigger := <-ready:
		if trigger == "" {
			trigger = "your assigned shortcut"
		}
		if !ui.Message(ctx, "Press "+trigger+" once to test Stop. Writer is still closed.") {
			return result, ErrDenied
		}
	case <-ctx.Done():
		return result, ctx.Err()
	}
	select {
	case <-tested:
	case <-ctx.Done():
		return result, ctx.Err()
	}
	if !ui.Confirm(ctx, "Stop verified. Press it again anytime to end the session. Open a new temporary Writer window?", "open", "") {
		return result, ErrDenied
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if !ui.Message(ctx, "Return to this terminal for each approval. Writer will close without saving.") {
		return result, ErrDenied
	}
	w, closeApp, err := openWriter(ctx, display)
	if err != nil {
		return result, err
	}
	defer closeApp()

	failures := make(chan error, 1)
	plan := func(ctx context.Context, v View) (Proposal, error) {
		a, err := model.Suggest(ctx, v.DraftReady)
		if err != nil {
			failures <- err
		}
		return Proposal{ID: v.ID, Action: a}, err
	}
	approve := func(ctx context.Context, s Step) bool {
		switch s.Action {
		case SetDraft:
			return ui.Confirm(ctx, fmt.Sprintf("Insert exactly %q in the empty Writer document?", s.Draft), "insert", w.insertCode)
		case Preview:
			return ui.Confirm(ctx, "Text verified. Open Print Preview without printing?", "preview", w.previewCode)
		default:
			return false
		}
	}
	result, err = task.Run(w.live, w.target, note, w, plan, approve)
	if err == ErrProposal {
		select {
		case err = <-failures:
		default:
		}
	}
	if err == nil {
		// The final prompt keeps the verified preview visible. Closing
		// Writer here cannot invalidate either completed action.
		ui.Confirm(w.live, "Print Preview verified. Press Enter to close the temporary document.", "", "")
	} else if context.Cause(w.live) == ErrTarget {
		return result, ErrTarget
	}
	return result, err
}
