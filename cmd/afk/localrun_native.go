package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// Tests replace these.
var (
	runGOOS     = runtime.GOOS
	nativeStart = localengine.StartDetached
)

// runNative runs a vLLM recipe without its container: in the venv for
// the vLLM release its image carries, installed first when it isn't here.
func runNative(ctx context.Context, o hops, e localengine.Env, f runFlags, id string, spec localrun.Spec, tokenAsk []string, wErr error, store localstore.Store, stdout, stderr io.Writer, fail func(error) int) int {
	if runGOOS != "linux" {
		return fail(errors.New("vLLM runs natively on Linux only (on other systems, run the recipe in its container)"))
	}
	v, err := spec.NativeVersion()
	if err != nil {
		return fail(fmt.Errorf("AFK won't run %s natively: %v", id, err))
	}
	data := config.DataDir(e.Home, e.Getenv)
	dir := localrun.VenvDir(data, v)
	bin := localrun.VenvBin(dir)
	dry := f.dry || f.json && !f.yes
	releaseV := func() {}
	if !dry {
		release, err := localrun.Claim(e.State, spec.Name)
		if err != nil {
			return fail(fmt.Errorf("%s: %v", id, err))
		}
		defer release()
		// The venv stays as it is from this look until the run is
		// recorded: no other install, and no rm, gets at it meanwhile.
		rv, err := localrun.ClaimVenv(data, v)
		if err != nil {
			return fail(err)
		}
		releaseV = sync.OnceFunc(rv)
		defer releaseV()
	}
	install := !localrun.VenvReady(dir)
	var steps [][]string
	noUV := ""
	if install {
		uv, err := runLookPath("uv")
		if err != nil {
			noUV = "installing vLLM needs uv, which isn't on PATH (https://docs.astral.sh/uv/getting-started/installation/)"
			if !dry {
				return fail(errors.New(noUV))
			}
			uv = "uv"
		}
		steps = localrun.VenvSteps(uv, dir, v)
	}
	reaped := false
	for _, rec := range localrun.Records(e.State) {
		if rec.Name == spec.Name {
			st := localrun.Status(ctx, runRunner, rec.Runtime, rec.Ref())
			if !localrun.Stale(st) {
				return fail(fmt.Errorf("%s is already there (%s) at %s; afk local stop %s stops it", id, st, rec.URL(), id))
			}
			// A native run that died may have left workers holding the GPU.
			if !dry && rec.Runtime.Name == localrun.Native && st != "gone" {
				if err := localrun.Remove(ctx, runRunner, rec.Runtime, rec.Ref()); err != nil {
					return fail(fmt.Errorf("the last run of %s left processes AFK couldn't stop (%v); afk local stop %s tries again", id, err, id))
				}
				reaped = true
			}
		}
	}
	port, err := localrun.FreePort(firstPos(f.port, spec.Port))
	if err != nil {
		return fail(err)
	}
	if f.port > 0 && port != f.port {
		return fail(fmt.Errorf("port %d is taken on 127.0.0.1; pick another with --port", f.port))
	}
	filesDir := filepath.Join(localrun.Dir(e.State), "files")
	plan, err := spec.NativePlanFor(bin, port, store.Dir, store.SnapshotDir, filesDir)
	if err != nil && (wErr == nil || !strings.Contains(err.Error(), "aren't pulled")) {
		return fail(fmt.Errorf("AFK won't run %s natively: %v", id, err))
	}
	env := plan.Env
	if plan.Argv != nil {
		// vLLM's own helpers (the compilers it calls) come from its venv.
		path := filepath.Join(dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
		// FlashInfer compiles some kernels at the first start with the
		// CUDA toolkit's nvcc; one installed off PATH (/opt/cuda on Arch)
		// is pointed at, and its absence is said up front.
		// The system's toolkit wins over the venv: vLLM's dependencies
		// can bring an nvcc of their own (nvidia-cuda-nvcc) newer than the
		// CUDA headers beside it, and with the venv first on PATH, PyTorch
		// takes that as CUDA_HOME; FlashInfer's build then stops with
		// "CUDA compiler and CUDA toolkit headers are incompatible". A
		// toolkit's own nvcc and headers match, so CUDA_HOME always names
		// it, and its bin goes first unless it is a shared one (/usr/bin),
		// which would put the system's python before the venv's.
		if cuda := findCUDA(dir); cuda == "" {
			plan.Notes = append(plan.Notes, "no CUDA toolkit (nvcc) found on PATH, in $CUDA_HOME, /usr/local/cuda or /opt/cuda: vLLM compiles some kernels at the first start and stops without it; install your system's CUDA toolkit package")
		} else {
			env = append(env, "CUDA_HOME="+cuda)
			if c := filepath.Clean(cuda); c != "/usr" && c != "/usr/local" && c != "/" {
				path = pathFirst(filepath.Join(c, "bin"), path)
			}
		}
		env = append(env, "VIRTUAL_ENV="+dir, "PATH="+path)
		// The token reaches vLLM only when asked for, as with a
		// container: not from AFK's environment, nor from the token file
		// huggingface_hub would otherwise read.
		if f.hfToken && len(tokenAsk) > 0 && hfToken() != "" {
			for _, k := range tokenAsk {
				env = append(env, k+"="+hfToken())
			}
		} else {
			env = append(env, "HF_TOKEN=", "HUGGING_FACE_HUB_TOKEN=", "HF_HUB_DISABLE_IMPLICIT_TOKEN=1", "HF_TOKEN_PATH="+filepath.Join(plan.Root, "no-token"))
		}
		plan.Env = env
	}
	users := localrun.GPUUsers(ctx, runRunner, runLookPath)
	visible := spec.Env["CUDA_VISIBLE_DEVICES"]
	if visible == "" {
		visible = os.Getenv("CUDA_VISIBLE_DEVICES")
	}
	memErr := checkVLLMMemory(ctx, spec, visible, reaped)
	if dry {
		if f.json {
			out := map[string]any{"verb": "run", "done": false, "dry_run": true, "native": true, "vllm": v, "venv": dir, "install": steps, "spec": spec, "port": port, "gpu_users": users}
			if memErr != nil {
				out["gpu_memory"] = memErr.Error()
			}
			if plan.Argv != nil {
				out["command"] = plan.Argv
				out["env"] = shownEnv(plan.Env)
				out["notes"] = plan.Notes
			}
			if wErr != nil {
				out["weights"] = wErr.Error()
			}
			if noUV != "" {
				out["uv"] = noUV
			}
			printHJSON(stdout, stderr, out)
			return 0
		}
		printNativePlan(stdout, id, spec, v, dir, steps, port, plan, users, tokenAsk, f.hfToken)
		if noUV != "" {
			fmt.Fprintf(stdout, "Not ready to run yet: %s\n", noUV)
		}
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
	printNativePlan(stderr, id, spec, v, dir, steps, port, plan, users, tokenAsk, f.hfToken)
	if !f.yes {
		if !o.isTTY {
			return fail(usageError{errors.New("starting it needs a yes: run it in a terminal, or add -y")})
		}
		q := "Start it?"
		if install {
			q = "Install vLLM " + v + " and start it?"
		}
		if !o.confirm(q) {
			fmt.Fprintln(stderr, "Nothing started.")
			return 1
		}
	}
	_ = localrun.Forget(e.State, spec.Name)
	sctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if install {
		if err := installVenv(sctx, dir, steps, stderr); err != nil {
			code := fail(err)
			if sctx.Err() != nil {
				return 130
			}
			return code
		}
	}
	if err := spec.MakeView(plan); err != nil {
		_ = os.RemoveAll(plan.Root)
		return fail(err)
	}
	if err := os.MkdirAll(localrun.Dir(e.State), 0o700); err != nil {
		return fail(err)
	}
	logFile := localrun.LogFile(e.State, spec.Name)
	_ = os.Remove(logFile)
	// The server holds the environment while it runs, so afk local vllm
	// rm can't take it from under it (from any state folder).
	if sctx.Err() != nil {
		_ = os.RemoveAll(plan.Root)
		fmt.Fprintln(stderr, "Nothing started.")
		return 130
	}
	hold, err := localrun.HoldVenv(data, v)
	if err != nil {
		_ = os.RemoveAll(plan.Root)
		return fail(err)
	}
	pid, ident, err := nativeStart(plan.Argv, plan.Env, logFile, hold)
	_ = hold.Close()
	if err != nil {
		if logs := localrun.NativeLogs(e.State, spec.Name, 40); logs != "" && !f.json {
			fmt.Fprintf(stderr, "Its last lines:\n%s\n", logs)
		}
		_ = os.RemoveAll(plan.Root)
		return fail(fmt.Errorf("starting vllm: %v", err))
	}
	rec := localrun.Record{Recipe: id, Name: spec.Name, Runtime: localrun.Runtime{Name: localrun.Native, Path: bin}, Image: spec.Image, Print: spec.Print, ID: localrun.NativeRef(pid, ident), Port: port, Served: spec.Served, Ctx: spec.Ctx, StartedAt: time.Now().UTC(), Again: f.again(port, ""), Keep: f.keep, Sleep: spec.Env["VLLM_SERVER_DEV_MODE"] == "1" && slices.Contains(spec.Args, "--enable-sleep-mode")}
	if err := localrun.Save(e.State, rec); err != nil {
		_ = localrun.Remove(ctx, runRunner, rec.Runtime, rec.Ref())
		_ = os.RemoveAll(plan.Root)
		return fail(err)
	}
	forgetRun(e, spec.Name)
	// Recorded: afk local vllm rm sees it from here on, and other runs
	// of this release may start.
	releaseV()
	if f.noWait && sctx.Err() == nil {
		return runDone(stdout, stderr, f.json, rec, false)
	}
	fmt.Fprintf(stderr, "Started vLLM %s (pid %d, log %s); waiting for its server at %s (up to %s)...\n", v, pid, logFile, rec.URL(), f.wait)
	wctx, cancel := context.WithTimeout(sctx, f.wait)
	defer cancel()
	last := time.Duration(0)
	err = localrun.Ready(wctx, runHTTP, rec.URL(), func() (bool, string) {
		st := localrun.Status(wctx, runRunner, rec.Runtime, rec.Ref())
		if st == "gone" {
			st = "exited"
		}
		// "unknown" is a moment AFK couldn't read the process: keep waiting.
		return st == "running" || st == "unknown", st
	}, func(d time.Duration) {
		if d-last >= time.Minute {
			last = d
			fmt.Fprintf(stderr, "  still starting (%s)\n", d.Round(time.Second))
		}
	})
	if err != nil {
		interrupted := sctx.Err() != nil
		if interrupted {
			stop()
			err = errors.New("stopped waiting")
		}
		if logs := localrun.NativeLogs(e.State, spec.Name, 40); logs != "" && !f.json {
			fmt.Fprintf(stderr, "Its last lines:\n%s\n", logs)
		}
		// A server that never came up has nothing to finish: five seconds
		// after SIGTERM it gets SIGKILL (a half-started one can hang).
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer ccancel()
		if !f.json {
			fmt.Fprintln(stderr, "Stopping vllm...")
		}
		// vLLM's own reason, read before the stop (the log stays either way).
		if cause := localrun.NativeCause(e.State, spec.Name); cause != "" {
			err = fmt.Errorf("%v; vLLM said: %s", err, cause)
		}
		if rerr := localrun.Remove(cctx, runRunner, rec.Runtime, rec.Ref()); rerr != nil && localrun.Status(context.WithoutCancel(ctx), runRunner, rec.Runtime, rec.Ref()) != "gone" {
			code := fail(fmt.Errorf("%s didn't come up: %v; AFK couldn't stop vllm either (%v), so afk local stop %s tries again (its log is at %s)", id, err, rerr, id, logFile))
			if interrupted {
				return 130
			}
			return code
		}
		_ = localrun.Forget(e.State, spec.Name)
		_ = os.RemoveAll(plan.Root)
		code := fail(fmt.Errorf("%s didn't come up: %v; vllm was stopped (its log stays at %s)", id, err, logFile))
		if interrupted {
			return 130 // Ctrl+C, as elsewhere
		}
		return code
	}
	return runDone(stdout, stderr, f.json, rec, true)
}

// installVenv makes the venv: each step in turn, output to w. A step
// that fails (or Ctrl+C) leaves no half-made venv behind.
func installVenv(ctx context.Context, dir string, steps [][]string, w io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	for _, s := range steps {
		fmt.Fprintf(w, "$ %s\n", shellJoin(s))
		if err := runRunner.Stream(ctx, w, s[0], s[1:]...); err != nil {
			_ = os.RemoveAll(dir)
			if ctx.Err() != nil {
				return errors.New("stopped installing vLLM; nothing was kept")
			}
			return fmt.Errorf("%s failed: %v; nothing was kept", filepath.Base(s[0])+" "+s[1], err)
		}
	}
	if err := localrun.MarkVenvReady(dir); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return nil
}

func printNativePlan(w io.Writer, id string, s localrun.Spec, v, dir string, steps [][]string, port int, p localrun.NativePlan, users []localrun.GPUUser, tokenAsk []string, hfTokenOK bool) {
	fmt.Fprintf(w, "Recipe %s, natively (no container)\n", id)
	fmt.Fprintf(w, "  vLLM     %s (the release in %s), in %s\n", v, s.Image[:strings.Index(s.Image, "@")], dir)
	if len(steps) > 0 {
		fmt.Fprintln(w, "  install  not here yet; AFK runs (several GB: vLLM, PyTorch, CUDA libraries; vLLM's version is pinned, its dependencies resolve now):")
		for _, st := range steps {
			fmt.Fprintf(w, "             %s\n", shellJoin(st))
		}
	}
	fmt.Fprintf(w, "  server   http://127.0.0.1:%d (loopback only)\n", port)
	if s.Served != "" {
		fmt.Fprintf(w, "  model    %s\n", s.Served)
	}
	for _, wt := range s.Weights {
		fmt.Fprintf(w, "  weights  %s@%s\n", wt.Repo, wt.Revision)
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "  note     %s\n", n)
	}
	if len(tokenAsk) > 0 {
		if hfTokenOK {
			fmt.Fprintf(w, "  token    your Hugging Face token goes to vLLM as %s\n", strings.Join(tokenAsk, ", "))
		} else {
			fmt.Fprintln(w, "  token    the recipe asks for your Hugging Face token; add --hf-token to pass it")
		}
	}
	if len(users) > 0 {
		var parts []string
		for _, u := range users {
			parts = append(parts, fmt.Sprintf("%s %d MiB", u.Name, u.MiB))
		}
		fmt.Fprintf(w, "  GPU now  %s\n", strings.Join(parts, ", "))
	}
	if p.Argv != nil {
		if e := shownEnv(p.Env); len(e) > 0 {
			fmt.Fprintf(w, "  env      %s\n", strings.Join(e, " "))
		}
		fmt.Fprintf(w, "  command  %s\n", shellJoin(p.Argv))
	}
}

// shownEnv is the environment as shown: values of token variables are
// never printed.
func shownEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if slices.Contains([]string{"HF_TOKEN", "HUGGING_FACE_HUB_TOKEN"}, k) {
			if v == "" {
				continue
			}
			v = "(your token)"
		}
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// localVLLMCmd lists the vLLM environments AFK installed, or removes one.
func localVLLMCmd(argv []string, stdout, stderr io.Writer) int {
	_, e := pullOps()
	data := config.DataDir(e.Home, e.Getenv)
	asJSON := slices.Contains(argv, "--json")
	var rest []string
	for _, a := range argv {
		switch a {
		case "--json":
		case "-h", "--help":
			fmt.Fprint(stdout, localRunUsage)
			return 0
		default:
			rest = append(rest, a)
		}
	}
	fail := func(err error, code int) int {
		fmt.Fprintf(stderr, "afk local vllm: %v\n", err)
		return code
	}
	vs := localrun.Venvs(data)
	switch {
	case len(rest) == 0:
		var names []string
		for v := range vs {
			names = append(names, v)
		}
		sort.Strings(names)
		if asJSON {
			var rows []map[string]any
			for _, v := range names {
				rows = append(rows, map[string]any{"version": v, "dir": localrun.VenvDir(data, v), "ready": vs[v], "in_use": localrun.VenvInUse(data, v)})
			}
			printHJSON(stdout, stderr, map[string]any{"schema": "afk-local-vllm/1", "venvs": rows})
			return 0
		}
		if len(names) == 0 {
			fmt.Fprintln(stdout, "No vLLM environments yet; afk local run <recipe> --native installs the one a recipe needs.")
			return 0
		}
		for _, v := range names {
			state := "ready"
			switch {
			case !vs[v]:
				state = "unfinished"
			case localrun.VenvInUse(data, v):
				state = "in use" // a server started on it still runs
			}
			fmt.Fprintf(stdout, "vLLM %-10s %-10s %s\n", v, state, localrun.VenvDir(data, v))
		}
		return 0
	case len(rest) == 2 && rest[0] == "rm":
		v := rest[1]
		if _, ok := vs[v]; !ok {
			return fail(fmt.Errorf("AFK has no vLLM %s environment", v), 1)
		}
		release, err := localrun.ClaimVenv(data, v)
		if err != nil {
			return fail(err, 1)
		}
		defer release()
		for _, rec := range localrun.Records(e.State) {
			if rec.Runtime.Name != localrun.Native || !strings.HasPrefix(rec.Runtime.Path, localrun.VenvDir(data, v)+string(filepath.Separator)) {
				continue
			}
			st := localrun.Status(context.Background(), runRunner, rec.Runtime, rec.Ref())
			if st == "exited" {
				// Workers a dead server left still run from the venv.
				_ = localrun.Remove(context.Background(), runRunner, rec.Runtime, rec.Ref())
				st = localrun.Status(context.Background(), runRunner, rec.Runtime, rec.Ref())
			}
			if st != "gone" {
				return fail(fmt.Errorf("%s may still run on vLLM %s (%s); afk local stop %s first", rec.Recipe, v, st, rec.Recipe), 1)
			}
		}
		unused, err := localrun.ClaimUnusedVenv(data, v)
		if err != nil {
			return fail(err, 1)
		}
		defer unused()
		if err := os.RemoveAll(localrun.VenvDir(data, v)); err != nil {
			return fail(err, 1)
		}
		// Its empty lock files (.lock, .inuse) stay: another AFK may have
		// one open, and a deleted lock file would split the lock in two.
		fmt.Fprintf(stdout, "Removed the vLLM %s environment.\n", v)
		return 0
	}
	return fail(usageError{errors.New("use afk local vllm, or afk local vllm rm <version>")}, 2)
}

// pathFirst puts dir first on a PATH, once: an entry already there for it
// moves to the front instead of showing twice, also when it reaches dir
// through a link (/usr/local/cuda/bin for /usr/local/cuda-12/bin). Every
// other entry stays, an empty one (the current folder) too.
func pathFirst(dir, path string) string {
	out := []string{dir}
	di, derr := os.Stat(dir)
	for _, p := range filepath.SplitList(path) {
		if p == "" {
			out = append(out, p)
			continue
		}
		if filepath.Clean(p) == dir {
			continue
		}
		if derr == nil {
			if pi, err := os.Stat(p); err == nil && os.SameFile(di, pi) {
				continue
			}
		}
		out = append(out, p)
	}
	return strings.Join(out, string(os.PathListSeparator))
}

// findCUDA is the system's CUDA toolkit for vLLM's kernel builds: the
// folder of the nvcc on PATH, else $CUDA_HOME, $CUDA_PATH, /usr/local/cuda
// or /opt/cuda ("" when there is none). An nvcc inside venv (vLLM's
// own environment) doesn't count.
func findCUDA(venv string) string {
	inVenv := func(d string) bool {
		r, err := filepath.EvalSymlinks(d)
		if err != nil {
			r = d
		}
		v, err := filepath.EvalSymlinks(venv)
		if err != nil {
			v = venv
		}
		return r == v || strings.HasPrefix(r, v+string(filepath.Separator))
	}
	if p, err := runLookPath("nvcc"); err == nil {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		if d := filepath.Dir(filepath.Dir(p)); !inVenv(d) {
			return d
		}
	}
	for _, d := range []string{os.Getenv("CUDA_HOME"), os.Getenv("CUDA_PATH"), "/usr/local/cuda", "/opt/cuda"} {
		if d == "" || inVenv(d) {
			continue
		}
		if st, err := os.Stat(filepath.Join(d, "bin", "nvcc")); err == nil && !st.IsDir() {
			return d
		}
	}
	return ""
}

// checkVLLMMemory is spec.CheckVLLMMemory on the GPUs as they are now.
// Right after AFK killed what a dead run left, the driver frees that
// memory a moment later, so a shortfall is read again for a few seconds.
func checkVLLMMemory(ctx context.Context, spec localrun.Spec, visible string, reaped bool) error {
	err := spec.CheckVLLMMemory(localrun.GPUMemory(ctx, runRunner, runLookPath), visible)
	for i := 0; reaped && err != nil && i < 20 && ctx.Err() == nil; i++ {
		time.Sleep(500 * time.Millisecond)
		err = spec.CheckVLLMMemory(localrun.GPUMemory(ctx, runRunner, runLookPath), visible)
	}
	return err
}
