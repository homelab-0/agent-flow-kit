package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// The model catalog and what fits: `afk local models`, `afk local
// catalog`, the Local tab's Models view and the web's Local models page.

// catalogSources and catalogClient are where the catalog comes from;
// tests replace them.
var (
	catalogSources              = localmodels.Sources
	catalogClient  *http.Client = nil
	catalogNow                  = time.Now
)

func catalogPath() string {
	home, _ := os.UserHomeDir()
	return localmodels.CachePath(statedir.CacheDir(home, os.Getenv))
}

// errNoCatalog is a machine with no catalog downloaded yet.
var errNoCatalog = errors.New("no model catalog downloaded yet")

// loadCatalog is the catalog kept on this machine. With fetch, a missing
// one is downloaded first.
func loadCatalog(ctx context.Context, fetch bool) (*localmodels.Catalog, localmodels.Meta, error) {
	c, meta, err := localmodels.Load(catalogPath())
	if errors.Is(err, fs.ErrNotExist) {
		if !fetch {
			return nil, localmodels.Meta{}, errNoCatalog
		}
		return updateCatalog(ctx)
	}
	return c, meta, err
}

func updateCatalog(ctx context.Context) (*localmodels.Catalog, localmodels.Meta, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, meta, err := localmodels.Fetch(ctx, catalogClient, catalogSources, catalogPath(), catalogNow())
	if err != nil {
		return nil, meta, fmt.Errorf("couldn't download the model catalog from any source (a catalog kept before stays as it was):\n%w", err)
	}
	return c, meta, nil
}

// checkLocalModels reads the machine and checks the catalog against it.
func checkLocalModels(ctx context.Context, fetch bool, o localmodels.Options) (*localmodels.Report, error) {
	cat, meta, err := loadCatalog(ctx, fetch)
	if err != nil {
		return nil, err
	}
	m := probeMachine(ctx)
	r := localmodels.CheckMachine(cat, meta, m, o)
	_, e := engineOps()
	applyBenches(&r, readBenches(e))
	return &r, nil
}

const catalogUsage = `afk local catalog [--json]   the model catalog kept on this machine
afk local catalog update     download it again
`

func localCatalogCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON, update := false, false
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		case "update":
			update = true
		case "-h", "--help":
			fmt.Fprint(stdout, catalogUsage)
			return 0
		default:
			fmt.Fprintf(stderr, "afk local catalog: unknown option %q\n", a)
			return 2
		}
	}
	ctx := context.Background()
	var (
		cat  *localmodels.Catalog
		meta localmodels.Meta
		err  error
	)
	if update {
		cat, meta, err = updateCatalog(ctx)
	} else {
		cat, meta, err = loadCatalog(ctx, false)
	}
	if errors.Is(err, errNoCatalog) {
		fmt.Fprintln(stderr, "afk: no model catalog downloaded yet; afk local catalog update downloads it")
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	if asJSON {
		return writeJSON(stdout, stderr, map[string]any{
			"schema": "afk-local-catalog/1", "path": catalogPath(), "catalog": meta,
			"cards": len(cat.Cards), "models": len(cat.Models), "recipes": len(cat.Recipes),
		})
	}
	w := &errWriter{w: stdout}
	if update {
		fmt.Fprintln(w, "Downloaded the model catalog.")
	}
	fmt.Fprintln(w, catalogLine(meta))
	fmt.Fprintf(w, "%d cards, %d models, %d recipes · kept in %s\n", len(cat.Cards), len(cat.Models), len(cat.Recipes), catalogPath())
	if w.err != nil {
		fmt.Fprintln(stderr, "afk:", w.err)
		return 1
	}
	return 0
}

// catalogLine says which catalog this is: where from, when, its sha256.
func catalogLine(meta localmodels.Meta) string {
	s := "Catalog: Local AI registry (MIT, by Sybil Solutions)"
	if !meta.FetchedAt.IsZero() {
		s += " · downloaded " + meta.FetchedAt.Local().Format("2006-01-02 15:04")
	}
	if len(meta.SHA256) >= 12 {
		s += " · sha256 " + meta.SHA256[:12]
	}
	return s
}

