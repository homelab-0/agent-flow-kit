package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/lease"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const localRunUsage = `afk local run|stop|ps: run a catalog recipe in a container

  afk local run <recipe> [--runtime docker|podman] [--port N] [--dry-run]
                [--no-wait] [--wait 30m] [--hf-token] [--gpu-memory F]
                [--keep] [--json] [-y]
                            start the recipe's container: its image pinned by
                            digest, the weights AFK pulled mounted read-only,
                            its server on 127.0.0.1 only, the GPU passed in.
                            Pull the weights first (afk local pull <recipe>).
                            AFK waits until the server answers (up to --wait)
  afk local run <recipe> --native [...]
                            run a vLLM recipe without a container (Linux):
                            AFK installs the vLLM release the recipe's image
                            carries into a Python environment of its own (uv)
                            and starts the recipe's vllm serve there
                            --gpu-memory F asks vLLM for that share of each
                            GPU's memory instead of the recipe's (vLLM stops at
                            start when less than its share is free; AFK checks
                            first)
  afk local stop <recipe>   stop and remove the container AFK started (or
                            stop the native run)
  afk local ps [--json]     the containers AFK started and whether they run
  afk local vllm [rm <version>]
                            the vLLM environments AFK installed; rm deletes one

AFK runs a recipe only when every part of its launch is one it knows: an
image pinned by digest, an NVIDIA GPU, a port, and container flags from a
short list (--ulimit, --shm-size, --cap-add IPC_LOCK, ...).
--network host is replaced by publishing the port on 127.0.0.1, so the
server isn't reachable from the network. Anything else (--privileged,
other folders, several machines, an image built from source) is refused
with the reason. --ipc host is replaced by a /dev/shm of the container's
own. A recipe that asks for your Hugging Face token gets it only with
--hf-token. Before it starts, AFK lists what already holds GPU memory.

