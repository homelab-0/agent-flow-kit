package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

const benchMineUsage = `afk bench mine — how each CLI and model did on your own runs

  afk bench mine [--days N] [--task <class>] [--json]

For each kind of task, what your run records say about each CLI and
model: your ratings, the races you kept, the race check, the exit
status, how often you launched AFK's pick from the route card rather
than another row, and how often you sent the same task again on another
route soon after. Project ratings count once per task in this
checkout. Three tasks can change a score. Shares need five examples.
The area breakdown shows the additional points for matching tasks.
Checks are shown separately and never supply a second vote.
The last column is what those signals add to the route's score while
route.learn is on. Routing reads the last 180 days, so with another
--days it is what those runs would add, not what routing adds now.

  --days N        how far back to read (default 180, as routing does)
  --task <class>  only task classes that contain this (e.g. review)
  --json          one object, with every count
`

// maxMineDays is the longest window --days takes (about 100 years).
const maxMineDays = 36500

// mineMinRuns is how many runs a cell needs before it shows a share.
const mineMinRuns = 5

// mineColumns are the signals as columns, in Signals' order.
var mineColumns = []struct{ name, head string }{
	{"ratings", "rated well"},
	{"project", "rated here"},
	{"verified", "improved here"},
	{"races", "kept"},
	{"checks", "check passed"},
	{"exit", "exit ok"},
	{"picks", "AFK's pick taken"},
	{"asked again", "not asked again"},
}

// mineRow is one CLI and model on one kind of task.
type mineRow struct {
	TaskClass   string              `json:"task_class"`
	Harness     string              `json:"harness"`
	Model       string              `json:"model"`
	Runs        int                 `json:"runs"`
	Stats       router.OutcomeStats `json:"-"`
	Counts      mineCounts          `json:"counts"`
	Signals     []mineSignal        `json:"signals"`
	Areas       []core.AreaSample   `json:"areas,omitempty"`
	ProjectRuns []string            `json:"project_runs,omitempty"`
	ProofRuns   []string            `json:"verification_runs,omitempty"`
	Adjustment  float64             `json:"adjustment"`
	Cells       map[string]string   `json:"-"`
	Key         router.OutcomeKey   `json:"-"`
}

type mineCounts struct {
	Solved        int `json:"solved"`
	Partly        int `json:"partly"`
	WrongPick     int `json:"wrong_pick"`
	Kept          int `json:"race_kept"`
	NotKept       int `json:"race_not_kept"`
	CheckPass     int `json:"check_passed"`
	CheckFail     int `json:"check_failed"`
	ExitOK        int `json:"exit_ok"`
	ExitFailed    int `json:"exit_failed"`
	Taken         int `json:"afk_pick_taken"`
	PassedOver    int `json:"passed_over"`
	Asked         int `json:"asked"`
	AskedAgain    int `json:"asked_again"`
	Improved      int `json:"improved"`
	Regressed     int `json:"regressed"`
	ProjectSolved int `json:"project_solved,omitempty"`
	ProjectPartly int `json:"project_partly,omitempty"`
	ProjectWrong  int `json:"project_wrong_pick,omitempty"`
}

type mineSignal struct {
	Name    string  `json:"name"`
	Label   string  `json:"label"`
	Good    float64 `json:"good"`
	Of      int     `json:"of"`
	Weight  float64 `json:"weight"`
	Min     int     `json:"min_runs"`
	Counted bool    `json:"counted"`
	Points  float64 `json:"points"`
}

// mineCell is a signal as a cell: "—" with no runs, "too few runs" under
// mineMinRuns, else the share that went well and of how many.
func mineCell(s router.Signal) string {
	switch {
	case s.Of == 0:
		return "—"
	case s.Name == "project" && s.Of < mineMinRuns:
		if s.Of == 1 {
			return "1 task"
		}
		return fmt.Sprintf("%d tasks", s.Of)
	case s.Of < mineMinRuns:
		return "too few runs"
	}
	return fmt.Sprintf("%.0f%% of %d", s.Rate()*100, s.Of)
}

