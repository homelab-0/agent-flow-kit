package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// testRegistry is a one-card catalog served the way the registry serves
// it, and this machine with that card.
func testRegistry(t *testing.T) *httptest.Server {
	t.Helper()
	body := map[string]any{
		"schema": localmodels.CatalogSchema,
		"models": map[string]any{"qwen": map[string]any{"name": "Qwen-27B", "family": "qwen", "good_for": "Coding agents", "reasoning": true, "vision": false}},
		"builds": map[string]any{"org/qwen@1": map[string]any{"format": "EXL3", "size_gb": 18.2}},
		"cards": map[string]any{"rtx-5090-32gb": map[string]any{"name": "GeForce RTX 5090", "vendor": "nvidia", "backend": "nvidia", "vram_gb": 32,
			"match": map[string]any{"names": []string{"rtx5090"}}, "picks": []string{"nvidia/rtx-5090-32gb/qwen.tabbyapi.256k"}, "more": []string{"nvidia/rtx-5090-32gb/qwen.vllm.64k"},
			"setups": []map[string]any{{"cards": 1, "machines": 1, "label": "GeForce RTX 5090", "vram_gb": 32, "picks": []string{"nvidia/rtx-5090-32gb/qwen.tabbyapi.256k"}, "more": []string{"nvidia/rtx-5090-32gb/qwen.vllm.64k"}}}}},
		"recipes": map[string]any{
			"nvidia/rtx-5090-32gb/qwen.tabbyapi.256k": map[string]any{"card": "rtx-5090-32gb", "model": "qwen", "engine": "tabbyapi-exl3@abc", "weights": "org/qwen@1",
				"proof":  []map[string]any{{"at": "2026-09-25", "on": "vast", "gates": "load chat reasoning tools context speed", "tps": 155}},
				"launch": map[string]any{"backend": "nvidia", "ctx": 262144, "seqs": 1, "image": "x@sha256:1", "vision": false}},
			"nvidia/rtx-5090-32gb/qwen.vllm.64k": map[string]any{"card": "rtx-5090-32gb", "model": "qwen", "engine": "vllm@abc", "weights": "org/qwen@1",
				"proof":  []map[string]any{{"at": "2026-09-26", "on": "owner", "gates": "load chat reasoning tools context speed", "tps": 68}},
				"launch": map[string]any{"backend": "nvidia", "ctx": 65536, "seqs": 1, "image": "x@sha256:2", "vision": false, "args": []string{"--gpu-memory-utilization", "0.95"}}},
		},
	}
	text, _ := json.Marshal(body)
	sum := sha256.Sum256(text)
	body["sha256"] = hex.EncodeToString(sum[:])
	raw, _ := json.Marshal(body)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/down" {
			http.NotFound(w, r)
			return
		}
		w.Write(append(raw, '\n'))
	}))
	t.Cleanup(srv.Close)
	oldSrc, oldProbe, oldNow := catalogSources, probeMachine, catalogNow
	t.Cleanup(func() { catalogSources, probeMachine, catalogNow = oldSrc, oldProbe, oldNow })
	// Hugging Face's list, and the engines here, stand in too: listing
	// models asks every source that is on.
	hf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lms" {
			if r.Header.Get("Authorization") != "" {
				t.Error("a token went to LM Studio's list")
			}
			w.Write([]byte(testLMSPicks))
			return
		}
		if r.URL.Path != "/api/models" || r.URL.Query().Get("filter") != "gguf" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("sort") != "trendingScore" {
			t.Errorf("the list was asked sorted by %q", r.URL.Query().Get("sort"))
		}
		w.Write([]byte(`[{"id":"unsloth/Qwen3.9-30B-GGUF","downloads":1200000,"likes":340,"lastModified":"2026-12-01T00:00:00.000Z"},{"id":"meta/Llama-5-GGUF","downloads":90000,"likes":12,"gated":"auto"}]`))
	}))
	t.Cleanup(hf.Close)
	oldBase, oldHTTP, oldEng, oldHFNow, oldTok := localstore.HFBase, searchHTTP, probeEngines, hfListNow, storedHFToken
	t.Cleanup(func() {
		localstore.HFBase, searchHTTP, probeEngines, hfListNow, storedHFToken = oldBase, oldHTTP, oldEng, oldHFNow, oldTok
	})
	localstore.HFBase, searchHTTP = hf.URL, hf.Client()
	oldLMS := lmsPicksURL
	t.Cleanup(func() { lmsPicksURL = oldLMS })
	lmsPicksURL = hf.URL + "/lms"
	hfListNow = func() time.Time { return time.Date(2026, 12, 8, 16, 40, 0, 0, time.UTC) }
	storedHFToken = func(string) (string, error) { return "", nil }
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	probeEngines = func(context.Context, localengine.Env, *hw.Machine) []localengine.Info {
		return []localengine.Info{{Name: "ollama", Installed: true, Running: true, Models: []string{"qwen3:8b"}}, {Name: "llama.cpp"}}
	}
	catalogSources = []string{srv.URL + "/down", srv.URL}
	catalogNow = func() time.Time { return time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC) }
	probeMachine = func(context.Context) hw.Machine {
		return hw.Machine{OS: "linux", ReadAt: time.Now(),
			GPUs:       []hw.GPU{{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5090", VRAMTotal: 32607 << 20, VRAMUsed: 3000 << 20, VRAMKnown: true, UsedKnown: true, CUDA: "13.5", Compute: "12.0", Counts: true}},
			Memory:     hw.Memory{Total: 91 << 30, Available: 70 << 30, AvailableKnown: true},
			Disks:      []hw.Disk{{Paths: []string{"/home/u"}, Labels: []string{"home folder"}, Free: 2000 << 30, Total: 4000 << 30}},
			Containers: hw.Containers{Docker: "/usr/bin/docker", GPU: "nvidia-ctk"}}
	}
	return srv
}

func TestLocalModelsCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	testRegistry(t)
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return localCmd(args, &out, &errb)
	}
	// A machine new to AFK: Hugging Face and the engines' models are on,
	// the registry is off and nothing is downloaded from it.
	if code := run("catalog"); code != 1 || !strings.Contains(errb.String(), "afk local sources on registry") {
		t.Fatalf("catalog with no catalog on: %d %q", code, errb.String())
	}
	if code := run("models"); code != 0 {
		t.Fatalf("models: %d %s", code, errb.String())
	}
	s := out.String()
	for _, w := range []string{"On this machine", "Ollama", "qwen3:8b: not loaded by AFK yet", "Hugging Face · trending GGUF repos · read " + hfListNow().Local().Format("2006-01-02"),
		"unsloth/Qwen3.9-30B-GGUF", "1.2M", "gated", "afk local search REPO", "Off: Local AI registry (registry) · afk local sources on ID turns one on"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in\n%s", w, s)
		}
	}
	if strings.Contains(s, "Catalog:") || strings.Contains(errb.String(), "Downloading") {
		t.Errorf("the registry is off, yet:\n%s%s", s, errb.String())
	}
	if _, err := os.Stat(localmodels.CachePath(filepath.Join(home, ".config", "afk"))); err == nil {
		t.Error("the registry's catalog was downloaded while it is off")
	}
	if code := run("models", "qwen"); code != 1 || !strings.Contains(errb.String(), "afk local sources on registry") {
		t.Errorf("a recipe with no catalog on: %d %q", code, errb.String())
	}
	// Turned on, it is downloaded the next time models are listed.
	if code := run("sources", "on", "registry"); code != 0 || !strings.Contains(out.String(), "Local AI registry is on.") {
		t.Fatalf("sources on: %d %s%s", code, out.String(), errb.String())
	}
	if code := run("catalog"); code != 0 || !strings.Contains(out.String(), "not downloaded yet") {
		t.Fatalf("catalog before a download: %d %q", code, out.String())
	}
	if code := run("models"); code != 0 {
		t.Fatalf("models: %d %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "Downloading the Local AI registry's catalog") {
		t.Errorf("stderr %q", errb.String())
	}
	s = out.String()
	for _, w := range []string{"On this machine", "Hugging Face · trending GGUF repos", "Catalog: Local AI registry (MIT, by Sybil Solutions) · downloaded", "NVIDIA GeForce RTX 5090: the registry's GeForce RTX 5090 (rtx-5090-32gb)",
		"fits", "Qwen-27B ★", "tabbyapi", "256K", "155 tok/s", "tested on this card, 2026-09-25", "GPU busy", "Qwen-27B (vllm, 64K): needs 30.3 GiB of the card free (--gpu-memory-utilization 0.95)"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in\n%s", w, s)
		}
	}
	if strings.Contains(s, "Off:") {
		t.Errorf("nothing is off now:\n%s", s)
	}
	if code := run("models", "nvidia/rtx-5090-32gb/qwen.vllm.64k"); code != 0 {
		t.Fatalf("detail: %d %s", code, errb.String())
	}
	for _, w := range []string{"Qwen-27B on NVIDIA GeForce RTX 5090", "status    GPU busy", "busy  gpu memory", "ok    containers  runs in a container: docker"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("detail missing %q in\n%s", w, out.String())
		}
	}
	if code := run("models", "--json"); code != 0 {
		t.Fatal(code)
	}
	var v localsources.View
	if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.Schema != localsources.ViewSchema || len(v.Sources) != 4 || v.LMStudio != nil || v.Installed == nil || len(v.Installed.Engines) != 1 ||
		v.HuggingFace == nil || len(v.HuggingFace.Repos) != 2 || v.HuggingFace.Sort != localstore.SortTrending ||
		len(v.Catalogs) != 1 || v.Catalogs[0].Source != "registry" || v.Catalogs[0].Report == nil || len(v.Catalogs[0].Report.Groups) != 1 || len(v.Catalogs[0].Report.Groups[0].Fits) != 2 {
		t.Errorf("json: %v %+v", err, v)
	}
	if code := run("catalog"); code != 0 || !strings.Contains(out.String(), "1 cards, 1 models, 2 recipes") {
		t.Errorf("catalog: %d %s", code, out.String())
	}
	if code := run("models", "nope"); code != 1 || !strings.Contains(errb.String(), "no recipe for this machine matches nope") {
		t.Errorf("unknown model: %d %q", code, errb.String())
	}
	if code := run("models", "--bogus"); code != 2 {
		t.Errorf("bad flag: %d", code)
	}
	if !isLocalCommand([]string{"local", "models"}) || !isLocalCommand([]string{"local", "catalog"}) || !isLocalCommand([]string{"local", "sources"}) || isLocalCommand([]string{"local", "llm", "please"}) {
		t.Error("isLocalCommand")
	}
	// A download that fails names each address and keeps the catalog.
	catalogSources = []string{catalogSources[0]}
	if code := run("catalog", "update"); code != 1 || !strings.Contains(errb.String(), "HTTP 404") {
		t.Errorf("failed update: %d %q", code, errb.String())
	}
	if code := run("catalog", "--json"); code != 0 || !strings.Contains(out.String(), `"afk-local-catalog/2"`) || !strings.Contains(out.String(), `"recipes": 2`) {
		t.Errorf("kept catalog after a failed update: %d %s", code, out.String())
	}
}

