package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bench"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func TestBenchModelsInventory(t *testing.T) {
	c := panelCore(t)
	c.Installed = func(h string) bool { return h == "codex" || h == "opencode" || h == "claude" }
	models := []string{"gpt-6.3-astra", "gpt-6.2-astra"}
	for i := range 14 {
		models = append(models, fmt.Sprintf("test-%d", i))
	}
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		switch h {
		case "codex":
			return harness.Account{ModelsKnown: true, Models: models}, true
		case "claude":
			return harness.Account{ModelsKnown: true, Models: []string{"test-0"}}, true
		case "opencode":
			return harness.Account{ModelsKnown: true, Models: []string{"opencode/big-pickle", "opencode/paid-free", "opencode/muse-ember-1.1-free", "elsewhere/big-pickle"}}, true
		}
		return harness.Account{}, false
	}
	path := bench.CatalogPath(c.Home, c.Getenv)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	score := 97.1
	cat := router.DefaultCatalog()
	for _, name := range []string{"GPT-6.3 Astra", "Muse Ember 1.1"} {
		cat.Models = append(cat.Models, router.ScoredModel{Name: name, Benchmarks: map[string]router.Benchmark{"coding_complex": {Score: &score, Name: "Agent #2", Basis: "measured", SyncedEpoch: time.Now().Unix()}}})
	}
	b, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	prices := modelprice.Snapshot{Checked: time.Now(), Models: map[string]string{"opencode/big-pickle": "free", "opencode/paid-free": "metered", "opencode/muse-ember-1.1-free": "free"}}
	if err := prices.Save(path); err != nil {
		t.Fatal(err)
	}
	list := func(args ...string) []tui.BenchRow {
		t.Helper()
		var out, errs bytes.Buffer
		if code := benchModels(c, append(args, "--json"), &out, &errs); code != 0 {
			t.Fatal(code, errs.String())
		}
		var doc struct{ Models []tui.BenchRow }
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Models
	}
	all := list("--task", "complex")
	if len(all) != 21 {
		t.Fatalf("want every report including duplicate names, got %d", len(all))
	}
	codex := list("--harness", "codex", "--task", "complex")
	if len(codex) != 16 || codex[0].Model != "gpt-6.3-astra" || codex[0].Score == nil || *codex[0].Score != score || codex[0].Evidence != "Agent #2" || codex[1].Score != nil {
		t.Fatalf("bad match: %+v", codex)
	}
	coding := list("--harness", "codex")
	if coding[0].Score != nil || coding[0].Basis != "unrated" || strings.Join(coding[0].Measured, ",") != "coding_complex" {
		t.Fatal("cross-task score or hidden model")
	}
	free := list("--free", "--task", "complex")
	if len(free) != 2 || free[0].Score == nil || free[1].Model != "opencode/big-pickle" || !strings.Contains(free[1].Note, "remote") || !strings.Contains(free[1].Note, "temporary free offer") || free[1].Price == "" || free[1].Score != nil {
		t.Fatalf("free rows %+v", free)
	}
}
