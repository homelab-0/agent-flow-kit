package core

import (
	"slices"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// LearningReport is shared by live picks and both views of bench mine.
// Journal membership is explicit. Inferring it from a historical cwd
// would resurrect ratings after forgetting a project.
func (c *Core) LearningReport(recs []runrec.Record, repo string) (map[router.OutcomeKey]router.OutcomeStats, map[router.OutcomeKey][]string, map[router.OutcomeKey][]string) {
	if c.TrustDir != "" || repo == "" {
		repo = c.trustDir()
	}
	stats, proofs := OutcomeReport(recs, repo)
	if !slices.ContainsFunc(recs, func(r runrec.Record) bool { return r.Headless && r.Where == "here" && r.Outcome != nil }) {
		return stats, proofs, nil
	}
	root := config.GitRoot(repo)
	if root == "" {
		return stats, proofs, nil
	}
	mem := project.Memory{Root: root, Dir: root, State: statedir.Dir(c.Home, c.getenv)}
	return stats, proofs, projectRatings(stats, mem.RatedTurns(recs))
}

// One vote per task and route key, using the latest eligible rating.
// Switched agents can each receive feedback on their own work.
func projectRatings(stats map[router.OutcomeKey]router.OutcomeStats, turns []runrec.Record) map[router.OutcomeKey][]string {
	type vote struct {
		key  router.OutcomeKey
		task string
	}
	used := map[vote]bool{}
	refs := map[router.OutcomeKey][]string{}
	for _, r := range turns {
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
	}
	return refs
}
