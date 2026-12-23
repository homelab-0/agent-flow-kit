package desktop

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot"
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

// RunWriter inserts supplied text. A nil model uses fixed steps without
// a model call. Only an explicit Ollama tag opts into local planning.
func RunWriter(parent context.Context, model *LocalDraftModel, note string, ui WriterUI) (Receipt, error) {
	return runWriter(parent, model, note, ui, nil)
}

// ComposeWriter keeps both drafting and planning on the explicit local model.
func ComposeWriter(parent context.Context, model *LocalDraftModel, request string, ui WriterUI) (Receipt, error) {
	if model == nil {
		return Receipt{}, ErrDenied
	}
	return runWriter(parent, model, request, ui, func(ctx context.Context) (string, error) {
		send := fmt.Sprintf("Send once to local Ollama (%s at %s)? No plan quota.\nSystem: %s\nRequest: %s",
			model.model, ollama, quoteWriterText(localDraftInstruction), quoteWriterText(request))
		if !ui.Confirm(ctx, send, "send", "") || !ui.Message(ctx, "Drafting locally. Writer is still closed.") {
			return "", ErrDenied
		}
		return model.compose(ctx, request)
	})
}

// ComposeWriterAFK uses Pilot's reviewed, single-attempt answer path. The
// offer and its bound prompt never reach the desktop controller.
func ComposeWriterAFK(parent context.Context, review pilot.Review, request string, ui WriterUI) (Receipt, error) {
	if review == nil {
		return Receipt{}, ErrDenied
	}
	return runWriter(parent, nil, request, ui, func(ctx context.Context) (string, error) {
		prompt := "Draft a short note. Return only the note in one line of plain text, at most 512 UTF-8 bytes. No commentary or markup.\nRequest: " + request
		offer, err := review(ctx, prompt, false)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil || offer.Run == nil || offer.Harness == "" || offer.Model == "" || offer.Destination == "" {
			return "", errors.New("could not review an eligible AFK route. Check afk harness or try an installed Ollama tag")
		}
		var cost string
		switch offer.Cost {
		case "Plan", "Gateway plan":
			cost = offer.Cost + " (uses subscription allowance)"
		case "Free":
			cost = "Free (shares text with a remote service)"
		case "Local":
			cost = "Local (no plan quota)"
		default:
			return "", ErrDenied
		}
		effort := offer.Effort
		if effort == "" {
			effort = "harness default"
		}
		send := fmt.Sprintf("Send one AFK request?\nHarness: %s\nModel: %s\nEffort: %s\nDestination: %s\nCost: %s\nExact prompt: %s",
			quoteWriterText(offer.Harness), quoteWriterText(offer.Model), quoteWriterText(effort), quoteWriterText(offer.Destination), cost, quoteWriterText(prompt))
		if !ui.Confirm(ctx, send, "send", "") || !ui.Message(ctx, "Drafting once. Writer is still closed.") {
			return "", ErrDenied
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		answer, err := offer.Run(ctx)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			// Provider errors may contain the request, credentials or controls.
			return "", errors.New("AFK could not complete the reviewed route. No retry. Start again to review a new route")
		}
		return proposedNote(answer)
	})
}

func runWriter(parent context.Context, model *LocalDraftModel, note string, ui WriterUI, compose func(context.Context) (string, error)) (result Receipt, err error) {
	if !validDraft(note) {
		return result, errors.New("enter one non-empty line of plain text up to 512 bytes")
	}
	if ui.Message == nil || ui.Confirm == nil {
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
	if compose != nil {
		if ctx.Err() != nil || !ui.Message(ctx, open) {
			return result, ErrDenied
		}
		note, err = compose(ctx)
		if err != nil {
			return result, err
		}
		open = "Proposed note (review for accuracy)\n" + quoteWriterText(note)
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
		if model == nil {
			action := SetDraft
			if v.DraftReady {
				action = Preview
			}
			return Proposal{ID: v.ID, Action: action}, nil
		}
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
