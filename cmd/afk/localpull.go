package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const localPullUsage = `afk local pull, load, rm, pulled: models for the engines here

  afk local pull <model> [--engine ollama|llama.cpp|lmstudio] [--ctx N] [--no-check] [-y] [--dry-run] [--json]
                            download a model into an engine, then load it
                            once (no tokens are generated) to check how it
                            fits at --ctx tokens of context (default 64K,
                            or less where the model has less)
  afk local load <model> [--engine ollama|llama.cpp] [--ctx N] [--keep] [-y] [--json]
                            the same check, for a model already there;
                            --keep leaves it loaded afterwards
  afk local rm <model> [--engine ollama|llama.cpp] [-y] [--dry-run] [--json]
                            delete a model from an engine, or weights AFK
                            pulled for a recipe
  afk local pulled [--json] the models each engine has, the checks AFK made,
                            and the recipe weights AFK pulled

<model> is one of:
  an Ollama name, like qwen3:8b or ollama:qwen3:8b (engine ollama)
  a GGUF repo on Hugging Face, like ggml-org/Qwen3-0.6B-GGUF:Q8_0
    (engine llama.cpp; without :QUANT llama.cpp picks Q4_K_M or the first)
  an LM Studio model, like lmstudio:qwen/qwen3-8b or one with
    --engine lmstudio (downloaded with lms get; LM Studio gets no load
    check, and AFK doesn't delete its models)
  a recipe key from afk local models: its weights, at the revision the
    recipe pins, go into the Hugging Face cache, LFS files sha256-checked

For Ollama and llama.cpp the engine's server must be running (afk local
engine start <engine>); LM Studio's lms get needs no server.
A check loads the model and reads how much went to each GPU and to the
CPU, then unloads it: a model that spills to the CPU runs, but slowly.
For llama.cpp, AFK keeps a preset per model with the context it checked,
and restarts the server it started so the preset counts.
local.installs = off (or AFK_LOCAL_INSTALLS=off) turns pulls off.
`

// TargetCtx is the context AFK checks a model at by default: agent CLIs
// send long prompts.
const pullTargetCtx = 65536

type pflags struct {
	engine         string
	ctx            int
	noCheck, keep  bool
	yes, dry, json bool
	help           bool
	args           []string
}

func parsePFlags(argv []string) (pflags, error) {
	var f pflags
	val := func(i *int, name string) (string, error) {
		if *i+1 >= len(argv) {
			return "", fmt.Errorf("%s needs a value", name)
		}
		*i++
		return argv[*i], nil
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, v, hasV := strings.Cut(a, "=")
		switch {
		case a == "--json":
			f.json = true
		case a == "-y" || a == "--yes":
			f.yes = true
		case a == "--dry-run":
			f.dry = true
		case a == "--no-check":
			f.noCheck = true
		case a == "--keep":
			f.keep = true
		case a == "-h" || a == "--help":
			f.help = true
		case name == "--engine":
			if !hasV {
				var err error
				if v, err = val(&i, name); err != nil {
					return f, err
				}
			}
			f.engine = v
		case name == "--ctx":
			if !hasV {
				var err error
				if v, err = val(&i, name); err != nil {
					return f, err
				}
			}
			n, err := parseCtx(v)
			if err != nil {
				return f, err
			}
			f.ctx = n
		case strings.HasPrefix(a, "-") && a != "-":
			return f, fmt.Errorf("unknown option %q", a)
		default:
			f.args = append(f.args, a)
		}
	}
	return f, nil
}

// parseCtx reads 65536, 64K or 64k.
func parseCtx(s string) (int, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	mul := 1
	if strings.HasSuffix(t, "k") {
		t, mul = strings.TrimSuffix(t, "k"), 1024
	}
	n, err := strconv.Atoi(t)
	if err != nil || n <= 0 || n > (16<<20)/mul {
		return 0, fmt.Errorf("--ctx %q isn't a context size (like 65536 or 64K)", s)
	}
	return n * mul, nil
}

// lmsNameRE and lmsURLRE are the names AFK hands to lms get: a model
// (owner/name, or a search word), with @quant, or a Hugging Face link.
var (
	lmsNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*(/[A-Za-z0-9_.-]+)?(@[A-Za-z0-9_.-]+)?$`)
	lmsURLRE  = regexp.MustCompile(`^https://huggingface\.co/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[A-Za-z0-9_./-]*)?$`)
)

// pullTarget is what a <model> argument names.
type pullTarget struct {
	Engine string // ollama, llama.cpp, or "" for recipe weights
	Model  string // the engine's name for it
	Recipe string // a catalog recipe key
}

// resolvePullTarget reads a <model> argument; recipe keys are checked
// against the catalog only when nothing else fits.
// modelEngines are the engines whose models AFK pulls, loads and times.
var modelEngines = []string{"ollama", "llama.cpp", "lmstudio"}

// modelEngineOnly refuses an engine AFK only finds and routes to, so a
// command never runs against another engine in its place.
func modelEngineOnly(man localengine.Manifest) error {
	if slices.Contains(modelEngines, man.Name) {
		return nil
	}
	return usageError{fmt.Errorf("AFK doesn't pull, load or time models in %s: it downloads and picks its own (%s). --engine takes %s", man.Display, man.Docs, strings.Join(modelEngines, ", "))}
}

func resolvePullTarget(arg, engine string, isRecipe func(string) bool) (pullTarget, error) {
	if engine != "" {
		man, ok := localengine.Lookup(engine)
		if !ok {
			return pullTarget{}, usageError{fmt.Errorf("AFK doesn't know an engine %q (engines: %s)", engine, strings.Join(localengine.Names(), ", "))}
		}
		engine = man.Name
		if err := modelEngineOnly(man); err != nil {
			return pullTarget{}, err
		}
	}
	if m, ok := strings.CutPrefix(arg, "lmstudio:"); ok {
		if engine != "" && engine != "lmstudio" {
			return pullTarget{}, usageError{fmt.Errorf("%s is an LM Studio name, but --engine is %s", arg, engine)}
		}
		arg, engine = m, "lmstudio"
	}
	if m, ok := strings.CutPrefix(arg, "ollama:"); ok {
		if engine != "" && engine != "ollama" {
			return pullTarget{}, usageError{fmt.Errorf("%s is an Ollama name, but --engine is %s", arg, engine)}
		}
		arg, engine = m, "ollama"
	}
	switch {
	case engine == "ollama":
		return pullTarget{Engine: "ollama", Model: arg}, nil
	case engine == "llama.cpp":
		return pullTarget{Engine: "llama.cpp", Model: arg}, nil
	case engine == "lmstudio":
		if !lmsNameRE.MatchString(arg) && !lmsURLRE.MatchString(arg) {
			return pullTarget{}, usageError{fmt.Errorf("%q isn't an LM Studio model name (like qwen/qwen3-8b, qwen3-8b@q4_k_m or a https://huggingface.co/ link)", arg)}
		}
		return pullTarget{Engine: "lmstudio", Model: arg}, nil
	case isRecipe != nil && isRecipe(arg):
		return pullTarget{Recipe: arg}, nil
	case strings.Count(strings.SplitN(arg, ":", 2)[0], "/") == 1:
		return pullTarget{Engine: "llama.cpp", Model: arg}, nil
	case arg != "" && !strings.Contains(arg, "/"):
		return pullTarget{Engine: "ollama", Model: arg}, nil
	}
	return pullTarget{}, usageError{fmt.Errorf("can't tell what %q is: name an Ollama model (qwen3:8b), a GGUF repo (owner/repo:QUANT) or a recipe key from afk local models", arg)}
}

