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

const benchModelsUsage = `afk bench models [--task coding] [--harness NAME] [--free] [--local] [--json]

Compare reported models against benchmark evidence. --free selects remote
OpenCode models with current zero prices. Combine with --local to include
local engines. This is an inventory. Routing still applies policy and limits.
`

func benchModels(c *core.Core, args []string, out, errs io.Writer) int {
	f := flag.NewFlagSet("afk bench models", flag.ContinueOnError)
	f.SetOutput(errs)
	f.Usage = func() { fmt.Fprint(errs, benchModelsUsage) }
	task := f.String("task", "coding", "task kind")
	harness := f.String("harness", "", "CLI")
	free := f.Bool("free", false, "free remote models")
	local := f.Bool("local", false, "local engines")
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
		rows = append(rows, r)
	}
	if *asJSON {
		if err := json.NewEncoder(out).Encode(map[string]any{"schema": "afk-bench-models/1", "task": *task, "models": rows}); err != nil {
			return 1
		}
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "No matching models. Check discovery and run afk bench sync for current prices.")
		return 0
	}
	fmt.Fprintf(out, "%s · %d models · route rules and limits still apply\n", *task, len(rows))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "HARNESS\tMODEL\tCOST\tSCORE\tBASIS\tEVIDENCE")
	for _, r := range rows {
		score := "—"
		if r.Score != nil {
			score = fmt.Sprintf("%.1f", *r.Score)
		}
		detail := []string{r.Source}
		for _, s := range []string{r.Endpoint, r.Evidence, r.Price, r.Note} {
			if s != "" {
				detail = append(detail, s)
			}
		}
		if r.Score == nil && len(r.Measured) > 0 {
			detail = append(detail, "measured for "+strings.Join(r.Measured, ", "))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", tui.CleanOutput(r.Harness), tui.CleanOutput(r.Model), r.Cost, score, tui.CleanOutput(r.Basis), tui.CleanOutput(strings.Join(detail, " · ")))
	}
	if w.Flush() != nil {
		return 1
	}
	return 0
}