// Sources are listed, turned on and off, and added; a catalog that was
// downloaded before sources could be chosen stays on until turned off.
// testLMSPicks is LM Studio's list as its site sends it: one plain
// entry, one whose vision differs by size, one too big for the test
// machine, and entries AFK drops (a name that isn't one, no name).
const testLMSPicks = `[
 {"owner":"qwen","name":"qwen3.9-8b","description":"A small model\u001b[31m for\nagents.","downloads":250000,"likeCount":40,"url":"https://lmstudio.ai/models/qwen/qwen3.9-8b",
  "metadata":{"architectures":["qwen3"],"compatibilityTypes":["gguf","safetensors"],"paramsStrings":["8B"],"minMemoryUsageBytes":5368709120,"trainedForToolUse":true,"vision":false,"reasoning":true,"contextLengths":[131072]}},
 {"owner":"google","name":"gemma-5","downloads":90000,"metadata":{"compatibilityTypes":["gguf"],"paramsStrings":["4B","12B","27B"],"minMemoryUsageBytes":3221225472,"vision":"mixed","contextLengths":[32768,131072]}},
 {"owner":"big","name":"giant-900b","metadata":{"compatibilityTypes":["gguf"],"paramsStrings":["900B"],"minMemoryUsageBytes":644245094400}},
 {"owner":"bad","name":"x; rm -rf ~","metadata":{}},
 {"owner":"","name":"","metadata":{}},
 "not an entry"
]`

