package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

type fakeContainers struct {
	mu      sync.Mutex
	calls   [][]string
	running map[string]bool
	env     map[string][]string // extra env per verb
}

func (c *fakeContainers) runner() localrun.Runner {
	var r localrun.Runner
	r = localrun.Runner{
		OutEnv: func(ctx context.Context, env []string, bin string, args ...string) ([]byte, error) {
			c.mu.Lock()
			if c.env == nil {
				c.env = map[string][]string{}
			}
			c.env[args[0]] = env
			c.mu.Unlock()
			return r.Out(ctx, bin, args...)
		},
		Out: func(_ context.Context, bin string, args ...string) ([]byte, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.calls = append(c.calls, append([]string{filepath.Base(bin)}, args...))
			switch args[0] {
			case "info":
				return []byte("29.1.0\n"), nil
			case "run":
				for i, a := range args {
					if a == "--name" {
						c.running[args[i+1]] = true
					}
				}
				return []byte("c0ffee\n"), nil
			case "inspect":
				if c.running[c.ref(args[len(args)-1])] {
					return []byte("running\n"), nil
				}
				return nil, errors.New("no such container")
			case "rm":
				delete(c.running, c.ref(args[len(args)-1]))
				return nil, nil
			case "logs":
				return []byte("INFO loading\n"), nil
			}
			return nil, errors.New("unexpected " + args[0])
		},
		Stream: func(_ context.Context, w io.Writer, bin string, args ...string) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.calls = append(c.calls, append([]string{filepath.Base(bin)}, args...))
			return nil
		},
	}
	return r
}

// ref is the name behind the ID run gives back (c0ffee: the last one
// started), or the name itself.
func (c *fakeContainers) ref(x string) string {
	if x != "c0ffee" {
		return x
	}
	for i := len(c.calls) - 1; i >= 0; i-- {
		if a := c.calls[i]; len(a) > 1 && a[1] == "run" {
			for j, v := range a {
				if v == "--name" {
					return a[j+1]
				}
			}
		}
	}
	return x
}

func (c *fakeContainers) called(verb string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range c.calls {
		if len(x) > 1 && x[1] == verb {
			return x
		}
	}
	return nil
}

func setupRun(t *testing.T) (*fakeEngines, *fakeContainers) {
	t.Helper()
	// The machine's own docker settings don't reach the fakes.
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("CONTAINER_HOST", "")
	t.Setenv("CONTAINER_CONNECTION", "")
	f := setupPull(t)
	const launch = `{"backend":"nvidia","cards":1,"ctx":65536,"image":"vllm/vllm-openai:v0.30.0@sha256:0a51ea5b4ae2aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","port":8000,
		"entrypoint":"vllm","args":["serve","org/model","--served-model-name","model-afk","--host","0.0.0.0","--port","8000"],
		"env":{"HF_HUB_OFFLINE":"1"},"flags":["--ipc host","--network host"],
		"weights":{"repo":"org/model","revision":"0123456789abcdef0123456789abcdef01234567","at":"/root/.cache/huggingface","layout":"hub"}}`
	var r localmodels.Recipe
	if err := json.Unmarshal([]byte(`{"card":"rtx-5090-32gb","engine":"vllm","launch":`+launch+`}`), &r); err != nil {
		t.Fatal(err)
	}
	cat := &localmodels.Catalog{Recipes: map[string]localmodels.Recipe{"model-vllm": r}}
	pullCatalog = func(context.Context) *localmodels.Catalog { return cat }
	c := &fakeContainers{running: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"model-afk"}]}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	oldR, oldL, oldH := runRunner, runLookPath, runHTTP
	runRunner = c.runner()
	runLookPath = func(n string) (string, error) {
		if n == "docker" {
			return "/usr/bin/docker", nil
		}
		return "", errors.New("not found")
	}
	// Every server the run waits on answers from the fake.
	runHTTP = &http.Client{Transport: rewrite{u.Host}}
	t.Cleanup(func() { runRunner, runLookPath, runHTTP = oldR, oldL, oldH })
	return f, c
}