// pullOps is how the pull commands reach the machine; tests replace it.
var pullOps = func() (hops, localengine.Env) { return engineOps() }

// detectEngine looks at one engine now; tests replace it.
var detectEngine = func(ctx context.Context, e localengine.Env, man localengine.Manifest) localengine.Info {
	return applyRecords(e, []localengine.Info{localengine.DetectOne(ctx, e, man, nil)})[0]
}

// pullCatalog is the catalog recipe keys are looked up in; tests replace it.
var pullCatalog = func(ctx context.Context) *localmodels.Catalog {
	c, _, _ := loadCatalog(ctx, false)
	return c
}

// pullHTTP is the client for downloads: no overall timeout, as weights
// take as long as they take, but a server that doesn't start answering
// within a minute is given up on (a download that stalls midway stops
// after localstore.IdleTimeout).
var pullHTTP = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: time.Minute,
	TLSHandshakeTimeout:   30 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}}

// loadHTTP is for loads: Ollama answers a load only once the model is
// in memory, which takes minutes for a big one. checkLoad bounds it.
var loadHTTP = &http.Client{}

// lmsGet downloads a model with LM Studio's lms get, its progress to out;
// tests replace it.
// With auto, lms takes its own first choices (--yes); without, it asks
// in this terminal.
var lmsGet = func(ctx context.Context, lms, model string, auto bool, out io.Writer) error {
	args := []string{"get"}
	if auto {
		args = append(args, "--yes")
	}
	cmd := exec.CommandContext(ctx, lms, append(args, "--", model)...)
	tail := &tailBuf{}
	// One writer for both, so os/exec serializes the writes.
	w := io.MultiWriter(out, tail)
	cmd.Stdout, cmd.Stderr = w, w
	if !auto {
		cmd.Stdin = os.Stdin
	}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if out != io.Discard {
			// lms printed its own message just above; not again.
			return fmt.Errorf("lms get %s failed (%v); LM Studio's message is above", model, err)
		}
		return fmt.Errorf("lms get %s failed (%v): %s", model, err, tail.last())
	}
	return nil
}

// ansiRE matches terminal escape sequences (colours, cursor moves, OSC
// titles), which lms writes even to a pipe.
var ansiRE = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// tailBuf keeps the last 2 KB written to it.
type tailBuf struct{ b []byte }

func (t *tailBuf) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 2048 {
		t.b = t.b[len(t.b)-2048:]
	}
	return len(p), nil
}

// last is the last line written, printable.
func (t *tailBuf) last() string {
	s := strings.TrimSpace(ansiRE.ReplaceAllString(strings.ToValidUTF8(string(t.b), "?"), ""))
	if i := strings.LastIndexAny(s, "\r\n"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	if s == "" {
		return "it printed nothing"
	}
	return s
}

// modelStore is the Hugging Face cache AFK pulls recipe weights into.
var modelStore = func(e localengine.Env) localstore.Store {
	home, _ := os.UserHomeDir()
	return localstore.Store{Dir: localstore.HubDir(home, os.Getenv), Index: filepath.Join(e.State, "pulled.json")}
}

// Check is one load AFK made, kept as "measured on this PC".
type modelCheck struct {
	Engine string `json:"engine"`
	Model  string `json:"model"`
	Ctx    int    `json:"ctx"`
	Asked  int    `json:"asked_ctx"`
	GPU    int64  `json:"gpu_bytes"`
	CPU    int64  `json:"cpu_bytes"`
	// Host is what llama.cpp keeps in system memory beside the GPU
	// (always the token embeddings and a buffer; with a full GPU, maybe
	// layers too). CPU is a load with no GPU at all.
	Host int64 `json:"host_bytes,omitempty"`
	// Full says a GPU had under 1 GiB left after the load: some layers
	// may have stayed in system memory.
	Full    bool     `json:"gpu_full,omitempty"`
	Devices []string `json:"devices,omitempty"`
	// LoadSeconds is how long the load took, from asking to loaded.
	LoadSeconds float64   `json:"load_seconds,omitempty"`
	At          time.Time `json:"at"`
	Error       string    `json:"error,omitempty"`
}

func checksFile(e localengine.Env) string { return filepath.Join(e.State, "model-checks.json") }

func readChecks(e localengine.Env) []modelCheck {
	b, err := os.ReadFile(checksFile(e))
	if err != nil {
		return nil
	}
	var cs []modelCheck
	_ = json.Unmarshal(b, &cs)
	return cs
}

func saveCheck(e localengine.Env, c modelCheck) {
	cs := readChecks(e)
	kept := cs[:0]
	for _, x := range cs {
		if x.Engine != c.Engine || x.Model != c.Model {
			kept = append(kept, x)
		}
	}
	if c.Model != "" {
		kept = append(kept, c)
	}
	b, _ := json.MarshalIndent(kept, "", "  ")
	_ = os.MkdirAll(e.State, 0o700)
	_ = statefile.WriteJSON(checksFile(e), b)
}

func gib(n int64) string {
	if n < 1<<30 {
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 0, 64) + " MiB"
	}
	return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB"
}

func (c modelCheck) text() string {
	if c.Error != "" {
		return "didn't load: " + c.Error
	}
	ctx := ctxLabel(c.Ctx) + " context"
	if c.Ctx <= 0 {
		// The engine didn't say what context it loaded at.
		ctx = "an unreported context"
	}
	note := ""
	if c.Asked > 0 && c.Ctx > 0 && c.Ctx < c.Asked {
		note = " (the most it takes; " + ctxLabel(c.Asked) + " was asked)"
	}
	host := ""
	if c.Host > 0 {
		host = fmt.Sprintf(", plus %s in system memory", gib(c.Host))
	}
	switch {
	case c.GPU > 0 && c.CPU == 0 && c.Full:
		return fmt.Sprintf("fills the GPU at %s: %s on it%s; with under 1 GiB left, some layers may run on the CPU%s", ctx, gib(c.GPU), host, note)
	case c.GPU > 0 && c.CPU == 0:
		return fmt.Sprintf("fits on the GPU at %s: %s%s%s", ctx, gib(c.GPU), host, note)
	case c.GPU > 0:
		return fmt.Sprintf("spills to the CPU at %s: %s on the GPU, %s on the CPU, so it runs slowly%s", ctx, gib(c.GPU), gib(c.CPU), note)
	case c.CPU > 0:
		return fmt.Sprintf("runs on the CPU only at %s: %s, so it runs slowly%s", ctx, gib(c.CPU), note)
	}
	return "loaded at " + ctx + note
}