func TestLocalModelsLMStudio(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	testRegistry(t)
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return localCmd(args, &out, &errb)
	}
	// Without LM Studio the list is off, not read, and not hinted at.
	if code := run("models"); code != 0 || strings.Contains(out.String(), "LM Studio's picks") {
		t.Fatalf("models without LM Studio: %d %s %s", code, out.String(), errb.String())
	}
	if code := run("sources"); code != 0 || !strings.Contains(out.String(), "LM Studio's picks") || !strings.Contains(out.String(), "lmstudio") {
		t.Errorf("sources: %d %s", code, out.String())
	}
	// Once LM Studio is here the list is on by itself.
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in lms is a Unix file")
	}
	bin := filepath.Join(home, ".lmstudio", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "lms"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := run("models"); code != 0 {
		t.Fatalf("models: %d %s", code, errb.String())
	}
	for _, w := range []string{"LM Studio's picks · read 2026-12-08", "qwen/qwen3.9-8b", "8B", "5.0 GiB", "gguf mlx", "250K", "tools · reasoning",
		"google/gemma-5", "4B 12B 27B", "vision in some sizes", "big/giant-900b", "600.0 GiB (more than this machine has)",
		"AFK measured none of it", "afk local pull lmstudio:MODEL downloads one with LM Studio"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("missing %q in\n%s", w, out.String())
		}
	}
	for _, w := range []string{"rm -rf", "\x1b", "not an entry"} {
		if strings.Contains(out.String(), w) {
			t.Errorf("%q reached the list:\n%s", w, out.String())
		}
	}
	if code := run("models", "--json"); code != 0 {
		t.Fatalf("json: %d %s", code, errb.String())
	}
	var v localsources.View
	if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.LMStudio == nil || len(v.LMStudio.Models) != 3 || !v.LMStudio.Installed ||
		v.LMStudio.Models[0].Description != "A small model[31m for agents." || v.LMStudio.Models[0].MaxContext != 131072 || v.LMStudio.Models[1].Vision != "some" ||
		v.LMStudio.MemoryBytes != 91<<30+32607<<20 || !v.LMStudio.TooBig(v.LMStudio.Models[2]) || v.LMStudio.TooBig(v.LMStudio.Models[0]) {
		t.Errorf("json: %v %+v", err, v.LMStudio)
	}
	// Off stops the reads and hides the list; the kept copy stays.
	if code := run("sources", "off", "lmstudio"); code != 0 || !strings.Contains(out.String(), "isn't read") {
		t.Errorf("off: %d %s %s", code, out.String(), errb.String())
	}
	if code := run("models"); code != 0 || strings.Contains(out.String(), "qwen/qwen3.9-8b") || !strings.Contains(out.String(), "LM Studio's picks (lmstudio)") {
		t.Errorf("models with the list off: %d %s", code, out.String())
	}
	if _, err := os.Stat(localsources.LMSListPath(afkCacheDir())); err != nil {
		t.Errorf("the kept list: %v", err)
	}
	if code := run("sources", "on", "lmstudio"); code != 0 {
		t.Errorf("on: %d %s", code, errb.String())
	}
	if said, err := refreshSources(context.Background()); err != nil || !strings.Contains(said, "Read LM Studio's picks: 3 models.") {
		t.Errorf("refresh: %q %v", said, err)
	}
	// A list that stops answering keeps the copy and says why.
	lmsPicksURL += "-gone"
	hfListNow = func() time.Time { return time.Date(2026, 12, 10, 16, 40, 0, 0, time.UTC) }
	if code := run("models"); code != 0 || !strings.Contains(out.String(), "couldn't read LM Studio's list") || !strings.Contains(out.String(), "qwen/qwen3.9-8b") {
		t.Errorf("models with the list gone: %d %s", code, out.String())
	}
	// It isn't asked for again within the hour, unless you ask.
	lmsPicksURL = strings.TrimSuffix(lmsPicksURL, "-gone")
	if code := run("models"); code != 0 || !strings.Contains(out.String(), "less than an hour ago") || !strings.Contains(out.String(), "read 2026-12-08") {
		t.Errorf("models soon after a failed read: %d %s", code, out.String())
	}
	if code := run("sources", "refresh"); code != 0 || !strings.Contains(out.String(), "Read LM Studio's picks: 3 models.") {
		t.Errorf("refresh after a failed read: %d %s%s", code, out.String(), errb.String())
	}
	if code := run("sources", "refresh", "now"); code != 2 {
		t.Errorf("refresh with more words: %d", code)
	}
	if code := run("models"); code != 0 || strings.Contains(out.String(), "hour ago") || !strings.Contains(out.String(), "read 2026-12-10") {
		t.Errorf("models after the refresh: %d %s", code, out.String())
	}
}

func TestLocalSourcesCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	srv := testRegistry(t)
	var out, errb bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errb.Reset()
		return localCmd(args, &out, &errb)
	}
	if code := run("sources"); code != 0 {
		t.Fatalf("sources: %d %s", code, errb.String())
	}
	for _, w := range []string{"Hugging Face", "huggingface", "On this machine", "installed", "Local AI registry", "registry", "Hugging Face token: none"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("missing %q in\n%s", w, out.String())
		}
	}
	state := func(id string) bool {
		t.Helper()
		list, err := localSources()
		if err != nil {
			t.Fatal(err)
		}
		s, ok := localsources.Find(list, id)
		if !ok {
			t.Fatalf("no source %s", id)
		}
		return s.On
	}
	if !state("huggingface") || !state("installed") || state("registry") {
		t.Error("defaults: Hugging Face and installed on, the registry off")
	}
	// The catalog from before, with no setting: the registry is on, and
	// says why.
	cache := localmodels.CachePath(filepath.Join(home, ".config", "afk"))
	if _, _, err := localmodels.Fetch(context.Background(), nil, []string{srv.URL}, cache, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !state("registry") {
		t.Error("a catalog downloaded before keeps the registry on")
	}
	if code := run("sources"); code != 0 || !strings.Contains(out.String(), "on because its catalog was downloaded here before") {
		t.Errorf("sources: %d %s", code, out.String())
	}
	if code := run("sources", "off", "registry"); code != 0 || !strings.Contains(out.String(), "isn't read") || state("registry") {
		t.Errorf("off: %d %s", code, out.String())
	}
	if _, err := os.Stat(cache); err != nil {
		t.Error("turning the registry off shouldn't delete its copy")
	}
	if code := run("catalog", "update", "registry"); code != 1 || !strings.Contains(errb.String(), "is off") {
		t.Errorf("update of a source that is off: %d %q", code, errb.String())
	}
	if code := run("sources", "off", "huggingface"); code != 0 || state("huggingface") {
		t.Errorf("off: %d %s", code, errb.String())
	}
	if code := run("search", "qwen"); code != 1 || !strings.Contains(errb.String(), "afk local sources on huggingface") {
		t.Errorf("search with Hugging Face off: %d %q", code, errb.String())
	}
	if code := run("models"); code != 0 || strings.Contains(out.String(), "Hugging Face ·") || !strings.Contains(out.String(), "Off: Hugging Face (huggingface), Local AI registry (registry)") {
		t.Errorf("models: %d %s", code, out.String())
	}
	// A catalog of one's own, at an address.
	if code := run("sources", "add", "mine", srv.URL+"/mine.json", "Mine"); code != 0 {
		t.Fatalf("add: %d %s", code, errb.String())
	}
	if code := run("sources", "add", "registry", srv.URL); code != 1 {
		t.Errorf("add over a built-in: %d", code)
	}
	if code := run("sources", "add", "bad", "ftp://x/y.json"); code != 1 {
		t.Errorf("add of an ftp address: %d", code)
	}
	if code := run("models"); code != 0 || !strings.Contains(errb.String(), "Downloading your catalog Mine") || !strings.Contains(out.String(), "Catalog: Mine · downloaded") ||
		!strings.Contains(out.String(), "NVIDIA GeForce RTX 5090: the catalog's GeForce RTX 5090") {
		t.Errorf("models with my catalog: %d %s\n%s", code, errb.String(), out.String())
	}
	// With the registry on too, both list the same keys: the registry is
	// first, so by key afk means its recipes, and mine say so.
	if code := run("sources", "on", "registry"); code != 0 {
		t.Fatalf("registry on: %d %s", code, errb.String())
	}
	if code := run("models", "--json"); code != 0 || !strings.Contains(out.String(), `"shadowed_by": "Local AI registry"`) {
		t.Errorf("the same recipes in two catalogs: %d %s", code, out.String())
	}
	if code := run("sources", "off", "registry"); code != 0 {
		t.Fatalf("registry off: %d %s", code, errb.String())
	}
	if code := run("models", "--json"); code != 0 || strings.Contains(out.String(), `"shadowed_by"`) {
		t.Errorf("one catalog on: %d %s", code, out.String())
	}
	if code := run("sources", "--json"); code != 0 || !strings.Contains(out.String(), `"afk-local-sources/1"`) || !strings.Contains(out.String(), `"id": "mine"`) {
		t.Errorf("json: %d %s", code, out.String())
	}
	if code := run("sources", "rm", "registry"); code != 1 || !strings.Contains(errb.String(), "built in") {
		t.Errorf("rm of a built-in: %d %q", code, errb.String())
	}
	if code := run("sources", "rm", "mine"); code != 0 {
		t.Fatalf("rm: %d %s", code, errb.String())
	}
	if list, _ := localSources(); len(list) != 4 {
		t.Errorf("after rm: %+v", list)
	}
	if code := run("sources", "on", "nope"); code != 1 || !strings.Contains(errb.String(), "no source") {
		t.Errorf("unknown source: %d %q", code, errb.String())
	}
}

