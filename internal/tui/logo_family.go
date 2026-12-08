package tui

import (
	"regexp"
	"strings"
)

// A model's family logo says whose model it is. It is drawn where a row
// has no logo for where the model runs: a gateway AFK couldn't name, a
// model in a list before it runs anywhere.

// family is one model family with an embedded logo.
type family struct {
	// name is how the family is written.
	name string
	// re matches the last part of a model's name, lower-cased. Each is
	// anchored, so a longer word that only starts the same way ("phind")
	// isn't taken for it, and a family whose word is an everyday one
	// (phi, step, command, gpt, o1) also asks for the version or model
	// name that follows it ("step-by-step", "command-line" are none).
	re *regexp.Regexp
	// logo is the logo's file name; mono a single-colour mark, which has
	// a -light and a -dark copy.
	logo string
	mono bool
	// code is the family's 2-letter tag.
	code string
}

// families are checked in order: NVIDIA's Nemotron comes before the
// Llama it is sometimes named after. web/src/ui.tsx has the same table,
// and a test keeps the two alike.
var families = []family{
	{"Nemotron", regexp.MustCompile(`^(nemotron|llama-?[0-9.]+-nemotron)`), "nvidia", false, "NV"},
	{"Qwen", regexp.MustCompile(`^(qwen|qwq|qvq)([^a-z]|$)`), "qwen", false, "QW"},
	{"DeepSeek", regexp.MustCompile(`^deepseek([^a-z]|$)`), "deepseek", false, "DS"},
	{"Llama", regexp.MustCompile(`^((meta-)?llama-?v?[0-9]|codellama([^a-z]|$))`), "meta", false, "LL"},
	{"Gemma", regexp.MustCompile(`^(code|med)?gemma([^a-z]|$)`), "gemma", false, "GM"},
	{"Gemini", regexp.MustCompile(`^gemini-?([0-9]|pro|flash)`), "gemini", false, "GE"},
	{"Mistral", regexp.MustCompile(`^(mistral|mixtral|codestral|devstral|magistral|ministral|pixtral)([^a-z]|$)`), "mistral", false, "MI"},
	{"Phi", regexp.MustCompile(`^phi-?[0-9]`), "microsoft", false, "PH"},
	{"GLM", regexp.MustCompile(`^(chat)?glm-?[0-9]`), "zhipu", false, "GL"},
	{"MiniMax", regexp.MustCompile(`^(minimax[-_]|abab[0-9])`), "minimax", false, "MM"},
	{"Cohere", regexp.MustCompile(`^((c4ai-)?command-(r|a|light|nightly)([^a-z]|$)|(c4ai-)?aya-(expanse|vision|23|101))`), "cohere", false, "CO"},
	{"StepFun", regexp.MustCompile(`^step-?[0-9]([^0-9]|$)`), "stepfun", false, "SF"},
	{"Granite", regexp.MustCompile(`^granite(-code|-guardian|-embedding)?[-:]?[0-9]`), "ibm", true, "GR"},
	{"LFM", regexp.MustCompile(`^lfm-?[0-9]`), "liquid", true, "LF"},
	{"Hermes", regexp.MustCompile(`^(nous-)?hermes-?[0-9]`), "nousresearch", true, "HE"},
	{"Kimi", regexp.MustCompile(`^(kimi-|moonshot-v)`), "kimi", true, "KM"},
	{"GPT", regexp.MustCompile(`^(gpt-?[0-9][0-9.]*(o|-|:|$)|gpt-oss|chatgpt-|o[134](-(mini|pro|preview|high|deep-research))*(-[0-9]{4}-[0-9]{2}-[0-9]{2})?$)`), "openai", true, "OA"},
	{"Claude", regexp.MustCompile(`^claude-(opus|sonnet|haiku|fable|mythos|instant|[0-9])`), "claude", false, "CL"},
	{"Grok", regexp.MustCompile(`^grok-?([0-9]|code|beta)`), "grok", true, "GK"},
}

// familyCodes are the tags of the family logos by file name, for the
// logos that aren't a CLI's or an engine's.
var familyCodes = func() map[string]string {
	m := map[string]string{}
	for _, f := range families {
		m[f.logo] = f.code
	}
	return m
}()

// gatewayMark starts the name of a family logo's copy for gateway rows:
// the same mark with the gateway's dot in its corner, so a model that
// comes through a gateway never draws as the CLI or the gateway kind
// whose logo its family shares.
const gatewayMark = "gw-"

var vendorPrefix = regexp.MustCompile(`^([a-z]+\.)+`)

// modelFamily finds a model's family from the last path part of its
// name ("openai/gpt-oss-20b", "hf.co/unsloth/Qwen3-8B-GGUF:Q4").
func modelFamily(model string) (family, bool) {
	// ASCII only, so the web UI's copy of this reads every name alike.
	n := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, strings.Trim(model, " \t\r\n"))
	if i := strings.LastIndexByte(n, '/'); i >= 0 {
		n = n[i+1:]
	}
	// A cloud's vendor prefix: anthropic.claude-..., us.meta.llama3-...
	n = vendorPrefix.ReplaceAllString(n, "")
	n = strings.ReplaceAll(n, " ", "-")
	for _, f := range families {
		if f.re.MatchString(n) {
			return f, true
		}
	}
	return family{}, false
}

// file is the family's logo file for this terminal's background.
func (f family) file(dark bool) string {
	switch {
	case !f.mono:
		return f.logo
	case dark:
		return f.logo + "-light"
	}
	return f.logo + "-dark"
}

// gatewayFamilyLogo is the logo for a model on a gateway AFK couldn't
// name: its family's mark with the gateway's dot, or "" when the family
// isn't known.
func (t Theme) gatewayFamilyLogo(model string) string {
	f, ok := modelFamily(model)
	if !ok {
		return ""
	}
	return gatewayMark + f.file(t.Dark)
}

// familyLogo is a model's family logo as a 2-cell segment: the image
// where the terminal draws them, else the family's tag. ok is false
// when the model's family isn't known.
func (t Theme) familyLogo(model string) (seg, bool) {
	f, ok := modelFamily(model)
	if !ok {
		return seg{}, false
	}
	if s, ok := t.drawLogo(f.file(t.Dark)); ok {
		return s, true
	}
	return sg(t.Badge(f.code), f.code), true
}
