package drive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSameLineThatWorks(t *testing.T) {
	for name, tc := range map[string]struct {
		line            string
		bottom          int // pages before the picture stops changing
		done            int // the model says done at this turn; 0 never
		atLeast, atMost int // turns
	}{
		"twelve new pages": {"press j", 99, 13, 13, 13},
		"to the bottom":    {"scroll 50 50 0 3", 30, 0, 31, 36},
		"dead click":       {"click 1 1", 0, 0, repeatStop, repeatStop},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &rig{}
				page := 0
				r.next = func(_ context.Context, _ Turn, emit func(string)) error {
					if len(r.turns) == tc.done {
						emit(`done "read"`)
					} else {
						emit(tc.line)
					}
					return nil
				}
				r.onAct = func(context.Context, string) error { page = min(page+1, tc.bottom); return nil }
				// A caret that differs from one turn to the next.
				r.picture = func() []byte { return fmt.Append(nil, page, len(r.turns)%2) }
				err := r.run(Options{}, nil)
				if (tc.done > 0) != (err == nil) || err != nil && !errors.Is(err, ErrStuck) {
					t.Fatal(err)
				}
				if n := len(r.turns); n < tc.atLeast || n > tc.atMost {
					t.Fatal("turns", n)
				}
				if !strings.Contains(r.results(), "if they are not getting anywhere") {
					t.Fatal("no warning", r.results())
				}
			})
		})
	}
}

// Every click works, but only shows after the wait the model asks for.
func TestSlowAppWithProperWaits(t *testing.T) {
	for _, rounds := range []int{3, 8} {
		synctest.Test(t, func(t *testing.T) {
			r := &rig{}
			page := 0
			r.next = func(_ context.Context, _ Turn, emit func(string)) error {
				switch n := len(r.turns); {
				case n > 2*rounds:
					emit(`done "there"`)
				case n%2 == 1:
					emit("click 1 1")
				default:
					emit("wait 4000")
				}
				return nil
			}
			r.onAct = func(context.Context, string) error {
				time.AfterFunc(3*time.Second, func() { r.mu.Lock(); page++; r.mu.Unlock() })
				return nil
			}
			r.picture = func() []byte { return fmt.Append(nil, page) }
			want(t, r.run(Options{}, nil), nil)
			if page != rounds {
				t.Fatal(page)
			}
		})
	}
}

// screen draws a grey picture with black patches.
func screen(patches ...image.Rectangle) []byte {
	img := image.NewGray(image.Rect(0, 0, 400, 300))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for _, p := range patches {
		draw.Draw(img, p, image.Black, image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestMoveAloneDoesNotWaitForAReaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("move 1 1", `done "ok"`)
		var start time.Time
		var took time.Duration
		r.picture = func() []byte { return []byte("still") }
		r.onAct = func(context.Context, string) error { start = time.Now(); return nil }
		want(t, r.run(Options{}, func(e Event) {
			if e.Kind == Thinking && !start.IsZero() {
				took = time.Since(start)
			}
		}), nil)
		if took > 2*settleStep || strings.Contains(r.results(), "did not change") {
			t.Fatal(took, r.results())
		}
	})
}

func TestRetryTellsWhatWasSaid(t *testing.T) {
	for _, line := range []string{"", "press a"} {
		synctest.Test(t, func(t *testing.T) {
			r := &rig{}
			r.next = func(_ context.Context, _ Turn, emit func(string)) error {
				if len(r.turns) > 1 {
					emit(`done "ok"`)
					return nil
				}
				emit(`say "opening it now"`)
				emit(line)
				return errors.New("brief")
			}
			want(t, r.run(Options{}, nil), nil)
			if !strings.Contains(r.results(), `already heard you say "opening it now"`) {
				t.Fatal(r.results())
			}
		})
	}
}
