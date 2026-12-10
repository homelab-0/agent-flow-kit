package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
)

// routeEngine is an engine's name as routing knows it (the probe's).
func routeEngine(name string) string {
	if name == "llama.cpp" {
		return "llamacpp"
	}
	return name
}

// routeModel is a model's name as its engine lists it to routing: Ollama
// lists a model with no tag as name:latest.
func routeModel(engine, model string) string {
	if engine == "ollama" && !strings.Contains(model, ":") {
		return model + ":latest"
	}
	return model
}

// keepLoadTime keeps how long a load AFK timed took, for routing to
// weigh a cold load; a timing that can't be kept is said and skipped.
func keepLoadTime(e localengine.Env, engine, model string, ctx int, took time.Duration, source string, stderr io.Writer) {
	if took <= 0 || engine == "" || model == "" {
		return
	}
	engine = routeEngine(engine)
	r := loadtime.Record{Engine: engine, Model: routeModel(engine, model), Ctx: ctx, Seconds: loadSecs(took), Source: source, At: time.Now().UTC()}
	if err := loadtime.Add(e.State, r); err != nil && stderr != nil {
		fmt.Fprintf(stderr, "afk: couldn't keep the load time: %v\n", err)
	}
}

// forgetLoadTimes drops a removed model's timings.
func forgetLoadTimes(e localengine.Env, engine, model string) {
	engine = routeEngine(engine)
	_ = loadtime.Forget(e.State, engine, routeModel(engine, model))
}

// runEngine is the engine a run's server is, as routing names it.
func runEngine(r localrun.Record) string {
	img := strings.ToLower(r.Image)
	switch {
	case r.Runtime.Name == localrun.Native || strings.Contains(img, "vllm"):
		return "vllm"
	case strings.Contains(img, "sglang"):
		return "sglang"
	}
	return ""
}

// keepRunLoad keeps how long a run took from start to ready.
func keepRunLoad(e localengine.Env, r localrun.Record, stderr io.Writer) {
	if r.Served == "" || r.StartedAt.IsZero() {
		return
	}
	keepLoadTime(e, runEngine(r), r.Served, r.Ctx, time.Since(r.StartedAt), "run", stderr)
}

// loadSecs is a load time in seconds to the millisecond; any load that
// took time reads as at least one.
func loadSecs(d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return max(math.Round(d.Seconds()*1000)/1000, 0.001)
}

// loadText says what AFK's load timings of a model say.
func loadText(e loadtime.Estimate) string {
	n := "the one load AFK timed here"
	if e.N > 1 {
		n = fmt.Sprintf("the median of the last %d loads AFK timed here", e.N)
	}
	return loadtime.Text(e.Seconds) + " (" + n + ", latest " + e.At.Local().Format("2006-01-02") + ")"
}
