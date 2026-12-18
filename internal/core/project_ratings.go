package core

import (
	"slices"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

type AreaSample struct {
	engine.AreaRating
	Runs []string `json:"runs"`
}

type Learning struct {
	Stats            map[router.OutcomeKey]router.OutcomeStats
	Proofs, Projects map[router.OutcomeKey][]string
	Areas            map[router.OutcomeKey]map[string]AreaSample
}

// LearningReport is shared by live picks and both views of bench mine.
// Journal membership is explicit. Inferring it from a historical cwd
// would resurrect ratings after forgetting a project.
func (c *Core) LearningReport(recs []runrec.Record, repo string) Learning {
	if c.TrustDir != "" || repo == "" {
		repo = c.trustDir()
	}
	var l Learning
	l.Stats, l.Proofs = OutcomeReport(recs, repo)
	if !slices.ContainsFunc(recs, func(r runrec.Record) bool { return r.Headless && r.Where == "here" && r.Outcome != nil }) {
		return l
	}
	root := config.GitRoot(repo)
	if root == "" {
		return l
	}
	mem := project.Memory{Root: root, Dir: root, State: statedir.Dir(c.Home, c.getenv)}
	l.projectRatings(mem.RatedTurns(recs))
	return l
}

// One vote per task and route key, using the latest eligible rating.
// Switched agents can each receive feedback on their own work.
func (l *Learning) projectRatings(turns []project.RatedTurn) {
	l.Areas = make(map[router.OutcomeKey]map[string]AreaSample)
	stats := l.Stats
	type vote struct {
		key  router.OutcomeKey
		task string
	}
	used := map[vote]bool{}
	refs := map[router.OutcomeKey][]string{}
	for _, turn := range turns {
		r := turn.Record
		if r.Outcome == nil || !r.Headless || r.Where != "here" || r.Route.Model == "" || r.Route.Harness == "" || r.Route.TaskClass == "" || r.ID == "" {
			continue
		}
		k := recKey(r)
		s, ok := stats[k]
		if !ok || len(refs[k]) >= OutcomesPerRoute {
			continue
		}
		task := r.Task
		if task == "" {
			task = r.Conversation
		}
		if task == "" {
			task = r.ID
		}
		v := vote{k, task}
		if used[v] {
			continue
		}
		switch *r.Outcome {
		case runrec.Solved:
			s.ProjectSolved++
		case runrec.Partly:
			s.ProjectPartly++
		case runrec.WrongPick:
			if r.Route.Pinned {
				continue
			}
			s.ProjectWrong++
		default:
			continue
		}
		used[v] = true
		refs[k] = append(refs[k], r.ID)
		stats[k] = s
		if turn.Area == "" {
			continue
		}
		if l.Areas[k] == nil {
			l.Areas[k] = map[string]AreaSample{}
		}
		a := l.Areas[k][turn.Area]
		a.Name = turn.Area
		a.Tasks++
		a.Runs = append(a.Runs, r.ID)
		switch *r.Outcome {
		case runrec.Solved:
			a.Solved++
		case runrec.Partly:
			a.Partly++
		}
		if e := r.Evidence; e != nil && (evidence.Verification{Preset: e.Preset}).Command() != "" {
			switch e.Verdict {
			case "pass":
				a.Passed++
			case "fail", "repeated":
				a.Failed++
			}
		}
		l.Areas[k][turn.Area] = a
	}
	l.Projects = refs
}