Once AFK's runs on it have been idle for local.idle (10m), AFK stops the
server and starts it again when a route picks its model (afk local idle
lists it); --keep leaves it running however long it sits idle.
`

type runFlags struct {
	args                       []string
	runtime                    string
	port                       int
	wait                       time.Duration
	dry, noWait, json, yes, hp bool
	hfToken                    bool
	native                     bool
	keep                       bool
	sleep                      bool // local.vllm_sleep, for a vLLM recipe
	gpuMem                     float64
	// runOnly names an option only run takes, for stop and ps to refuse.
	runOnly string
}

// again are the options that start a run the same way: on the same port
// (so routing finds it where it was), the same runtime, and the same
// choices about the GPU's memory and the token.
func (f runFlags) again(port int, runtime string) []string {
	out := []string{"--port", strconv.Itoa(port)}
	if f.native {
		out = append(out, "--native")
	} else if runtime != "" {
		out = append(out, "--runtime", runtime)
	}
	if f.gpuMem > 0 {
		out = append(out, "--gpu-memory", strconv.FormatFloat(f.gpuMem, 'f', -1, 64))
	}
	if f.hfToken {
		out = append(out, "--hf-token")
	}
	if f.keep {
		out = append(out, "--keep")
	}
	return out
}

func parseRunFlags(argv []string) (runFlags, error) {
	f := runFlags{wait: 30 * time.Minute}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		val := func() (string, error) {
			if _, v, ok := strings.Cut(a, "="); ok {
				return v, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return argv[i], nil
		}
		name, _, _ := strings.Cut(a, "=")
		switch name {
		case "-h", "--help":
			f.hp = true
		case "--dry-run":
			f.dry, f.runOnly = true, name
		case "--no-wait":
			f.noWait, f.runOnly = true, name
		case "--hf-token":
			on := true
			if _, v, ok := strings.Cut(a, "="); ok {
				b, err := strconv.ParseBool(v)
				if err != nil {
					return f, fmt.Errorf("--hf-token=%q isn't true or false", v)
				}
				on = b
			}
			f.hfToken, f.runOnly = on, name
		case "--native":
			f.native, f.runOnly = true, name
		case "--keep":
			f.keep, f.runOnly = true, name
		case "--gpu-memory":
			v, err := val()
			if err != nil {
				return f, err
			}
			x, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(x) || x < 0.05 || x > 0.98 {
				return f, fmt.Errorf("--gpu-memory %q isn't a share of the GPU's memory between 0.05 and 0.98", v)
			}
			f.gpuMem, f.runOnly = x, name
		case "--json":
			f.json = true
		case "-y", "--yes":
			f.yes = true
		case "--runtime":
			v, err := val()
			if err != nil {
				return f, err
			}
			f.runtime, f.runOnly = v, name
		case "--port":
			v, err := val()
			if err != nil {
				return f, err
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 65535 {
				return f, fmt.Errorf("--port %q isn't a port", v)
			}
			f.port, f.runOnly = n, name
		case "--wait":
			v, err := val()
			if err != nil {
				return f, err
			}
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return f, fmt.Errorf("--wait %q isn't a duration (like 30m)", v)
			}
			f.wait, f.runOnly = d, name
		default:
			if strings.HasPrefix(a, "-") {
				return f, fmt.Errorf("unknown option %q", a)
			}
			f.args = append(f.args, a)
		}
	}
	return f, nil
}

// Tests replace these.
var (
	runRunner   = localrun.OS
	runLookPath = exec.LookPath
	runHTTP     = &http.Client{Timeout: 5 * time.Second}
)

func localRunCmd(verb string, argv []string, stdout, stderr io.Writer) int {
	return localRunCmdCtx(context.Background(), verb, argv, stdout, stderr)
}

// localRunCmdCtx is localRunCmd for a caller whose own context can stop
// it (AFK starting a stopped server for a run).
func localRunCmdCtx(ctx context.Context, verb string, argv []string, stdout, stderr io.Writer) int {
	f, err := parseRunFlags(argv)
	if err != nil || f.hp {
		if f.hp {
			fmt.Fprint(stdout, localRunUsage)
			return 0
		}
		fmt.Fprintf(stderr, "afk local %s: %v\n\n%s", verb, err, localRunUsage)
		return 2
	}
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
	if verb != "run" && f.runOnly != "" {
		return fail(usageError{fmt.Errorf("%s is for afk local run, not %s", f.runOnly, verb)})
	}
	switch verb {
	case "ps":
		if len(f.args) > 0 {
			return fail(usageError{errors.New("ps takes no recipe")})
		}
		return runPS(ctx, e, f.json, stdout, stderr)
	case "stop":
		if len(f.args) != 1 {
			return fail(usageError{errors.New("name one recipe")})
		}
		return runStop(ctx, e, f.args[0], f.json, stdout, stderr, fail)
	}
	if len(f.args) != 1 {
		return fail(usageError{errors.New("name one recipe")})
	}
	if ok, why := installsAllowed(); !ok {
		return fail(errors.New(why))
	}
	id := f.args[0]
	cat := pullCatalog(ctx)
	if cat == nil {
		return fail(errors.New("no catalog of recipes here: afk local sources on registry turns the Local AI registry's on, and afk local catalog update downloads it"))
	}
	r, ok := cat.Recipes[id]
	if !ok {
		if name := shadowedRecipe(ctx, id); name != "" {
			return fail(fmt.Errorf("%s has a recipe %s, but it names a model, weights or card that another catalog that is on describes differently, so AFK can't tell which is meant; turn the other catalog off (afk local sources)", name, id))
		}
		return fail(fmt.Errorf("the catalog has no recipe %s (afk local models --all lists them)", id))
	}
	store := modelStore(e)
	spec, err := localrun.Plan(id, r, store.Dir)
	spec.Print = r.Fingerprint()
	if err != nil {
		return fail(fmt.Errorf("AFK won't run %s: %v", id, err))
	}
	// A dry run shows the plan even before the weights are here.
	wErr := weightsPulled(store, &spec)
	if wErr != nil && !(f.dry || f.json && !f.yes) {
		return fail(wErr)
	}
	// The token goes into a third party's image only when asked for.
	tokenAsk := spec.TokenEnv
	if !f.hfToken {
		spec.TokenEnv = nil
	}
	if f.gpuMem > 0 {
		if !spec.IsVLLM() {
			return fail(usageError{errors.New("--gpu-memory sets vLLM's --gpu-memory-utilization, and this recipe doesn't run vLLM")})
		}
		spec.SetVLLMMemory(f.gpuMem)
	}
	// Sleep mode, when on, for a vLLM server: AFK puts it to sleep once
	// idle and wakes it for the next run.
	sleep := spec.IsVLLM() && vllmSleepOn()
	if sleep {
		spec.SetSleepMode()
	}
	f.sleep = sleep
	if f.native {
		if f.runtime != "" {
			return fail(usageError{errors.New("--native runs without a container, so --runtime doesn't apply")})
		}
		return runNative(ctx, o, e, f, id, spec, tokenAsk, wErr, store, stdout, stderr, fail)
	}
	rt, err := localrun.FindRuntime(ctx, runRunner, f.runtime, runLookPath)
	if err != nil {
		return fail(err)
	}
	// From the first look at the container to its server answering, this
	// run alone acts on the name: another run or stop of it waits its
	// turn, so neither removes or forgets what the other started.
	if !f.dry && !(f.json && !f.yes) {
		release, err := localrun.Claim(e.State, spec.Name)
		if err != nil {
			return fail(fmt.Errorf("%s: %v", id, err))
		}
		defer release()
	}
	// A container of this recipe that is still there (a record, or one
	// left by a run that was stopped midway) is either running, so this
	// run is refused, or over, and removed once you say yes.
	stale, reaped := false, false
	for _, rec := range localrun.Records(e.State) {
		if rec.Name == spec.Name {
			st := localrun.Status(ctx, runRunner, rec.Runtime, rec.Ref())
			if !localrun.Stale(st) {
				return fail(fmt.Errorf("%s is already there (%s) at %s; afk local stop %s stops it", id, st, rec.URL(), id))
			}
			// A native run that died may have left workers holding the GPU.
			if !f.dry && !(f.json && !f.yes) && rec.Runtime.Name == localrun.Native && st != "gone" {
				if err := localrun.Remove(ctx, runRunner, rec.Runtime, rec.Ref()); err != nil {
					return fail(fmt.Errorf("the last run of %s left processes AFK couldn't stop (%v); afk local stop %s tries again", id, err, id))
				}
				reaped = true
			}
		}
	}
	switch st := localrun.Status(ctx, runRunner, rt, spec.Name); {
	case st == "gone":
	case localrun.Stale(st):
		stale = true
	default:
		return fail(fmt.Errorf("a container %s is already there (%s); afk local stop %s removes it", spec.Name, st, id))
	}
	port, err := localrun.FreePort(firstPos(f.port, spec.Port))
	if err != nil {
		return fail(err)
	}
	if f.port > 0 && port != f.port {
		return fail(fmt.Errorf("port %d is taken on 127.0.0.1; pick another with --port", f.port))
	}
	filesDir := filepath.Join(localrun.Dir(e.State), "files")
	argv2, err := spec.Argv(rt, port, store.SnapshotDir, filesDir)
	if err != nil && wErr == nil {
		return fail(err)
	}
	users := localrun.GPUUsers(ctx, runRunner, runLookPath)
	memErr := checkVLLMMemory(ctx, spec, spec.Env["CUDA_VISIBLE_DEVICES"], reaped)
	if f.dry || f.json && !f.yes {
		if f.json {
			out := map[string]any{"verb": "run", "done": false, "dry_run": true, "spec": spec, "runtime": rt, "port": port, "gpu_users": users}
			if memErr != nil {
				out["gpu_memory"] = memErr.Error()
			}
			if argv2 != nil {
				out["command"] = append([]string{rt.Path}, argv2...)
			}
			if wErr != nil {
				out["weights"] = wErr.Error()
			}
			printHJSON(stdout, stderr, out)
			return 0
		}
		printRunPlan(stdout, id, spec, tokenAsk, rt, port, argv2, users, f.hfToken)
		if wErr != nil {
			fmt.Fprintf(stdout, "Not ready to run yet: %v\n", wErr)
		}
		if memErr != nil {
			fmt.Fprintf(stdout, "Won't start now: %v\n", memErr)
		}
		return 0
	}
	if memErr != nil {
		return fail(memErr)
	}
	printRunPlan(stderr, id, spec, tokenAsk, rt, port, argv2, users, f.hfToken)
	if !f.yes {
		if !o.isTTY {
			return fail(usageError{errors.New("starting a container needs a yes: run it in a terminal, or add -y")})
		}
		q := "Start it?"
		if stale {
			q = "Remove the stopped container " + spec.Name + " and start it?"
		}
		if !o.confirm(q) {
			fmt.Fprintln(stderr, "Nothing started.")
			return 1
		}
	}
	if stale {
		fmt.Fprintf(stderr, "Removing the stopped container %s.\n", spec.Name)
		_ = localrun.RemoveStopped(ctx, runRunner, rt, spec.Name)
	}
	_ = localrun.Forget(e.State, spec.Name)
	var tokenEnv []string
	if len(spec.TokenEnv) > 0 {
		// Both names reach the container from the container program's own
		// environment, set for that one start: AFK's environment never
		// holds the token, so nothing else AFK runs gets it.
		if t := hfToken(); t != "" {
			for _, k := range spec.TokenEnv {
				tokenEnv = append(tokenEnv, k+"="+t)
			}
		}
	}
	if err := spec.WriteFiles(filesDir); err != nil {
		return fail(err)
	}
	sctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	fmt.Fprintf(stderr, "Pulling %s (if it isn't here yet)...\n", spec.Image)
	if err := runRunner.Stream(sctx, stderr, rt.Path, "pull", spec.Image); err != nil {
		return fail(fmt.Errorf("%s pull %s: %v", rt.Name, spec.Image, err))
	}
	out, err := runRunner.OutWith(sctx, tokenEnv, rt.Path, argv2...)
	if err != nil {
		if strings.Contains(err.Error(), "already in use") {
			// Another afk local run of this recipe got there first: its
			// container isn't this run's to remove.
			return fail(fmt.Errorf("a container named %s appeared while AFK started it (another afk local run of %s?); afk local ps shows it", spec.Name, id))
		}
		// Stopped midway, the container may be there without a record:
		// removed even when the run's context was cancelled.
		err = leftContainer(ctx, rt, spec.Name, err)
		_ = os.RemoveAll(filepath.Join(filesDir, spec.Name))
		return fail(err)
	}
	rec := localrun.Record{Recipe: id, Name: spec.Name, Runtime: rt, Image: spec.Image, Print: spec.Print, ID: strings.TrimSpace(string(out)), Port: port, Served: spec.Served, Ctx: spec.Ctx, StartedAt: idleNow().UTC(), Again: f.again(port, rt.Name), Keep: f.keep, Sleep: sleep}
	if err := localrun.Save(e.State, rec); err != nil {
		return fail(leftContainer(ctx, rt, spec.Name, err))
	}
	// Started by you now: what AFK remembered of an earlier run of it goes.
	forgetRun(e, spec.Name)
	if f.noWait {
		return runDone(stdout, stderr, f.json, rec, false)
	}
	fmt.Fprintf(stderr, "Started %s; waiting for its server at %s (up to %s; loading weights and compiling can take a while)...\n", spec.Name, rec.URL(), f.wait)
	wctx, cancel := context.WithTimeout(sctx, f.wait)
	defer cancel()
	last := time.Duration(0)
	err = localrun.Ready(wctx, runHTTP, rec.URL(), func() (bool, string) {
		// unknown is a daemon that didn't answer this time, not a
		// container that stopped: the wait goes on.
		st := localrun.Status(wctx, runRunner, rt, rec.Ref())
		return st == "running" || st == "created" || st == "restarting" || st == "unknown", st
	}, func(d time.Duration) {
		if d-last >= time.Minute {
			last = d
			fmt.Fprintf(stderr, "  still starting (%s)\n", d.Round(time.Second))
		}
	})
	if err != nil {
		// After a Ctrl+C a second one stops AFK at once; otherwise a
		// Ctrl+C during cleanup is held so the container still goes. The
		// container's last lines get ten seconds.
		interrupted := sctx.Err() != nil
		if interrupted {
			stop()
		}
		lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
		logs := ""
		if !f.json {
			logs = localrun.Logs(lctx, runRunner, rt, rec.Ref(), 40)
		}
		lcancel()
		if logs != "" && !f.json {
			fmt.Fprintf(stderr, "Its last lines:\n%s\n", logs)
		}
		if interrupted {
			err = errors.New("stopped waiting")
		}
		// The container this run started (by its ID), within a minute;
		// one that can't be removed keeps its record, so afk local stop
		// can try again.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if rerr := localrun.Remove(cctx, runRunner, rt, rec.Ref()); rerr != nil && localrun.Status(cctx, runRunner, rt, rec.Ref()) != "gone" {
			code := fail(fmt.Errorf("%s didn't come up: %v; AFK couldn't remove its container either (%v), so afk local stop %s tries again", id, err, rerr, id))
			if interrupted {
				return 130
			}
			return code
		}
		_ = localrun.Forget(e.State, spec.Name)
		_ = os.RemoveAll(filepath.Join(filesDir, spec.Name))
		code := fail(fmt.Errorf("%s didn't come up: %v; the container was removed", id, err))
		if interrupted {
			return 130 // Ctrl+C, as elsewhere
		}
		return code
	}
	return runDone(stdout, stderr, f.json, rec, true)
}

func firstPos(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

// weightsPulled says the recipe's weights are all in AFK's store.
// A set that names a branch is pinned to the commit AFK pulled for it,
// whose snapshot is the one there.
func weightsPulled(s localstore.Store, spec *localrun.Spec) error {
	if len(spec.Weights) == 0 {
		return nil
	}
	es, err := s.List()
	if err != nil {
		return err
	}
	for i, w := range spec.Weights {
		found := false
		for _, en := range es {
			if en.Repo == w.Repo && (en.Revision == w.Revision || en.Ref == w.Revision) && len(en.Pending) == 0 && s.Owns(en) && covers(en, w, spec.Recipe) {
				found = true
				spec.Weights[i].Revision = en.Revision
				break
			}
		}
		if !found {
			return fmt.Errorf("the weights %s aren't pulled here yet; afk local pull %s downloads them", w.Repo, spec.Recipe)
		}
	}
	return nil
}

// covers says en holds what w needs: each file it names, or, for a set
// that takes the whole repo, a pull made for this very recipe (another
// recipe's pull may have taken only some of the files).
func covers(en localstore.Entry, w localstore.WeightSet, recipe string) bool {
	if len(w.Files) == 0 {
		// The whole repository: only a pull that finished counts.
		return slices.Contains(en.Complete, recipe)
	}
	have := map[string]bool{}
	for _, f := range en.Files {
		have[f.Path] = true
	}
	for _, f := range w.Files {
		if !have[f] {
			return false
		}
	}
	return true
}

func printRunPlan(w io.Writer, id string, s localrun.Spec, tokenAsk []string, rt localrun.Runtime, port int, argv []string, users []localrun.GPUUser, hfTokenOK bool) {
	fmt.Fprintf(w, "Recipe %s\n", id)
	fmt.Fprintf(w, "  image    %s (%s)\n", s.Image, rt.Name)
	fmt.Fprintf(w, "  server   http://127.0.0.1:%d (port %d in the container)\n", port, s.Port)
	if s.Served != "" {
		fmt.Fprintf(w, "  model    %s\n", s.Served)
	}
	for _, m := range s.Mounts {
		if m.Host != "" {
			fmt.Fprintf(w, "  mounts   %s at %s (read-only)\n", m.Host, m.At)
		}
	}
	for _, x := range s.Weights {
		if x.At != "" {
			fmt.Fprintf(w, "  weights  %s@%s at %s\n", x.Repo, shortRev(x.Revision), x.At)
		}
	}
	for _, d := range s.Dropped {
		fmt.Fprintf(w, "  left out %s\n", d)
	}
	if len(tokenAsk) > 0 {
		state := "left out: the image would get your Hugging Face token; --hf-token passes it"
		switch {
		case hfTokenOK && hfToken() == "":
			state = "--hf-token, but no Hugging Face token is stored or set (afk local sources token), so none is passed"
		case hfTokenOK:
			state = "yours, passed through the environment (--hf-token)"
		}
		fmt.Fprintf(w, "  token    %s: %s\n", strings.Join(tokenAsk, ", "), state)
	}
	if len(users) == 0 {
		fmt.Fprintln(w, "  GPU      nothing else holds GPU memory (as nvidia-smi says)")
	}
	for _, u := range users {
		fmt.Fprintf(w, "  GPU      %s (pid %d) holds %d MiB\n", u.Name, u.PID, u.MiB)
	}
	if len(argv) > 0 {
		fmt.Fprintf(w, "  command  %s %s\n", rt.Path, shellJoin(argv))
	}
}

// shellJoin shows argv as one might type it.
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n'\"$`\\;&|<>()*?![]{}#~") {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		} else {
			out[i] = a
		}
	}
	s := strings.Join(out, " ")
	if len(s) > 2000 {
		s = s[:2000] + " ..."
	}
	return s
}

