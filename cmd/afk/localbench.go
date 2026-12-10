package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localbench"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const localBenchUsage = `afk local bench: how fast a model runs on this machine

  afk local bench <model> [--engine ollama|llama.cpp|lmstudio]
                  [--prompt N] [--tokens N] [--runs N] [--json]
                            time a model in Ollama, llama.cpp or LM Studio
                            (lmstudio:<key> names an LM Studio model)
  afk local bench <recipe> [same options]
                            time a recipe AFK runs (afk local run)
  afk local bench --engine <engine>
                            pick one of the engine's models (in a terminal)

A bench warms the model up with a short request, then times --runs runs
(default 2) that each read a fresh prompt of about --prompt tokens
(default 4000, a short agent turn) and write --tokens tokens (default 256).
It shows the medians: tokens a second writing (decode) and reading the
prompt, and the time to the first token. Ollama and llama.cpp report their
own timings; for LM Studio, vLLM and SGLang AFK times the stream itself.

This one generates tokens, unlike afk local load: the GPU is busy for the
bench. A model that wasn't loaded is loaded for it (which may push others
out) and unloaded after. In LM Studio a model already loaded with too
little context for the prompt is left alone: the bench says so and stops.
AFK keeps the figures, and afk local models, afk local pulled and the
control panel show them as measured on this PC in place of the catalog's
figure.
`

type bflags struct {
	engine           string
	prompt, gen, run int
	json, help       bool
	args             []string
}

func parseBFlags(argv []string) (bflags, error) {
	var f bflags
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, v, hasV := strings.Cut(a, "=")
		val := func() (string, error) {
			if hasV {
				return v, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return argv[i], nil
		}
		num := func(into *int) error {
			s, err := val()
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || n <= 0 {
				return fmt.Errorf("%s %q isn't a number above 0", name, s)
			}
			*into = n
			return nil
		}
		var err error
		switch {
		case a == "--json":
			f.json = true
		case a == "-h" || a == "--help":
			f.help = true
		case name == "--engine":
			f.engine, err = val()
		case name == "--prompt":
			err = num(&f.prompt)
		case name == "--tokens":
			err = num(&f.gen)
		case name == "--runs":
			err = num(&f.run)
		case strings.HasPrefix(a, "-") && a != "-":
			err = fmt.Errorf("unknown option %q", a)
		default:
			f.args = append(f.args, a)
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

// benchRecord is one bench AFK kept, as "measured on this PC".
type benchRecord struct {
	// Engine is ollama, llama.cpp or lmstudio, or "run" for a recipe AFK runs.
	Engine string `json:"engine"`
	Model  string `json:"model"`
	Recipe string `json:"recipe,omitempty"`
	// Image is the image the recipe's run was started from: a key can
	// name another recipe once the catalogs that are on change.
	Image string `json:"image,omitempty"`
	// Print is the fingerprint of the recipe that was timed (weights,
	// engine and launch): two recipes can share an image.
	Print string `json:"recipe_print,omitempty"`
	// Ctx is the context Ollama ran it at (0: the server's own).
	Ctx int `json:"ctx,omitempty"`
	localbench.Result
	At time.Time `json:"at"`
	// loadTook is how long AFK's own load of the model took before the
	// bench; coldOllama says Ollama loads it for the warm-up, which then
	// says how long that took.
	loadTook   time.Duration
	coldOllama bool
}

func benchFile(e localengine.Env) string { return filepath.Join(e.State, "local-bench.json") }

func readBenches(e localengine.Env) []benchRecord {
	b, err := os.ReadFile(benchFile(e))
	if err != nil {
		return nil
	}
	var rs []benchRecord
	_ = json.Unmarshal(b, &rs)
	return rs
}

// claimModelUse is held by a bench, and by a load check, for as long as
// it uses a model: one unloading a model the other is timing would spoil
// the figure, and two benches at once would each measure half the GPU.
func claimModelUse(e localengine.Env) (func(), error) {
	release, err := localrun.Claim(e.State, ".model-use")
	if errors.Is(err, localrun.ErrBusy) {
		return nil, errors.New("another afk local bench or load is using a model right now; try again when it's done")
	}
	return release, err
}

func saveBench(e localengine.Env, r benchRecord) error {
	return changeBenches(e, func(rs []benchRecord) []benchRecord {
		kept := rs[:0]
		for _, x := range rs {
			// A recipe's bench is the recipe's, whatever name it serves.
			if x.Engine != r.Engine || x.Recipe != r.Recipe || (r.Recipe == "" && x.Model != r.Model) {
				kept = append(kept, x)
			}
		}
		return append(kept, r)
	})
}

// dropBench forgets an engine's model's bench (afk local rm).
func dropBench(e localengine.Env, engine, model string) {
	_ = changeBenches(e, func(rs []benchRecord) []benchRecord {
		kept := rs[:0]
		for _, x := range rs {
			if x.Recipe != "" || x.Engine != engine || x.Model != model {
				kept = append(kept, x)
			}
		}
		return kept
	})
}

// changeBenches rewrites the kept benches under the file's lock. A file
// that doesn't parse is left alone rather than written over.
func changeBenches(e localengine.Env, change func([]benchRecord) []benchRecord) error {
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		return err
	}
	l, err := statefile.FileLock(e.State, benchFile(e))
	if err != nil {
		return err
	}
	defer l.Release()
	var rs []benchRecord
	if b, err := os.ReadFile(benchFile(e)); err == nil {
		if err := json.Unmarshal(b, &rs); err != nil {
			return fmt.Errorf("%s doesn't read as AFK's benches (%v); move it aside and bench again", benchFile(e), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b, _ := json.MarshalIndent(change(rs), "", "  ")
	return statefile.WriteJSON(benchFile(e), b)
}

// benchOf is the kept bench for an engine's model, or a recipe's.
func benchOf(rs []benchRecord, engine, model, recipe string) *benchRecord {
	for i := range rs {
		r := &rs[i]
		if recipe != "" && r.Recipe == recipe {
			return r
		}
		if recipe == "" && r.Recipe == "" && r.Engine == engine && r.Model == model {
			return r
		}
	}
	return nil
}

func (r benchRecord) text() string {
	return r.Result.Text() + "; measured on this PC " + r.At.Local().Format("2006-01-02 15:04")
}

// applyBenches puts the speed AFK measured for a recipe in place of the
// registry's figure. cat is the catalog the report was made from: a
// bench of a run from another image than the recipe's was of another
// catalog's recipe under the same key, and isn't shown.
func applyBenches(rep *localmodels.Report, rs []benchRecord, cat *localmodels.Catalog) {
	if rep == nil || len(rs) == 0 {
		return
	}
	for gi := range rep.Groups {
		for fi := range rep.Groups[gi].Fits {
			f := &rep.Groups[gi].Fits[fi]
			if f.ShadowedBy != "" {
				// The bench under this key timed the other catalog's recipe.
				continue
			}
			b := benchOf(rs, "", "", f.Key)
			if b == nil || b.DecodeTPS <= 0 {
				continue
			}
			if cat != nil {
				// The speed belongs to the recipe that was timed: by its
				// fingerprint, or for an older record by its image.
				// One made from another list of fields goes by the image too.
				r, ok := cat.Recipes[f.Key]
				printed := strings.HasPrefix(b.Print, localmodels.PrintV)
				if ok && printed && r.Fingerprint() != b.Print {
					continue
				} else if ok && !printed && b.Image != "" && r.Launch.Image != nil && *r.Launch.Image != b.Image {
					continue
				}
			}
			was := ""
			if f.TPS > 0 {
				was = fmt.Sprintf("; the catalog's figure was %.0f tok/s, %s", f.TPS, f.SpeedFrom)
			}
			f.TPS = b.DecodeTPS
			f.PromptTPS = b.PromptTPS
			f.SpeedFrom = "measured on this PC " + b.At.Local().Format("2006-01-02") + " (afk local bench)" + was
			f.Measured = true
		}
	}
}

// benchHTTP has no overall timeout: a slow model takes minutes for a
// run. Each run is bounded by the bench's own context.
// A server that sends nothing for localbench.Idle is given up on.
var benchHTTP = &http.Client{Transport: &http.Transport{Proxy: nil}}

// benchRun runs a bench; tests replace it.
var benchRun = localbench.Run

// benchStdin is where a model is picked from; tests replace it.
var benchStdin io.Reader = os.Stdin

func localBenchCmd(argv []string, stdout, stderr io.Writer) int {
	f, err := parseBFlags(argv)
	if err != nil || f.help {
		if f.help {
			fmt.Fprint(stdout, localBenchUsage)
			return 0
		}
		fmt.Fprintf(stderr, "afk local bench: %v\n\n%s", err, localBenchUsage)
		return 2
	}
	fail := func(err error) int {
		if f.json {
			printHJSON(stdout, stderr, map[string]any{"verb": "bench", "done": false, "error": err.Error()})
		} else {
			fmt.Fprintf(stderr, "afk local bench: %v\n", err)
		}
		var ue usageError
		if errors.As(err, &ue) {
			return 2
		}
		return 1
	}
	opts, err := localbench.Options{Prompt: f.prompt, Gen: f.gen, Runs: f.run}.Fill()
	if err != nil {
		return fail(usageError{err})
	}
	if len(f.args) > 1 {
		return fail(usageError{errors.New("name one model")})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o, e := pullOps()
	// Ctrl+C anywhere stops the bench, keeps nothing, and exits 130.
	failOrStop := fail
	fail = func(err error) int {
		if ctx.Err() == nil {
			return failOrStop(err)
		}
		if f.json {
			printHJSON(stdout, stderr, map[string]any{"verb": "bench", "done": false, "error": "stopped; nothing was kept"})
		} else {
			fmt.Fprintln(stderr, "afk local bench: stopped; nothing was kept")
		}
		return 130
	}
	release, err := claimModelUse(e)
	if err != nil {
		return fail(err)
	}
	defer release()

	// A recipe AFK runs.
	runs := localrun.Records(e.State)
	if len(f.args) == 1 && f.engine == "" {
		for _, r := range runs {
			if r.Recipe == f.args[0] || r.Name == f.args[0] {
				return benchRecipe(ctx, e, r, opts, f, stdout, stderr, fail)
			}
		}
	}
	if len(f.args) == 0 && f.engine == "" {
		return fail(usageError{errors.New("name a model, a recipe AFK runs, or --engine to pick one")})
	}
	isRecipe := func(k string) bool {
		cat := pullCatalog(ctx)
		if cat == nil {
			return false
		}
		_, ok := cat.Recipes[k]
		return ok
	}
	model := ""
	if len(f.args) == 1 {
		model = f.args[0]
	}
	var t pullTarget
	if model != "" {
		t, err = resolvePullTarget(model, f.engine, isRecipe)
		if err != nil {
			return fail(err)
		}
		if t.Recipe != "" {
			return fail(fmt.Errorf("%s isn't running: afk local run %s starts it, then bench it", t.Recipe, t.Recipe))
		}
		if t.Engine == "ollama" && !strings.Contains(path.Base(t.Model), ":") {
			// Ollama lists an untagged name as :latest; keep it the same.
			t.Model += ":latest"
		}
	} else {
		man, ok := localengine.Lookup(f.engine)
		if !ok {
			return fail(usageError{fmt.Errorf("AFK doesn't know an engine %q (engines: %s)", f.engine, strings.Join(localengine.Names(), ", "))})
		}
		if err := modelEngineOnly(man); err != nil {
			return fail(err)
		}
		t.Engine = man.Name
	}
	man, _ := localengine.Lookup(t.Engine)
	in := detectEngine(ctx, e, man)
	if !in.Running {
		start := "afk local engine start " + man.Name
		if in.Service != nil && in.Service.Scope == "system" {
			start = "sudo systemctl start " + in.Service.Unit
		}
		if !in.Installed {
			start = "afk local engine add " + man.Name
		}
		return fail(fmt.Errorf("%s isn't running here; %s first", man.Display, start))
	}
	if t.Model == "" {
		names, err := engineModelNames(ctx, man, in)
		if err != nil {
			return fail(err)
		}
		if len(names) == 0 {
			return fail(fmt.Errorf("%s has no models yet; afk local pull <model> downloads one", man.Display))
		}
		if f.json || !o.isTTY {
			return fail(usageError{fmt.Errorf("name a model; %s has: %s", man.Display, strings.Join(names, ", "))})
		}
		t.Model, err = pickModel(ctx, stdout, benchStdin, man.Display, names)
		if err != nil {
			return fail(err)
		}
	}

	rec := benchRecord{Engine: man.Name, Model: t.Model}
	tgt := localbench.Target{Base: in.URL, Model: t.Model}
	progress := benchProgress(stderr, f.json)
	switch man.Name {
	case "ollama":
		tgt.Kind = localbench.Ollama
		ol := localstore.Ollama{Base: in.URL, Client: &http.Client{Timeout: 10 * time.Second}}
		loaded, was, perr := ollamaLoaded(ctx, ol, t.Model)
		if perr != nil {
			progress("couldn't read what Ollama has loaded, so AFK leaves " + t.Model + " loaded after")
		}
		// A loaded model keeps its context when that holds the prompt;
		// else the context AFK checked it at (what routing will use), or
		// enough for the prompt.
		need := opts.Prompt + opts.Gen + 512
		ctxN := need
		for _, c := range readChecks(e) {
			if c.Engine == "ollama" && c.Model == t.Model && c.Ctx > need {
				ctxN = c.Ctx
			}
		}
		if was && loaded.Context >= need {
			ctxN = loaded.Context
		}
		if was && pinnedForGood(loaded.ExpiresAt) {
			tgt.KeepAlive = "-1m" // loaded for good: it stays so
		}
		tgt.Ctx, rec.Ctx = ctxN, ctxN
		rec.coldOllama = !was && perr == nil
		if !was && perr == nil {
			defer func() {
				uctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = ol.Unload(uctx, t.Model)
			}()
		}
	case "llama.cpp":
		tgt.Kind = localbench.OpenAI
		r := localstore.LlamaRouter{Base: in.URL, Client: loadHTTP}
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		m, ok, err := r.Find(fctx, t.Model)
		cancel()
		if err != nil {
			return fail(err)
		}
		if !ok {
			return fail(fmt.Errorf("llama.cpp doesn't have %s; afk local pull %s downloads it", t.Model, t.Model))
		}
		if m.Status != "loaded" && m.Status != "loading" {
			// Unloaded after, also when the load fails or is stopped:
			// the router may go on loading it.
			defer func() {
				uctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = r.UnloadWait(uctx, t.Model)
			}()
			progress("loading " + t.Model + " in llama.cpp")
			lctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			t0 := time.Now()
			_, err := r.Load(lctx, t.Model)
			cancel()
			if err != nil {
				return fail(err)
			}
			rec.loadTook = time.Since(t0)
		}
	case "lmstudio":
		tgt.Kind = localbench.OpenAI
		l := localstore.LMStudio{Base: in.URL, Client: loadHTTP}
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		m, ok, err := l.Find(fctx, t.Model)
		cancel()
		if err != nil {
			return fail(err)
		}
		if !ok && (strings.Contains(t.Model, "@") || strings.Contains(t.Model, "://")) {
			return fail(usageError{fmt.Errorf("name the model by its LM Studio key, not %s; afk local bench --engine lmstudio lists them, as does lms ls", t.Model)})
		}
		if !ok {
			return fail(fmt.Errorf("LM Studio doesn't have %s; afk local pull lmstudio:%s downloads it (lms ls lists what it has)", t.Model, t.Model))
		}
		if m.Type != "" && m.Type != "llm" {
			return fail(fmt.Errorf("%s is an LM Studio %s model; AFK benches chat models", t.Model, m.Type))
		}
		need := opts.Prompt + opts.Gen + 512
		inst, small := lmStudioInstance(m, need)
		switch {
		case inst.ID != "":
			// Loaded already, with room for the prompt: timed as it is,
			// and left loaded.
			tgt.Model, rec.Ctx = inst.ID, inst.Config.Ctx
		case small.ID != "":
			return fail(fmt.Errorf("LM Studio has %s loaded at %d tokens of context, and the bench needs %d; lms unload %s frees it for AFK to load at %d, or a smaller --prompt fits", t.Model, small.Config.Ctx, need, small.ID, need))
		default:
			if m.MaxCtx > 0 && need > m.MaxCtx {
				return fail(usageError{fmt.Errorf("%s takes at most %d tokens of context, and the bench needs %d; use a smaller --prompt or --tokens", t.Model, m.MaxCtx, need)})
			}
			progress("loading " + t.Model + " in LM Studio")
			lctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			t0 := time.Now()
			id, err := l.Load(lctx, t.Model, need)
			rec.loadTook = time.Since(t0)
			cut := lctx.Err() != nil
			cancel()
			if err != nil {
				// LM Studio names the instance only when a load succeeds.
				// A load AFK cut off (Ctrl+C, the time limit) may still
				// finish: for 30 seconds, a new instance of the model is
				// taken as that load's and unloaded. After a load LM Studio
				// refused, a new one may be another program's, so AFK only
				// says it is there.
				wait := time.Duration(0)
				if cut {
					wait = 30 * time.Second
				}
				if nid := newLMStudioInstance(l, m, wait); nid != "" {
					if !cut {
						fmt.Fprintf(stderr, "afk local bench: LM Studio now has %s loaded as %s, maybe from another program; lms unload %s frees it\n", t.Model, nid, nid)
					} else {
						uctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
						if uerr := l.Unload(uctx, nid); uerr != nil {
							fmt.Fprintf(stderr, "afk local bench: the stopped load left %s loaded as %s, and AFK couldn't unload it (%v); lms unload %s frees it\n", t.Model, nid, uerr, nid)
						} else {
							fmt.Fprintf(stderr, "afk local bench: unloaded %s, which the stopped load left in LM Studio\n", nid)
						}
						cancel()
					}
				}
				return fail(err)
			}
			// Unloaded after, also when the bench fails or is stopped; one
			// that can't be unloaded is named, so it doesn't sit in memory
			// unnoticed.
			defer func() {
				uctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := l.Unload(uctx, id); err != nil {
					fmt.Fprintf(stderr, "afk local bench: AFK couldn't unload %s after the bench (%v); lms unload %s frees it\n", id, err, id)
				}
			}()
			tgt.Model, rec.Ctx = id, need
		}
	default:
		return fail(fmt.Errorf("AFK can't bench %s models yet", man.Display))
	}
	return finishBench(ctx, e, tgt, opts, rec, f, stdout, stderr, fail, progress)
}

func benchRecipe(ctx context.Context, e localengine.Env, r localrun.Record, opts localbench.Options, f bflags, stdout, stderr io.Writer, fail func(error) int) int {
	recs := []localrun.Record{r}
	localrun.Statuses(ctx, runRunner, recs)
	if recs[0].Status != "running" {
		st := recs[0].Status
		if st == "" {
			st = "not running"
		}
		return fail(fmt.Errorf("%s's container is %s; afk local run %s starts it again", r.Recipe, st, r.Recipe))
	}
	model := r.Served
	if model == "" {
		var err error
		if model, err = servedModel(ctx, r.URL()); err != nil {
			return fail(err)
		}
	}
	rec := benchRecord{Engine: "run", Model: model, Recipe: r.Recipe, Image: r.Image, Print: r.Print}
	tgt := localbench.Target{Kind: localbench.OpenAI, Base: r.URL(), Model: model}
	return finishBench(ctx, e, tgt, opts, rec, f, stdout, stderr, fail, benchProgress(stderr, f.json))
}

func finishBench(ctx context.Context, e localengine.Env, tgt localbench.Target, opts localbench.Options, rec benchRecord, f bflags, stdout, stderr io.Writer, fail func(error) int, progress localbench.Progress) int {
	res, err := benchRun(ctx, benchHTTP, tgt, opts, progress)
	if err != nil {
		return fail(err) // 130 after Ctrl+C
	}
	rec.Result, rec.At = res, time.Now().UTC()
	took := rec.loadTook
	// Ollama reports a few milliseconds of load_duration for a model it
	// already had: under minOllamaLoad the warm-up found it loaded (another
	// program loaded it after AFK looked), and nothing is kept.
	if rec.coldOllama && res.WarmupLoadMS >= minOllamaLoad {
		took = time.Duration(res.WarmupLoadMS * float64(time.Millisecond))
	}
	if took > 0 && rec.Recipe == "" {
		keepLoadTime(e, rec.Engine, rec.Model, rec.Ctx, took, "bench", stderr)
	}
	kept := true
	if err := saveBench(e, rec); err != nil {
		kept = false
		fmt.Fprintf(stderr, "afk local bench: couldn't keep the result: %v\n", err)
	}
	if f.json {
		return printHJSON(stdout, stderr, map[string]any{"schema": "afk-local-bench/1", "done": true, "kept": kept, "bench": rec})
	}
	what := rec.Model
	if rec.Recipe != "" {
		what = rec.Recipe
	}
	fmt.Fprintf(stdout, "%s: %s.\n", what, res.Text())
	if rec.Ctx > 0 {
		who := rec.Engine
		if man, ok := localengine.Lookup(rec.Engine); ok {
			who = man.Display
		}
		fmt.Fprintf(stdout, "%s ran it at %s context.\n", who, ctxLabel(rec.Ctx))
	}
	if took > 0 && rec.Recipe == "" {
		fmt.Fprintf(stdout, "Loading it took %s (not part of the speeds).\n", loadtime.Text(took.Seconds()))
	}
	for i, s := range res.Samples {
		line := fmt.Sprintf("  run %d: wrote %d tokens in %.1f s", i+1, s.GenTokens, s.GenMS/1000)
		if s.PromptMS > 0 {
			line += fmt.Sprintf(", read %d in %.1f s", s.PromptTokens, s.PromptMS/1000)
		}
		fmt.Fprintln(stdout, line)
	}
	switch {
	case kept && rec.Recipe != "":
		fmt.Fprintln(stdout, "AFK keeps this as measured on this PC: afk local pulled shows it, as do the run's row in the Local tab's Engines view and the web UI, and the recipe's row in afk local models when the recipe is for a GPU found here.")
	case kept:
		fmt.Fprintln(stdout, "AFK keeps this as measured on this PC; afk local pulled shows it.")
	}
	return 0
}

func benchProgress(stderr io.Writer, quiet bool) localbench.Progress {
	return func(s string) {
		if !quiet {
			fmt.Fprintln(stderr, "· "+s)
		}
	}
}

// ollamaLoaded says whether Ollama has the model loaded; an error means
// AFK doesn't know.
func ollamaLoaded(ctx context.Context, o localstore.Ollama, model string) (localstore.Loaded, bool, error) {
	ps, err := o.PS(ctx)
	if err != nil {
		return localstore.Loaded{}, false, err
	}
	for _, l := range ps {
		if strings.EqualFold(l.Name, model) || strings.EqualFold(l.Model, model) || strings.EqualFold(l.Name, model+":latest") {
			return l, true, nil
		}
	}
	return localstore.Loaded{}, false, nil
}

// minOllamaLoad is the least load_duration, in milliseconds, that is a
// load and not a model Ollama already had.
const minOllamaLoad = 100

// pinnedForGood says Ollama keeps a model loaded for good (keep_alive -1 shows
// as an expiry years ahead).
func pinnedForGood(expires string) bool {
	t, err := time.Parse(time.RFC3339Nano, expires)
	return err == nil && time.Until(t) > 365*24*time.Hour
}

// engineModelNames are the models a running engine has, chat ones only.
func engineModelNames(ctx context.Context, man localengine.Manifest, in localengine.Info) ([]string, error) {
	if man.Name == "llama.cpp" {
		ms, err := localstore.LlamaRouter{Base: in.URL, Client: &http.Client{Timeout: 5 * time.Second}}.Models(ctx)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, m := range ms {
			if localstore.Downloaded(m.Status) {
				out = append(out, m.ID)
			}
		}
		return out, nil
	}
	if man.Name == "lmstudio" {
		ms, err := localstore.LMStudio{Base: in.URL, Client: &http.Client{Timeout: 5 * time.Second}}.Models(ctx)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, m := range ms {
			if m.Type == "" || m.Type == "llm" {
				out = append(out, m.Key)
			}
		}
		return out, nil
	}
	return in.Models, nil
}

// newLMStudioInstance is an instance of m that wasn't loaded when AFK
// read m ("" when there is none), looking again for up to wait while a
// cut-off load may still finish.
func newLMStudioInstance(l localstore.LMStudio, m localstore.LMStudioModel, wait time.Duration) string {
	had := map[string]bool{}
	for _, i := range m.Loaded {
		had[i.ID] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait+10*time.Second)
	defer cancel()
	until := time.Now().Add(wait)
	for {
		now, ok, err := l.Find(ctx, m.Key)
		if err == nil && ok {
			for _, i := range now.Loaded {
				if !had[i.ID] {
					return i.ID
				}
			}
		}
		if time.Now().After(until) {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(lmStudioPoll):
		}
	}
}

// lmStudioPoll is how often AFK looks for a cut-off load; tests shorten it.
var lmStudioPoll = 2 * time.Second

// lmStudioInstance is a loaded instance of m with at least need tokens
// of context (the largest), else the largest one that is too small.
func lmStudioInstance(m localstore.LMStudioModel, need int) (fits, small localstore.LMStudioInstance) {
	for _, i := range m.Loaded {
		if i.Config.Ctx >= need {
			if i.Config.Ctx > fits.Config.Ctx {
				fits = i
			}
		} else if i.Config.Ctx > small.Config.Ctx || small.ID == "" {
			small = i
		}
	}
	return fits, small
}

func pickModel(ctx context.Context, stdout io.Writer, in io.Reader, engine string, names []string) (string, error) {
	fmt.Fprintf(stdout, "%s's models:\n", engine)
	for i, n := range names {
		fmt.Fprintf(stdout, "  %d  %s\n", i+1, n)
	}
	fmt.Fprint(stdout, "Bench which one (number, or enter to stop)? ")
	got := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(in).ReadString('\n')
		got <- l
	}()
	var line string
	select {
	case line = <-got:
	case <-ctx.Done():
		fmt.Fprintln(stdout)
		return "", ctx.Err()
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return "", errors.New("nothing picked")
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(names) {
		return "", usageError{fmt.Errorf("%q isn't one of 1 to %d", line, len(names))}
	}
	return names[n-1], nil
}

// servedModel asks an OpenAI server which model it serves.
func servedModel(ctx context.Context, base string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, strings.TrimRight(base, "/")+"/v1/models", nil)
	if err != nil {
		return "", err
	}
	resp, err := benchHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking %s which model it serves: %w", base, err)
	}
	defer resp.Body.Close()
	var v struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v) != nil || len(v.Data) == 0 || v.Data[0].ID == "" {
		return "", fmt.Errorf("%s didn't say which model it serves (GET /v1/models answered %s)", base, localbench.Clean(resp.Status))
	}
	id := v.Data[0].ID
	if c := localbench.Clean(id); c != id || len(id) > 256 {
		return "", fmt.Errorf("%s serves a model whose name AFK won't send back (%q)", base, c)
	}
	return id, nil
}
