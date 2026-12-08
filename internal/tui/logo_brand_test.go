package tui

import (
	"slices"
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
		"qwen36-27b": "qwen", "Qwen3.8-27B": "qwen", "hf.co/unsloth/Qwen3-8B-GGUF:Q4_K_M": "qwen", "qwq-32b": "qwen",
		"deepseek-v4.1-flash": "deepseek", "openai/deepseek-v4.1-flash": "deepseek",
		"llama3.3:70b": "meta", "meta-llama/Llama-4-Scout": "meta", "gemma-4-12b": "gemma", "Gemma 4 12B": "gemma",
		"mistral-small": "mistral", "devstral-2": "mistral", "phi-4": "microsoft", "phi4:14b": "microsoft",
		"glm-5": "zhipu", "Nemotron 3.5 Lightning 30B-A3B": "nvidia", "granite4:8b": "ibm", "LFM2.5-2.6B": "liquid",
		"hermes-4-70b": "nousresearch", "kimi-k3": "kimi", "openai/gpt-oss-20b": "openai", "o3": "openai",
		// Not a family AFK has a logo for, or only the start of another word.
		"phind-codellama": "", "stepmother": "", "commander": "", "o3x": "", "nanbeige4.3-33b": "", "ornith-1.5": "", "": "", "big-pickle": "",
	} {
		got, _, _, ok := modelFamily(model)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", model, got, ok, want)
		}
	}
	// Every family's logo is embedded on both backgrounds, and has a tag.
	names := logoNames()
	for _, f := range families {
		for _, dark := range []bool{true, false} {
			if n := NewTheme(dark).familyLogoName(f.words[0]); !slices.Contains(names, n) {
				t.Errorf("%s (dark=%v): logo %q is not embedded", f.words[0], dark, n)
			}
		}
		if len(f.code) != 2 {
			t.Errorf("%s: tag %q", f.logo, f.code)
		}
	}
}

// A gateway AFK can't name shows whose model it is; a named gateway
// keeps its own logo, and an unknown family keeps the GW tag.
func TestGatewayFamilyLogo(t *testing.T) {
	ids := Logos{}
	for i, n := range logoNames() {
		ids[n] = uint32(logoBase + i)
	}
	th := NewTheme(true).WithLogos(ids)
	gw := func(kind, model string) engine.Route {
		return engine.Route{LaunchClass: "claude-gateway", GatewayKind: kind, Model: model}
	}
	if n := th.logoName(gw("", "qwen36-27b")); n != "qwen" {
		t.Errorf("unnamed gateway: %q", n)
	}
	if n := th.logoName(gw("litellm", "qwen36-27b")); n != "litellm" {
		t.Errorf("named gateway: %q", n)
	}
	if n := th.logoName(gw("", "granite4")); n != "ibm-light" {
		t.Errorf("single-colour family: %q", n)
	}
	plain := NewTheme(true)
	// Without images the tag says where it runs.
	if s := plain.logo(gw("", "qwen36-27b")); s.s != "GW" {
		t.Errorf("no images: %q", s.s)
	}
	if s := th.logo(gw("", "big-pickle")); s.s != "GW" {
		t.Errorf("unknown family with images: %q", s.s)
	}
	if s := plain.logo(gw("", "big-pickle")); s.s != "GW" {
		t.Errorf("unknown family: %q", s.s)
	}
	if s := plain.logo(gw("litellm", "qwen36-27b")); s.s != "GW" {
		t.Errorf("named gateway without images: %q", s.s)
	}
}