// mineRows are the tallies as rows, most runs first. taskClass, when not
// empty, keeps only the task classes that contain it.
func mineRows(stats map[router.OutcomeKey]router.OutcomeStats, taskClass string) []mineRow {
	var out []mineRow
	for k, st := range stats {
		if len(st.Signals()) == 0 || (taskClass != "" && !strings.Contains(k.TaskClass, taskClass)) {
			continue
		}
		row := mineRow{TaskClass: k.TaskClass, Harness: k.Harness, Model: k.Model, Runs: st.Seen, Stats: st, Key: k, Cells: map[string]string{}, Adjustment: st.Adjustment(),
			Counts: mineCounts{st.Solved, st.Partly, st.Wrong, st.Kept, st.NotKept, st.CheckPass, st.CheckFail, st.ExitOK, st.ExitFailed, st.Taken, st.PassedOver, st.Asked, st.AskedAgain, st.Improved, st.Regressed, st.ProjectSolved, st.ProjectPartly, st.ProjectWrong}}
		row.Signals = []mineSignal{}
		for _, sig := range st.Signals() {
			row.Cells[sig.Name] = mineCell(sig)
			row.Signals = append(row.Signals, mineSignal{sig.Name, sig.Label, sig.Good, sig.Of, sig.Weight, sig.Min, sig.Counted(), sig.Points})
		}
		for _, c := range mineColumns {
			if row.Cells[c.name] == "" {
				row.Cells[c.name] = "—"
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.TaskClass != b.TaskClass {
			return a.TaskClass < b.TaskClass
		}
		if a.Runs != b.Runs {
			return a.Runs > b.Runs
		}
		if a.Harness != b.Harness {
			return a.Harness < b.Harness
		}
		return a.Model < b.Model
	})
	return out
}

// effectText is a row's effect on the score: "+2.3", "0" when no signal
// moves it, "off" with route.learn off.
func effectText(r mineRow, learn bool) string {
	switch {
	case !learn:
		return "off"
	case !r.Stats.Moves():
		return "0"
	}
	return fmt.Sprintf("%+.1f", r.Adjustment)
}

func benchMineCmd(argv []string, stdout, stderr io.Writer) int {
	days, task, asJSON := 180, "", false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		val := func() (string, bool) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, true
			}
			// The next word is the value, unless it is another option.
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
				return argv[i], true
			}
			return "", false
		}
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, benchMineUsage)
			return 0
		case a == "--json":
			asJSON = true
		case a == "--days" || strings.HasPrefix(a, "--days="):
			v, ok := val()
			n, err := strconv.Atoi(v)
			if !ok || err != nil || n < 1 || n > maxMineDays {
				fmt.Fprintf(stderr, "afk bench mine: --days takes a whole number of days, 1 to %d\n", maxMineDays)
				return 2
			}
			days = n
		case a == "--task" || strings.HasPrefix(a, "--task="):
			v, ok := val()
			if !ok || strings.TrimSpace(v) == "" {
				fmt.Fprintln(stderr, "afk bench mine: --task takes a task class, such as review")
				return 2
			}
			task = strings.TrimSpace(v)
		default:
			fmt.Fprintf(stderr, "afk bench mine: unknown option %s\n", a)
			return 2
		}
	}
	dir, err := runrec.Dir()
	if err != nil {
		fmt.Fprintln(stderr, "afk bench mine:", err)
		return 1
	}
	learn := true
	if s, err := core.New().LoadSettings(""); err == nil {
		learn = s.Learn
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	l := core.New().LearningReport(runrec.Load(dir, since), "")
	stats, refs, projects := l.Stats, l.Proofs, l.Projects
	rows := mineRows(stats, task)
	for i := range rows {
		rows[i].ProofRuns = refs[rows[i].Key]
		rows[i].ProjectRuns = projects[rows[i].Key]
		for _, sample := range l.Areas[rows[i].Key] {
			st := rows[i].Stats
			st.Area = sample.AreaRating
			sample.AreaRating = st.AreaEffect()
			rows[i].Areas = append(rows[i].Areas, sample)
		}
		sort.Slice(rows[i].Areas, func(a, b int) bool { return rows[i].Areas[a].Name < rows[i].Areas[b].Name })
	}
	if asJSON {
		out := struct {
			Schema string    `json:"schema"`
			Since  string    `json:"since"`
			Learn  bool      `json:"learn"`
			Rows   []mineRow `json:"rows"`
		}{"afk-bench-mine/1", runrec.Stamp(since), learn, rows}
		if out.Rows == nil {
			out.Rows = []mineRow{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return 1
		}
		return 0
	}
	state := "on: these move route scores"
	if !learn {
		state = "off: these don't move route scores"
	}
	fmt.Fprintf(stdout, "Your runs, last %d days (route.learn is %s)\n", days, state)
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "\nNo run records with a task class yet. Run a few tasks, rate them, or race two CLIs.")
		return 0
	}
	cur := ""
	var tw *tabwriter.Writer
	for _, r := range rows {
		if r.TaskClass != cur {
			if tw != nil {
				tw.Flush()
			}
			cur = r.TaskClass
			fmt.Fprintf(stdout, "\n%s\n", cur)
			tw = tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
			head := []string{"  CLI", "model", "runs"}
			for _, c := range mineColumns {
				head = append(head, c.head)
			}
			fmt.Fprintln(tw, strings.Join(append(head, "score"), "\t"))
		}
		cells := []string{"  " + r.Harness, r.Model, strconv.Itoa(r.Runs)}
		for _, c := range mineColumns {
			cells = append(cells, r.Cells[c.name])
		}
		fmt.Fprintln(tw, strings.Join(append(cells, effectText(r, learn)), "\t"))
	}
	tw.Flush()
	shown := false
	for _, row := range rows {
		for _, area := range row.Areas {
			if !shown {
				fmt.Fprintln(stdout, "\nAreas in this checkout · points included only for matching tasks")
				shown = true
			}
			info := area.Text()
			if !learn {
				info += " · learning off"
			} else if area.Tasks < router.MinProjectTasks {
				info += fmt.Sprintf(" · needs %d tasks", router.MinProjectTasks)
			}
			fmt.Fprintf(stdout, "  %s / %s · %s · %s\n", row.Harness, row.Model, row.TaskClass, info)
		}
	}
	fmt.Fprintln(stdout, "\nA share needs 5 runs. --json has every count.")
	return 0
}