const modelsUsage = `afk local models [--all] [--json] [MODEL|RECIPE]

Which models can run on this machine. Each recipe in the Local AI
registry's catalog for this machine's GPU is checked against what was read
from the machine: memory free on the card, system memory, disk for the
weights, the CUDA driver, and container support. A GPU the catalog has no
card for gets the recipes of the nearest cards of its kind, marked as
AFK's estimate. Name a model or recipe to see every check.

  --all     also list recipes that need more cards than this machine has
  --json    the report as JSON

The catalog is downloaded the first time (afk local catalog update
downloads it again).
`

func localModelsCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	var o localmodels.Options
	var want []string
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		case "--all":
			o.All = true
		case "-h", "--help":
			fmt.Fprint(stdout, modelsUsage)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(stderr, "afk local models: unknown option %q\n", a)
				return 2
			}
			want = append(want, a)
		}
	}
	ctx := context.Background()
	if _, err := os.Stat(catalogPath()); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(stderr, "Downloading the model catalog (Local AI registry)…")
	}
	r, err := checkLocalModels(ctx, true, o)
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	if len(want) > 0 {
		r = filterReport(r, want)
		if countFits(r) == 0 {
			fmt.Fprintf(stderr, "afk: no recipe for this machine matches %s\n", strings.Join(want, " "))
			return 1
		}
	}
	if asJSON {
		return writeJSON(stdout, stderr, r)
	}
	var werr error
	if len(want) > 0 {
		werr = printFitDetail(stdout, r)
	} else {
		werr = printModelsReport(stdout, r)
	}
	if werr != nil {
		fmt.Fprintln(stderr, "afk:", werr)
		return 1
	}
	return 0
}

// filterReport keeps the recipes whose key, model id or model name is
// one of want.
func filterReport(r *localmodels.Report, want []string) *localmodels.Report {
	out := *r
	out.Groups = nil
	for _, g := range r.Groups {
		var fs []localmodels.Fit
		for _, f := range g.Fits {
			for _, w := range want {
				if strings.EqualFold(w, f.Key) || strings.EqualFold(w, f.Model) || strings.EqualFold(w, f.ModelName) {
					fs = append(fs, f)
					break
				}
			}
		}
		g.Fits = fs
		out.Groups = append(out.Groups, g)
	}
	return &out
}

func countFits(r *localmodels.Report) int {
	n := 0
	for _, g := range r.Groups {
		n += len(g.Fits)
	}
	return n
}

// statusText is a status in words, short.
func statusText(s string) string {
	switch s {
	case localmodels.Fits:
		return "fits"
	case localmodels.Busy:
		return "GPU busy"
	case localmodels.NeedsSetup:
		return "needs setup"
	}
	return "doesn't fit"
}

// firstConcern is the check that decided a recipe's status, or its
// first warning ("" none).
func firstConcern(f localmodels.Fit) string {
	order := []string{"fail", "setup", "busy", "unknown", "warn"}
	for _, st := range order {
		for _, c := range f.Checks {
			if c.State == st && !(st == "warn" && (c.Name == "card" || c.Name == "tools" || c.Name == "context")) {
				return c.Text
			}
		}
	}
	return ""
}

func groupHead(g localmodels.Group) string {
	n := g.GPU
	if g.Count > 1 {
		n = fmt.Sprintf("%d × %s", g.Count, g.GPU)
	}
	switch {
	case g.Card != "":
		if g.ByMemory {
			return fmt.Sprintf("%s: taken for the registry's %s (%s) by its memory", n, g.CardName, g.Card)
		}
		return fmt.Sprintf("%s: the registry's %s (%s)", n, g.CardName, g.Card)
	case len(g.Near) > 0:
		return fmt.Sprintf("%s: not in the registry; AFK's estimate from %s", n, strings.Join(g.Near, ", "))
	case len(g.Ambiguous) > 0:
		return fmt.Sprintf("%s: could be any of %s", n, strings.Join(g.Ambiguous, ", "))
	}
	return n + ": not in the registry"
}