// The Hugging Face token: HF_TOKEN in the environment first, else what
// local.sources.huggingface_token points at. Its state is said in
// words, never the token.
func TestHFToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	hfTokenForget()
	t.Cleanup(hfTokenForget)
	if hfToken() != "" || !strings.HasPrefix(hfTokenState(), "none") {
		t.Errorf("no token: %q %q", hfToken(), hfTokenState())
	}
	paths := config.PathsFor(home, os.Getenv)
	if _, err := config.SetKey(paths, hfTokenKey, "env:MY_HF_TOKEN", false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MY_HF_TOKEN", "hf_fromtheref")
	// A token stored after the first look is taken up without a restart.
	if hfToken() != "hf_fromtheref" || hfTokenState() != "set (env:MY_HF_TOKEN)" {
		t.Errorf("from the setting: %q %q", hfToken(), hfTokenState())
	}
	t.Setenv("HF_TOKEN", "hf_fromenv")
	if hfToken() != "hf_fromenv" || !strings.Contains(hfTokenState(), "HF_TOKEN in the environment") {
		t.Errorf("the environment wins: %q %q", hfToken(), hfTokenState())
	}
	// A reference that can't be read gives no token and isn't kept: the
	// next call reads it again. The state never reads it, and names a
	// command or a file by its kind only.
	t.Setenv("HF_TOKEN", "")
	if _, err := config.SetKey(paths, hfTokenKey, "env:OTHER_HF_TOKEN", false); err != nil {
		t.Fatal(err)
	}
	if hfToken() != "" || hfTokenState() != "set (env:OTHER_HF_TOKEN)" {
		t.Errorf("unreadable: %q %q", hfToken(), hfTokenState())
	}
	t.Setenv("OTHER_HF_TOKEN", "hf_later")
	if hfToken() != "hf_later" {
		t.Errorf("a store that answers later: %q", hfToken())
	}
	ran := filepath.Join(home, "ran")
	if _, err := config.SetKey(paths, hfTokenKey, "cmd:touch "+ran+"; echo hf_cmd", false); err != nil {
		t.Fatal(err)
	}
	if got := hfTokenState(); got != "set (a command prints it)" {
		t.Errorf("command state: %q", got)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("saying where the token comes from ran its command")
	}
	if _, err := config.SetKey(paths, hfTokenKey, "env:OTHER_HF_TOKEN", false); err != nil {
		t.Fatal(err)
	}
	// The key setting is one afk secret knows.
	if ks, err := keySettings(paths); err != nil || len(ks) != 1 || ks[0].Setting != hfTokenKey || ks[0].Name != hfTokenName {
		t.Errorf("key settings: %v %+v", err, ks)
	}
	if _, err := config.SetKey(paths, hfTokenKey, "afk:"+hfTokenName, false); err != nil {
		t.Fatal(err)
	}
	if u := secretUsers(paths, hfTokenName); len(u) != 1 || u[0] != hfTokenKey {
		t.Errorf("users of the stored token: %v", u)
	}
}