func runDone(stdout, stderr io.Writer, asJSON bool, rec localrun.Record, ready bool) int {
	if asJSON {
		printHJSON(stdout, stderr, map[string]any{"verb": "run", "done": true, "ready": ready, "run": rec, "url": rec.URL()})
		return 0
	}
	state := "is starting"
	if ready {
		state = "is up"
	}
	fmt.Fprintf(stdout, "%s %s at %s", rec.Recipe, state, rec.URL())
	if rec.Served != "" {
		fmt.Fprintf(stdout, " (model %s)", rec.Served)
	}
	fmt.Fprintf(stdout, ".\nRouting finds it there. afk local stop %s stops it.\n", rec.Recipe)
	return 0
}

func runPS(ctx context.Context, e localengine.Env, asJSON bool, stdout, stderr io.Writer) int {
	recs := localrun.Records(e.State)
	localrun.Statuses(ctx, runRunner, recs)
	if asJSON {
		if recs == nil {
			recs = []localrun.Record{}
		}
		printHJSON(stdout, stderr, map[string]any{"runs": recs})
		return 0
	}
	var parked []string
	for _, p := range lease.Read(e.State).Parked {
		if p.Run != "" {
			parked = append(parked, p.Recipe+"  stopped by AFK for being idle  "+p.URL+"  (a route to it starts it again)")
		}
	}
	if len(recs) == 0 && len(parked) == 0 {
		fmt.Fprintln(stdout, "No recipes AFK started. afk local run <recipe> starts one.")
		return 0
	}
	for _, l := range parked {
		fmt.Fprintln(stdout, l)
	}
	for _, r := range recs {
		how := r.Name + " (" + r.Runtime.Name + ")"
		if r.Runtime.Name == localrun.Native {
			pid, _, _ := strings.Cut(r.ID, " ")
			how = "natively, pid " + pid + ", " + r.Runtime.Path
		}
		fmt.Fprintf(stdout, "%s  %s  %s  %s  started %s\n", r.Recipe, r.Status, r.URL(), how, r.StartedAt.Local().Format("2006-01-02 15:04"))
	}
	return 0
}

