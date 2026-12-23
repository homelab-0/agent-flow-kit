package desktop

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// %q leaves printable but invisible selectors and fillers literal. Show
// their exact escapes at every approval without changing the actual note.
func quoteWriterText(s string) string {
	var out strings.Builder
	for _, r := range strconv.Quote(s) {
		if invisibleDraftRune(r) {
			escaped := strconv.QuoteRuneToASCII(r)
			out.WriteString(escaped[1 : len(escaped)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// RunWriter owns the portal and the private app for a single interactive run.
// No existing window, saved grant, automatic approval or remote model option.
func RunWriter(parent context.Context, model *LocalDraftModel, note string, ui WriterUI) (Receipt, error) {
	return runWriter(parent, model, note, ui, false)
}

// ComposeWriter offers one local composition turn after a verified Stop
// press and a separate send approval. The original request stays out of Writer.
func ComposeWriter(parent context.Context, model *LocalDraftModel, request string, ui WriterUI) (Receipt, error) {
	return runWriter(parent, model, request, ui, true)
}

func runWriter(parent context.Context, model *LocalDraftModel, note string, ui WriterUI, compose bool) (result Receipt, err error) {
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

	// Stop must also cancel composition before Task.Run installs its own
	// cancellation function. Portal cleanup may take longer.
	task := Task{cancel: cancel}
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
	open := "Stop verified. Press it again anytime to end the session."
	if compose {
		send := fmt.Sprintf("%s\nSend this request once to local Ollama (%s)?\n%s", open, model.model, quoteWriterText(note))
		if !ui.Confirm(ctx, send, "send", "") {
			return result, ErrDenied
		}
		if !ui.Message(ctx, "Drafting locally. Writer is still closed.") {
			return result, ErrDenied
		}
		note, err = model.compose(ctx, note)
		if err != nil {
			return result, err
		}
		open = fmt.Sprintf("Proposed note from %s (review for accuracy)\n%s", model.model, quoteWriterText(note))
	}
	if !ui.Confirm(ctx, open+"\nOpen a new temporary Writer window?", "open", "") {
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
			return ui.Confirm(ctx, fmt.Sprintf("Insert exactly %s in the empty Writer document?", quoteWriterText(s.Draft)), "insert", w.insertCode)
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
