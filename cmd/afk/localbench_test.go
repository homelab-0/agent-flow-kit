package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localbench"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
)

// fakeBench stands in for the bench itself and keeps what it was asked.
func fakeBench(t *testing.T) *[]localbench.Target {
	t.Helper()
	var asked []localbench.Target
	old := benchRun
	benchRun = func(_ context.Context, _ *http.Client, tg localbench.Target, o localbench.Options, p localbench.Progress) (localbench.Result, error) {
		asked = append(asked, tg)
		p("run 1 of 1")
		return localbench.Result{PromptTokens: o.Prompt, PromptTPS: 2000, GenTokens: o.Gen, DecodeTPS: 61.5, From: "engine", WarmupLoadMS: 4200,
			Samples: []localbench.Sample{{PromptTokens: o.Prompt, PromptMS: 2000, GenTokens: o.Gen, GenMS: 4000}}}, nil
	}
	t.Cleanup(func() { benchRun = old })
	return &asked
}

func TestLocalBenchOllama(t *testing.T) {
	asked := fakeBench(t)
	fo, url := newFakeOllama(t)
	fo.have["qwen3:8b"] = true
	in := ollamaPacman()
	in.URL = url
	in.Models = []string{"qwen3:8b"}
	f := setupPull(t, in)
	// AFK checked it at 40K: the bench runs at that context.
	saveCheck(f.e, modelCheck{Engine: "ollama", Model: "qwen3:8b", Ctx: 40960, At: time.Now()})
	out, errb, code := runLocal("bench", "qwen3:8b", "--runs", "1")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	if len(*asked) != 1 || (*asked)[0].Kind != localbench.Ollama || (*asked)[0].Ctx != 40960 || (*asked)[0].Model != "qwen3:8b" {
		t.Fatalf("asked %+v", *asked)
	}
	if !strings.Contains(out, "qwen3:8b: 62 tok/s writing, 2000 tok/s reading a 4000-token prompt") || !strings.Contains(out, "40K context") {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(errb, "· run 1 of 1") {
		t.Errorf("progress %q", errb)
	}
	// Ollama loaded it for the warm-up and said how long that took.
	if lt := loadtime.Read(f.e.State); len(lt) != 1 || lt[0].Seconds != 4.2 || lt[0].Source != "bench" || lt[0].Model != "qwen3:8b" {
		t.Errorf("load times %+v", lt)
	}
	if !strings.Contains(out, "Loading it took about 4 s") {
		t.Errorf("out %q", out)
	}
	bs := readBenches(f.e)
	if len(bs) != 1 || bs[0].DecodeTPS != 61.5 || bs[0].Engine != "ollama" {
		t.Fatalf("kept %+v", bs)
	}
	// pulled shows it, and the engine rows too.
	out, _, _ = runLocal("pulled")
	if !strings.Contains(out, "speed: 62 tok/s writing") {
		t.Errorf("pulled %q", out)
	}
	if s := engineSpeeds(f.e, in); len(s) != 1 || !strings.HasPrefix(s[0], "qwen3:8b: 62 tok/s") {
		t.Errorf("speeds %v", s)
	}
	// A model Ollama already had: a few milliseconds of load_duration is
	// no load, and nothing is kept.
	fo.loaded["qwen3:8b"] = true
	old := benchRun
	benchRun = func(ctx context.Context, c *http.Client, tg localbench.Target, o localbench.Options, p localbench.Progress) (localbench.Result, error) {
		r, err := old(ctx, c, tg, o, p)
		r.WarmupLoadMS = 12
		return r, err
	}
	if _, _, code := runLocal("bench", "qwen3:8b", "--runs", "1"); code != 0 {
		t.Fatal("bench of a loaded model")
	}
	benchRun = old
	if lt := loadtime.Read(f.e.State); len(lt) != 1 {
		t.Errorf("kept a load for a model Ollama had: %+v", lt)
	}
	delete(fo.loaded, "qwen3:8b")
	// A second bench replaces the first.
	if _, _, code := runLocal("bench", "qwen3:8b", "--json"); code != 0 || len(readBenches(f.e)) != 1 {
		t.Fatalf("second bench %d %d", code, len(readBenches(f.e)))
	}
	// Without a check, the context is just enough for the prompt.
	saveCheck(f.e, modelCheck{Engine: "ollama", Model: "qwen3:8b"})
	if _, _, code := runLocal("bench", "qwen3:8b", "--prompt", "1000", "--tokens", "100"); code != 0 || (*asked)[3].Ctx != 1000+100+512 {
		t.Fatalf("ctx %d %+v", code, (*asked)[3])
	}
}

func TestLocalBenchPicksAndRefuses(t *testing.T) {
	asked := fakeBench(t)
	_, url := newFakeOllama(t)
	in := ollamaPacman()
	in.URL = url
	in.Models = []string{"a:1", "b:2"}
	f := setupPull(t, in)
	f.tty = false
	// Nobody to ask: the models are named.
	if _, errb, code := runLocal("bench", "--engine", "ollama"); code != 2 || !strings.Contains(errb, "a:1, b:2") {
		t.Fatalf("no tty %d %q", code, errb)
	}
	f.tty = true
	old := benchStdin
	benchStdin = strings.NewReader("2\n")
	t.Cleanup(func() { benchStdin = old })
	if out, errb, code := runLocal("bench", "--engine", "ollama"); code != 0 || (*asked)[0].Model != "b:2" {
		t.Fatalf("pick %d %q %q", code, out, errb)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"bench"}, "name a model"},
		{[]string{"bench", "x", "y"}, "name one model"},
		{[]string{"bench", "x:1", "--runs", "99"}, "--runs is 99"},
		{[]string{"bench", "x:1", "--tokens", "abc"}, "isn't a number"},
		{[]string{"bench", "x", "--engine", "llama.cpp"}, "llama.cpp isn't running"},
	} {
		if _, errb, code := runLocal(c.args...); code == 0 || !strings.Contains(errb, c.want) {
			t.Errorf("%v: %d %q", c.args, code, errb)
		}
	}
}