// Callers who ask while the store is being read share that one read and
// what it says; a read that failed isn't kept.
func TestHFTokenOneRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	if _, err := config.SetKey(config.PathsFor(home, os.Getenv), hfTokenKey, "env:SLOW_HF_TOKEN", false); err != nil {
		t.Fatal(err)
	}
	old := storedHFToken
	t.Cleanup(func() { storedHFToken = old; hfTokenForget() })
	hfTokenForget()
	var reads atomic.Int32
	gate := make(chan struct{})
	fail := true
	storedHFToken = func(string) (string, error) {
		reads.Add(1)
		<-gate
		if fail {
			return "", errors.New("the store didn't answer")
		}
		return "hf_slow", nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = hfTokenFrom() }()
	}
	// All four are in, the first reading and the rest waiting on it.
	for reads.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	for i, err := range errs {
		if err == nil {
			t.Errorf("caller %d got no error from the failed read", i)
		}
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("the store was read %d times for four callers", n)
	}
	fail = false
	if tok, err := hfTokenFrom(); tok != "hf_slow" || err != nil || reads.Load() != 2 {
		t.Errorf("after a failed read: %q %v, %d reads", tok, err, reads.Load())
	}
	if tok, _ := hfTokenFrom(); tok != "hf_slow" || reads.Load() != 2 {
		t.Errorf("a read that worked is kept: %q, %d reads", tok, reads.Load())
	}
}