type rewrite struct{ host string }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.host
	return http.DefaultTransport.RoundTrip(req)
}

func markPulled(t *testing.T, f *fakeEngines) {
	t.Helper()
	s := modelStore(f.e)
	dir := s.SnapshotDir("org/model", "0123456789abcdef0123456789abcdef01234567")
	b, _ := json.Marshal([]map[string]any{{"repo": "org/model", "revision": "0123456789abcdef0123456789abcdef01234567", "files": []any{}, "bytes": 1, "dir": dir, "for": []string{"model-vllm"}, "complete": []string{"model-vllm"}}})
	if err := os.MkdirAll(filepath.Dir(s.Index), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Index, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalRunRecipe(t *testing.T) {
	f, c := setupRun(t)
	if _, errb, code := runLocal("run", "model-vllm", "-y"); code != 1 || !strings.Contains(errb, "afk local pull model-vllm") {
		t.Fatalf("unpulled: %d %q", code, errb)
	}
	// A dry run still shows the plan, and says what's missing.
	if out, errb, code := runLocal("run", "model-vllm", "--dry-run"); code != 0 || !strings.Contains(out, "Recipe model-vllm") || !strings.Contains(out, "Not ready to run yet") {
		t.Fatalf("unpulled dry run: %d %q %q", code, out, errb)
	}
	markPulled(t, f)
	out, errb, code := runLocal("run", "model-vllm", "--dry-run")
	if code != 0 || !strings.Contains(out, "--publish 127.0.0.1:") || !strings.Contains(out, "/hub/models--org--model:/root/.cache/huggingface/hub/models--org--model:ro") || !strings.Contains(out, "left out --network host") {
		t.Fatalf("dry run %d %q %q", code, out, errb)
	}
	if c.called("run") != nil {
		t.Fatal("a dry run started a container")
	}
	out, errb, code = runLocal("run", "model-vllm", "-y")
	if code != 0 || !strings.Contains(out, "model-vllm is up at http://127.0.0.1:") || !strings.Contains(out, "model model-afk") {
		t.Fatalf("run %d %q %q", code, out, errb)
	}
	run := strings.Join(c.called("run"), " ")
	for _, w := range []string{"--gpus all", "--shm-size 16g", "--env HF_HUB_OFFLINE=1", "--label afk.recipe=model-vllm", "--entrypoint vllm"} {
		if !strings.Contains(run, w) {
			t.Errorf("missing %q in %s", w, run)
		}
	}
	if strings.Contains(run, "--network") || strings.Contains(run, "--ipc") {
		t.Errorf("kept --network: %s", run)
	}
	if c.called("pull") == nil {
		t.Error("the image wasn't pulled first")
	}
	recs := localrun.Records(f.e.State)
	if len(recs) != 1 || recs[0].Served != "model-afk" {
		t.Fatalf("records %+v", recs)
	}
	if urls := localRunURLs(f.e.State); len(urls) != 1 || urls[0] != recs[0].URL() {
		t.Errorf("routing urls %v", urls)
	}
	out, _, _ = runLocal("ps")
	if !strings.Contains(out, "model-vllm  running") {
		t.Errorf("ps %q", out)
	}
	if _, errb, code := runLocal("run", "model-vllm", "-y"); code != 1 || !strings.Contains(errb, "already there (running)") {
		t.Errorf("twice: %d %q", code, errb)
	}
	if out, errb, code := runLocal("stop", "model-vllm"); code != 0 || !strings.Contains(out, "Stopped and removed afk-model-vllm-") {
		t.Errorf("stop %d %q %q", code, out, errb)
	}
	if len(localrun.Records(f.e.State)) != 0 {
		t.Error("the record stayed")
	}
	// A container that went away by itself: stop says so.
	_ = localrun.Save(f.e.State, localrun.Record{Recipe: "model-vllm", Name: "afk-model-vllm-gone", Runtime: localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}, Port: 8000})
	if out, errb, code := runLocal("stop", "model-vllm"); code != 0 || !strings.Contains(out, "was already gone") {
		t.Errorf("stop gone %d %q %q", code, out, errb)
	}
	if _, errb, code := runLocal("stop", "model-vllm"); code != 1 || !strings.Contains(errb, "started no container") {
		t.Errorf("stop again %d %q", code, errb)
	}
}

func TestLocalRunRefusesUnsafeRecipe(t *testing.T) {
	f, _ := setupRun(t)
	markPulled(t, f)
	cat := pullCatalog(context.Background())
	r := cat.Recipes["model-vllm"]
	r.Launch.Flags = []string{"--privileged"}
	cat.Recipes["model-vllm"] = r
	if _, errb, code := runLocal("run", "model-vllm", "-y"); code != 1 || !strings.Contains(errb, `AFK won't run model-vllm: it asks for "--privileged"`) {
		t.Errorf("%d %q", code, errb)
	}
}

// A dry run changes nothing, even with a stopped container of the
// recipe around; the token reaches the image only with --hf-token.
func TestLocalRunDryRunAndToken(t *testing.T) {
	f, c := setupRun(t)
	markPulled(t, f)
	cat := pullCatalog(context.Background())
	r := cat.Recipes["model-vllm"]
	r.Launch.Env = map[string]string{"HF_TOKEN": "${HF_TOKEN:-}"}
	cat.Recipes["model-vllm"] = r
	name := localrun.ContainerName("model-vllm")
	c.running[name] = true // there, as far as inspect says
	_ = localrun.Save(f.e.State, localrun.Record{Recipe: "model-vllm", Name: name, Runtime: localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}, Port: 8000})
	if _, errb, code := runLocal("run", "model-vllm", "--dry-run"); code != 1 || !strings.Contains(errb, "already there (running)") {
		t.Fatalf("%d %q", code, errb)
	}
	if c.called("rm") != nil || len(localrun.Records(f.e.State)) != 1 {
		t.Error("a dry run removed something")
	}
	_ = localrun.Forget(f.e.State, name)
	delete(c.running, name)
	t.Setenv("HF_TOKEN", "hf_secret")
	out, _, code := runLocal("run", "model-vllm", "--dry-run")
	if code != 0 || !strings.Contains(out, "left out: the image would get your Hugging Face token") || strings.Contains(out, "--env HF_TOKEN") {
		t.Errorf("without --hf-token: %q", out)
	}
	out, _, _ = runLocal("run", "model-vllm", "--dry-run", "--hf-token")
	if !strings.Contains(out, "--env HF_TOKEN") || strings.Contains(out, "hf_secret") {
		t.Errorf("with --hf-token: %q", out)
	}
}

