package session

import (
	"fmt"
	"math/rand"
	"testing"
)

// uncapped is a log that keeps every step (the rule before the cap), to hold
// the capped one against.
type uncapped struct {
	steps []Step
	at    map[string]int
}

func (r *uncapped) add(ev Event) {
	s := *ev.Step
	key := "t\x00" + s.ID
	if ev.Kind == File {
		if i, ok := r.at[key]; ok && s.ID != "" && r.steps[i].Op != "" {
			return
		}
		key = "f\x00" + s.ID + "\x00" + s.Detail
	}
	if i, ok := r.at[key]; ok && s.ID != "" {
		if s.Detail == "" {
			s.Detail = r.steps[i].Detail
		}
		r.steps[i] = s
		return
	}
	if s.ID != "" {
		r.at[key] = len(r.steps)
	}
	r.steps = append(r.steps, s)
}

// Random turns, step by step: the capped log lists the same steps as one
// that keeps them all, less the ones it counts in More.
func TestTheLogAgainstOneThatKeepsEveryStep(t *testing.T) {
	for seed := int64(1); seed <= 30; seed++ {
		rng := rand.New(rand.NewSource(seed))
		ref, l := &uncapped{at: map[string]int{}}, &Log{}
		var open []Step
		next := 0
		both := func(ev Event) {
			cp := *ev.Step
			ref.add(Event{Kind: ev.Kind, Step: &cp})
			l.Add(ev)
		}
		for i := 0; i < 6000; i++ {
			switch k := rng.Intn(10); {
			case k < 4: // a call starts
				next++
				s := Step{ID: fmt.Sprint("c", next), Name: "Bash", Detail: fmt.Sprint("cmd ", next), Status: StepStarted}
				if rng.Intn(3) == 0 {
					s.Name, s.Op = "Edit", "edit"
				}
				open = append(open, s)
				both(Event{Kind: Tool, Step: &s})
			case k < 8 && len(open) > 0: // a call ends, any of the open ones
				j := rng.Intn(len(open))
				if rng.Intn(4) == 0 {
					j = 0 // the oldest: likely no longer listed
				}
				s := open[j]
				open = append(open[:j], open[j+1:]...)
				s.Status = StepDone
				if rng.Intn(5) == 0 {
					s.Status = StepFailed
				}
				if rng.Intn(2) == 0 {
					s.Detail = ""
				}
				e := s
				both(Event{Kind: Tool, Step: &e})
				if s.Op != "" && s.Status == StepDone {
					f := s
					f.Detail = fmt.Sprint("cmd ", s.ID[1:])
					both(Event{Kind: File, Step: &f})
				}
			case k == 8: // a step with no id
				next++
				s := Step{Name: "shell", Detail: fmt.Sprint("noid ", next), Status: StepDone}
				both(Event{Kind: Tool, Step: &s})
			default: // codex file changes: one item, a few paths
				next++
				for p := 0; p <= rng.Intn(3); p++ {
					s := Step{ID: fmt.Sprint("f", next), Name: "file_change", Detail: fmt.Sprint("p", p), Op: "edit", Status: StepDone}
					both(Event{Kind: File, Step: &s})
				}
			}
			total := len(ref.steps)
			if len(l.Steps)+l.More != total {
				t.Fatalf("seed %d, event %d: %d kept + %d more, of %d", seed, i, len(l.Steps), l.More, total)
			}
			if len(l.Steps) > maxLogSteps || len(l.keys) != len(l.Steps) {
				t.Fatalf("seed %d: %d steps, %d keys", seed, len(l.Steps), len(l.keys))
			}
			for j, s := range l.Steps {
				n := j
				if j >= logHead {
					n = j + l.More
				}
				if want := ref.steps[n]; s != want {
					t.Fatalf("seed %d, event %d: step %d of the log (the turn's %d) is %+v, not %+v", seed, i, j, n, s, want)
				}
			}
			if len(l.at) > maxLogSteps+len(open)+1 {
				t.Fatalf("seed %d: %d places kept, %d calls open", seed, len(l.at), len(open))
			}
		}
	}
}
