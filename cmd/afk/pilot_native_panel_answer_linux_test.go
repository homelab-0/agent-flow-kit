package main

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// lateContext holds back whoever waits for an answer until use is closed. A question asks
// for Done once, after it is shown and without the lock, so all that is pressed before then
// comes between the answer and its use.
type lateContext struct {
	context.Context
	use chan struct{}
}

func (c lateContext) Done() <-chan struct{} {
	<-c.use
	return c.Context.Done()
}

// Prompt returns what the person has answered, also if the session is over before it can use
// that. So an early press is reported after Allow, whatever comes next, and never without
// one. Either way the guard then finds the grant over, and nothing starts.
func TestPilotNativePanelPromptAnswer(t *testing.T) {
	early := errors.New("Stop was pressed before its test was ready. Retry and wait for the prompt.")
	const (
		slept  = "The computer slept, so the session ended."
		up     = "The time for this session is up."
		undone = "The Stop key was not set up."
	)
	sleep := func(s *sessionRig) { s.clock.sleep(time.Second) } // nothing notices that by itself yet
	expire := func(*sessionRig) { time.Sleep(grantTime); synctest.Wait() }
	for name, tc := range map[string]struct {
		do      []any // events and words, "cancel" for the context of Prompt and "again" for another Prompt
		allowed bool
		used    bool // Prompt has returned before the last one of do
		why     string
	}{
		"allow, end":           {[]any{"allow", "end"}, true, false, "Ended."},
		"allow, stop":          {[]any{"allow", "stop"}, true, false, "Stopped."},
		"allow, quit":          {[]any{"allow", "quit"}, true, false, ""},
		"allow, used, end":     {[]any{"allow", "end"}, true, true, "Ended."},
		"allow, used, stop":    {[]any{"allow", "stop"}, true, true, "Stopped."},
		"allow, used, quit":    {[]any{"allow", "quit"}, true, true, ""},
		"allow, decline, end":  {[]any{"allow", "decline", "end"}, true, false, "Ended."},
		"allow, sleep":         {[]any{"allow", sleep}, true, false, slept},
		"allow, expire":        {[]any{"allow", expire}, true, false, up},
		"allow, cancel":        {[]any{"allow", "cancel"}, true, false, undone},
		"allow, again":         {[]any{"allow", "again"}, true, false, "The Stop key could not be set up."},
		"decline, allow":       {[]any{"decline", "allow"}, false, false, undone},
		"end, allow":           {[]any{"end", "allow"}, false, false, "Ended."},
		"stop, allow":          {[]any{"stop", "allow"}, false, false, "Stopped."},
		"quit, allow":          {[]any{"quit", "allow"}, false, false, ""},
		"sleep, allow":         {[]any{sleep, "allow"}, false, false, slept},
		"expire, allow":        {[]any{expire, "allow"}, false, false, up},
		"cancel, allow":        {[]any{"cancel", "allow"}, false, false, undone},
		"again, allow":         {[]any{"again", "allow"}, false, false, "The Stop key could not be set up."},
		"another number, end":  {[]any{"allow 1", "end"}, false, false, "Ended."},
		"no answer, then late": {[]any{expire}, false, false, up},
	} {
		for _, press := range []bool{true, false} {
			t.Run(name+"/early press "+strconv.FormatBool(press), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := newSessionRig(t)
					s.tested <- struct{}{} // the key works, but by then the session is over
					use, goOn := make(chan struct{}), make(chan struct{})
					guard := s.parts.guard
					s.parts.guard = func(ctx context.Context, prompt func(string), run func(context.Context) error) error {
						return guard(ctx, func(text string) {
							prompt(text)
							if over := ctx.Err() != nil; over == tc.used {
								t.Errorf("the guard goes on with the grant over: %v", over)
							}
							<-goOn
						}, run)
					}
					if press {
						late := s.parts.guard
						s.parts.guard = func(ctx context.Context, prompt func(string), _ func(context.Context) error) error {
							_ = late(ctx, prompt, func(context.Context) error { t.Error("the key was tested"); return nil })
							return early
						}
					}
					opts := s.options()
					run := opts.run
					var ask func(context.Context, string) bool
					var cancel context.CancelFunc
					var answers []bool
					opts.run = func(ctx context.Context, in voice.Input, c nativeControls) error {
						ask = c.Prompt
						c.Prompt = func(ctx context.Context, text string) bool {
							ctx, cancel = context.WithCancel(ctx)
							answers = append(answers, ask(lateContext{ctx, use}, text))
							return answers[0]
						}
						return run(ctx, in, c)
					}
					go func() { s.result <- runNativePanel(t.Context(), opts) }()
					s.press("start " + strconv.Itoa(s.shows("Ready").ConsentID))
					id := " " + strconv.Itoa(s.now().ApprovalID)
					for i, do := range tc.do {
						if tc.used && i == len(tc.do)-1 {
							close(use)
							synctest.Wait()
						}
						switch do {
						case "allow", "decline":
							s.press(do.(string) + id)
						case "cancel":
							cancel()
						case "again":
							if ask(s.ctx, keyPrompt) {
								t.Error("a second question was allowed")
							}
						default:
							if event, ok := do.(func(*sessionRig)); ok {
								event(s)
							} else {
								s.press(do.(string))
							}
						}
					}
					if !tc.used {
						if len(answers) != 0 {
							t.Fatal("the answer was used too early")
						}
						close(use)
					}
					if synctest.Wait(); len(answers) != 1 || answers[0] != tc.allowed || s.ctx.Err() == nil {
						t.Errorf("answered %v, and the grant ended with %v", answers, s.ctx.Err())
					}
					cancel()
					close(goOn)

					var want []error
					why := tc.why + "\n"
					if press && tc.allowed {
						want, why = append(want, early), why+early.Error()+"\n"
					}
					err := s.returned()
					if want == nil && err != s.ctx.Err() || want != nil && (!errors.Is(err, early) || !errors.Is(err, s.ctx.Err())) {
						t.Errorf("returned %v", err)
					}
					s.did("guard") // and nothing else has started
					if tc.why != "" {
						if v := s.shows("Ready"); v.Detail != why+"Mic off." {
							t.Errorf("shows %q", v.Detail)
						}
						s.press("quit")
					}
					s.ended(want...)
					s.sane()
				})
			})
		}
	}
}

// For a search the answer alone is not enough. The permission must last until it is used.
func TestPilotNativePanelSearchAnswer(t *testing.T) {
	for _, word := range []string{"", "end", "stop", "quit"} {
		t.Run("allow, "+word, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s, use := r.listen(), make(chan struct{})
				answer, v := r.asks(s.ConfirmSearch, lateContext{s.ctx, use}, "keyboards")
				r.press("allow " + strconv.Itoa(v.ApprovalID))
				if word != "" {
					r.press(word)
				}
				close(use)
				if <-answer != (word == "") {
					t.Error("the wrong answer")
				}
				r.press("quit")
				r.ended()
			})
		})
	}
}