func TestLocalBenchRecipe(t *testing.T) {
	asked := fakeBench(t)
	f, c := setupRun(t)
	// A recipe that isn't running says how to start it.
	if _, errb, code := runLocal("bench", "model-vllm"); code != 1 || !strings.Contains(errb, "afk local run model-vllm starts it") {
		t.Fatalf("not running %d %q", code, errb)
	}
	rec := localrun.Record{Recipe: "model-vllm", Name: "afk-model-vllm-1", Runtime: localrun.Runtime{Name: "docker", Path: "/usr/bin/docker"}, Port: 8123, Served: "model-afk"}
	_ = localrun.Save(f.e.State, rec)
	if _, errb, code := runLocal("bench", "model-vllm"); code != 1 || !strings.Contains(errb, "afk local run model-vllm starts it again") {
		t.Fatalf("stopped %d %q", code, errb)
	}
	c.running[rec.Name] = true
	out, errb, code := runLocal("bench", "model-vllm")
	if code != 0 {
		t.Fatalf("exit %d %q %q", code, out, errb)
	}
	if g := (*asked)[0]; g.Kind != localbench.OpenAI || g.Base != "http://127.0.0.1:8123" || g.Model != "model-afk" {
		t.Fatalf("asked %+v", g)
	}
	bs := readBenches(f.e)
	if len(bs) != 1 || bs[0].Recipe != "model-vllm" || bs[0].Engine != "run" {
		t.Fatalf("kept %+v", bs)
	}
	// The Models view shows it in place of the registry's figure.
	rep := &localmodels.Report{Groups: []localmodels.Group{{Fits: []localmodels.Fit{{Key: "model-vllm", TPS: 40, SpeedFrom: "measured in the catalog's run on this card"}, {Key: "other", TPS: 10}}}}}
	applyBenches(rep, bs, nil)
	// Under the same key another catalog's recipe runs another image:
	// the speed isn't its.
	img, other := "vllm/vllm-openai:v1@sha256:aa", "vllm/vllm-openai:v1@sha256:bb"
	withImg := append([]benchRecord{}, bs...)
	withImg[0].Image = img
	for _, tc := range []struct {
		image string
		shown bool
	}{{img, true}, {other, false}} {
		r2 := &localmodels.Report{Groups: []localmodels.Group{{Fits: []localmodels.Fit{{Key: "model-vllm", TPS: 40}}}}}
		applyBenches(r2, withImg, &localmodels.Catalog{Recipes: map[string]localmodels.Recipe{"model-vllm": {Launch: localmodels.Launch{Image: &tc.image}}}})
		if r2.Groups[0].Fits[0].Measured != tc.shown {
			t.Errorf("recipe image %s: measured %v", tc.image, r2.Groups[0].Fits[0].Measured)
		}
	}
	// Two recipes can share an image: with a fingerprint on the record
	// the speed shows only on the recipe that was timed.
	timed := localmodels.Recipe{Model: "m", Weights: "w-a", Launch: localmodels.Launch{Image: &img}}
	sameImage := timed
	sameImage.Weights = "w-b"
	withPrint := append([]benchRecord{}, withImg...)
	withPrint[0].Print = timed.Fingerprint()
	for _, tc := range []struct {
		r     localmodels.Recipe
		shown bool
	}{{timed, true}, {sameImage, false}} {
		r2 := &localmodels.Report{Groups: []localmodels.Group{{Fits: []localmodels.Fit{{Key: "model-vllm", TPS: 40}}}}}
		applyBenches(r2, withPrint, &localmodels.Catalog{Recipes: map[string]localmodels.Recipe{"model-vllm": tc.r}})
		if r2.Groups[0].Fits[0].Measured != tc.shown {
			t.Errorf("recipe weights %s: measured %v", tc.r.Weights, r2.Groups[0].Fits[0].Measured)
		}
	}
	got := rep.Groups[0].Fits
	if !got[0].Measured || got[0].TPS != 61.5 || got[0].PromptTPS != 2000 || !strings.Contains(got[0].SpeedFrom, "measured on this PC") || !strings.Contains(got[0].SpeedFrom, "catalog's figure was 40 tok/s") {
		t.Errorf("fit %+v", got[0])
	}
	if got[1].Measured || got[1].TPS != 10 {
		t.Errorf("other fit changed: %+v", got[1])
	}
	var v map[string]any
	out, _, _ = runLocal("bench", "model-vllm", "--json")
	if json.Unmarshal([]byte(out), &v) != nil || v["schema"] != "afk-local-bench/1" {
		t.Errorf("json %q", out)
	}
}

