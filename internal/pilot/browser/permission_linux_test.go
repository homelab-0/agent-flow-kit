package browser

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The browser can close while a command's check runs. The pipe closes only once the
// check is over, so until then it would still take a command that the check allows.
func TestClosingDuringACheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		full bool // there is no room at first
		size int
		at   int // the check that sees the closing begin
	}{
		{"before the first byte", false, 1, 1},
		{"after waiting for room", true, 1, 2},
		{"partway", false, 1 << 20, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := connect(t, noEvents(t))
			var filled int64
			if tc.full {
				filled = fillUp(t, c.w)
			}
			checks, closed := 0, make(chan struct{})
			ctx := turn.WithCheck(t.Context(), func() error {
				if checks++; checks != tc.at {
					return nil
				}
				if tc.size > 1 { // make room, so only the closing can stop the rest
					if _, err := p.in.Read(make([]byte, 1<<20)); err != nil {
						t.Error(err)
					}
				}
				go func() { c.shut(); close(closed) }()
				<-c.done
				return nil
			})
			q, err := c.queue("", "Test.late", strings.Repeat("a", tc.size), nil)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- c.send(ctx, q) }()
			if tc.full {
				blocked(t, c)
				if _, err := io.CopyN(io.Discard, p.in, filled); err != nil {
					t.Fatal(err)
				}
			}
			if err := receive(t, done); err != ErrClosed || checks != tc.at {
				t.Errorf("%v after %d checks", err, checks)
			}
			receive(t, closed)
			p.ended(t)
			idle(t, c)
		})
	}
}

// Whoever asked for an action learns why it was refused, wherever that happened. A
// command that was refused partway also costs the browser.
func TestRefusalReachesTheAction(t *testing.T) {
	for _, tc := range []struct {
		name  string
		at    int  // the check that refuses
		gone  bool // the browser closes right after the refusal
		ends  bool // the check also ends the request
		wants []error
	}{
		{"before the line", 1, false, false, []error{errOver}},
		{"before the first byte", 2, false, false, []error{errOver}},
		{"partway", 3, false, false, []error{errOver, ErrClosed}},
		{"before the line, then closed", 1, true, false, []error{errOver, ErrClosed}},
		{"before the first byte, then closed", 2, true, false, []error{errOver, ErrClosed}},
		{"before the line, ended", 1, false, true, []error{context.Canceled}},
		{"before the first byte, ended", 2, false, true, []error{context.Canceled}},
		{"partway, ended", 3, false, true, []error{context.Canceled}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, p := fake(t, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks := 0
			ctx = turn.WithCheck(ctx, func() error {
				if checks++; checks < tc.at {
					return nil
				}
				if tc.ends {
					cancel()
				}
				return errOver
			})
			err := b.do(ctx, false, func(ctx context.Context) error {
				err := b.call(ctx, "Test.large", strings.Repeat("a", 4<<20), nil)
				if tc.gone {
					b.conn.shut()
				}
				return err
			})
			for _, e := range []error{errOver, ErrClosed, ErrUnverified, context.Canceled} {
				if errors.Is(err, e) != slices.Contains(tc.wants, e) {
					t.Errorf("got %v, want %v", err, tc.wants)
				}
			}
			if checks != tc.at || slices.Contains(p.commands(), "Test.large") {
				t.Errorf("%d checks, sent %q", checks, p.commands())
			}
			// The next action has its own answer, and never a half-written pipe.
			var after error
			if tc.gone || tc.at == 3 {
				after = ErrClosed
			} else {
				stillOpen(t, b)
			}
			if err := b.do(t.Context(), false, func(ctx context.Context) error { return b.call(ctx, "Test.next", nil, nil) }); err != after {
				t.Errorf("next action: %v, want %v", err, after)
			}
		})
	}
}

// Nothing the browser said gets into an error, and none of these is a refusal. If the
// browser closes too, only that counts.
func TestOtherErrorsAreNotRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		params       any
		want         error
	}{
		{"unusable answer", `"result":777777`, nil, ErrUnverified},
		{"rejected command", `"error":{"message":"777777"}`, nil, errProtocol},
		{"unusable parameters", accepted, marshalFunc(func() ([]byte, error) { return nil, errors.New("777777") }), ErrUnverified},
		{"encoding error wraps closure", accepted, marshalFunc(func() ([]byte, error) {
			return nil, errors.Join(ErrClosed, errors.New("777777"))
		}), ErrUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := fake(t, func(_ *chromium, command string) string {
				if command == "Test.any" {
					return tc.answer
				}
				return ""
			})
			ctx := turn.WithCheck(t.Context(), func() error { return nil })
			for _, gone := range []bool{false, true} {
				err := b.do(ctx, false, func(ctx context.Context) error {
					err := b.call(ctx, "Test.any", tc.params, new(int8))
					if gone {
						b.conn.shut()
					}
					return err
				})
				if gone && err != ErrClosed || !gone && !errors.Is(err, tc.want) || strings.Contains(err.Error(), "777777") {
					t.Errorf("closed %v: %v", gone, err)
				}
			}
		})
	}
}
