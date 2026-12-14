package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const benchModelsUsage = `afk bench models [--task coding] [--harness NAME] [--free] [--local]
                 [--measured] [--tested] [--personal] [--details] [--json]

Compare reported models against benchmark evidence. --free selects remote
OpenCode models with current zero prices. Combine with --local to include
local engines. --measured keeps direct board results. --tested shows completed
coding trials by pass count. --personal adds the router's learned adjustment.
--details includes full evidence and notices. This is an inventory. Routing still applies policy and limits.
`

func benchModels(c *core.Core, args []string, out, errs io.Writer) int {
	f := flag.NewFlagSet("afk bench models", flag.ContinueOnError)
	f.SetOutput(errs)
	f.Usage = func() { fmt.Fprint(errs, benchModelsUsage) }
	task := f.String("task", "coding", "task kind")
	harness := f.String("harness", "", "CLI")
	free := f.Bool("free", false, "free remote models")
	local := f.Bool("local", false, "local engines")
	measured := f.Bool("measured", false, "direct measurements")
	tested := f.Bool("tested", false, "completed coding trials")
	personal := f.Bool("personal", false, "include the learned adjustment")
	details := f.Bool("details", false, "full evidence and price details")
	asJSON := f.Bool("json", false, "machine-readable inventory")
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, benchModelsUsage)
		return 0
	}
	if err := f.Parse(args); err != nil {
		return 2
	}
	if _, _, err := router.TaskRoute(*task, "balanced"); err != nil || f.NArg() != 0 {
		f.Usage()
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	v, err := newPanelSource(c, c.Cwd).benchmarkInventory(ctx, *task, false)
	if err != nil {
		fmt.Fprintln(errs, "afk bench models:", tui.CleanOutput(err.Error()))
		return 1
	}
	rows := make([]tui.BenchRow, 0, len(v.Rows))
	for _, r := range v.Rows {
		if *harness != "" && r.Harness != *harness {
			continue
		}
		if (*local || *free) && !((*free && r.Cost == "free") || (*local && r.Cost == "local")) {
			continue
		}
		if *measured && r.Basis != "measured" || *tested && r.Trial == nil {
			continue
		}
		if *personal {
			r.PersonalScore = r.DisplayScore(true)
		}
		rows = append(rows, r)
	}
	tui.SortBench(rows, *personal, *tested)
	coverage := tui.Coverage(rows)
	if *asJSON {
		if err := json.NewEncoder(out).Encode(map[string]any{"schema": "afk-bench-models/1", "task": *task, "models": rows, "coverage": coverage, "personal": *personal}); err != nil {
			return 1
		}
		return 0
	}
	if len(rows) == 0 && *tested {
		fmt.Fprintln(out, "No completed trials match. Preview one with afk bench eval --free opencode/big-pickle")
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "No matching models. Check discovery and run afk bench sync for current prices.")
		return 0
	}
	fmt.Fprintf(out, "%s · %d models · %d free · %d local · %d tested\n%s\n", *task, coverage.Total, coverage.Free, coverage.Local, coverage.Tested, coverage.Text())
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	head := "SCORE"
	if *personal {
		head = "YOURS"
	}
	fmt.Fprintf(w, "HARNESS\tMODEL\tCOST\t%s\tBASIS\tTRIAL\tEVIDENCE\n", head)
	for _, r := range rows {
		score := "—"
		if x := r.DisplayScore(*personal); x != nil {
			score = fmt.Sprintf("%.2f", *x)
		}
		trial := r.TrialText()
		if trial == "" {
			trial = "—"
		}
		detail := strings.Split(r.Evidence, " (")[0]
		if r.Endpoint != "" {
			detail = r.Endpoint
		}
		if r.Score == nil && len(r.Measured) > 0 {
			detail = "other tasks measured"
		}
		if *details {
			detail = r.Details()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", tui.CleanOutput(r.Harness), tui.CleanOutput(r.Model), r.Cost, score, tui.CleanOutput(r.Basis), trial, tui.CleanOutput(detail))
	}
	if w.Flush() != nil {
		return 1
	}
	if coverage.Free > 0 {
		fmt.Fprintln(out, "Free models are remote. Provider limits and data policies apply.")
	}
	if !*details {
		fmt.Fprintln(out, "--details shows sources, timestamps and availability. Route rules still apply.")
	}
	return 0
}