func TestLocalBenchLockLatestAndRm(t *testing.T) {
	asked := fakeBench(t)
	fo, url := newFakeOllama(t)
	fo.have["qwen3:latest"] = true
	in := ollamaPacman()
	in.URL = url
	f := setupPull(t, in)
	// Another bench or load holds the model: refused, not waited on.
	release, err := claimModelUse(f.e)
	if err != nil {
		t.Fatal(err)
	}
	if _, errb, code := runLocal("bench", "qwen3"); code != 1 || !strings.Contains(errb, "another afk local bench or load") {
		t.Fatalf("busy %d %q", code, errb)
	}
	if _, errb, code := runLocal("load", "qwen3:latest", "-y"); code != 1 || !strings.Contains(errb, "another afk local bench or load") {
		t.Fatalf("load while busy %d %q", code, errb)
	}
	release()
	// An untagged name is kept as Ollama lists it.
	if _, errb, code := runLocal("bench", "qwen3"); code != 0 || (*asked)[0].Model != "qwen3:latest" {
		t.Fatalf("latest %d %q %+v", code, errb, *asked)
	}
	if bs := readBenches(f.e); len(bs) != 1 || bs[0].Model != "qwen3:latest" {
		t.Fatalf("kept %+v", bs)
	}
	// rm forgets the bench with the model.
	if _, errb, code := runLocal("rm", "qwen3:latest", "-y"); code != 0 {
		t.Fatalf("rm %d %q", code, errb)
	}
	if bs := readBenches(f.e); len(bs) != 0 {
		t.Fatalf("bench outlived the model: %+v", bs)
	}
}

func TestPinnedForGood(t *testing.T) {
	if !pinnedForGood("2318-08-10T00:00:00.123456789Z") || pinnedForGood(time.Now().Add(5*time.Minute).Format(time.RFC3339Nano)) || pinnedForGood("") {
		t.Fatal("pinned")
	}
}

func TestSaveBenchRecipeByRecipe(t *testing.T) {
	f := setupPull(t, ollamaPacman())
	// A recipe's served name changed: the new bench replaces the old.
	if err := saveBench(f.e, benchRecord{Engine: "run", Model: "old-name", Recipe: "a/b/c", Result: localbench.Result{DecodeTPS: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := saveBench(f.e, benchRecord{Engine: "run", Model: "new-name", Recipe: "a/b/c", Result: localbench.Result{DecodeTPS: 20}}); err != nil {
		t.Fatal(err)
	}
	// An engine's model is kept apart by name.
	_ = saveBench(f.e, benchRecord{Engine: "ollama", Model: "x:latest", Result: localbench.Result{DecodeTPS: 5}})
	_ = saveBench(f.e, benchRecord{Engine: "ollama", Model: "y:latest", Result: localbench.Result{DecodeTPS: 6}})
	bs := readBenches(f.e)
	if len(bs) != 3 || benchOf(bs, "run", "", "a/b/c").DecodeTPS != 20 {
		t.Fatalf("kept %+v", bs)
	}
}

// A recipe's bench shows wherever recipes are listed: pulled lists every
// one, and a run's row and the web view carry its speed.
func TestRecipeBenchesShown(t *testing.T) {
	f := setupPull(t, ollamaPacman())
	_ = saveBench(f.e, benchRecord{Engine: "run", Model: "m", Recipe: "nvidia/rtx-2080-8gb/x", Result: localbench.Result{DecodeTPS: 450}})
	_ = saveBench(f.e, benchRecord{Engine: "ollama", Model: "x:latest", Result: localbench.Result{DecodeTPS: 5}})
	sp := recipeSpeeds(f.e)
	if len(sp) != 1 || !strings.Contains(sp["nvidia/rtx-2080-8gb/x"], "450") {
		t.Fatalf("speeds %v", sp)
	}
	v := pulledReport(context.Background(), f.e)
	if len(v.RecipeBenches) != 1 || v.RecipeBenches[0].Recipe != "nvidia/rtx-2080-8gb/x" {
		t.Fatalf("pulled recipe benches %+v", v.RecipeBenches)
	}
}

func TestPickModelStopsOnCancel(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := pickModel(ctx, io.Discard, r, "Ollama", []string{"a"})
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("picker kept waiting after Ctrl+C")
	}
	if got, err := pickModel(context.Background(), io.Discard, strings.NewReader("1\n"), "Ollama", []string{"a"}); err != nil || got != "a" {
		t.Fatalf("pick %q %v", got, err)
	}
}
