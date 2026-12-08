package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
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

const catalogUsage = `afk local catalog [--json]        the catalogs of recipes kept on this machine
afk local catalog update [ID]     download them again, or one of them

A catalog is a source of tested recipes: the Local AI registry's, or one
of your own (afk local sources). Only catalogs that are on are kept and
downloaded.
`

// catalogDoc is one catalog in afk local catalog --json.
type catalogDoc struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	// File is a catalog read from a file of yours, not downloaded.
	File    bool             `json:"file,omitempty"`
	Catalog localmodels.Meta `json:"catalog"`
	Cards   int              `json:"cards"`
	Models  int              `json:"models"`
	Recipes int              `json:"recipes"`
	// NotDownloaded is a catalog that is on with no copy here yet; Error
	// one that couldn't be read or downloaded.
	NotDownloaded bool   `json:"not_downloaded,omitempty"`
	Error         string `json:"error,omitempty"`
}

func localCatalogCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON, update, only := false, false, ""
	for _, a := range argv {
		switch {
		case a == "--json":
			asJSON = true
		case a == "update" && !update:
			update = true
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, catalogUsage)
			return 0
		case update && only == "" && !strings.HasPrefix(a, "-"):
			only = a
		default:
			fmt.Fprintf(stderr, "afk local catalog: unknown option %q\n", a)
			return 2
		}
	}
	ctx := context.Background()
	list, err := localSources()
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	if only != "" {
		s, ok := localsources.Find(list, only)
		switch {
		case !ok || !s.IsCatalog():
			fmt.Fprintf(stderr, "afk: no catalog %q (afk local sources lists them)\n", only)
			return 1
		case !s.On:
			fmt.Fprintf(stderr, "afk: %s is off, so nothing is downloaded from it; afk local sources on %s turns it on\n", s.Name, s.ID)
			return 1
		}
		list = []localsources.Source{s}
	}
	var docs []catalogDoc
	failed := false
	for _, s := range list {
		if !s.On || !s.IsCatalog() {
			continue
		}
		d := catalogDoc{Source: s.ID, Name: s.Name, Path: s.Cache}
		if s.File != "" {
			d.Path, d.File = s.File, true
		}
		var cat *localmodels.Catalog
		if update {
			cat, d.Catalog, err = fetchCatalog(ctx, s)
		} else {
			cat, d.Catalog, err = localsources.LoadCatalog(s)
		}
		switch {
		case errors.Is(err, localsources.ErrNotDownloaded):
			d.NotDownloaded = true
		case err != nil:
			d.Error, failed = err.Error(), true
			fmt.Fprintf(stderr, "afk: %s: %v\n", s.Name, err)
		default:
			d.Cards, d.Models, d.Recipes = len(cat.Cards), len(cat.Models), len(cat.Recipes)
		}
		docs = append(docs, d)
	}
	if len(docs) == 0 {
		fmt.Fprintln(stderr, "afk: "+noRecipesHint)
		return 1
	}
	if asJSON {
		if rc := writeJSON(stdout, stderr, map[string]any{"schema": "afk-local-catalog/2", "catalogs": docs}); rc != 0 {
			return rc
		}
	} else {
		w := &errWriter{w: stdout}
		for _, d := range docs {
			switch {
			case d.NotDownloaded:
				fmt.Fprintf(w, "%s: not downloaded yet; afk local catalog update downloads it\n", d.Name)
			case d.Error != "":
				// Said on stderr.
			default:
				if update {
					verb := "Downloaded"
					if d.File {
						verb = "Read"
					}
					fmt.Fprintf(w, "%s %s.\n", verb, catalogTitle(d.Source, d.Name))
				}
				fmt.Fprintln(w, catalogLine(d.Source, d.Name, d.Catalog))
				fmt.Fprintf(w, "%d cards, %d models, %d recipes · kept in %s\n", d.Cards, d.Models, d.Recipes, d.Path)
			}
		}
		if w.err != nil {
			fmt.Fprintln(stderr, "afk:", w.err)
			return 1
		}
	}
	if failed {
		return 1
	}
	return 0
}