func localPullCmd(verb string, argv []string, stdout, stderr io.Writer) int {
	f, err := parsePFlags(argv)
	if err != nil || f.help {
		if f.help {
			fmt.Fprint(stdout, localPullUsage)
			return 0
		}
		fmt.Fprintf(stderr, "afk local %s: %v\n\n%s", verb, err, localPullUsage)
		return 2
	}
	ctx := context.Background()
	o, e := pullOps()
	fail := func(err error) int {
		if f.json {
			printHJSON(stdout, stderr, map[string]any{"verb": verb, "done": false, "error": err.Error()})
		} else {
			fmt.Fprintf(stderr, "afk local %s: %v\n", verb, err)
		}
		var ue usageError
		if errors.As(err, &ue) {
			return 2
		}
		return 1
	}
	// ask asks once; -y answers yes. --json never does, and with nobody
	// to ask the answer is a usage error, as for afk local engine.
	ask := func(q, what string) (bool, error) {
		if f.yes {
			return true, nil
		}
		if f.json || !o.isTTY {
			return false, usageError{fmt.Errorf("%s needs a yes: run it in a terminal, or add -y", what)}
		}
		return o.confirm(q), nil
	}
	if verb == "pulled" {
		if len(f.args) > 0 {
			return fail(usageError{errors.New("pulled takes no model")})
		}
		return printPulled(ctx, e, f.json, stdout, stderr)
	}
	if len(f.args) != 1 {
		return fail(usageError{errors.New("name one model")})
	}
	var cat *localmodels.Catalog
	isRecipe := func(k string) bool {
		if cat == nil {
			cat = pullCatalog(ctx)
		}
		if cat != nil {
			if _, ok := cat.Recipes[k]; ok {
				return true
			}
		}
		// A recipe AFK pulled weights for is still one to rm after the
		// catalog drops it.
		if verb == "rm" {
			if es, err := modelStore(e).List(); err == nil {
				for _, x := range es {
					if slices.Contains(x.For, k) {
						return true
					}
				}
			}
		}
		return false
	}
	t, err := resolvePullTarget(f.args[0], f.engine, isRecipe)
	if err != nil {
		if f.engine == "" && cat == nil && pullCatalog(ctx) == nil {
			// It may be a recipe key: there's no catalog here to say.
			err = usageError{fmt.Errorf("%v; AFK has no catalog of recipes here, so recipe keys aren't known: afk local sources on registry turns the Local AI registry's on, and afk local catalog update downloads it", err)}
		}
		return fail(err)
	}
	if verb == "pull" || verb == "rm" {
		if ok, why := installsAllowed(); !ok {
			return fail(errors.New(why))
		}
	}
	if t.Recipe != "" {
		switch verb {
		case "pull":
			return pullRecipe(ctx, e, cat, t.Recipe, f, stdout, stderr, fail, ask)
		case "rm":
			return removeRecipe(e, t.Recipe, f, stdout, stderr, fail, ask)
		}
		return fail(usageError{fmt.Errorf("%s is a recipe: AFK loads its weights with the recipe's own engine, which a later AFK runs", t.Recipe)})
	}
	man, _ := localengine.Lookup(t.Engine)
	in := detectEngine(ctx, e, man)
	if t.Engine == "lmstudio" {
		// LM Studio downloads through lms get, which starts its daemon
		// itself. AFK can't read how LM Studio places a model, so it
		// makes no load check there, and leaves deleting to LM Studio.
		switch {
		case verb == "load":
			return fail(errors.New("AFK checks loads in Ollama and llama.cpp; for LM Studio, lms load --estimate-only " + t.Model + " shows its own estimate"))
		case verb == "rm":
			return fail(fmt.Errorf("AFK doesn't delete LM Studio's models; delete %s in LM Studio's My Models, or its folder in %s", t.Model, in.Store))
		case !in.Installed:
			return fail(errors.New("LM Studio isn't installed here; afk local engine add lmstudio first"))
		}
		f.noCheck = true
		in.Running = true // lms get needs no server
	}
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
	want := f.ctx
	if want == 0 {
		want = pullTargetCtx
	}
	switch verb {
	case "pull":
		q := fmt.Sprintf("Download %s into %s at %s", t.Model, man.Display, in.URL)
		if t.Engine == "lmstudio" {
			q = fmt.Sprintf("Download %s with LM Studio (lms get %s", t.Model, t.Model)
			if in.Store != "" {
				q += ", into " + in.Store
			}
			if f.yes || f.json {
				q += "; with -y LM Studio takes its first pick when several match, and a Hub name can also be a preset or plugin"
			} else {
				q += "; LM Studio then shows what it found and asks too"
			}
			q += ")"
		}
		if (t.Engine == "ollama") && in.Store != "" {
			q += " (it keeps models in " + in.Store + ")"
		}
		if !f.noCheck {
			q += ", then load it once at " + ctxLabel(want) + " context to check it"
			if t.Engine == "llama.cpp" {
				q += " (AFK may restart the llama.cpp server it started, so it reads the model's preset; that unloads its other models)"
			}
		}
		if f.dry {
			if f.json {
				return printHJSON(stdout, stderr, map[string]any{"verb": verb, "dry_run": true, "engine": man.Name, "model": t.Model, "plan": q})
			}
			fmt.Fprintln(stdout, "afk local pull would: "+q+".")
			return 0
		}
		if ok, err := ask(q+"?", "downloading a model"); err != nil {
			return fail(err)
		} else if !ok {
			fmt.Fprintln(stdout, "Nothing downloaded.")
			return 1
		}
		if err := pullInto(ctx, t, in, stderr, f.json, f.yes || f.json || !o.isTTY); err != nil {
			return fail(err)
		}
		if !f.json {
			fmt.Fprintf(stdout, "Downloaded %s into %s.\n", t.Model, man.Display)
		}
		if f.noCheck {
			if f.json {
				return printHJSON(stdout, stderr, map[string]any{"verb": verb, "done": true, "engine": man.Name, "model": t.Model})
			}
			return 0
		}
		fallthrough
	case "load":
		restart := func() (bool, error) {
			if verb == "pull" {
				return true, nil // asked with the pull
			}
			return ask("To check "+t.Model+" at "+ctxLabel(want)+" context, AFK restarts the llama.cpp server it started so it reads the model's preset; that unloads its other models. Restart it?", "restarting llama.cpp")
		}
		release, err := claimModelUse(e)
		if err != nil {
			return fail(err)
		}
		c, err := checkLoad(ctx, e, man, in, t.Model, want, f.keep, restart, ask, stderr)
		release()
		if c.Error != "" || err == nil {
			saveCheck(e, c)
		}
		// The check right after a pull reads the file the download just
		// put in the page cache: faster than a load will be later, so it
		// isn't kept as the model's load time.
		if err == nil && c.LoadSeconds > 0 && verb == "load" {
			keepLoadTime(e, man.Name, t.Model, c.Ctx, time.Duration(c.LoadSeconds*float64(time.Second)), "load", stderr)
		}
		if f.json {
			out := map[string]any{"verb": verb, "done": err == nil, "engine": man.Name, "model": t.Model, "check": c}
			if err != nil {
				out["error"] = err.Error()
				printHJSON(stdout, stderr, out)
				var ue usageError
				if errors.As(err, &ue) {
					return 2
				}
				return 1
			}
			return printHJSON(stdout, stderr, out)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "%s %s.\n", t.Model, c.text())
		if c.LoadSeconds > 0 && verb == "load" {
			fmt.Fprintf(stdout, "Loading it took %s; routing counts that against a quick task when the model isn't loaded.\n", loadtime.Text(c.LoadSeconds))
		}
		return 0
	case "rm":
		q := fmt.Sprintf("Delete %s from %s", t.Model, man.Display)
		if f.dry {
			if f.json {
				return printHJSON(stdout, stderr, map[string]any{"verb": verb, "dry_run": true, "engine": man.Name, "model": t.Model, "plan": q})
			}
			fmt.Fprintln(stdout, "afk local rm would: "+q+".")
			return 0
		}
		if ok, err := ask(q+"?", "deleting a model"); err != nil {
			return fail(err)
		} else if !ok {
			fmt.Fprintln(stdout, "Nothing deleted.")
			return 1
		}
		// An engine that answers but then hangs mustn't hold rm: each
		// step (unload, delete) is quick when the engine is well.
		dctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := deleteFrom(dctx, e, t, in)
		cancel()
		if err != nil {
			return fail(err)
		}
		dropCheck(e, t.Engine, t.Model)
		dropBench(e, t.Engine, t.Model)
		forgetLoadTimes(e, t.Engine, t.Model)
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"verb": verb, "done": true, "engine": man.Name, "model": t.Model})
		}
		fmt.Fprintf(stdout, "Deleted %s from %s.\n", t.Model, man.Display)
		return 0
	}
	return fail(usageError{fmt.Errorf("unknown command %q", verb)})
}