// A recipe of a second catalog is looked up with its own model and
// card, or not at all: never with another catalog's under the same name.
func TestMergeCatalog(t *testing.T) {
	mk := func() *localmodels.Catalog {
		return &localmodels.Catalog{Models: map[string]localmodels.Model{}, Builds: map[string]localmodels.Build{}, Cards: map[string]localmodels.Card{}, Recipes: map[string]localmodels.Recipe{}}
	}
	reg, mine, dst := mk(), mk(), mk()
	reg.Models["m"] = localmodels.Model{Name: "Registry's"}
	reg.Recipes["r1"] = localmodels.Recipe{Model: "m"}
	mine.Models["m"] = localmodels.Model{Name: "Mine"}
	mine.Models["own"] = localmodels.Model{Name: "Own"}
	mine.Recipes["r1"] = localmodels.Recipe{Model: "own"}
	mine.Recipes["r2"] = localmodels.Recipe{Model: "m"}
	mine.Recipes["r3"] = localmodels.Recipe{Model: "own"}
	mergeCatalog(dst, reg)
	mergeCatalog(dst, mine)
	if dst.Recipes["r1"].Model != "m" || dst.Models["m"].Name != "Registry's" {
		t.Errorf("the first catalog's recipe should win: %+v", dst.Recipes["r1"])
	}
	if _, ok := dst.Recipes["r2"]; ok {
		t.Error("r2 names a model the registry describes differently, and was merged")
	}
	if dst.Recipes["r3"].Model != "own" || dst.Models["own"].Name != "Own" {
		t.Errorf("r3 should come with its model: %+v", dst)
	}
}
