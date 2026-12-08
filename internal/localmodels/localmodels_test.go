package localmodels

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// rawCatalog writes a catalog as the registry does: compact, keys
// sorted, its sha256 over the document without that key.
func rawCatalog(t *testing.T, body map[string]any) []byte {
	t.Helper()
	text, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(text)
	body["sha256"] = hex.EncodeToString(sum[:])
	out, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	delete(body, "sha256")
	return append(out, '\n')
}

func proof(on, gates string, tps float64) []map[string]any {
	return []map[string]any{{"at": "2026-11-23", "on": on, "gates": gates, "tps": tps}}
}

const fullGates = "load chat reasoning tools context speed"

// testBody is a small catalog: an RTX 5090 with five recipes, an RTX 5060
// Ti with one, a laptop card, and an Ada card.
func testBody() map[string]any {
	img := "lmsysorg/sglang@sha256:abc"
	card := func(name string, vram int, picks, more []string, setups ...map[string]any) map[string]any {
		c := map[string]any{"name": name, "vendor": "nvidia", "backend": "nvidia", "vram_gb": vram, "bandwidth_gb_s": 1000,
			"match": map[string]any{"names": []string{norm(name)}}, "picks": picks, "more": more}
		c["setups"] = append([]map[string]any{{"cards": 1, "machines": 1, "label": name, "vram_gb": vram, "picks": picks, "more": more}}, setups...)
		return c
	}
	recipe := func(card, model, engine, weights string, launch map[string]any, pr []map[string]any) map[string]any {
		return map[string]any{"card": card, "model": model, "engine": engine, "weights": weights, "profile": "x", "set": map[string]any{}, "proof": pr, "launch": launch}
	}
	return map[string]any{
		"schema": CatalogSchema,
		"models": map[string]any{
			"qwen": map[string]any{"name": "Qwen-27B", "family": "qwen", "good_for": "Coding agents", "reasoning": true, "vision": false, "released": "2026-09-01"},
			"tiny": map[string]any{"name": "Tiny-2B", "family": "lfm", "reasoning": false, "vision": false, "released": "2026-09-01"},
		},
		"builds": map[string]any{
			"org/qwen@1": map[string]any{"format": "NVFP4", "size_gb": 18.5},
			"org/tiny@1": map[string]any{"format": "BF16", "size_gb": 5},
		},
		"cards": map[string]any{
			"rtx-5090-32gb": card("GeForce RTX 5090", 32,
				[]string{"nvidia/rtx-5090-32gb/qwen.vllm.64k"},
				[]string{"nvidia/rtx-5090-32gb/tiny.sglang.32k", "nvidia/rtx-5090-32gb/qwen.big.256k", "nvidia/rtx-5090-32gb/qwen.win.128k", "nvidia/rtx-5090-32gb/qwen.cuda.128k"},
				map[string]any{"cards": 2, "machines": 1, "label": "2 × GeForce RTX 5090 (one machine)", "vram_gb": 64, "picks": []string{"nvidia/rtx-5090-32gb/qwen.vllm.128k.2x"}, "more": []string{}}),
			"rtx-5060-ti-16gb":     card("GeForce RTX 5060 Ti", 16, []string{"nvidia/rtx-5060-ti-16gb/tiny.sglang.64k"}, []string{}),
			"rtx-5090-laptop-24gb": card("NVIDIA GeForce RTX 5090 Laptop GPU", 24, []string{"nvidia/rtx-5090-laptop-24gb/tiny.sglang.64k"}, []string{}),
			"rtx-4060-ti-16gb":     card("GeForce RTX 4060 Ti", 16, []string{"nvidia/rtx-4060-ti-16gb/tiny.sglang.64k"}, []string{}),
		},
		"recipes": map[string]any{
			"nvidia/rtx-5090-32gb/qwen.vllm.64k": recipe("rtx-5090-32gb", "qwen", "vllm@abc", "org/qwen@1",
				map[string]any{"backend": "nvidia", "ctx": 65536, "seqs": 1, "image": img, "vision": false, "args": []string{"--gpu-memory-utilization", "0.92"}, "min_cuda": 13.0},
				proof("owner", fullGates, 70)),
			"nvidia/rtx-5090-32gb/tiny.sglang.32k": recipe("rtx-5090-32gb", "tiny", "sglang-tiny@abc", "org/tiny@1",
				map[string]any{"backend": "nvidia", "ctx": 32768, "seqs": 1, "image": img, "vision": false, "args": []string{}},
				[]map[string]any{{"at": nil, "on": "legacy", "gates": "load chat", "tps": nil, "legacy": true}}),
			"nvidia/rtx-5090-32gb/qwen.big.256k": recipe("rtx-5090-32gb", "qwen", "tabbyapi-exl3@abc", "org/qwen@2",
				map[string]any{"backend": "nvidia", "ctx": 262144, "seqs": 1, "image": img, "vision": false, "needs": map[string]any{"host_ram_gb": 120, "disk_gb": 90, "fast_storage": "nvme"}},
				proof("vast", fullGates, 50)),
			"nvidia/rtx-5090-32gb/qwen.win.128k": recipe("rtx-5090-32gb", "qwen", "llama.cpp-qwen@abc", "org/qwen@3",
				map[string]any{"backend": "nvidia", "kind": "host", "ctx": 131072, "seqs": 1, "image": nil, "vision": false, "command": []string{"llama/llama-server.exe"}},
				[]map[string]any{{"at": "2026-11-01", "on": "miaai-lab", "gates": fullGates, "tps": 40, "reported": true}}),
			"nvidia/rtx-5090-32gb/qwen.cuda.128k": recipe("rtx-5090-32gb", "qwen", "vllm@abc", "org/qwen@1",
				map[string]any{"backend": "nvidia", "ctx": 131072, "seqs": 1, "image": img, "vision": false, "min_cuda": 13.9},
				proof("owner", fullGates, 60)),
			"nvidia/rtx-5090-32gb/qwen.vllm.128k.2x": recipe("rtx-5090-32gb", "qwen", "vllm@abc", "org/qwen@1",
				map[string]any{"backend": "nvidia", "cards": 2, "ctx": 131072, "seqs": 1, "image": img, "vision": false},
				proof("owner", fullGates, 90)),
			"nvidia/rtx-5060-ti-16gb/tiny.sglang.64k": recipe("rtx-5060-ti-16gb", "tiny", "sglang@abc", "org/tiny@1",
				map[string]any{"backend": "nvidia", "ctx": 65536, "seqs": 1, "image": img, "vision": false},
				proof("owner", fullGates, 120)),
			"nvidia/rtx-5090-laptop-24gb/tiny.sglang.64k": recipe("rtx-5090-laptop-24gb", "tiny", "sglang@abc", "org/tiny@1",
				map[string]any{"backend": "nvidia", "ctx": 65536, "seqs": 1, "image": img, "vision": false},
				proof("owner", fullGates, 100)),
			"nvidia/rtx-4060-ti-16gb/tiny.sglang.64k": recipe("rtx-4060-ti-16gb", "tiny", "sglang@abc", "org/tiny@1",
				map[string]any{"backend": "nvidia", "ctx": 65536, "seqs": 1, "image": img, "vision": false},
				proof("owner", fullGates, 80)),
		},
	}
}

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := Parse(rawCatalog(t, testBody()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func forge() hw.Machine {
	return hw.Machine{OS: "linux", ReadAt: time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC),
		GPUs: []hw.GPU{
			{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5090", VRAMTotal: 32607 << 20, VRAMUsed: 3000 << 20, VRAMKnown: true, UsedKnown: true, CUDA: "13.5", Compute: "12.0", Counts: true},
			{Vendor: "amd", Name: "AMD Radeon 610M", VRAMTotal: 512 << 20, VRAMKnown: true},
		},
		Memory:     hw.Memory{Total: 91 << 30, Available: 70 << 30, AvailableKnown: true},
		CPU:        hw.CPU{Threads: 8},
		Disks:      []hw.Disk{{Paths: []string{"/home/u"}, Labels: []string{"home folder"}, Free: 2000 << 30, Total: 4000 << 30}},
		Containers: hw.Containers{Docker: "/usr/bin/docker", GPU: "nvidia-ctk"},
	}
}

func TestParseChecksHashAndSchema(t *testing.T) {
	raw := rawCatalog(t, testBody())
	if _, err := Parse(raw); err != nil {
		t.Fatalf("good catalog: %v", err)
	}
	bad := bytes.Replace(raw, []byte("Qwen-27B"), []byte("Qwen-28B"), 1)
	if _, err := Parse(bad); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Errorf("tampered catalog: %v", err)
	}
	if _, err := Parse([]byte(`{"schema":"x"}`)); err == nil {
		t.Error("no sha256 should fail")
	}
	b := testBody()
	b["schema"] = "local-ai-registry/catalog/5"
	if _, err := Parse(rawCatalog(t, b)); err == nil || !strings.Contains(err.Error(), "catalog/5") {
		t.Errorf("newer schema: %v", err)
	}
}

// The real catalog's own sha256 checks out (when the registry is
// checked out beside this repository).
func TestParseRealCatalog(t *testing.T) {
	p := os.Getenv("AFK_TEST_REGISTRY_CATALOG")
	if p == "" {
		t.Skip("AFK_TEST_REGISTRY_CATALOG not set")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if card, _ := MatchCard(c, forge().GPUs[0], forge()); card != "rtx-5090-32gb" {
		t.Error("the RTX 5090 should match rtx-5090-32gb")
	}
}

func TestFetchFallsBackAndKeepsGoodCatalog(t *testing.T) {
	raw := rawCatalog(t, testBody())
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"schema":"nope"}`)) }))
	defer bad.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) }))
	defer down.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(raw) }))
	defer good.Close()
	dir := t.TempDir()
	path := CachePath(dir)
	if _, _, err := Load(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing catalog: %v", err)
	}
	now := time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)
	c, meta, err := Fetch(context.Background(), nil, []string{down.URL, bad.URL, good.URL}, path, now)
	if err != nil {
		t.Fatal(err)
	}
	if meta.URL != good.URL || !meta.FetchedAt.Equal(now) || meta.SHA256 != c.SHA256 {
		t.Errorf("meta %+v", meta)
	}
	c2, meta2, err := Load(path)
	if err != nil || c2.SHA256 != c.SHA256 || meta2.URL != good.URL {
		t.Fatalf("load: %v %+v", err, meta2)
	}
	// A failed download leaves the kept catalog as it was.
	if _, _, err := Fetch(context.Background(), nil, []string{down.URL, bad.URL}, path, now); err == nil {
		t.Fatal("no good source should fail")
	} else if !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "no sha256") {
		t.Errorf("error should name each source's failure: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Error("the kept catalog changed")
	}
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("mode %v", fi.Mode())
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.tmp.*")); len(m) > 0 {
		t.Errorf("temp files left: %v", m)
	}
}

func TestMatchCard(t *testing.T) {
	c := testCatalog(t)
	m := forge()
	cases := []struct {
		name string
		vram int64
		want string
	}{
		{"NVIDIA GeForce RTX 5090", 32607 << 20, "rtx-5090-32gb"},
		{"NVIDIA GeForce RTX 5090 Laptop GPU", 24 << 30, "rtx-5090-laptop-24gb"},
		{"NVIDIA GeForce RTX 5090", 24 << 30, ""},   // memory more than 2 GB off
		{"NVIDIA GeForce RTX 5060 Ti", 8 << 30, ""}, // the 8 GB one isn't in this catalog
		{"NVIDIA GeForce RTX 5060 Ti", 16 << 30, "rtx-5060-ti-16gb"},
	}
	for _, tc := range cases {
		g := hw.GPU{Vendor: "nvidia", Name: tc.name, VRAMTotal: tc.vram, VRAMKnown: true, Counts: true}
		if got, _ := MatchCard(c, g, m); got != tc.want {
			t.Errorf("%s %d: %q, want %q", tc.name, tc.vram>>30, got, tc.want)
		}
	}
	if got, _ := MatchCard(c, hw.GPU{Vendor: "amd", Name: "RTX 5090", VRAMTotal: 32 << 30, VRAMKnown: true}, m); got != "" {
		t.Errorf("another vendor's card matched %q", got)
	}
	// An integrated GPU is as large as the machine, which must not make
	// it a discrete card of that size.
	small := hw.Machine{Memory: hw.Memory{Total: 32 << 30}}
	if got, _ := MatchCard(c, hw.GPU{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5090", VRAMTotal: 512 << 20, VRAMKnown: true, Unified: true, Integrated: true, SharedLimit: 16 << 30}, small); got != "" {
		t.Errorf("an integrated GPU matched the discrete card %q", got)
	}
}

func fitByKey(t *testing.T, r Report, key string) Fit {
	t.Helper()
	for _, g := range r.Groups {
		for _, f := range g.Fits {
			if f.Key == key {
				return f
			}
		}
	}
	t.Fatalf("no %s in %+v", key, r)
	return Fit{}
}

func check(f Fit, name string) Check {
	for _, c := range f.Checks {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestCheckMachineOnForge(t *testing.T) {
	c := testCatalog(t)
	r := CheckMachine(c, Meta{SHA256: c.SHA256}, forge(), Options{})
	if r.Schema != Schema || len(r.Groups) != 1 {
		t.Fatalf("groups %+v", r.Groups)
	}
	g := r.Groups[0]
	if g.Card != "rtx-5090-32gb" || g.Count != 1 || len(g.Fits) != 5 {
		t.Fatalf("group %+v", g)
	}
	// vLLM takes 92% of the card at start; the desktop's 2.9 GiB leaves
	// less than that free.
	f := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.64k")
	if f.Status != Busy || !f.Pick || f.Basis != Tested || !f.Agent || f.SizeGB != 18.5 {
		t.Errorf("vllm: %+v", f)
	}
	if c := check(f, "gpu memory"); c.State != "busy" || !strings.Contains(c.Text, "--gpu-memory-utilization 0.92") {
		t.Errorf("gpu memory: %+v", c)
	}
	if c := check(f, "cuda"); c.State != "ok" {
		t.Errorf("cuda: %+v", c)
	}
	tiny := fitByKey(t, r, "nvidia/rtx-5090-32gb/tiny.sglang.32k")
	if tiny.Status != Fits || tiny.Basis != LoadChat || tiny.Agent {
		t.Errorf("tiny: %+v", tiny)
	}
	if c := check(tiny, "context"); c.State != "warn" || !strings.Contains(c.Text, "32K context, under the 64K") {
		t.Errorf("context: %+v", c)
	}
	if c := check(tiny, "gpu memory"); c.State != "warn" {
		t.Errorf("no fraction, card in use: %+v", c)
	}
	big := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.big.256k")
	if big.Status != No {
		t.Errorf("big needs 120 GB of RAM on a 91 GiB machine: %+v", big)
	}
	if c := check(big, "memory"); c.State != "fail" {
		t.Errorf("memory: %+v", c)
	}
	if c := check(big, "storage"); c.State != "unknown" || !strings.Contains(c.Text, "NVME") {
		t.Errorf("storage: %+v", c)
	}
	if c := check(big, "disk"); c.State != "ok" || !strings.Contains(c.Text, "90.0 GB") {
		t.Errorf("disk from needs: %+v", c)
	}
	win := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.win.128k")
	if win.Status != No || win.Basis != Reported || win.Runs != "host" {
		t.Errorf("windows build on linux: %+v", win)
	}
	cuda := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.cuda.128k")
	if cuda.Status != NeedsSetup || check(cuda, "cuda").State != "setup" {
		t.Errorf("CUDA 13.9 on a 13.5 driver: %+v", cuda)
	}
	// Order: fits, busy, setup, no.
	var got []string
	for _, f := range g.Fits {
		got = append(got, f.Status)
	}
	if strings.Join(got, ",") != "fits,busy,setup,no,no" {
		t.Errorf("order %v", got)
	}
	// --all adds the two-card setup, which doesn't fit one card.
	all := CheckMachine(c, Meta{}, forge(), Options{All: true})
	two := fitByKey(t, all, "nvidia/rtx-5090-32gb/qwen.vllm.128k.2x")
	if two.Status != No || two.Cards != 2 || check(two, "cards").State != "fail" {
		t.Errorf("two cards: %+v", two)
	}
}

func TestCheckMachineTwoCardsAndNoContainers(t *testing.T) {
	c := testCatalog(t)
	m := forge()
	g := m.GPUs[0]
	g.VRAMUsed = 100 << 20
	m.GPUs = []hw.GPU{g, g}
	m.Containers = hw.Containers{Docker: "/usr/bin/docker"}
	r := CheckMachine(c, Meta{}, m, Options{})
	if r.Groups[0].Count != 2 {
		t.Fatalf("%+v", r.Groups)
	}
	two := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.128k.2x")
	if two.Status != NeedsSetup || check(two, "containers").State != "setup" {
		t.Errorf("two cards, no GPU for containers: %+v", two)
	}
	vllm := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.64k")
	if check(vllm, "gpu memory").State != "ok" {
		t.Errorf("an idle card has room: %+v", vllm.Checks)
	}
}

func TestEstimateForUnknownCard(t *testing.T) {
	c := testCatalog(t)
	m := forge()
	m.GPUs = []hw.GPU{{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5065", VRAMTotal: 20 << 30, VRAMKnown: true, CUDA: "13.5", Compute: "12.0", Counts: true}}
	r := CheckMachine(c, Meta{}, m, Options{})
	g := r.Groups[0]
	// Blackwell, desktop, 20 GB: the 5060 Ti, not the Ada 4060 Ti or the
	// laptop card.
	if g.Card != "" || len(g.Near) != 1 || g.Near[0] != "rtx-5060-ti-16gb" {
		t.Fatalf("near %+v", g)
	}
	f := g.Fits[0]
	if f.Basis != Estimate || !strings.HasPrefix(f.BasisText, "AFK estimate from GeForce RTX 5060 Ti (tested on it") || f.SpeedFrom != "measured on GeForce RTX 5060 Ti" || check(f, "card").State != "warn" {
		t.Errorf("estimate: %+v", f)
	}
	// An unknown generation borrows nothing.
	m.GPUs[0].Compute = ""
	r = CheckMachine(c, Meta{}, m, Options{})
	if g := r.Groups[0]; len(g.Fits) != 0 || !strings.Contains(g.Why, "generation is unknown") {
		t.Errorf("unknown generation: %+v", g)
	}
	// No GPU that counts: a note, no groups.
	m.GPUs = nil
	r = CheckMachine(c, Meta{}, m, Options{})
	if len(r.Groups) != 0 || len(r.Notes) != 1 {
		t.Errorf("no GPU: %+v", r)
	}
}

func TestSmallHelpers(t *testing.T) {
	for _, tc := range []struct {
		v    string
		want float64
		less bool
	}{{"12.9", 13.0, true}, {"13.0", 13.0, false}, {"13.5", 13.2, false}, {"13.1", 13.2, true}, {"14", 13.9, false}, {"x", 13, false}} {
		if got := versionLess(tc.v, tc.want); got != tc.less {
			t.Errorf("versionLess(%s, %v) = %v", tc.v, tc.want, got)
		}
	}
	if f, flag := memFraction([]string{"--port", "1", "--mem-fraction-static=0.9"}); f != 0.9 || flag != "--mem-fraction-static" {
		t.Errorf("%v %s", f, flag)
	}
	if f, _ := memFraction([]string{"--gpu-memory-utilization", "2"}); f != 0 {
		t.Errorf("out of range fraction: %v", f)
	}
	for in, want := range map[string]string{"sglang-exl3-qwen@abc": "sglang-exl3", "tabbyapi-exl3@x": "tabbyapi", "llama.cpp-foo@1": "llama.cpp", "vllm@1": "vllm", "squid5060ti": "squid5060ti"} {
		if got := engineKind(in); got != want {
			t.Errorf("engineKind(%s) = %s, want %s", in, got, want)
		}
	}
	if computeArch("8.9") != "ada" || computeArch("8.6") != "ampere" || computeArch("12.0") != "blackwell" || computeArch("") != "" {
		t.Error("computeArch")
	}
	if hostOS(Launch{Install: "https://x/llama-b1-bin-ubuntu-x64.tar.gz"}) != "linux" || hostOS(Launch{Backend: "metal"}) != "darwin" {
		t.Error("hostOS")
	}
}

// moreCards adds cards that trip naive name matching: AMD cards named by
// chip, variants, and a Spark.
func moreCards(b map[string]any) {
	cards := b["cards"].(map[string]any)
	recipes := b["recipes"].(map[string]any)
	add := func(id, vendor, name string, vram int, names []string, unified bool) {
		key := vendor + "/" + id + "/tiny.x.64k"
		m := map[string]any{"names": names}
		if unified {
			m["unifiedMemory"] = true
		}
		cards[id] = map[string]any{"name": name, "vendor": vendor, "backend": vendor, "vram_gb": vram, "bandwidth_gb_s": 500, "match": m,
			"picks": []string{key}, "more": []string{},
			"setups": []map[string]any{{"cards": 1, "machines": 1, "label": name, "vram_gb": vram, "picks": []string{key}, "more": []string{}}}}
		recipes[key] = map[string]any{"card": id, "model": "tiny", "engine": "vllm@1", "weights": "org/tiny@1", "profile": "x", "set": map[string]any{},
			"proof":  proof("owner", fullGates, 50),
			"launch": map[string]any{"backend": vendor, "ctx": 65536, "seqs": 1, "image": "img@sha256:1", "vision": false}}
	}
	add("rx-9070-xt-16gb", "amd", "AMD Radeon RX 9070 XT", 16, []string{"rx9070xt"}, false)
	add("rx-9070-16gb", "amd", "AMD Radeon RX 9070", 16, []string{"rx9070"}, false)
	add("rx-7900-xt-20gb", "amd", "AMD Radeon RX 7900 XT", 20, []string{"rx7900xt"}, false)
	add("rx-7900-xtx-24gb", "amd", "AMD Radeon RX 7900 XTX", 24, []string{"rx7900xtx"}, false)
	add("gtx-1050-laptop-3gb", "nvidia", "GTX 1050 Laptop", 3, []string{"gtx1050"}, false)
	add("rtx-2080-8gb", "nvidia", "GeForce RTX 2080", 8, []string{"rtx2080"}, false)
	add("dgx-spark-gb10-128gb", "nvidia", "DGX Spark", 128, []string{"gb10", "dgxspark"}, true)
}

func TestMatchCardHardNames(t *testing.T) {
	b := testBody()
	moreCards(b)
	c, err := Parse(rawCatalog(t, b))
	if err != nil {
		t.Fatal(err)
	}
	m := forge()
	gpu := func(vendor, name string, gib int64) hw.GPU {
		return hw.GPU{Vendor: vendor, Name: name, VRAMTotal: gib << 30, VRAMKnown: true, Counts: true}
	}
	for _, tc := range []struct {
		g    hw.GPU
		want string
		amb  int
	}{
		// lspci names the chip and every card it is sold as.
		{gpu("amd", "AMD Navi 31 [Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M]", 24), "rx-7900-xtx-24gb", 0},
		{gpu("amd", "AMD Navi 31 [Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M]", 20), "rx-7900-xt-20gb", 0},
		{gpu("amd", "AMD Navi 48 [Radeon RX 9070/9070 XT/9070 GRE]", 16), "", 2},
		// A variant is another card.
		{gpu("nvidia", "NVIDIA GeForce RTX 2080 SUPER", 8), "", 0},
		{gpu("nvidia", "NVIDIA GeForce RTX 2080", 8), "rtx-2080-8gb", 0},
		{gpu("nvidia", "NVIDIA GeForce GTX 1050 Ti", 4), "", 0},
	} {
		got, amb := MatchCard(c, tc.g, m)
		if got != tc.want || len(amb) != tc.amb {
			t.Errorf("%s %d GiB: %q %v, want %q and %d ambiguous", tc.g.Name, tc.g.VRAMTotal>>30, got, amb, tc.want, tc.amb)
		}
	}
	// A Spark shows less memory than its 128 GB.
	spark := m
	spark.Memory = hw.Memory{Total: 119 << 30, Available: 100 << 30, AvailableKnown: true}
	g := hw.GPU{Vendor: "nvidia", Name: "NVIDIA GB10", Unified: true, Compute: "12.1", Counts: true}
	if got, _ := MatchCard(c, g, spark); got != "dgx-spark-gb10-128gb" {
		t.Errorf("spark: %q", got)
	}
	spark.GPUs = []hw.GPU{g}
	r := CheckMachine(c, Meta{}, spark, Options{})
	f := r.Groups[0].Fits[0]
	if ch := check(f, "memory"); ch.State != "ok" || !strings.Contains(ch.Text, "5.0 GB of the machine's memory") {
		t.Errorf("unified memory check: %+v", f.Checks)
	}
	// Held to a limit: its use unread is unknown, a weight past it fails.
	g.SharedLimit = 64 << 30
	spark.GPUs = []hw.GPU{g}
	f = CheckMachine(c, Meta{}, spark, Options{}).Groups[0].Fits[0]
	if ch := check(f, "memory"); ch.State != "unknown" || !strings.Contains(ch.Text, "may use 64.0 GiB") {
		t.Errorf("limit, use unread: %+v", ch)
	}
	g.SharedUsed, g.SharedUsedKnown = 62<<30, true
	spark.GPUs = []hw.GPU{g}
	f = CheckMachine(c, Meta{}, spark, Options{}).Groups[0].Fits[0]
	if ch := check(f, "memory"); ch.State != "busy" || !strings.Contains(ch.Text, "the GPU may take 2.0 GiB more") {
		t.Errorf("limit nearly used: %+v", ch)
	}
	g.SharedLimit = 2 << 30
	spark.GPUs = []hw.GPU{g}
	f = CheckMachine(c, Meta{}, spark, Options{}).Groups[0].Fits[0]
	if ch := check(f, "memory"); ch.State != "fail" || !strings.Contains(ch.Text, "the GPU may use 2.0 GiB") {
		t.Errorf("limit under the weights: %+v", ch)
	}
	// A card picked by memory from the driver's list says so.
	xtx := m
	xtx.GPUs = []hw.GPU{gpu("amd", "AMD Navi 31 [Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M]", 24)}
	r = CheckMachine(c, Meta{}, xtx, Options{})
	if gr := r.Groups[0]; !gr.ByMemory || check(gr.Fits[0], "card").State != "warn" || !strings.Contains(check(gr.Fits[0], "card").Text, "by its memory") {
		t.Errorf("by memory: %+v", gr)
	}
	// The ambiguous AMD card says why it has no recipes, and borrows none.
	amd := m
	amd.GPUs = []hw.GPU{gpu("amd", "AMD Navi 48 [Radeon RX 9070/9070 XT/9070 GRE]", 16)}
	r = CheckMachine(c, Meta{}, amd, Options{})
	if gr := r.Groups[0]; len(gr.Fits) != 0 || !strings.Contains(gr.Why, "rx-9070-16gb, rx-9070-xt-16gb") || !strings.Contains(gr.Why, "generation of AMD") {
		t.Errorf("ambiguous: %+v", gr)
	}
}

func TestReportedAndFailedRunsAreNotChecks(t *testing.T) {
	b := testBody()
	rec := b["recipes"].(map[string]any)
	rec["nvidia/rtx-5090-32gb/qwen.win.128k"].(map[string]any)["proof"] = []map[string]any{{"at": "2026-11-01", "on": "miaai-lab", "gates": "", "claims": "reasoning tools", "tps": 40, "reported": true}}
	rec["nvidia/rtx-5090-32gb/tiny.sglang.32k"].(map[string]any)["proof"] = []map[string]any{{"at": "2026-11-01", "on": "owner", "gates": fullGates, "tps": 9.5, "failed": "speed"}}
	c, err := Parse(rawCatalog(t, b))
	if err != nil {
		t.Fatal(err)
	}
	r := CheckMachine(c, Meta{}, forge(), Options{})
	win := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.win.128k")
	if win.Tools || win.Agent || win.SpeedFrom != "reported by miaai-lab" || !strings.Contains(check(win, "tools").Text, "publisher reports") {
		t.Errorf("reported: %+v", win)
	}
	tiny := fitByKey(t, r, "nvidia/rtx-5090-32gb/tiny.sglang.32k")
	if ch := check(tiny, "run"); ch.State != "warn" || !strings.Contains(ch.Text, "failed the registry's speed check") {
		t.Errorf("failed run: %+v", tiny.Checks)
	}
	if tiny.SpeedFrom != "measured in the registry's run on this card" {
		t.Errorf("speed from %q", tiny.SpeedFrom)
	}
}

func TestBusiestOfTheCardsUsed(t *testing.T) {
	c := testCatalog(t)
	m := forge()
	idle, busy := m.GPUs[0], m.GPUs[0]
	idle.VRAMUsed, busy.VRAMUsed = 100<<20, 20<<30
	m.GPUs = []hw.GPU{busy, idle}
	r := CheckMachine(c, Meta{}, m, Options{})
	if f := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.64k"); check(f, "gpu memory").State != "ok" {
		t.Errorf("one card: the idle one has room: %+v", f.Checks)
	}
	if f := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.128k.2x"); f.Status != Fits {
		t.Errorf("two cards, no fraction: %+v", f)
	}
}

func TestUncheckedAndHostAndBuild(t *testing.T) {
	b := testBody()
	rec := b["recipes"].(map[string]any)
	l := rec["nvidia/rtx-5090-32gb/qwen.win.128k"].(map[string]any)["launch"].(map[string]any)
	l["command"] = []string{"llama-server"} // no OS to tell
	l2 := rec["nvidia/rtx-5090-32gb/qwen.cuda.128k"].(map[string]any)["launch"].(map[string]any)
	l2["image"] = nil
	l2["build"] = map[string]any{"repo": "x/y", "commit": "abc"}
	c, err := Parse(rawCatalog(t, b))
	if err != nil {
		t.Fatal(err)
	}
	m := forge()
	m.GPUs[0].CUDA = ""
	r := CheckMachine(c, Meta{}, m, Options{})
	win := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.win.128k")
	if check(win, "host").State != "unknown" || len(win.Unchecked) == 0 {
		t.Errorf("host of no known OS: %+v", win)
	}
	built := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.cuda.128k")
	if built.Runs != "container" || !strings.Contains(check(built, "containers").Text, "built from source") {
		t.Errorf("built image: %+v", built)
	}
	if check(built, "cuda").State != "unknown" || built.Status != Fits || built.Unchecked[0] != "cuda" {
		t.Errorf("CUDA unread: %+v", built)
	}
}

func TestControlCharactersAreDropped(t *testing.T) {
	b := testBody()
	b["models"].(map[string]any)["qwen"].(map[string]any)["name"] = "Qwen\x1b]0;pwned\x07\x1b[2J\u202e-27B"
	c, err := Parse(rawCatalog(t, b))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Models["qwen"].Name; got != "Qwen]0;pwned[2J-27B" {
		t.Errorf("name %q", got)
	}
	r := CheckMachine(c, Meta{}, forge(), Options{})
	if f := fitByKey(t, r, "nvidia/rtx-5090-32gb/qwen.vllm.64k"); strings.ContainsAny(f.ModelName, "\x1b\x07") {
		t.Errorf("fit name %q", f.ModelName)
	}
}

func TestCtxLabel(t *testing.T) {
	for n, want := range map[int]string{262144: "256K", 199936: "~195K", 512: "512"} {
		if got := CtxLabel(n); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
}

func TestAppleVariantsAreOtherCards(t *testing.T) {
	c := Card{Name: "Apple M4"}
	if matchLen("apple-m4", c, norm("Apple M4")) == 0 {
		t.Error("M4 should match M4")
	}
	for _, n := range []string{"Apple M4 Pro", "Apple M4 Max", "Apple M4 Ultra"} {
		if matchLen("apple-m4", c, norm(n)) != 0 {
			t.Errorf("%s matched the M4 card", n)
		}
	}
	if matchLen("rtx-pro-6000", Card{Name: "RTX PRO 6000"}, norm("NVIDIA RTX PRO 6000 Blackwell Workstation Edition")) == 0 {
		t.Error("RTX PRO 6000 should still match")
	}
}

func TestLoadOnlyAFile(t *testing.T) {
	if _, _, err := Load(t.TempDir()); err == nil || !strings.Contains(err.Error(), "isn't a file") {
		t.Errorf("a folder was read as a catalog: %v", err)
	}
}