func dropCheck(e localengine.Env, engine, model string) {
	cs := readChecks(e)
	kept := cs[:0]
	for _, c := range cs {
		if c.Model != "" && !(c.Engine == engine && c.Model == model) {
			kept = append(kept, c)
		}
	}
	b, _ := json.MarshalIndent(kept, "", "  ")
	_ = statefile.WriteJSON(checksFile(e), b)
}

// progressPrinter shows a download's progress: one line redrawn in a
// terminal, a line every few seconds otherwise, nothing for --json.
func progressPrinter(w io.Writer, quiet bool) localstore.Progress {
	if quiet {
		return nil
	}
	tty := false
	if f, ok := w.(*os.File); ok {
		if st, err := f.Stat(); err == nil {
			tty = st.Mode()&os.ModeCharDevice != 0
		}
	}
	var last time.Time
	return func(file string, done, total int64) {
		if !tty && time.Since(last) < 5*time.Second && done != total {
			return
		}
		last = time.Now()
		pct := ""
		if total > 0 {
			pct = fmt.Sprintf(" %3d%%", done*100/total)
		}
		line := fmt.Sprintf("  %s %s of %s%s", file, gib(done), gib(total), pct)
		if tty {
			fmt.Fprintf(w, "\r\033[K%s", line)
			if total > 0 && done >= total {
				fmt.Fprintln(w)
			}
			return
		}
		fmt.Fprintln(w, line)
	}
}

func pullInto(ctx context.Context, t pullTarget, in localengine.Info, stderr io.Writer, quiet, auto bool) error {
	p := progressPrinter(stderr, quiet)
	switch t.Engine {
	case "ollama":
		return localstore.Ollama{Base: in.URL, Client: pullHTTP}.Pull(ctx, t.Model, p)
	case "llama.cpp":
		r := localstore.LlamaRouter{Base: in.URL, Client: pullHTTP}
		if m, ok, err := r.Find(ctx, t.Model); err == nil && ok && localstore.Downloaded(m.Status) {
			return nil // already in the cache
		}
		return r.Pull(ctx, t.Model, p)
	case "lmstudio":
		lms := in.Launch
		if lms == "" {
			lms = in.Path
		}
		out := stderr
		if quiet {
			out = io.Discard
		}
		return lmsGet(ctx, lms, t.Model, auto, out)
	}
	return fmt.Errorf("AFK can't pull into %s", t.Engine)
}

