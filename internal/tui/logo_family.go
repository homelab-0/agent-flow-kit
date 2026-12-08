package tui

import "strings"

// A model's family logo says whose model it is. It is drawn where the
// row has no logo for where the model runs: a gateway AFK couldn't name,
// a model listed before it is anywhere.

// families are the model families with an embedded logo, each with the
// words its models' names start with, the logo's file name, whether the
// mark is single-colour (a -light and a -dark copy) and its text tag.
// Longer words come first where one starts another.
var families = []struct {
	words []string
	logo  string
	mono  bool
	code  string
}{
	{[]string{"qwen", "qwq", "qvq"}, "qwen", false, "QW"},
	{[]string{"deepseek"}, "deepseek", false, "DS"},
	{[]string{"llama", "meta-llama", "codellama"}, "meta", false, "LL"},
	{[]string{"gemma", "codegemma", "medgemma"}, "gemma", false, "GM"},
	{[]string{"gemini"}, "gemini", false, "GE"},
	{[]string{"mistral", "mixtral", "codestral", "devstral", "magistral", "ministral", "pixtral"}, "mistral", false, "MS"},
	{[]string{"phi"}, "microsoft", false, "PH"},
	{[]string{"glm", "chatglm", "codegeex"}, "zhipu", false, "GL"},
	{[]string{"nemotron"}, "nvidia", false, "NV"},
	{[]string{"minimax", "abab"}, "minimax", false, "MM"},
	{[]string{"command", "aya", "c4ai"}, "cohere", false, "CO"},
	{[]string{"step"}, "stepfun", false, "SF"},
	{[]string{"granite"}, "ibm", true, "GR"},
	{[]string{"lfm"}, "liquid", true, "LF"},
	{[]string{"hermes"}, "nousresearch", true, "HE"},
	{[]string{"kimi", "moonshot"}, "kimi", true, "KM"},
	{[]string{"gpt", "o1", "o3", "o4"}, "openai", true, "OA"},
	{[]string{"claude"}, "claude", false, "CL"},
	{[]string{"grok"}, "grok", true, "GK"},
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

// modelFamily finds a model's family from its name: the name's last
// path part ("openai/gpt-oss-20b", "hf.co/unsloth/Qwen3-8B-GGUF:Q4")
// must start with one of the family's words, followed by something that
// isn't a letter ("phi-4" is Phi, "phind" is not). ok is false when no
// family fits.
func modelFamily(model string) (logo string, mono bool, code string, ok bool) {
	n := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(n, '/'); i >= 0 {
		n = n[i+1:]
	}
	for _, f := range families {
		for _, w := range f.words {
			if !strings.HasPrefix(n, w) {
				continue
			}
			if rest := n[len(w):]; rest == "" || rest[0] < 'a' || rest[0] > 'z' {
				return f.logo, f.mono, f.code, true
			}
		}
	}
	return "", false, "", false
}

// familyLogoName is the embedded logo of a model's family for this
// terminal's background, or "" for none.
func (t Theme) familyLogoName(model string) string {
	logo, mono, _, ok := modelFamily(model)
	switch {
	case !ok:
		return ""
	case !mono:
		return logo
	case t.Dark:
		return logo + "-light"
	}
	return logo + "-dark"
}

// familyLogo is a model's family logo as a 2-cell segment: the image
// where the terminal draws them, else the family's tag. ok is false
// when the model's family isn't known.
func (t Theme) familyLogo(model string) (seg, bool) {
	_, _, code, ok := modelFamily(model)
	if !ok {
		return seg{}, false
	}
	if s, ok := t.drawLogo(t.familyLogoName(model)); ok {
		return s, true
	}
	return sg(t.Badge(code), code), true
}