func runStop(ctx context.Context, e localengine.Env, which string, asJSON bool, stdout, stderr io.Writer, fail func(error) int) int {
	return runStopHeld(ctx, e, which, asJSON, false, stdout, stderr, fail)
}

// runStopHeld is runStop; held says this process already holds the
// server's start lock (the parked path), so a busy claim isn't waited
// out on that lock again.
func runStopHeld(ctx context.Context, e localengine.Env, which string, asJSON, held bool, stdout, stderr io.Writer, fail func(error) int) int {
	ok := false
	for _, r := range localrun.Records(e.State) {
		if r.Recipe != which && r.Name != which {
			continue
		}
		release, err := localrun.Claim(e.State, r.Name)
		if errors.Is(err, localrun.ErrBusy) && !held {
			// A route may be starting it again (it holds the claim until
			// the server answers): wait for that start, then stop it.
			lk, lerr := startLock(ctx, e, r.URL())
			if lerr != nil {
				return fail(fmt.Errorf("another AFK run is starting %s: %v", r.Name, lerr))
			}
			defer lk.Release()
			release, err = localrun.Claim(e.State, r.Name)
		}
		if err != nil {
			return fail(fmt.Errorf("%s: %v", r.Name, err))
		}
		defer release()
		// Read again under the claim: a run that finished meanwhile
		// left a newer record, and that is the container there now.
		if r, ok = localrun.Find(e.State, r.Name); !ok {
			return fail(fmt.Errorf("AFK started no container for %s (afk local ps lists them)", which))
		}
		gone, err := localrun.StopRecord(ctx, runRunner, r)
		if err != nil {
			return fail(err)
		}
		_ = localrun.Forget(e.State, r.Name)
		_ = os.RemoveAll(filepath.Join(localrun.Dir(e.State), "files", r.Name))
		forgetRun(e, r.Name)
		if asJSON {
			printHJSON(stdout, stderr, map[string]any{"verb": "stop", "done": true, "name": r.Name, "was_gone": gone})
		} else if gone {
			fmt.Fprintf(stdout, "%s was already gone; AFK forgot its record and files.\n", r.Name)
		} else {
			if r.Runtime.Name == localrun.Native {
				fmt.Fprintf(stdout, "Stopped %s.\n", r.Name)
			} else {
				fmt.Fprintf(stdout, "Stopped and removed %s.\n", r.Name)
			}
		}
		return 0
	}
	// A server AFK stopped for being idle has no record, only its entry
	// for starting it again: stopping it forgets that.
	parked := func(p lease.Parked) bool { return p.Run != "" && (p.Recipe == which || p.Run == which) }
	if p, ok := lease.Find(e.State, parked); ok {
		// Under the lock a route takes to start it again: a start under
		// way finishes first, and then the server has a record to stop.
		lk, err := startLock(ctx, e, p.URL)
		if err != nil {
			return fail(fmt.Errorf("another AFK run is starting %s: %v", p.Run, err))
		}
		defer lk.Release()
		if _, ok := localrun.Find(e.State, p.Run); ok {
			return runStopHeld(ctx, e, which, asJSON, true, stdout, stderr, fail)
		}
		if p, ok = lease.Find(e.State, parked); !ok {
			return fail(fmt.Errorf("AFK started no container for %s (afk local ps lists them)", which))
		}
		_ = lease.Forget(e.State, parked)
		forgetRun(e, p.Run)
		if asJSON {
			printHJSON(stdout, stderr, map[string]any{"verb": "stop", "done": true, "name": p.Run, "was_gone": true})
		} else {
			fmt.Fprintf(stdout, "%s was stopped already (AFK stopped it after it sat idle); AFK won't start it again for a route.\n", p.Run)
		}
		return 0
	}
	return fail(fmt.Errorf("AFK started no container for %s (afk local ps lists them)", which))
}