func printModelsReport(out io.Writer, r *localmodels.Report) error {
	w := &errWriter{w: out}
	fmt.Fprintln(w, catalogLine(r.Catalog))
	for _, g := range r.Groups {
		fmt.Fprintln(w)
		fmt.Fprintln(w, groupHead(g))
		if g.Why != "" {
			fmt.Fprintln(w, "  "+g.Why)
		}
		if len(g.Fits) == 0 {
			if g.Why == "" {
				fmt.Fprintln(w, "  no recipes")
			}
			continue
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  STATUS\tMODEL\tENGINE\tCONTEXT\tSPEED\tAGENTS\tBASIS")
		for _, f := range g.Fits {
			name := f.ModelName
			if f.Pick {
				name += " ★"
			}
			if f.Cards > 1 {
				name += fmt.Sprintf(" (%d cards)", f.Cards)
			}
			speed := "-"
			if f.TPS > 0 {
				speed = fmt.Sprintf("%.0f tok/s", f.TPS)
				if f.Measured {
					speed += " (here)"
				}
			}
			agents := "no"
			if f.Agent {
				agents = "yes"
			}
			st := fitStatus(f)
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", st, name, f.Engine, ctxLabel(f.Ctx), speed, agents, f.BasisText)
		}
		tw.Flush()
		// Why each one that doesn't simply fit doesn't, by name.
		for _, f := range g.Fits {
			c := firstConcern(f)
			if f.Status == localmodels.Fits && len(f.Unchecked) == 0 {
				continue
			}
			if f.Status == localmodels.Fits {
				c = "not checked here: " + strings.Join(f.Unchecked, ", ")
			}
			if c == "" {
				continue
			}
			fmt.Fprintf(w, "  %s (%s, %s): %s\n", f.ModelName, f.Engine, ctxLabel(f.Ctx), c)
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintln(w, "note:", n)
	}
	if countFits(r) == 0 {
		return w.err
	}
	fmt.Fprintln(w)
	legend := "fits? = fits, with a check AFK couldn't make here · speed is from the run the basis names; (here) = measured on this PC"
	if r.AnyPick() {
		legend = "★ the registry's pick for the card · " + legend
	}
	fmt.Fprintln(w, legend)
	fmt.Fprintf(w, "agents: tool calls checked and at least %s of context · afk local models MODEL shows every check\n", ctxLabel(r.TargetCtx))
	return w.err
}

func printFitDetail(out io.Writer, r *localmodels.Report) error {
	w := &errWriter{w: out}
	for _, g := range r.Groups {
		for _, f := range g.Fits {
			fmt.Fprintf(w, "%s on %s\n", f.ModelName, g.GPU)
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintf(tw, "  recipe\t%s\n", f.Key)
			fmt.Fprintf(tw, "  status\t%s\n", fitStatus(f))
			fmt.Fprintf(tw, "  basis\t%s\n", f.BasisText)
			if f.GoodFor != "" {
				fmt.Fprintf(tw, "  good for\t%s\n", f.GoodFor)
			}
			fmt.Fprintf(tw, "  engine\t%s, %s\n", f.Engine, map[string]string{"container": "in a container", "host": "as a program on this machine"}[f.Runs])
			weights := f.Weights
			if f.Format != "" {
				weights += " · " + f.Format
			}
			if f.SizeGB > 0 {
				weights += fmt.Sprintf(" · %.1f GB", f.SizeGB)
			}
			fmt.Fprintf(tw, "  weights\t%s\n", weights)
			fmt.Fprintf(tw, "  context\t%s, %d at once\n", ctxLabel(f.Ctx), max(f.Seqs, 1))
			if f.TPS > 0 {
				if f.PromptTPS > 0 {
					fmt.Fprintf(tw, "  speed\t%.0f tok/s decode, %.0f tok/s prompt, %s\n", f.TPS, f.PromptTPS, f.SpeedFrom)
				} else {
					fmt.Fprintf(tw, "  speed\t%.0f tok/s decode, %s\n", f.TPS, f.SpeedFrom)
				}
			}
			tw.Flush()
			fmt.Fprintln(w, "  checks")
			tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			for _, c := range f.Checks {
				fmt.Fprintf(tw, "    %s\t%s\t%s\n", checkMark(c.State), c.Name, c.Text)
			}
			tw.Flush()
			fmt.Fprintln(w)
		}
	}
	return w.err
}

func checkMark(state string) string {
	switch state {
	case "ok":
		return "ok"
	case "warn":
		return "note"
	case "busy":
		return "busy"
	case "setup":
		return "setup"
	case "fail":
		return "FAIL"
	}
	return "?"
}

func ctxLabel(n int) string { return localmodels.CtxLabel(n) }

// fitStatus is a recipe's status as shown: "fits?" for one that passed
// every check AFK could make, with one it couldn't.
func fitStatus(f localmodels.Fit) string {
	s := statusText(f.Status)
	if f.Status == localmodels.Fits && len(f.Unchecked) > 0 {
		s += "?"
	}
	return s
}