// refreshSources reads again what the sources that are on list:
// Hugging Face's list and every downloaded catalog. It says what it
// did; the error is set only when nothing could be read.
func refreshSources(ctx context.Context) (string, error) {
	list, err := localSources()
	if err != nil {
		return "", err
	}
	var said []string
	var errs []error
	if s, _ := localsources.Find(list, localsources.HuggingFace); s.On {
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		l, err := localsources.FetchHFList(fctx, searchHTTP, afkCacheDir(), hfToken(), hfListNow())
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("Hugging Face: %w", err))
		} else {
			said = append(said, fmt.Sprintf("Read Hugging Face's list: %d repos.", len(l.Repos)))
		}
	}
	if s, _ := localsources.Find(list, localsources.LMStudio); s.On {
		// Asked again: Hugging Face's read may have taken a while.
		if on, err := sourceOn(localsources.LMStudio); err != nil {
			errs = append(errs, fmt.Errorf("LM Studio: %w", err))
		} else if on {
			fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			l, err := localsources.FetchLMSList(fctx, searchHTTP, lmsPicksURL, afkCacheDir(), hfListNow())
			cancel()
			if err != nil {
				errs = append(errs, fmt.Errorf("LM Studio: %w", err))
			} else {
				said = append(said, fmt.Sprintf("Read LM Studio's picks: %d models.", len(l.Models)))
			}
		}
	}
	for _, s := range list {
		if !s.On || !s.IsCatalog() {
			continue
		}
		// Asked again: the source may have been turned off or removed
		// while the ones before it were read.
		now, err := localSources()
		if err != nil {
			// Not known to be on still, so nothing is downloaded.
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
			continue
		}
		if cur, ok := localsources.Find(now, s.ID); !ok || !cur.On {
			continue
		}
		cat, _, err := fetchCatalog(ctx, s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		verb := "Downloaded"
		if s.File != "" {
			verb = "Read"
		}
		said = append(said, fmt.Sprintf("%s %s: %d cards, %d recipes.", verb, catalogTitle(s.ID, s.Name), len(cat.Cards), len(cat.Recipes)))
	}
	switch {
	case len(said) == 0 && len(errs) > 0:
		return "", errors.Join(errs...)
	case len(said) == 0:
		return "No source that is on has anything to download (afk local sources).", nil
	}
	for _, e := range errs {
		said = append(said, "Failed: "+e.Error())
	}
	return strings.Join(said, " "), nil
}

// catalogTitle is a catalog's name as a title: the registry's says what
// it is, one of the user's own that it is theirs.
func catalogTitle(id, name string) string {
	if id == localsources.Registry {
		return "the Local AI registry's catalog"
	}
	return "your catalog " + name
}

// catalogLine says which catalog this is: where from, when, its sha256.
func catalogLine(id, name string, meta localmodels.Meta) string {
	s := "Catalog: " + name
	if id == localsources.Registry {
		s = "Catalog: Local AI registry (MIT, by Sybil Solutions)"
	}
	if !meta.FetchedAt.IsZero() {
		s += " · downloaded " + meta.FetchedAt.Local().Format("2006-01-02 15:04")
	}
	if len(meta.SHA256) >= 12 {
		s += " · sha256 " + meta.SHA256[:12]
	}
	return s
}

