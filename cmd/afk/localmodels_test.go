package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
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
	testRegistry(t)
	var out, errb bytes.Buffer
	if code := localCmd([]string{"catalog"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no model catalog downloaded yet") {
		t.Fatalf("catalog before a download: %d %q", code, errb.String())
	}
	out.Reset()
	errb.Reset()
	if code := localCmd([]string{"models"}, &out, &errb); code != 0 {
		t.Fatalf("models: %d %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "Downloading the model catalog") {
		t.Errorf("stderr %q", errb.String())
	}
	s := out.String()
	for _, w := range []string{"Catalog: Local AI registry (MIT, by Sybil Solutions) · downloaded", "NVIDIA GeForce RTX 5090: the registry's GeForce RTX 5090 (rtx-5090-32gb)",
		"fits", "Qwen-27B ★", "tabbyapi", "256K", "155 tok/s", "tested on this card, 2026-09-25", "GPU busy", "Qwen-27B (vllm, 64K): needs 30.3 GiB of the card free (--gpu-memory-utilization 0.95)"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in\n%s", w, s)
		}
	}
	out.Reset()
	if code := localCmd([]string{"models", "nvidia/rtx-5090-32gb/qwen.vllm.64k"}, &out, &errb); code != 0 {
		t.Fatalf("detail: %d %s", code, errb.String())
	}
	for _, w := range []string{"Qwen-27B on NVIDIA GeForce RTX 5090", "status    GPU busy", "busy  gpu memory", "ok    containers  runs in a container: docker"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("detail missing %q in\n%s", w, out.String())
		}
	}
	out.Reset()
	if code := localCmd([]string{"models", "--json"}, &out, &errb); code != 0 {
		t.Fatal(code)
	}
	var r localmodels.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Schema != localmodels.Schema || len(r.Groups) != 1 || len(r.Groups[0].Fits) != 2 {
		t.Errorf("json: %v %+v", err, r)
	}
	out.Reset()
	if code := localCmd([]string{"catalog"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "1 cards, 1 models, 2 recipes") {
		t.Errorf("catalog: %d %s", code, out.String())
	}
	out.Reset()
	errb.Reset()
	if code := localCmd([]string{"models", "nope"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no recipe for this machine matches nope") {
		t.Errorf("unknown model: %d %q", code, errb.String())
	}
	if code := localCmd([]string{"models", "--bogus"}, &out, &errb); code != 2 {
		t.Errorf("bad flag: %d", code)
	}
	if !isLocalCommand([]string{"local", "models"}) || !isLocalCommand([]string{"local", "catalog"}) || isLocalCommand([]string{"local", "llm", "please"}) {
		t.Error("isLocalCommand")
	}
	// A download that fails names each source and keeps the catalog.
	catalogSources = []string{catalogSources[0]}
	errb.Reset()
	if code := localCmd([]string{"catalog", "update"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "HTTP 404") {
		t.Errorf("failed update: %d %q", code, errb.String())
	}
	out.Reset()
	if code := localCmd([]string{"catalog", "--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"afk-local-catalog/1"`) {
		t.Errorf("kept catalog after a failed update: %d %s", code, out.String())
	}
}