// checkLoad loads model once at want tokens of context and reads where
// it went. A model that was loaded before stays loaded afterwards, as
// does one with keep; any other is unloaded. restart is asked before
// AFK restarts llama.cpp to read a changed preset.
func checkLoad(ctx context.Context, e localengine.Env, man localengine.Manifest, in localengine.Info, model string, want int, keep bool, restart func() (bool, error), ask func(q, what string) (bool, error), stderr io.Writer) (c modelCheck, err error) {
	c = modelCheck{Engine: man.Name, Model: model, Asked: want, At: time.Now().UTC()}
	// Only a load that ran and failed is a check worth keeping (it says
	// the model didn't load here). A failure before the load (the server
	// can't be restarted, a preset can't be written) leaves c.Error
	// empty, so the last good check stays.
	lctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	switch man.Name {
	case "ollama":
		o := localstore.Ollama{Base: in.URL, Client: loadHTTP}
		was := false
		if ps, err := o.PS(lctx); err == nil {
			for _, l := range ps {
				if l.Name == model || l.Model == model || l.Name == model+":latest" {
					was = true
				}
			}
		}
		if was {
			// Unload it first, so the check reads a fresh load at want.
			_ = o.Unload(lctx, model)
		}
		keepAlive := "5m"
		if was && !keep {
			keepAlive = "" // loaded again, for Ollama's own default time
		}
		t0 := time.Now()
		l, err := o.Load(lctx, model, want, keepAlive)
		took := time.Since(t0)
		if err != nil {
			if strings.Contains(err.Error(), "not found") {
				return c, notThere{err}
			}
			if lctx.Err() == nil {
				c.Error = err.Error() // a cancelled check says nothing
			}
			return c, err
		}
		c.Ctx, c.GPU, c.CPU = l.Context, l.SizeVRAM, l.Size-l.SizeVRAM
		c.LoadSeconds = loadSecs(took)
		if c.CPU < 0 {
			c.CPU = 0
		}
		switch {
		case !keep && !was:
			_ = o.Unload(lctx, model)
		default:
			// A request that sends no context (Claude Code's through
			// Ollama's Anthropic API) runs at Ollama's default and makes
			// Ollama load a model held at another context again. A model
			// that stays loaded is loaded at that default, so a routed
			// run finds it ready.
			ka := ""
			if keep {
				ka = "-1m" // until unloaded or Ollama stops
			}
			if _, err := o.Load(lctx, model, 0, ka); err != nil {
				fmt.Fprintf(stderr, "afk local load: %s stays loaded at %d context, and couldn't be loaded at Ollama's default context for routed runs (%v)\n", model, c.Ctx, err)
			}
		}
	case "llama.cpp":
		r := localstore.LlamaRouter{Base: in.URL, Client: loadHTTP}
		m, ok, err := r.Find(lctx, model)
		if err != nil {
			return c, err
		}
		if !ok {
			return c, notThere{fmt.Errorf("llama.cpp doesn't have %s; afk local pull %s downloads it", model, model)}
		}
		ctxN := want
		if m.TrainCtx > 0 && m.TrainCtx < ctxN {
			ctxN = m.TrainCtx
		}
		was := m.Status == "loaded" || m.Status == "loading"
		// The file alone isn't proof: a router started before AFK last
		// wrote it still runs the old context. Newer routers show the
		// preset they hold (AFK's file with the router's own flags over
		// it) and read the file again on request: that's the proof. A
		// server AFK runs is otherwise restarted; for one started by
		// hand the load's own context is the proof (after the load).
		old, unread := localengine.PresetPendingFrom(e, model)
		have, _ := localengine.Presets(e)
		hand := canReload(e, in) != nil
		held := m.HasPreset // the router shows what it holds
		// heldErr says the router holds another context than ctxN even
		// after reading its presets again, and how to check it anyway.
		heldErr := func(n int) error {
			got := "no ctx-size"
			if n > 0 {
				got = fmt.Sprintf("ctx-size %d", n)
			}
			fix := fmt.Sprintf("restart it with --models-preset %s and no -c of its own", localengine.PresetFile(e))
			if n > 0 && (m.TrainCtx == 0 || n <= m.TrainCtx) {
				fix += fmt.Sprintf(", or check it at the context it runs: afk local load %s --ctx %d", model, n)
			}
			return fmt.Errorf("llama.cpp holds %s for %s even after reading its presets again, not the %d AFK asks (its own -c wins over the preset, or it can't read the file), so nothing was checked; %s", got, model, ctxN, fix)
		}
		// restore loads the model again if the user had it loaded and a
		// reload unloaded it, before giving up.
		restore := func() {
			if !was {
				return
			}
			if m2, ok2, err2 := r.Find(lctx, model); err2 == nil && ok2 && m2.Status != "loaded" && m2.Status != "loading" {
				_, _ = r.Load(lctx, model)
			}
		}
		// reload has the router read its presets again. That unloads
		// every loaded model whose preset changed, so when that is
		// another model than this one, the user says yes first. done is
		// whether the router read them; err is a no (or no way to ask),
		// which ends the check.
		reload := func() (done bool, err error) {
			q := ""
			ps, perr := localengine.Presets(e)
			ms, merr := r.Models(lctx)
			if perr != nil || merr != nil || !localengine.PendingKnown(e) {
				// AFK can't tell which models would unload: ask anyway.
				q = "For llama.cpp to read " + model + "'s preset, it reads all of AFK's presets again, which may unload other loaded models. Go on?"
			} else {
				var others []string
				for _, o := range ms {
					// Running models (llama.cpp counts sleeping ones too)
					// whose section AFK changed or removed since the
					// router read it.
					running := o.Status == "loaded" || o.Status == "loading" || o.Status == "sleeping"
					if o.ID == model || !running || !localengine.PresetPending(e, o.ID) {
						continue
					}
					changed := true
					for _, p := range ps {
						if p.ID == o.ID && o.HasPreset && p.Ctx == o.PresetCtx {
							changed = false
						}
					}
					if changed {
						others = append(others, o.ID)
					}
				}
				if len(others) > 0 {
					q = "For llama.cpp to read " + model + "'s preset, it reads all of AFK's presets again, which unloads " + strings.Join(others, ", ") + " (their presets changed too). Go on?"
				}
			}
			if q != "" {
				ok, err := ask(q, "reading llama.cpp's presets again")
				if err != nil {
					return false, err
				}
				if !ok {
					return false, errors.New("nothing checked: llama.cpp didn't read its presets again")
				}
			}
			return r.ReloadPresets(lctx) == nil, nil
		}
		// A router that shows another context than AFK's file holds for
		// the model gets the file read again, mark or not: its own -c
		// can win over the preset at any time.
		if held && presetHas(have, model, ctxN) && (unread || m.PresetCtx != ctxN) {
			if m.PresetCtx != ctxN {
				done, err := reload()
				if err != nil {
					return c, err
				}
				// A reload unloads the model if its preset changed; was
				// keeps whether it was loaded, so it's loaded again after.
				if m2, ok2, err2 := r.Find(lctx, model); done && err2 == nil && ok2 {
					m = m2
				}
			}
			if m.HasPreset && m.PresetCtx == ctxN {
				localengine.PresetApplied(e, model)
				unread = false
			} else if hand {
				restore()
				return c, heldErr(m.PresetCtx)
			} else {
				// AFK's own server still runs another context: restart
				// it below, as for a preset it hasn't read.
				unread = true
			}
		}
		pending := canReload(e, in) == nil && unread
		reread := false
		if hand && (!presetHas(have, model, ctxN) || m.Source != "preset") {
			// Write the preset anyway, so the file the advice names has
			// the model in it; a newer router reads it again on request.
			if !localengine.ValidPresetID(model) {
				// Not a model AFK can write a preset for (a models-dir
				// entry, say): only a restart with the file would do.
				return c, canReload(e, in)
			}
			if _, err := localengine.SetPreset(e, model, ctxN); err != nil {
				return c, err
			}
			done, err := reload()
			if err != nil {
				return c, err
			}
			if m2, ok2, err2 := r.Find(lctx, model); done && err2 == nil && ok2 {
				m = m2
			}
			held = m.HasPreset
			switch {
			case held && m.PresetCtx == ctxN:
				// The router holds AFK's context for it. A model it
				// first found in the cache keeps source "cache" after a
				// reload, though the preset it holds is AFK's.
				localengine.PresetApplied(e, model)
				unread, reread = false, true
			case m.Source == "preset" && held:
				restore()
				return c, heldErr(m.PresetCtx)
			case m.Source == "preset":
				// An older build with the model in its preset: the load's
				// context says whether it reads the new one (below).
				old, unread = localengine.PresetPendingFrom(e, model)
				reread = true
			default:
				restore()
				return c, canReload(e, in)
			}
		}
		if !reread && (!presetHas(have, model, ctxN) || m.Source != "preset" || pending) {
			if ok, err := restart(); err != nil {
				return c, err
			} else if !ok {
				return c, errors.New("nothing checked: llama.cpp wasn't restarted")
			}
			if _, err := localengine.SetPreset(e, model, ctxN); err != nil {
				return c, err
			}
			if err := reloadRouter(lctx, e, man, in, stderr); err != nil {
				return c, err
			}
			unread = false // AFK restarted it with the file as it is now
			m, ok, err = r.Find(lctx, model)
			if err != nil {
				restore()
				return c, err
			}
			if !ok || m.Source != "preset" {
				restore()
				return c, fmt.Errorf("llama.cpp didn't take AFK's preset for %s after a restart (its build may predate --models-preset); afk local engine update llama.cpp may help", model)
			}
			// The restart unloaded it; the check's load below brings it
			// back, and was keeps it loaded after if it was before.
		} else if m.Status == "loaded" || m.Status == "loading" {
			if err := r.UnloadWait(lctx, model); err != nil {
				return c, err
			}
		}
		t0 := time.Now()
		info, err := r.Load(lctx, model)
		if err != nil {
			if lctx.Err() == nil {
				c.Error = err.Error()
			}
			return c, err
		}
		c.LoadSeconds = loadSecs(time.Since(t0))
		if unread && !held {
			// A router started by hand that doesn't show its preset: the
			// context it loaded at is the only word. Near the preset's
			// (llama.cpp rounds down to a multiple of 256) means it read
			// it. No context said shows nothing: the check is kept, with
			// no context in it, and the mark stays.
			switch {
			case info.Ctx <= 0:
			case info.Ctx <= ctxN && ctxN-info.Ctx < 256 && (info.Ctx != old || old == ctxN):
				localengine.PresetApplied(e, model)
			default:
				if !keep && !was {
					_ = r.UnloadWait(lctx, model)
				}
				return c, fmt.Errorf("llama.cpp loaded %s at %d context, not the %d in AFK's preset (it hasn't read the preset since AFK changed it, or its own -c wins), so nothing was saved; restart it with --models-preset %s and no -c of its own, or check it at the context it runs: afk local load %s --ctx %d", model, info.Ctx, ctxN, localengine.PresetFile(e), model, info.Ctx)
			}
		}
		c.Ctx = info.Ctx
		c.GPU, c.CPU, c.Host, c.Full, c.Devices = splitLlamaMemory(info.Devices)
		if !keep && !was {
			_ = r.UnloadWait(lctx, model)
		}
	default:
		return c, fmt.Errorf("AFK can't load models into %s", man.Display)
	}
	return c, nil
}