// localRunURLs are the servers of the containers AFK started, for
// routing to find on ports it doesn't look at by default.
func localRunURLs(state string) []string {
	var out []string
	for _, r := range localrun.Records(state) {
		out = append(out, r.URL())
	}
	return out
}

func init() {
	config.ExtraLocalURLs = func() []string {
		home, _ := os.UserHomeDir()
		return localRunURLs(localengine.DefaultEnv(stateDir(home)).State)
	}
}

// runRows are the containers AFK started, as rows of the Local tab's
// Engines view.
func runRows(ctx context.Context, e localengine.Env) []tui.LocalEngineRow {
	var out []tui.LocalEngineRow
	recs := localrun.Records(e.State)
	localrun.Statuses(ctx, runRunner, recs)
	speeds := recipeSpeeds(e)
	for _, r := range recs {
		st := r.Status
		row := tui.LocalEngineRow{Name: r.Name, Display: path.Base(r.Recipe), Container: r.Recipe, Installed: true, Running: st == "running", CanStop: true,
			InstalledText: r.Name + " (" + r.Runtime.Name + "), " + st,
			Program:       r.Image,
			Server:        r.URL() + " on 127.0.0.1 only",
			API:           "OpenAI chat completions",
			Next:          "s stops and removes it (afk local stop " + r.Recipe + ")"}
		if r.Runtime.Name == localrun.Native {
			row.Native = true
			row.InstalledText = "natively"
			if st != "running" {
				row.InstalledText += ", " + st
			}
			row.Program = r.Runtime.Path + " (the vLLM release in " + r.Image + ")"
			row.Next = "s stops it (afk local stop " + r.Recipe + ")"
		}
		if r.Served != "" {
			row.Models = r.Served
		}
		if r.Ctx > 0 {
			row.Notes = append(row.Notes, "the recipe's context: "+ctxLabel(r.Ctx))
		}
		row.Notes = append(row.Notes, "started "+r.StartedAt.Local().Format("2006-01-02 15:04"))
		if sp := speeds[r.Recipe]; sp != "" {
			row.Speeds = []string{sp}
		}
		out = append(out, row)
	}
	return out
}

// leftContainer removes the stopped container a failed start may have
// left without a record (even when the run was cancelled: within a
// minute), and adds to err when one is still there. One that runs is
// left alone: plain rm refuses it.
func leftContainer(ctx context.Context, rt localrun.Runtime, name string, err error) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	rerr := localrun.RemoveStopped(cctx, runRunner, rt, name)
	if rerr == nil || rt.Name == localrun.Native || localrun.Status(cctx, runRunner, rt, name) == "gone" {
		return err
	}
	return fmt.Errorf("%w; AFK couldn't remove the container %s it may have left (%v): %s rm -f %s removes it", err, name, rerr, rt.Name, name)
}

// vllmSleepOn reads local.vllm_sleep; tests replace it.
var vllmSleepOn = func() bool {
	home, _ := os.UserHomeDir()
	s, err := config.Resolve(config.Env{Home: home, Getenv: os.Getenv})
	return err == nil && s.LocalVLLMSleep
}
