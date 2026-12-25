package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The browser stops reading while the page is armed, for longer than the cleanup
// waits for its answers. The page is disarmed all the same once reading resumes,
// after the release and before anything else. If it never does, the browser closes.
func TestStuckPipeIsStillDisarmed(t *testing.T) {
	for _, c := range []struct {
		name, on string
		nth      int // which of these commands gets stuck
		cleanup  []string
		resumes  bool
	}{
		{"armed", "arm", 3, []string{"disarm", stop}, true},
		{"pressed", press, 1, []string{letGo, "disarm", stop}, true},
		{"released", release, 1, []string{letGo, "disarm", stop}, true},
		{"never read again", "arm", 3, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stuck, reading := make(chan struct{}), make(chan struct{})
			seen := 0
			b, s := clickable(t, func(s *surface, did string) string {
				if did != c.on {
					return ""
				}
				if seen++; seen != c.nth {
					return ""
				}
				s.armed = true
				switch did {
				case press:
					s.presses, s.down = 1, true
				case release:
					s.releases, s.down = 1, false
				}
				close(stuck)
				<-reading
				return silent
			})
			stalled := make(chan error, 1)
			go func() {
				defer close(reading)
				<-stuck
				joined(t, b.conn, func() {
					go func() {
						stalled <- b.conn.call(context.Background(), "", "Test.stalled", strings.Repeat("a", 1<<20), nil)
					}()
				})
				_, first := waiting(b)
				cancel()
				if !c.resumes {
					<-b.conn.done
					return
				}
				// The last command of the cleanup is in line, so every wait before it is over.
				eventually(t, func() bool { _, newest := waiting(b); return newest >= first+len(c.cleanup) })
			}()
			_, err := s.try(ctx, t, b, result)
			if !errors.Is(err, context.Canceled) || b.ended() == c.resumes {
				t.Errorf("%v, closed %v", err, b.ended())
			}
			if err := receive(t, stalled); (err == nil) != c.resumes {
				t.Errorf("the stalled command: %v", err)
			}
			if n, _ := waiting(b); n != 0 {
				t.Errorf("%d waiting", n)
			}
			got := s.log()
			i := slices.Index(got, "Test.stalled")
			if !c.resumes {
				if i >= 0 {
					t.Errorf("sent %q", got[i:])
				}
				return
			}
			same(t, slices.DeleteFunc(got[i+1:], func(did string) bool { return did == "failRequest late" }), c.cleanup...)
		})
	}
}

// looking is a desk whose window is visible if look says so.
type looking struct {
	fakeDesk
	look func() bool
}

func (d looking) find(context.Context, string) (window, bool, error) {
	return window{visible: d.look()}, true, nil
}

// pause sets a hold and ends it once the page was seen to be left alone: it is not
// armed, so the person can click anywhere, and it gets no command. meanwhile happens
// just before the end.
func (s *surface) pause(t *testing.T, hold *turn.Hold, meanwhile func()) <-chan struct{} {
	done := make(chan struct{})
	hold.Set(true)
	go func() {
		defer close(done)
		defer hold.Set(false)
		armed := func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.armed }
		for end := time.Now().Add(time.Second); armed(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Error("the page stays armed during a hold")
				return
			}
		}
		before := len(s.log())
		time.Sleep(30 * time.Millisecond)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.armed || len(s.did) != before {
			t.Errorf("armed %v, sent %q during a hold", s.armed, s.did[before:])
		}
		meanwhile()
	}()
	return done
}

// Whenever a hold starts before the press, the page is disarmed until it ends. Then
// everything is checked again. Nothing arms the page while the hold is on.
func TestNothingIsArmedDuringAHold(t *testing.T) {
	const look = "look at the window"
	for _, c := range []struct {
		name, on      string
		nth           int
		arms, disarms int // in all, if the target stays
	}{
		{"cursor arrived", "at", 1, 3, 1},
		{"found in place", "arm", 1, 3, 2},
		{"cursor follows the target", "cursor", 2, 4, 2},
		{"looking before the hover", look, 2, 3, 2},
		{"checked before the hover", "arm", 2, 4, 2},
		{"hover", "mouseMoved 10,20", 1, 3, 2},
		{"looking before the press", look, 3, 3, 2},
		{"checked before the press", "arm", 3, 4, 2},
	} {
		for _, vanishes := range []bool{false, true} {
			t.Run(fmt.Sprint(c.name, ", vanishes ", vanishes), func(t *testing.T) {
				ctx, hold := turn.New(t.Context())
				var s *surface
				var done <-chan struct{}
				seen := 0
				at := func(s *surface, did string) {
					if did != c.on {
						return
					}
					if seen++; seen == c.nth {
						done = s.pause(t, hold, func() {
							if vanishes {
								s.target = point{}
							}
						})
					}
				}
				b, s := clickable(t, func(s *surface, did string) string {
					if c.on == "cursor" && did == "cursor" && seen == 0 {
						s.target.X = 15
					}
					at(s, did)
					return ""
				})
				b.desk = looking{b.desk.(fakeDesk), func() bool { at(s, look); return true }}
				after, err := s.try(ctx, t, b, result)
				if done == nil {
					t.Fatal("there was no hold")
				}
				receive(t, done)
				if vanishes {
					if !errors.Is(err, ErrStale) || s.presses != 0 {
						t.Errorf("%v, %d presses", err, s.presses)
					}
					return
				}
				if err != nil || s.presses != 1 || len(after) != 2 || after[1] != "disarm" {
					t.Errorf("%v, then %q", err, after)
				}
				n := map[string]int{}
				for _, did := range s.log() {
					n[did]++
				}
				if n["arm"] != c.arms || n["disarm"] != c.disarms {
					t.Errorf("%d arms and %d disarms, want %d and %d", n["arm"], n["disarm"], c.arms, c.disarms)
				}
			})
		}
	}
}

// Even a hold that is over before the check is done means another one, because the
// answers may be from before it.
func TestAShortHoldIsNotMissed(t *testing.T) {
	for _, during := range []string{"look", "arm"} {
		t.Run(during, func(t *testing.T) {
			ctx, hold := turn.New(t.Context())
			looks, arms := 0, 0
			short := func(n int, on string) {
				if n == 3 && on == during {
					hold.Set(true)
					hold.Set(false)
				}
			}
			b, s := clickable(t, func(_ *surface, did string) string {
				if did == "arm" {
					arms++
					short(arms, did)
				}
				return ""
			})
			b.desk = looking{b.desk.(fakeDesk), func() bool {
				looks++
				short(looks, "look")
				return looks < 4 // the person puts something in front of it
			}}
			if after, err := s.try(ctx, t, b, result); !errors.Is(err, ErrHidden) || after != nil || looks != 4 {
				t.Errorf("%v after %d looks, then %q", err, looks, after)
			}
		})
	}
}