// splitLlamaMemory sums where a llama.cpp load went: gpu on the GPUs,
// host in system memory. llama.cpp always keeps the token embeddings
// and a buffer in system memory, even with every layer on the GPU, and
// its event doesn't say how many layers it offloaded, so AFK doesn't
// call system memory a spill. full says a GPU had less than 1 GiB left
// after the load, which is where layers would start to stay behind.
func splitLlamaMemory(devs []localstore.Device) (gpu, cpu, host int64, full bool, names []string) {
	var onHost int64
	for _, d := range devs {
		used := d.Model + d.Context + d.Compute
		if d.Kind == "host" {
			onHost += used
			continue
		}
		gpu += used
		if used > 0 && d.Total > 0 && d.Free < 1<<30 {
			full = true
		}
		names = append(names, fmt.Sprintf("%s %s", d.Name, gib(used)))
	}
	if gpu == 0 {
		return 0, onHost, 0, false, names
	}
	return gpu, 0, onHost, full, names
}

// notThere is a load of a model the engine doesn't have: no check to
// keep.
type notThere struct{ error }

func (n notThere) Unwrap() error { return n.error }

func presetHas(ps []localengine.Preset, id string, ctx int) bool {
	for _, p := range ps {
		if p.ID == id {
			return p.Ctx == ctx
		}
	}
	return false
}

// canReload says whether AFK may restart this llama.cpp server: only
// one it started, as a process or as its user service.
func canReload(e localengine.Env, in localengine.Info) error {
	if in.Proc == nil && !(in.Service != nil && in.Service.ByAFK) {
		return fmt.Errorf("llama.cpp at %s wasn't started by AFK, so AFK can't have it read its presets (%s); start it with afk local engine start llama.cpp, or add --models-preset %s to how you start it", in.URL, localengine.PresetFile(e), localengine.PresetFile(e))
	}
	return nil
}

// reloadRouter restarts the llama.cpp server AFK started, so it reads
// AFK's presets. AFK's user service is written again first, so its
// command line has the preset file too.
func reloadRouter(ctx context.Context, e localengine.Env, man localengine.Manifest, in localengine.Info, stderr io.Writer) error {
	if err := canReload(e, in); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "  restarting llama.cpp so it reads AFK's presets")
	if in.Service != nil && in.Service.ByAFK {
		marks := localengine.SnapPresets(e)
		plan, err := localengine.PlanService(e, man, in, true)
		if err != nil {
			return err
		}
		if err := localengine.ApplyService(ctx, e, plan); err != nil {
			return err
		}
		// On Linux the plan ends in systemctl restart, so a running
		// server comes back with the preset file as it is now.
		if err := waitRouter(ctx, in.URL); err != nil {
			return err
		}
		marks.Read(e)
		return nil
	}
	if _, err := localengine.Stop(ctx, e, man, in); err != nil {
		return err
	}
	fresh := detectEngine(ctx, e, man)
	_, err := localengine.Start(ctx, e, man, fresh)
	return err
}

// waitRouter waits for the router at url to answer again.
func waitRouter(ctx context.Context, url string) error {
	r := localstore.LlamaRouter{Base: url, Client: &http.Client{Timeout: 3 * time.Second}}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := r.Models(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("llama.cpp didn't answer at %s within a minute of its restart", url)
}

func deleteFrom(ctx context.Context, e localengine.Env, t pullTarget, in localengine.Info) error {
	switch t.Engine {
	case "ollama":
		o := localstore.Ollama{Base: in.URL, Client: loadHTTP}
		// Unload first: once deleted, a loaded model can't be unloaded
		// by name and holds its memory until Ollama restarts.
		if ps, err := o.PS(ctx); err == nil {
			for _, l := range ps {
				if l.Name == t.Model || l.Model == t.Model || l.Name == t.Model+":latest" {
					_ = o.Unload(ctx, l.Name)
				}
			}
		}
		return o.Delete(ctx, t.Model)
	case "llama.cpp":
		r := localstore.LlamaRouter{Base: in.URL, Client: pullHTTP}
		m, ok, err := r.Find(ctx, t.Model)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("llama.cpp doesn't have %s", t.Model)
		}
		if m.Source == "preset" {
			// A model under AFK's preset can't be removed by the router:
			// drop the preset, let the router read that, then delete.
			if err := canReload(e, in); err != nil {
				return err
			}
			if _, err := localengine.SetPreset(e, t.Model, 0); err != nil {
				return err
			}
			man, _ := localengine.Lookup("llama.cpp")
			if err := reloadRouter(ctx, e, man, in, io.Discard); err != nil {
				return err
			}
		}
		return r.Delete(ctx, t.Model)
	}
	return fmt.Errorf("AFK can't delete from %s", t.Engine)
}

func recipeWeights(cat *localmodels.Catalog, key string) ([]localstore.WeightSet, error) {
	r, ok := cat.Recipes[key]
	if !ok {
		return nil, fmt.Errorf("the catalog has no recipe %s", key)
	}
	ws, err := localstore.ParseWeights(r.Launch.Weights)
	if err != nil {
		return nil, fmt.Errorf("recipe %s: %v", key, err)
	}
	if len(ws) == 0 {
		return nil, fmt.Errorf("recipe %s names no weights to download", key)
	}
	return ws, nil
}

