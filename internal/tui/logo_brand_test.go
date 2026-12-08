package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// noBrandLogo are the kinds that publish no mark AFK can ship; they keep
// their text tag.
var noBrandLogo = []string{"tabbyapi"}

// Every gateway kind and engine AFK knows has a logo on both terminal
// backgrounds, so adding one in Config shows its mark. (Terminals without
// images draw a pixel mark, except for thin marks, which keep their text
// tag there by design.)
func TestBrandLogosCoverEveryGatewayAndEngine(t *testing.T) {
	names := logoNames()
	kinds := append(slices.Clone(config.Gateways), config.Engines...)
	for _, kind := range kinds {
		for _, dark := range []bool{true, false} {
			name := NewTheme(dark).brandLogo(kind)
			if slices.Contains(noBrandLogo, kind) {
				if name != "" {
					t.Errorf("%s is listed as having no logo but maps to %q", kind, name)
				}
				continue
			}
			if !slices.Contains(names, name) {
				t.Errorf("%s (dark=%v): logo %q is not embedded", kind, dark, name)
			}
		}
	}
	for kind := range brandLogos {
		if !slices.Contains(kinds, kind) {
			t.Errorf("logo for %q, which is no gateway kind or engine", kind)
		}
	}
	for kind := range engineCodes {
		if !slices.Contains(config.Engines, kind) {
			t.Errorf("engine code for %q, which config does not know", kind)
		}
	}
}

// A gateway row and an engine draw their own marks, a gateway kind
// without one keeps the GW tag, and single-colour marks follow the background.
func TestBrandLogoCells(t *testing.T) {
	ids := Logos{}
	for i, n := range logoNames() {
		ids[n] = uint32(logoBase + i)
	}
	dark := NewTheme(true).WithLogos(ids)
	light := NewTheme(false).WithLogos(ids)
	gw := func(kind string) engine.Route {
		return engine.Route{LaunchClass: "claude-gateway", GatewayKind: kind}
	}
	if dark.logoName(gw("litellm")) != "litellm" || dark.logoName(gw("kong")) != "kong-light" || light.logoName(gw("kong")) != "kong-dark" {
		t.Error("gateway kinds should map to their logos")
	}
	if dark.logoName(gw("vllm")) != "vllm" || light.logoName(gw("ollama")) != "ollama-dark" {
		t.Error("a gateway whose kind is an engine should use the engine's logo")
	}
	if s := (line{dark.logo(gw("somegateway"))}).plain(); s != "GW" {
		t.Errorf("an unknown gateway kind should keep the GW tag, got %q", s)
	}
	if s := (line{dark.logo(gw(""))}).plain(); s != "GW" {
		t.Errorf("a gateway of no kind should keep the GW tag, got %q", s)
	}
	for _, e := range config.Engines {
		if slices.Contains(noBrandLogo, e) {
			continue
		}
		if s := (line{dark.engineLogo(e)}).plain(); s == engineCodes[e] {
			t.Errorf("%s fell back to its text tag", e)
		}
	}
	if s := (line{dark.engineLogo("someengine")}).plain(); s != "LO" {
		t.Errorf("an unknown engine should read LO, got %q", s)
	}
}

// A model's family is read from the last part of its name, and never
// from a longer word that only starts the same way.
func TestModelFamily(t *testing.T) {
	for model, want := range map[string]string{
		"qwen36-27b": "qwen", "Qwen3.8-27B": "qwen", "hf.co/unsloth/Qwen3-8B-GGUF:Q4_K_M": "qwen", "qwq-32b": "qwen", "qwen3:8b": "qwen",
		"deepseek-v4.1-flash": "deepseek", "openai/deepseek-v4.1-flash": "deepseek",
		"llama3.3:70b": "meta", "meta-llama/Llama-4-Scout": "meta", "meta-llama-3.1-8b": "meta", "codellama:13b": "meta",
		"gemma-4-12b": "gemma", "Gemma 4 12B": "gemma", "gemini-4-hydrogen-high": "gemini",
		"mistral-small": "mistral", "devstral-2": "mistral", "phi-4": "microsoft", "phi4:14b": "microsoft",
		"glm-5": "zhipu", "Nemotron 3.5 Lightning 30B-A3B": "nvidia", "llama-3.1-nemotron-70b": "nvidia",
		"granite4:8b": "ibm", "LFM2.5-2.6B": "liquid", "hermes-4-70b": "nousresearch", "kimi-k3": "kimi",
		"openai/gpt-oss-20b": "openai", "gpt-oss:20b": "openai", "gpt-6.2-sol": "openai", "o3": "openai", "o3-mini": "openai",
		"command-r": "cohere", "c4ai-command-r-plus": "cohere", "aya-expanse": "cohere", "step-3": "stepfun",
		"claude-fable-5-2": "claude", "grok-4.7": "grok", "minimax-m3": "minimax",
		// Names as hosted APIs and clouds spell them.
		"grok-code-fast-1": "grok", "gemini-pro-latest": "gemini", "o3-mini-2025-01-31": "openai", "o3-deep-research": "openai",
		"chatgpt-4o-latest": "openai", "bedrock/anthropic.claude-sonnet-4-5-v1:0": "claude", "us.anthropic.claude-opus-4": "claude",
		"meta.llama3-70b-instruct-v1:0": "meta", "accounts/fireworks/models/llama-v3p1-70b-instruct": "meta", "nous-hermes2": "nousresearch",
		"c4ai-aya-expanse-8b": "cohere", "granite-code:8b": "ibm", "minimax_m2": "minimax", "step-2-16k": "stepfun",
		// A checkpoint of a fine-tune, not StepFun.
		"step-12000": "", "checkpoints/step-500": "",
		// Not a family AFK has a logo for, or only the start of another word.
		"phind-codellama": "", "stepmother": "", "step-by-step-solver": "", "step_distill": "", "commander": "", "command-line-helper": "",
		"command_model": "", "phi-redactor": "", "phi-detector-bert": "", "phi_local": "", "gpt-j": "", "gpt-sw3": "", "gpt4all-falcon": "",
		"o1-labs-model": "", "o4-voice-clone": "", "o3x": "", "llama.cpp": "", "llama-server": "", "claude2-alpaca": "",
		"nanbeige4.3-33b": "", "ornith-1.5": "", "": "", "big-pickle": "", "yi-large": "", "dolphin-llama3": "", "aya": "",
	} {
		f, ok := modelFamily(model)
		if f.logo != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", model, f.logo, ok, want)
		}
	}
	// Every family's logo, and its copy for gateways, is embedded on both
	// backgrounds.
	names := logoNames()
	for _, f := range families {
		for _, dark := range []bool{true, false} {
			for _, n := range []string{f.file(dark), gatewayMark + f.file(dark)} {
				if !slices.Contains(names, n) {
					t.Errorf("%s (dark=%v): logo %q is not embedded", f.name, dark, n)
				}
			}
		}
		if len(f.code) != 2 {
			t.Errorf("%s: tag %q", f.logo, f.code)
		}
	}
}

