package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Permission can end while speech holds a click. The caller learns that, even if the
// browser closes as well, and nothing is pressed.
func TestRefusalAfterAHoldIsKept(t *testing.T) {
	for _, w := range []want{result, search} {
		for _, on := range []string{"at", "arm", "mouseMoved 10,20"} {
			for _, gone := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, closed %v", w.Kind, on, gone), func(t *testing.T) {
					ctx, over := expiring(t, false, errOver)
					ctx, hold := turn.New(ctx)
					held, done := false, make(chan struct{})
					b, s := clickable(t, func(_ *surface, did string) string {
						if did == on && !held {
							held = true
							hold.Set(true)
							go func() {
								defer close(done)
								eventually(t, func() bool { return running("[select", "browser.(*Browser).click(", "turn.Wait(") })
								over.Store(true)
								hold.Set(false)
							}()
						}
						return ""
					})
					err := b.do(ctx, true, func(ctx context.Context) error {
						err := b.click(ctx, b.page, w)
						if gone {
							b.conn.shut()
						}
						return err
					})
					receive(t, done)
					if !errors.Is(err, errOver) || errors.Is(err, ErrClosed) != gone || b.ended() != gone {
						t.Errorf("%v, closed %v", err, b.ended())
					}
					if got := s.log(); strings.Contains(strings.Join(got, " "), "mousePressed") || !gone && got[len(got)-1] != stop {
						t.Errorf("sent %q", got)
					}
				})
			}
		}
	}
}

// Once a document is let through, it can take the place of the page at any moment, even
// while the old one still answers. So nothing is pressed any more, up to the moment
// when the press would be written.
func TestNoPressAfterADocumentIsLetThrough(t *testing.T) {
	for _, w := range []want{result, search} {
		for _, c := range []struct {
			name, on string // the command that the page answers with a request, if any
			check    int    // or the check of the press that sees one let through
			refuses  bool   // and then refuses the press itself
			want     error
		}{
			{name: "before the click", want: ErrStale},
			{name: "first look", on: "aim", want: ErrStale},
			{name: "hover", on: "mouseMoved 10,20", want: ErrStale},
			{name: "before the line", check: 1, want: ErrStale},
			{name: "before the first byte", check: 2, want: ErrStale},
			{name: "refused too", check: 2, refuses: true, want: errOver},
		} {
			t.Run(w.Kind+", "+c.name, func(t *testing.T) {
				var b *Browser
				var s *surface
				load := func() {
					s.request(t, "1", "S", "main", "GET", site)
					eventually(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.latest == "loader 1" })
				}
				var checks atomic.Int32
				ctx := turn.WithCheck(t.Context(), func() error {
					// The third arm is the last command before the press.
					if did := s.log(); len(did) != 7 || did[6] != "arm" {
						return nil
					}
					if int(checks.Add(1)) != c.check {
						return nil
					}
					load()
					if c.refuses {
						return errOver
					}
					return nil
				})
				b, s = clickable(t, func(s *surface, did string) string {
					if did == c.on {
						s.request(t, "1", "S", "main", "GET", site)
					}
					return ""
				})
				var clicked error
				err := b.do(ctx, true, func(ctx context.Context) error {
					b.grant(ctx, anywhere)
					if c.on == "" && c.check == 0 {
						load()
					}
					clicked = b.click(ctx, b.page, w)
					return clicked
				})
				for _, err := range []error{clicked, err} {
					if !errors.Is(err, c.want) || errors.Is(err, ErrStale) != (c.want == ErrStale) || b.ended() {
						t.Errorf("%v, closed %v", err, b.ended())
					}
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.presses != 0 || s.releases != 0 || s.down || s.armed || len(s.odd) != 0 {
					t.Errorf("%d presses, %d releases, down %v, armed %v, odd %q", s.presses, s.releases, s.down, s.armed, s.odd)
				}
				if !slices.Contains(s.did, stop) || c.want == ErrStale && slices.Contains(s.did, letGo) {
					t.Errorf("sent %q", s.did)
				}
			})
		}
	}
}

// An action can load the page that it clicks on. Only another document stands in the
// way, even if an earlier permit let it through.
func TestClickOnADocumentOfItsAction(t *testing.T) {
	for _, w := range []want{result, search} {
		for _, loader := range []string{"L", "another"} {
			t.Run(w.Kind+", "+loader, func(t *testing.T) {
				b, s := clickable(t, nil)
				var clicked error
				_ = b.do(t.Context(), true, func(ctx context.Context) error {
					b.grant(ctx, anywhere)
					b.mu.Lock()
					b.permits(true, loader, "GET", site)
					b.mu.Unlock()
					b.grant(ctx, anywhere)
					clicked = b.click(ctx, b.page, w)
					return clicked
				})
				if loader == b.page.loader {
					if clicked != nil || s.presses != 1 {
						t.Errorf("%v, %d presses", clicked, s.presses)
					}
				} else if !errors.Is(clicked, ErrStale) || s.presses != 0 {
					t.Errorf("%v, %d presses", clicked, s.presses)
				}
			})
		}
	}
}

// Speech can start just before a command that arms the page, or that follows while it
// is armed. That command does not wait, or the page would drop what the person does.
func TestNoCommandWaitsWhileArmed(t *testing.T) {
	for _, c := range []struct {
		name, next string
		sent       int // the commands before it
	}{
		{"arm", "arm", 3},
		{"hover", "mouseMoved 10,20", 5},
		{"press", press, 7},
	} {
		t.Run(c.name, func(t *testing.T) {
			var s *surface
			var hold *turn.Hold
			held, done := false, make(chan struct{})
			ctx := turn.WithCheck(t.Context(), func() error {
				before := s.log()
				if held || len(before) != c.sent {
					return nil
				}
				held = true
				hold.Set(true)
				go func() {
					defer close(done)
					defer hold.Set(false)
					eventually(t, func() bool {
						if did := s.log(); len(did) > c.sent {
							if did[c.sent] != c.next {
								t.Errorf("sent %q", did)
							}
							return true
						}
						if running("[select", "browser.(*Browser).call(", "turn.Wait(") {
							t.Error("it waits for the hold")
							return true
						}
						return false
					})
				}()
				return nil
			})
			ctx, hold = turn.New(ctx)
			b, s2 := clickable(t, nil)
			s = s2
			if _, err := s.try(ctx, t, b, search); err != nil {
				t.Error(err)
			}
			receive(t, done)
		})
	}
}