func pullRecipe(ctx context.Context, e localengine.Env, cat *localmodels.Catalog, key string, f pflags, stdout, stderr io.Writer, fail func(error) int, ask func(q, what string) (bool, error)) int {
	ws, err := recipeWeights(cat, key)
	if err != nil {
		return fail(err)
	}
	s := modelStore(e)
	var plans []localstore.Plan
	var need, total, unlinked int64
	for _, w := range ws {
		p, err := s.PlanPull(ctx, pullHTTP, w, hfToken())
		if err != nil {
			return fail(err)
		}
		// Refused before any output or question, so no weight set of the
		// recipe is downloaded only for a later one to be refused.
		if err := s.CheckCache(p); err != nil {
			return fail(err)
		}
		plans = append(plans, p)
		need += p.Need()
		total += p.Total
		unlinked += p.Unlinked
	}
	free, freeOK := hw.FreeSpace(s.Dir)
	// Where links can't be made, each file is also copied into its
	// snapshot, including ones whose blob is already here.
	room := need
	if unlinked > 0 && !localstore.CanLink(s.Dir) {
		room += unlinked
	}
	var b strings.Builder
	fmt.Fprintf(&b, "afk local pull %s: the recipe's weights, into the Hugging Face cache %s\n", key, s.Dir)
	for _, p := range plans {
		fmt.Fprintf(&b, "  %s@%s: %d files, %s", p.Set.Repo, shortRev(p.Commit), len(p.Files), gib(p.Total))
		if p.Set.Revision != p.Commit {
			fmt.Fprintf(&b, " (%s now)", p.Set.Revision)
		}
		if p.Have > 0 {
			fmt.Fprintf(&b, ", %s already here", gib(p.Have))
		}
		b.WriteString("\n")
	}
	switch {
	case need == 0 && room > 0 && freeOK:
		fmt.Fprintf(&b, "  nothing to download; %s to copy into the snapshot (links can't be made here); %s free there\n", gib(room), gib(free))
	case need == 0 && room > 0:
		fmt.Fprintf(&b, "  nothing to download; %s to copy into the snapshot (links can't be made here)\n", gib(room))
	case need == 0:
		b.WriteString("  everything is here already\n")
	case freeOK:
		fmt.Fprintf(&b, "  to download: %s; %s free there\n", gib(need), gib(free))
	default:
		fmt.Fprintf(&b, "  to download: %s; the free space there couldn't be read\n", gib(need))
	}
	if !f.json {
		fmt.Fprint(stdout, b.String())
	}
	if freeOK && room > 0 && room+2<<30 > free {
		return fail(fmt.Errorf("not enough room: %s to download and %s to copy into snapshots, %s free in %s (AFK keeps 2 GiB spare)", gib(need), gib(room-need), gib(free), s.Dir))
	}
	if f.dry {
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"verb": "pull", "dry_run": true, "recipe": key, "cache": s.Dir, "plans": plans, "need_bytes": need, "total_bytes": total})
		}
		return 0
	}
	if need > 0 {
		if ok, err := ask("Download "+gib(need)+"?", "downloading weights"); err != nil {
			return fail(err)
		} else if !ok {
			fmt.Fprintln(stdout, "Nothing downloaded.")
			return 1
		}
	}
	// From here Ctrl+C cancels the download rather than killing AFK, so
	// the pull lets go of its locks on the way out instead of leaving
	// them for minutes; a second Ctrl+C stops at once.
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	go func() {
		<-ctx.Done()
		stopSignals()
	}()
	var entries []localstore.Entry
	for _, p := range plans {
		en, err := s.Pull(ctx, pullHTTP, p, hfToken(), key, time.Now(), progressPrinter(stderr, f.json))
		if err != nil && ctx.Err() != nil {
			fmt.Fprintf(stderr, "\nStopped. What was downloaded stays: run the pull again to go on, or afk local rm %s to delete it.\n", key)
			return 130
		}
		if err != nil {
			return fail(err)
		}
		entries = append(entries, en)
	}
	if f.json {
		return printHJSON(stdout, stderr, map[string]any{"verb": "pull", "done": true, "recipe": key, "pulled": entries})
	}
	fmt.Fprintf(stdout, "Done: %s's weights are in %s.\n", key, s.Dir)
	return 0
}

// removeRecipe removes what AFK's record says it pulled for key, which
// may be an older revision than the catalog names now.
func removeRecipe(e localengine.Env, key string, f pflags, stdout, stderr io.Writer, fail func(error) int, ask func(q, what string) (bool, error)) int {
	s := modelStore(e)
	es, err := s.List()
	if err != nil {
		return fail(err)
	}
	var mine []localstore.Entry
	for _, x := range es {
		if slices.Contains(x.For, key) {
			mine = append(mine, x)
		}
	}
	if len(mine) == 0 {
		return fail(fmt.Errorf("AFK pulled no weights for %s here, so it deletes nothing", key))
	}
	for _, x := range mine {
		if !s.Owns(x) {
			return fail(fmt.Errorf("AFK pulled %s@%s into %s, not this cache (%s); set the cache back to remove it", x.Repo, shortRev(x.Revision), x.Dir, s.Dir))
		}
	}
	if f.dry {
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"verb": "rm", "dry_run": true, "recipe": key, "cache": s.Dir, "weights": mine})
		}
		for _, x := range mine {
			fmt.Fprintf(stdout, "afk local rm would delete the files AFK pulled for %s@%s from %s, unless another recipe uses them\n", x.Repo, shortRev(x.Revision), s.Dir)
		}
		return 0
	}
	if ok, err := ask("Delete the weights AFK pulled for "+key+" from "+s.Dir+"?", "deleting weights"); err != nil {
		return fail(err)
	} else if !ok {
		fmt.Fprintln(stdout, "Nothing deleted.")
		return 1
	}
	var said []string
	for _, x := range mine {
		_, kept, gone, err := s.Remove(x.Repo, x.Revision, key)
		switch {
		case err != nil:
			return fail(err)
		case !gone:
			said = append(said, fmt.Sprintf("%s@%s was already gone", x.Repo, shortRev(x.Revision)))
		case kept:
			said = append(said, fmt.Sprintf("%s@%s stays: another recipe AFK pulled uses it", x.Repo, shortRev(x.Revision)))
		default:
			said = append(said, fmt.Sprintf("Deleted %s@%s", x.Repo, shortRev(x.Revision)))
		}
	}
	if f.json {
		return printHJSON(stdout, stderr, map[string]any{"verb": "rm", "done": true, "recipe": key, "said": said})
	}
	for _, l := range said {
		fmt.Fprintln(stdout, l+".")
	}
	return 0
}

func shortRev(r string) string {
	if len(r) > 12 {
		return r[:12]
	}
	return r
}

// pulledView is afk local pulled.
type pulledView struct {
	Schema  string             `json:"schema"`
	Engines []pulledEngine     `json:"engines"`
	Weights []localstore.Entry `json:"weights"`
	Cache   string             `json:"cache"`
	// RecipeBenches are AFK's last afk local bench of each recipe it ran.
	RecipeBenches []benchRecord `json:"recipe_benches"`
}

