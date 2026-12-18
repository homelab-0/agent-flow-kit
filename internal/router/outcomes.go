package router

import (
	"fmt"
	"math"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// OutcomeKey is what a signal is about: one CLI running one model on one
// kind of task.
type OutcomeKey struct {
	Harness   string
	Model     string // the canonical model id, or the CLI's model id when none
	TaskClass string
}

// OutcomeStats counts what your run records say about one key. Each pair
// is one signal: how many runs it saw, and how many of them went well.
type OutcomeStats struct {
	// Seen is how many run records gave this key any signal.
	Seen int
	// Your ratings after runs.
	Solved, Partly, Wrong int
	// Distinct rated tasks remembered in this checkout.
	ProjectSolved, ProjectPartly, ProjectWrong int
	Area                                       engine.AreaRating
	// Races: the side you kept, and a side you didn't.
	Kept, NotKept int
	// A race's check command in this route's worktree.
	CheckPass, CheckFail int
	// Repeated baseline comparisons in this checkout only.
	Improved, Regressed int
	// Exit status: the CLI ended with 0, or with a failure. A run you
	// stopped is neither.
	ExitOK, ExitFailed int
	// The route card: you launched AFK's pick (Taken), or picked
	// another row over this one (PassedOver).
	Taken, PassedOver int
	// Runs with a prompt (Asked), and how many of them you sent again
	// on another route within a day (AskedAgain).
	Asked, AskedAgain int
}

// Runs is how many rated runs the stats hold.
func (s OutcomeStats) Runs() int { return s.Solved + s.Partly + s.Wrong }

// Signal is one kind of evidence about a key and the points it moves the
// key's score by.
type Signal struct {
	// Name is short ("ratings", "races", "checks", "exit", "picks",
	// "asked again"); Label says what was counted, for a Why panel.
	Name, Label string
	// Good of Of went well (a partly rating counts half).
	Good float64
	Of   int
	// Weight is how much this signal counts next to a rating (1), and
	// Min the runs it needs before it moves the score at all.
	Weight float64
	Min    int
	// Points is what it adds to the score (0 below Min).
	Points float64
}

// Counted says the signal has enough runs to move the score.
func (s Signal) Counted() bool { return s.Of >= s.Min && s.Of > 0 }

// Rate is the share that went well, 0..1 (0 with no runs).
func (s Signal) Rate() float64 {
	if s.Of == 0 {
		return 0
	}
	return s.Good / float64(s.Of)
}

// Signal scoring. Each signal's weight grows with its number of runs,
// n/(n+outcomeShrink), so a few lucky runs can't swamp the benchmark. A
// rate equal to the signal's neutral point leaves the score as it is; the
// further off, the more it moves, times the signal's weight. Together the
// signals move a score by at most outcomeMaxUp or outcomeMaxDown points.
//
// Ratings are the strongest signal (weight 1). A run that exits with 0 is
// expected, so the exit status counts only a little and its neutral point
// is high.
const (
	MinRatedRuns    = 2
	MinProjectTasks = 3
	projectLimit    = 3.0
	outcomeShrink   = 4.0
	outcomeNeutral  = 0.6
	outcomeSlope    = 20.0
	outcomeMaxUp    = 6.0
	outcomeMaxDown  = 8.0
)

type signalRule struct {
	name    string
	weight  float64
	neutral float64
	min     int
	// onlyDown: the signal can take points away, never add them. Exit
	// status, card picks and asking again are what an ordinary run looks
	// like, and only AFK's own pick can be taken from the card, so a
	// reward for them would keep raising whatever AFK picks already.
	onlyDown bool
}

var (
	ruleRatings = signalRule{"ratings", 1, outcomeNeutral, MinRatedRuns, false}
	ruleRaces   = signalRule{"races", 0.75, 0.5, 2, false}
	ruleChecks  = signalRule{"checks", 0.5, 0.7, 2, false}
	ruleProofs  = signalRule{"verified", 0.9, 0.5, 3, false}
	ruleExit    = signalRule{"exit", 0.25, 0.9, 5, true}
	rulePicks   = signalRule{"picks", 0.5, 0.8, 3, true}
	ruleAsked   = signalRule{"asked again", 0.5, 0.9, 3, true}
)

func (r signalRule) signal(label string, good float64, of int) Signal {
	s := Signal{Name: r.name, Label: label, Good: good, Of: of, Weight: r.weight, Min: r.min}
	if !s.Counted() {
		return s
	}
	n := float64(of)
	p := r.weight * n / (n + outcomeShrink) * (s.Rate() - r.neutral) * outcomeSlope
	if r.onlyDown {
		p = math.Min(p, 0)
	}
	s.Points = math.Round(p*100)/100 + 0 // + 0 turns -0 into 0
	return s
}

// Signals are the stats as signals, in a fixed order, each with the
// points it moves the score by. A signal with no runs is left out.
func (s OutcomeStats) Signals() []Signal {
	var out []Signal
	add := func(sig Signal) {
		if sig.Of > 0 {
			out = append(out, sig)
		}
	}
	add(ruleRatings.signal(ratingsLabel(s), float64(s.Solved)+0.5*float64(s.Partly), s.Runs()))
	if s.ProjectSolved+s.ProjectPartly+s.ProjectWrong > 0 {
		add(s.ProjectSignal())
		if s.Area.Tasks > 0 {
			add(s.areaSignal())
		}
	}
	add(ruleProofs.signal(fmt.Sprintf("%d improved, %d regressed in this checkout", s.Improved, s.Regressed), float64(s.Improved), s.Improved+s.Regressed))
	add(ruleRaces.signal(fmt.Sprintf("%d of %d races kept", s.Kept, s.Kept+s.NotKept), float64(s.Kept), s.Kept+s.NotKept))
	add(ruleChecks.signal(fmt.Sprintf("%d of %d race checks passed", s.CheckPass, s.CheckPass+s.CheckFail), float64(s.CheckPass), s.CheckPass+s.CheckFail))
	add(ruleExit.signal(fmt.Sprintf("%d of %d runs exited with an error", s.ExitFailed, s.ExitOK+s.ExitFailed), float64(s.ExitOK), s.ExitOK+s.ExitFailed))
	add(rulePicks.signal(fmt.Sprintf("%d of %d times you picked another row over it", s.PassedOver, s.Taken+s.PassedOver), float64(s.Taken), s.Taken+s.PassedOver))
	add(ruleAsked.signal(fmt.Sprintf("%d of %d runs you asked again elsewhere", s.AskedAgain, s.Asked), float64(s.Asked-s.AskedAgain), s.Asked))
	return out
}

func ratingsLabel(s OutcomeStats) string {
	var parts []string
	if s.Solved > 0 {
		parts = append(parts, fmt.Sprintf("%d solved", s.Solved))
	}
	if s.Partly > 0 {
		parts = append(parts, fmt.Sprintf("%d partly", s.Partly))
	}
	if s.Wrong > 0 {
		parts = append(parts, fmt.Sprintf("%d wrong pick", s.Wrong))
	}
	return strings.Join(parts, ", ") + " (your ratings)"
}

// Moves says whether any signal moves the score.
func (s OutcomeStats) Moves() bool {
	for _, sig := range s.Signals() {
		if sig.Points != 0 {
			return true
		}
	}
	return false
}

// Adjustment is the points the signals add to (or take from) a route's
// score, all together: 0 when none has enough runs.
func (s OutcomeStats) Adjustment() float64 {
	sum := 0.0
	for _, sig := range s.Signals() {
		sum += sig.Points
	}
	sum = math.Max(-outcomeMaxDown, math.Min(outcomeMaxUp, sum))
	return math.Round(sum*100) / 100
}

// OutcomeKeyFor is the key for a route: the canonical model id when there
// is one, else the CLI's own model id.
func OutcomeKeyFor(harness, canonical, model, taskClass string) OutcomeKey {
	m := canonical
	if m == "" {
		m = model
	}
	return OutcomeKey{Harness: harness, Model: m, TaskClass: taskClass}
}

// ProjectSignal shifts the rating rate toward this checkout's rate.
// Only the difference counts, so matching the general rate never earns
// a second bonus. A partly solved task earns half credit in both samples.
func (s OutcomeStats) ProjectSignal() Signal {
	n := s.ProjectSolved + s.ProjectPartly + s.ProjectWrong
	good := float64(s.ProjectSolved) + 0.5*float64(s.ProjectPartly)
	sig := Signal{Name: "project", Label: fmt.Sprintf("this checkout · %d/%d solved, %d partly", s.ProjectSolved, n, s.ProjectPartly), Good: good, Of: n, Weight: 1, Min: MinProjectTasks}
	if !sig.Counted() || s.Runs() < MinRatedRuns {
		return sig
	}
	overall := (float64(s.Solved) + 0.5*float64(s.Partly)) / float64(s.Runs())
	points := outcomeSlope * (good - overall*float64(n)) / (float64(n) + outcomeShrink)
	sig.Points = math.Round(max(-projectLimit, min(projectLimit, points))*100)/100 + 0
	return sig
}

// A specialty can move a close call by up to two points within the
// existing three-point checkout budget. Identical rates earn nothing.
func (s OutcomeStats) areaSignal() Signal {
	a := s.Area
	project := s.ProjectSignal()
	rule := signalRule{"area", 1, project.Rate(), MinProjectTasks, false}
	sig := rule.signal(fmt.Sprintf("%s in this checkout · %d/%d solved, %d partly", a.Name, a.Solved, a.Tasks, a.Partly), float64(a.Solved)+0.5*float64(a.Partly), a.Tasks)
	if !project.Counted() || a.Tasks > project.Of || a.Name == "" {
		sig.Points = 0
		return sig
	}
	delta := max(-2, min(2, sig.Points))
	sig.Points = math.Round(100*max(-projectLimit-project.Points, min(projectLimit-project.Points, delta)))/100 + 0
	return sig
}

// AreaEffect includes the combined run-history cap. Use the same
// counterfactual in the live comparison and bench mine.
func (s OutcomeStats) AreaEffect() engine.AreaRating {
	a := s.Area
	without := s
	without.Area = engine.AreaRating{}
	a.Points = math.Round((s.Adjustment()-without.Adjustment())*100)/100 + 0
	return a
}