// The token goes to the container program's own environment for the
// start, never into AFK's.
func TestLocalRunTokenChildOnly(t *testing.T) {
	f, c := setupRun(t)
	markPulled(t, f)
	cat := pullCatalog(context.Background())
	r := cat.Recipes["model-vllm"]
	r.Launch.Env = map[string]string{"HF_TOKEN": "${HF_TOKEN:-}"}
	cat.Recipes["model-vllm"] = r
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "hf_secret")
	if _, errb, code := runLocal("run", "model-vllm", "-y", "--hf-token"); code != 0 {
		t.Fatalf("run %d %q", code, errb)
	}
	if env := strings.Join(c.env["run"], " "); env != "HF_TOKEN=hf_secret" {
		t.Errorf("run env %q", env)
	}
	if v := os.Getenv("HF_TOKEN"); v != "" {
		t.Errorf("AFK's own HF_TOKEN became %q", v)
	}
}

// Weights a recipe names by branch are pinned to the commit AFK pulled.
func TestWeightsPulledPinsBranch(t *testing.T) {
	f, _ := setupRun(t)
	s := modelStore(f.e)
	rev := "0123456789abcdef0123456789abcdef01234567"
	b, _ := json.Marshal([]map[string]any{{"repo": "org/model", "revision": rev, "ref": "main", "files": []any{}, "bytes": 1, "dir": s.SnapshotDir("org/model", rev), "for": []string{"x"}, "complete": []string{"x"}}})
	_ = os.MkdirAll(filepath.Dir(s.Index), 0o700)
	if err := os.WriteFile(s.Index, b, 0o600); err != nil {
		t.Fatal(err)
	}
	spec := localrun.Spec{Recipe: "x", Weights: []localstore.WeightSet{{Repo: "org/model", Revision: "main"}}}
	if err := weightsPulled(s, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Weights[0].Revision != rev {
		t.Errorf("revision %q", spec.Weights[0].Revision)
	}
}

func TestRunFlagsRunOnly(t *testing.T) {
	if f, err := parseRunFlags([]string{"r", "--hf-token=false"}); err != nil || f.hfToken {
		t.Errorf("--hf-token=false: %+v %v", f, err)
	}
	if f, err := parseRunFlags([]string{"r", "--hf-token"}); err != nil || !f.hfToken {
		t.Errorf("--hf-token: %+v %v", f, err)
	}
	if _, err := parseRunFlags([]string{"r", "--hf-token=maybe"}); err == nil {
		t.Error("--hf-token=maybe passed")
	}
	setupRun(t)
	if _, errb, code := runLocal("stop", "model-vllm", "--dry-run"); code != 2 || !strings.Contains(errb, "--dry-run is for afk local run") {
		t.Errorf("stop --dry-run: %d %q", code, errb)
	}
}

func TestCoversNeedsTheFiles(t *testing.T) {
	en := localstore.Entry{Files: []localstore.HFFile{{Path: "a"}}, For: []string{"other"}}
	if covers(en, localstore.WeightSet{}, "mine") {
		t.Error("another recipe's pull covered a whole-repo set")
	}
	if !covers(en, localstore.WeightSet{Files: []string{"a"}}, "mine") {
		t.Error("a pull with the file didn't cover it")
	}
	if covers(en, localstore.WeightSet{Files: []string{"a", "b"}}, "mine") {
		t.Error("a pull missing a file covered it")
	}
	part := localstore.Entry{Files: []localstore.HFFile{{Path: "a"}}, For: []string{"mine"}}
	if covers(part, localstore.WeightSet{}, "mine") {
		t.Error("a whole-repo pull that stopped partway covered the recipe")
	}
	part.Complete = []string{"mine"}
	if !covers(part, localstore.WeightSet{}, "mine") {
		t.Error("a finished whole-repo pull didn't cover the recipe")
	}
}

// A container a failed start left that AFK can't remove is named in the
// error; one that is gone isn't.
func TestLeftContainer(t *testing.T) {
	old := runRunner
	t.Cleanup(func() { runRunner = old })
	there := true
	runRunner = localrun.Runner{Out: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "rm":
			return nil, errors.New("container is running")
		case "inspect":
			if there {
				return []byte("running\n"), nil
			}
			return nil, errors.New("no such container")
		}
		return nil, nil
	}}
	rt := localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}
	base := errors.New("start failed")
	if err := leftContainer(context.Background(), rt, "afk-x", base); !errors.Is(err, base) || !strings.Contains(err.Error(), "docker rm -f afk-x") {
		t.Errorf("left: %v", err)
	}
	there = false
	if err := leftContainer(context.Background(), rt, "afk-x", base); err != base {
		t.Errorf("gone: %v", err)
	}
}

// local.vllm_sleep starts a vLLM recipe in sleep mode, and its record
// says so.
func TestLocalRunSleepMode(t *testing.T) {
	f, c := setupRun(t)
	markPulled(t, f)
	old := vllmSleepOn
	vllmSleepOn = func() bool { return true }
	t.Cleanup(func() { vllmSleepOn = old })
	if _, errb, code := runLocal("run", "model-vllm", "-y"); code != 0 {
		t.Fatalf("run: %s", errb)
	}
	run := strings.Join(c.called("run"), " ")
	if !strings.Contains(run, "--enable-sleep-mode") || !strings.Contains(run, "--env VLLM_SERVER_DEV_MODE=1") {
		t.Errorf("run %s", run)
	}
	if recs := localrun.Records(f.e.State); len(recs) != 1 || !recs[0].Sleep {
		t.Errorf("records %+v", recs)
	}
}
