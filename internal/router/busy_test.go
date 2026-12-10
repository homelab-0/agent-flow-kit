package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// Other programs keeping the GPU busy: local work goes elsewhere when
// something else can take it, and runs here, saying so, when nothing
// can. A cold model that may not fit in what they leave is used last,
// and never held back when you picked it.
func TestBusyGate(t *testing.T) {
	const url = "http://127.0.0.1:11434"
	probe := &Probe{
		Harnesses: map[string]HarnessState{"claude": {Installed: true}},
		Pools:     map[string]Pool{LocalPool: localPool([]LocalEngine{{}})},
		Local: []LocalEngine{{Engine: "ollama", URL: url, Models: []string{"big:70b", "small:8b"},
			State: "idle", LoadedRead: true, Sizes: map[string]int64{"big:70b": 40 << 30, "small:8b": 5 << 30}}},
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	stage, risk, _ := TaskRoute("coding", "balanced")
	sel := func(model string, pinned bool) Route {
		return r.Select(Input{Stage: stage, Risk: risk, Surfaces: []string{"code"}, OnlyPool: LocalPool, Pinned: pinned,
			KeepModel: func(m, _ string) bool { return model == "" || m == model }})
	}
	// Nothing read: as before.
	if rt := sel("big:70b", false); rt.IsFallback() || rt.LocalBusy != "" || rt.LocalPassedOver != "" {
		t.Fatalf("unread: %+v", rt)
	}
	// Busy, nothing else: runs here and says so.
	probe.LocalBusy = &GPUBusy{Util: 78, UtilKnown: true, Why: "game.exe 78%"}
	rt := sel("small:8b", false)
	if rt.IsFallback() || !strings.Contains(rt.LocalBusy, "78% busy with other programs (game.exe 78%)") {
		t.Fatalf("busy: %+v", rt)
	}
	// Busy below the line: nothing said.
	probe.LocalBusy = &GPUBusy{Util: BusyUtil, UtilKnown: true}
	if rt := sel("small:8b", false); rt.LocalBusy != "" {
		t.Errorf("at the line: %q", rt.LocalBusy)
	}
	// Too big for the room other programs leave: last of all, said.
	probe.LocalBusy = &GPUBusy{Room: 20 << 30, RoomKnown: true, Total: 48 << 30}
	rt = sel("big:70b", false)
	if rt.IsFallback() || !strings.Contains(rt.LocalBusy, "big:70b may not fit now: it needs at least 44 GB and other programs leave 20 GB") {
		t.Fatalf("too big: %+v", rt)
	}
	// Passed over for one that fits, and said.
	rt = sel("", false)
	if rt.Model != "small:8b" || rt.LocalBusy != "" || !strings.Contains(rt.LocalPassedOver, "big:70b may not fit now") {
		t.Fatalf("both: %+v", rt)
	}
	// Bigger than the GPU: the engine splits it with system memory
	// anyway, so other programs aren't why.
	probe.LocalBusy = &GPUBusy{Room: 20 << 30, RoomKnown: true, Total: 24 << 30}
	if rt := sel("big:70b", false); rt.LocalBusy != "" {
		t.Errorf("bigger than the GPU: %+v", rt)
	}
	probe.LocalBusy = &GPUBusy{Room: 20 << 30, RoomKnown: true, Total: 48 << 30}
	if rt := sel("small:8b", false); rt.IsFallback() || rt.Model != "small:8b" {
		t.Errorf("small one: %+v", rt)
	}
	// Picked by you: loaded anyway.
	if rt := sel("big:70b", true); rt.IsFallback() {
		t.Errorf("pinned: %+v", rt)
	}
	// Loaded already: no load to fit.
	probe.Local[0].Loaded = []string{"big:70b"}
	if rt := sel("big:70b", false); rt.IsFallback() {
		t.Errorf("warm: %+v", rt)
	}
	// Room unknown: not judged.
	probe.Local[0].Loaded = nil
	probe.LocalBusy = &GPUBusy{Util: 5, UtilKnown: true}
	if rt := sel("big:70b", false); rt.IsFallback() {
		t.Errorf("room unknown: %+v", rt)
	}
	// A vLLM server AFK put to sleep: waking takes back what sleeping
	// freed, judged as such (no tenth on top).
	probe.Local[0] = LocalEngine{Engine: "vllm", URL: url, Models: []string{"small:8b"}, State: "sleeping", LoadedRead: true, WakeNeed: 21 << 30}
	probe.LocalBusy = &GPUBusy{Room: 20 << 30, RoomKnown: true, Total: 32 << 30}
	if rt := sel("small:8b", false); rt.IsFallback() || !strings.Contains(rt.LocalBusy, "small:8b may not fit now: waking it takes back 21 GB and other programs leave 20 GB") {
		t.Errorf("asleep, no room: %+v", rt)
	}
	probe.Local[0].WakeNeed = 19 << 30
	if rt := sel("small:8b", false); rt.LocalBusy != "" {
		t.Errorf("asleep, room: %+v", rt)
	}
}

func TestGPUBusyText(t *testing.T) {
	var b *GPUBusy
	if b.Busy() || b.BusyText() != "" || b.tooBig(1<<30) != "" {
		t.Error("nil busy")
	}
	b = &GPUBusy{Util: 31, UtilKnown: true}
	if b.BusyText() != "the GPU is 31% busy with other programs" {
		t.Errorf("%q", b.BusyText())
	}
}

// A vLLM server in sleep mode routes as cold, its engine as sleeping.
func TestVLLMAsleep(t *testing.T) {
	asleep, broken := true, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken && r.URL.Path == "/is_sleeping" {
			w.WriteHeader(500)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"model-afk","owned_by":"vllm"}]}`)
		case "/is_sleeping":
			_, _ = io.WriteString(w, `{"is_sleeping":`+strconv.FormatBool(asleep)+`}`)
		case "/v1/messages":
			w.WriteHeader(400)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// Not AFK's to wake: passed over.
	if got, _, _, _ := probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{srv.URL}}); len(got) != 0 {
		t.Fatalf("someone else's: %+v", got)
	}
	wake := func(string) bool { return true }
	need := func(string) int64 { return 7 << 30 }
	got, _, _, _ := probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{srv.URL}, CanWake: wake, WakeNeed: need})
	if len(got) != 1 || got[0].State != "sleeping" || !got[0].LoadedRead || len(got[0].Loaded) != 0 || got[0].WakeNeed != 7<<30 {
		t.Fatalf("asleep: %+v", got)
	}
	asleep = false
	got, _, _, _ = probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{srv.URL}})
	if len(got) != 1 || got[0].State == "sleeping" || len(got[0].Loaded) != 1 {
		t.Fatalf("awake: %+v", got)
	}
	// A failed read: whether its model is in memory isn't known.
	broken = true
	got, _, _, _ = probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{srv.URL}})
	if len(got) != 1 || got[0].State == "sleeping" || got[0].LoadedRead {
		t.Fatalf("unknown: %+v", got)
	}
	// No sleep endpoint (404): an ordinary server, awake.
	broken = false
	srv.Close()
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"model-afk","owned_by":"vllm"}]}`)
		case "/v1/messages":
			w.WriteHeader(400)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	got, _, _, _ = probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{srv.URL}})
	if len(got) != 1 || !got[0].LoadedRead || len(got[0].Loaded) != 1 {
		t.Fatalf("no endpoint: %+v", got)
	}
}