type pulledEngine struct {
	Name    string        `json:"name"`
	Running bool          `json:"running"`
	Models  []pulledModel `json:"models"`
	Note    string        `json:"note,omitempty"`
}

type pulledModel struct {
	Name   string      `json:"name"`
	Status string      `json:"status,omitempty"`
	Check  *modelCheck `json:"check,omitempty"`
	// Bench is AFK's last afk local bench of the model.
	Bench *benchRecord `json:"bench,omitempty"`
	// Load is how long the model took to load here, from the loads AFK
	// timed (afk local load, bench); nil when it never timed one.
	Load *loadtime.Estimate `json:"load,omitempty"`
}

func pulledReport(ctx context.Context, e localengine.Env) pulledView {
	v := pulledView{Schema: "afk-local-pulled/1"}
	benches := readBenches(e)
	v.Engines = pulledEngines(ctx, e, probeEngines(ctx, e, nil), benches)
	v.RecipeBenches = []benchRecord{}
	for _, b := range benches {
		if b.Recipe != "" {
			v.RecipeBenches = append(v.RecipeBenches, b)
		}
	}
	sort.Slice(v.RecipeBenches, func(a, b int) bool { return v.RecipeBenches[a].Recipe < v.RecipeBenches[b].Recipe })
	s := modelStore(e)
	v.Cache = s.Dir
	v.Weights, _ = s.List()
	if v.Weights == nil {
		v.Weights = []localstore.Entry{}
	}
	for i := range v.Engines {
		if v.Engines[i].Models == nil {
			v.Engines[i].Models = []pulledModel{}
		}
	}
	return v
}

func printPulled(ctx context.Context, e localengine.Env, asJSON bool, stdout, stderr io.Writer) int {
	v := pulledReport(ctx, e)
	if asJSON {
		return printHJSON(stdout, stderr, v)
	}
	for _, pe := range v.Engines {
		man, _ := localengine.Lookup(pe.Name)
		fmt.Fprintln(stdout, man.Display)
		if pe.Note != "" {
			fmt.Fprintln(stdout, "  "+pe.Note)
		}
		if pe.Note == "" && len(pe.Models) == 0 {
			fmt.Fprintln(stdout, "  no models yet")
		}
		for _, m := range pe.Models {
			line := "  " + m.Name
			if m.Status != "" {
				line += " (" + m.Status + ")"
			}
			if m.Check != nil {
				line += ": " + m.Check.text() + ", checked " + m.Check.At.Local().Format("2006-01-02")
			}
			fmt.Fprintln(stdout, line)
			if m.Bench != nil {
				fmt.Fprintln(stdout, "    speed: "+m.Bench.text())
			}
			if m.Load != nil {
				fmt.Fprintln(stdout, "    load: "+loadText(*m.Load))
			}
		}
		fmt.Fprintln(stdout)
	}
	fmt.Fprintln(stdout, "Recipe weights AFK pulled, in "+v.Cache)
	if len(v.Weights) == 0 {
		fmt.Fprintln(stdout, "  none")
	}
	for _, w := range v.Weights {
		unfinished := ""
		if len(w.Pending) > 0 {
			unfinished = fmt.Sprintf(" (%d file(s) unfinished: pull again to go on)", len(w.Pending))
		}
		fmt.Fprintf(stdout, "  %s@%s: %s, for %s%s\n", w.Repo, shortRev(w.Revision), gib(w.Bytes), strings.Join(w.For, ", "), unfinished)
	}
	if len(v.RecipeBenches) > 0 {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Recipes AFK benched")
		for _, b := range v.RecipeBenches {
			fmt.Fprintln(stdout, "  "+b.Recipe+": "+b.text())
		}
	}
	return 0
}

// pulledEngines is each engine in infos with the models it holds, AFK's
// last load of each and its last bench.
func pulledEngines(ctx context.Context, e localengine.Env, infos []localengine.Info, benches []benchRecord) []pulledEngine {
	checks := readChecks(e)
	checkOf := func(engine, model string) *modelCheck {
		for i := range checks {
			if checks[i].Engine == engine && checks[i].Model == model {
				return &checks[i]
			}
		}
		return nil
	}
	var out []pulledEngine
	for _, in := range infos {
		pe := pulledEngine{Name: in.Name, Running: in.Running}
		switch {
		case !in.Installed && !in.Running:
			// One AFK can't find the program of but which answers (a
			// service's own program off PATH) still lists its models.
			pe.Note = "not installed"
		case !in.Running:
			pe.Note = "not running, so its models can't be listed"
		case in.Name == "llama.cpp":
			ms, err := localstore.LlamaRouter{Base: in.URL, Client: &http.Client{Timeout: 5 * time.Second}}.Models(ctx)
			if err != nil {
				pe.Note = err.Error()
			}
			for _, m := range ms {
				pe.Models = append(pe.Models, pulledModel{Name: m.ID, Status: m.Status, Check: checkOf(in.Name, m.ID), Bench: benchOf(benches, in.Name, m.ID, "")})
			}
		case in.Name == "lmstudio" && lmStudioPulled(ctx, in, &pe, checkOf, benches):
			// Every model LM Studio has, loaded or not (its /v1/models
			// lists only loaded ones when JIT loading is off).
		case in.Unlisted && len(in.Notes) > 0:
			// Why the list is empty, not "no models yet".
			pe.Note = in.Notes[len(in.Notes)-1]
		default:
			for _, m := range append(append([]string{}, in.Models...), in.Embedding...) {
				pe.Models = append(pe.Models, pulledModel{Name: m, Check: checkOf(in.Name, m), Bench: benchOf(benches, in.Name, m, "")})
			}
		}
		out = append(out, pe)
	}
	loads := loadtime.Read(e.State)
	for i, pe := range out {
		eng := routeEngine(pe.Name)
		for j, m := range pe.Models {
			if est, ok := loadtime.Of(loads, eng, routeModel(eng, m.Name)); ok {
				out[i].Models[j].Load = &est
			}
		}
	}
	return out
}

// lmStudioPulled fills pe from LM Studio's /api/v1 list, with "loaded"
// for a model that has an instance; false when that list can't be read
// (an LM Studio before 0.4, or one asking for a key).
func lmStudioPulled(ctx context.Context, in localengine.Info, pe *pulledEngine, checkOf func(string, string) *modelCheck, benches []benchRecord) bool {
	ms, err := localstore.LMStudio{Base: in.URL, Client: &http.Client{Timeout: 5 * time.Second}}.Models(ctx)
	if err != nil {
		return false
	}
	for _, m := range ms {
		st := ""
		if len(m.Loaded) > 0 {
			st = "loaded"
		}
		pe.Models = append(pe.Models, pulledModel{Name: m.Key, Status: st, Check: checkOf(in.Name, m.Key), Bench: benchOf(benches, in.Name, m.Key, "")})
	}
	return true
}