const modelsUsage = `afk local models [--all] [--json] [MODEL|RECIPE]

The models this machine can run, from every source that is on (afk local
sources):

  On this machine   what your installed engines already hold, with AFK's
                    last load and bench of each
  Hugging Face      its trending GGUF repos; afk local search REPO reads
                    a repo's header and checks each quantization here
  Catalogs          tested recipes (the Local AI registry's, or your own),
                    each checked against what was read from the machine:
                    memory free on the card, system memory, disk for the
                    weights, the CUDA driver, and container support. A
                    GPU a catalog has no card for gets the recipes of the
                    nearest cards of its kind, marked as AFK's estimate.

Name a model or recipe to see every check of a catalog's recipe.

  --all     also list recipes that need more cards than this machine has
  --json    the list as JSON

What a source that is on hasn't got here yet is downloaded first, and a
Hugging Face list older than a day is read again. Nothing is downloaded
from a source that is off.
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
	if list, err := localSources(); err == nil {
		for _, s := range list {
			if s.On && s.IsCatalog() && s.File == "" && s.FetchedAt.IsZero() {
				fmt.Fprintf(stderr, "Downloading %s…\n", catalogTitle(s.ID, s.Name))
			}
		}
	}
	v, err := modelsView(ctx, modelsOpts{fetch: true, fit: o, catalogsOnly: len(want) > 0})
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	if len(want) > 0 {
		if len(v.Catalogs) == 0 {
			fmt.Fprintln(stderr, "afk: "+noRecipesHint)
			return 1
		}
		// Naming a recipe asks about catalogs only.
		v.Installed, v.HuggingFace, v.LMStudio = nil, nil, nil
		for i := range v.Catalogs {
			if v.Catalogs[i].Report != nil {
				v.Catalogs[i].Report = filterReport(v.Catalogs[i].Report, want)
			}
		}
		if v.Fits() == 0 {
			for _, c := range v.Catalogs {
				if c.Error != "" {
					fmt.Fprintf(stderr, "afk: %s: %s\n", c.Name, c.Error)
				}
			}
			fmt.Fprintf(stderr, "afk: no recipe for this machine matches %s\n", strings.Join(want, " "))
			return 1
		}
	}
	if asJSON {
		return writeJSON(stdout, stderr, v)
	}
	var werr error
	if len(want) > 0 {
		// A recipe more than one catalog has is shown once per catalog,
		// under the catalog's name, so the blocks can be told apart.
		var with []localsources.CatalogView
		for _, c := range v.Catalogs {
			if c.Report == nil {
				continue
			}
			for _, g := range c.Report.Groups {
				if len(g.Fits) > 0 {
					with = append(with, c)
					break
				}
			}
		}
		for _, c := range with {
			if werr != nil {
				break
			}
			if len(with) > 1 {
				fmt.Fprintf(stdout, "From %s\n", c.Name)
			}
			werr = printFitDetail(stdout, c.Report)
		}
	} else {
		werr = printModelsView(stdout, v)
	}
	if werr != nil {
		fmt.Fprintln(stderr, "afk:", werr)
		return 1
	}
	return 0
}

// printModelsView is afk local models: each source that is on, in turn.
func printModelsView(out io.Writer, v *localsources.View) error {
	w := &errWriter{w: out}
	sep := func() {
		if w.n > 0 {
			fmt.Fprintln(w)
		}
	}
	if iv := v.Installed; iv != nil {
		fmt.Fprintln(w, "On this machine")
		if len(iv.Engines) == 0 {
			fmt.Fprintln(w, "  no engine installed (afk local engines)")
		}
		for _, e := range iv.Engines {
			switch {
			case e.Note != "":
				fmt.Fprintf(w, "  %s: %s\n", e.Display, e.Note)
			case len(e.Models) == 0:
				fmt.Fprintf(w, "  %s: no models yet\n", e.Display)
			default:
				fmt.Fprintf(w, "  %s\n", e.Display)
			}
			for _, m := range e.Models {
				line := "    " + m.Name
				if m.Status != "" {
					line += " (" + m.Status + ")"
				}
				switch {
				case m.Check != "":
					line += ": " + m.Check + ", checked " + m.CheckedAt.Local().Format("2006-01-02")
				case !slices.Contains(modelEngines, e.Name):
					// AFK routes to this engine's models; it doesn't
					// load or time them.
				default:
					line += ": not loaded by AFK yet (afk local load checks it)"
				}
				if m.Speed != "" {
					line += " · " + m.Speed
				}
				fmt.Fprintln(w, line)
			}
		}
	}
	if hv := v.HuggingFace; hv != nil {
		sep()
		head := "Hugging Face"
		switch hv.Sort {
		case localstore.SortTrending:
			head += " · trending GGUF repos"
		case localstore.SortDownloads:
			head += " · most downloaded GGUF repos"
		}
		if !hv.FetchedAt.IsZero() {
			head += " · read " + hv.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintln(w, head)
		if hv.Error != "" {
			fmt.Fprintln(w, "  "+hv.Error)
		}
		if len(hv.Repos) > 0 {
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  REPO\tDOWNLOADS\tLIKES\tUPDATED\t")
			for _, x := range hv.Repos {
				up := "-"
				if !x.Updated.IsZero() {
					up = x.Updated.Format("2006-01-02")
				}
				note := ""
				if x.Gated {
					note = "gated"
				}
				fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\t%s\n", x.ID, countText(x.Downloads), x.Likes, up, note)
			}
			tw.Flush()
			fmt.Fprintln(w, "  afk local search REPO shows how each of a repo's quantizations fits this machine; afk local search WORDS finds others")
		} else if hv.Error == "" {
			fmt.Fprintln(w, "  nothing listed")
		}
	}
	if lv := v.LMStudio; lv != nil {
		sep()
		head := "LM Studio's picks"
		if !lv.FetchedAt.IsZero() {
			head += " · read " + lv.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintln(w, head)
		if lv.Error != "" {
			fmt.Fprintln(w, "  "+lv.Error)
		}
		if len(lv.Models) > 0 {
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "  MODEL\tSIZES\tNEEDS AT LEAST\tFORMATS\tDOWNLOADS\t")
			for _, x := range lv.Models {
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", x.Key, orDash(strings.Join(x.Params, " ")), lmsNeeds(lv, x), orDash(strings.Join(x.Formats, " ")), lmsCount(x.Downloads), strings.Join(lmsTraits(x), " · "))
			}
			tw.Flush()
			fmt.Fprintln(w, "  The list and its figures are LM Studio's own: \"needs at least\" is what it says a model's smallest download takes, and AFK measured none of it.")
			if lv.Installed {
				fmt.Fprintln(w, "  afk local pull lmstudio:MODEL downloads one with LM Studio, which picks the size for this machine")
			} else {
				fmt.Fprintln(w, "  LM Studio isn't installed here; afk local engine add lmstudio installs it, and afk local pull lmstudio:MODEL then downloads one")
			}
		} else if lv.Error == "" {
			fmt.Fprintln(w, "  nothing listed")
		}
	}
	for _, c := range v.Catalogs {
		sep()
		switch {
		case c.NotDownloaded:
			fmt.Fprintf(w, "%s: not downloaded yet; afk local catalog update downloads it\n", c.Name)
		case c.Error != "":
			fmt.Fprintf(w, "%s: %s\n", c.Name, c.Error)
		default:
			if err := printModelsReport(w, c.Report); err != nil {
				return err
			}
		}
	}
	if off := v.Off(); len(off) > 0 {
		sep()
		names := make([]string, 0, len(off))
		for _, s := range off {
			names = append(names, s.Name+" ("+s.ID+")")
		}
		fmt.Fprintf(w, "Off: %s · afk local sources on ID turns one on\n", strings.Join(names, ", "))
	}
	return w.err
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

// catalogWord is how a report's catalog is named in a sentence: the
// registry, or the catalog for one of the user's own.
func catalogWord(source string) string {
	if source == "" || source == localsources.Registry {
		return "the registry"
	}
	return "the catalog"
}

func groupHead(g localmodels.Group, cat string) string {
	n := g.GPU
	if g.Count > 1 {
		n = fmt.Sprintf("%d × %s", g.Count, g.GPU)
	}
	switch {
	case g.Card != "":
		if g.ByMemory {
			return fmt.Sprintf("%s: taken for %s's %s (%s) by its memory", n, cat, g.CardName, g.Card)
		}
		return fmt.Sprintf("%s: %s's %s (%s)", n, cat, g.CardName, g.Card)
	case len(g.Near) > 0:
		return fmt.Sprintf("%s: not in %s; AFK's estimate from %s", n, cat, strings.Join(g.Near, ", "))
	case len(g.Ambiguous) > 0:
		return fmt.Sprintf("%s: could be any of %s", n, strings.Join(g.Ambiguous, ", "))
	}
	return n + ": not in " + cat
}

func printModelsReport(out io.Writer, r *localmodels.Report) error {
	w := &errWriter{w: out}
	cat := catalogWord(r.Source)
	fmt.Fprintln(w, catalogLine(r.Source, r.SourceName, r.Catalog))
	for _, g := range r.Groups {
		fmt.Fprintln(w)
		fmt.Fprintln(w, groupHead(g, cat))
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
			basis := f.BasisText
			if f.ShadowedBy != "" {
				// The same key in an earlier catalog: that one runs.
				basis += " · also in " + f.ShadowedBy + ", which runs"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\n", st, name, f.Engine, ctxLabel(f.Ctx), speed, agents, basis)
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
		legend = "★ " + cat + "'s pick for the card · " + legend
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
			if f.ShadowedBy != "" {
				fmt.Fprintf(tw, "  runs\t%s has a recipe with this key too: afk local run, pull and bench use that one\n", f.ShadowedBy)
			}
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

// lmsNeeds is LM Studio's least-memory figure for x, marked when it is
// more than the machine has.
func lmsNeeds(lv *localsources.LMSView, x localsources.LMSModel) string {
	if x.MinMemory <= 0 {
		return "-"
	}
	s := fmt.Sprintf("%.1f GiB", float64(x.MinMemory)/(1<<30))
	if lv.TooBig(x) {
		s += " (more than this machine has)"
	}
	return s
}

// lmsTraits are what LM Studio says a model can do, in words.
func lmsTraits(x localsources.LMSModel) []string {
	var out []string
	if x.ToolUse {
		out = append(out, "tools")
	}
	switch x.Vision {
	case "yes":
		out = append(out, "vision")
	case "some":
		out = append(out, "vision in some sizes")
	}
	if x.Reasoning {
		out = append(out, "reasoning")
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// lmsCount is a count LM Studio gave, "-" when it gave none.
func lmsCount(n int64) string {
	if n <= 0 {
		return "-"
	}
	return countText(n)
}
