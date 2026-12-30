package drive

import (
	"context"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func yield() {
	for range rand.IntN(60) {
		runtime.Gosched()
	}
}

// Corrections, stops, answers and yeses arrive at random while questions are
// open and actions run. After Say returns nothing written for the older goal may
// start, after Stop nothing at all, and a confirmed step only after its yes.
func TestNothingAfterInterruptMixedShuffled(t *testing.T) {
	var steps, corrections int
	for i := range 400 {
		synctest.Test(t, func(t *testing.T) {
			var floor, turns atomic.Int32 // floor: corrections that have returned
			var stopped atomic.Bool
			var yes, bad sync.Map
			var questions, steered sync.WaitGroup
			r := &rig{}
			r.next = func(_ context.Context, turn Turn, emit func(string)) error {
				g := strings.Count(turn.Goal, "Correction from")
				k := fmt.Sprintf("%d.%d", g, turns.Add(1))
				for _, line := range []string{`type "%[1]d"`, `ask "which?"`, `type "%[1]d"`} {
					if rand.IntN(3) == 0 {
						yield()
						emit(fmt.Sprintf(line, g))
					}
				}
				emit(`confirm "` + k + `"`)
				emit(fmt.Sprintf(`type at 9 9 "%d step %s"`, g, k))
				return nil
			}
			r.onAct = func(_ context.Context, call string) error {
				var g int32
				var k string
				n, _ := fmt.Sscanf(call, "type %d step %s", &g, &k)
				if _, ok := yes.Load(k); n == 2 && !ok {
					bad.Store(call+" without a yes", true)
				} else if n == 2 {
					steps++
				}
				if stopped.Load() || g < floor.Load() {
					bad.Store(call+" after an interrupt returned", true)
				}
				return nil
			}
			on := func(e Event) {
				if e.Kind != Ask && e.Kind != Confirm {
					return
				}
				questions.Go(func() {
					yield()
					if e.Kind == Ask {
						r.s.Answer(e.ID, "that one")
						return
					}
					ok := rand.IntN(3) > 0
					if ok {
						yes.Store(e.Text, true)
					}
					r.s.Approve(e.ID, ok)
				})
			}
			r.s = New(r, r, r, Options{MaxTurns: 6, AnswerWait: 5 * time.Millisecond}, on)
			start := make(chan struct{})
			var once sync.Once
			r.onLook = func(context.Context) { once.Do(func() { close(start) }) }
			steered.Go(func() {
				<-start
				for j := range int32(3) {
					for range rand.IntN(4) {
						yield()
					}
					if j == 2 && i%2 == 0 {
						r.s.Stop()
						stopped.Store(true)
					} else if r.s.Say("instead") {
						floor.Store(j + 1)
						corrections++
					}
				}
			})
			_ = r.s.Run(context.Background(), "goal")
			steered.Wait()
			questions.Wait()
			bad.Range(func(k, _ any) bool {
				t.Fatalf("schedule %d: %v", i, k)
				return false
			})

		})
	}
	if steps == 0 || corrections == 0 {
		t.Fatalf("the schedules never ran a confirmed step (%d) or a correction (%d)", steps, corrections)
	}
}

func TestSayAfterStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("press a")
		want(t, r.run(Options{}, func(e Event) {
			if e.Kind == Action {
				r.s.Stop()
				r.s.Stop()
				if r.s.Say("go on") {
					t.Error("a correction restarted a stopped task")
				}
			}
		}), ErrStopped)
		if r.got() != "" {
			t.Fatal(r.got())
		}
	})
}