// The web UI's family table is this one: same names, patterns, logos.
func TestWebFamiliesMatch(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "ui.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	rows := regexp.MustCompile("(?m)^  \\[\"([^\"]+)\", /(.+)/, \"([a-z]+)\", (true|false)\\],$").FindAllStringSubmatch(string(b), -1)
	if len(rows) != len(families) {
		t.Fatalf("web has %d families, the TUI %d", len(rows), len(families))
	}
	for i, f := range families {
		r := rows[i]
		if r[1] != f.name || r[2] != f.re.String() || r[3] != f.logo || (r[4] == "true") != f.mono {
			t.Errorf("family %d: web %v, TUI %s %s %s %v", i, r[1:], f.name, f.re, f.logo, f.mono)
		}
	}
}

// A gateway AFK can't name shows whose model it is, marked as a
// gateway's so it never draws as a CLI's row or a named gateway's; a
// named gateway keeps its own logo, and where it runs is the gateway.
func TestGatewayFamilyLogo(t *testing.T) {
	ids := Logos{}
	for i, n := range logoNames() {
		ids[n] = uint32(logoBase + i)
	}
	gw := func(kind, model string) engine.Route {
		return engine.Route{LaunchClass: "claude-gateway", GatewayKind: kind, Model: model}
	}
	plain := NewTheme(true)
	for mode, th := range map[string]Theme{"kitty": plain.WithLogos(ids), "tokens": plain.WithLogos(PixelLogos())} {
		if n := th.logoName(gw("", "qwen36-27b")); n != "gw-qwen" {
			t.Errorf("%s unnamed gateway: %q", mode, n)
		}
		if n := th.logoName(gw("litellm", "qwen36-27b")); n != "litellm" {
			t.Errorf("%s named gateway: %q", mode, n)
		}
		if n := th.logoName(gw("", "granite4")); n != "gw-ibm-light" {
			t.Errorf("%s single-colour family: %q", mode, n)
		}
		for model, other := range map[string]engine.Route{
			"claude-sonnet-4-5": {Harness: "claude"}, "qwen3-coder": {Harness: "qwen"}, "gemini-3-pro": {Harness: "gemini"},
			"kimi-k3": {Harness: "kimi"}, "grok-4.7": {Harness: "grok"}, "gpt-oss-20b": gw("openai", "x"),
		} {
			if th.logoName(gw("", model)) == th.logoName(other) {
				t.Errorf("%s: a gateway serving %s draws as %+v", mode, model, other)
			}
		}
		if s := th.gatewayLogo(gw("", "qwen36-27b")); s.s != "GW" {
			t.Errorf("%s: where it runs is %q", mode, s.s)
		}
	}
	// Without images, and for a family AFK doesn't know, the tag says
	// where it runs.
	if s := plain.logo(gw("", "qwen36-27b")); s.s != "GW" {
		t.Errorf("no images: %q", s.s)
	}
	if s := plain.WithLogos(ids).logo(gw("", "big-pickle")); s.s != "GW" {
		t.Errorf("unknown family with images: %q", s.s)
	}
	// A pixel mark is too small for the dot: the row keeps its tag.
	if s := plain.WithLogos(BlockLogos()).logo(gw("", "qwen36-27b")); s.s != "GW" {
		t.Errorf("pixel marks: %q", s.s)
	}
	for n := range BlockLogos() {
		if strings.HasPrefix(n, gatewayMark) {
			t.Errorf("%s has a pixel mark", n)
		}
	}
	// The token under a gateway family image reads GW too.
	if c := logoCode("gw-qwen"); c != "GW" {
		t.Errorf("token %q", c)
	}
	// In lists of local models the family is drawn plainly, or as its tag.
	if s, ok := plain.familyLogo("Qwen3.8-27B"); !ok || s.s != "QW" {
		t.Errorf("family tag: %q %v", s.s, ok)
	}
	if _, ok := plain.familyLogo("Nanbeige4.3-33B"); ok {
		t.Error("an unknown family got a logo")
	}
}
