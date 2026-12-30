package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

var (
	envNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	vendorVarRE  = regexp.MustCompile(`^(CLAUDE_|ANTHROPIC_|OPENAI_|CODEX_|XAI_|GROK_|GEMINI_|GOOGLE_|OPENCODE_)`)
	planPoolRE   = regexp.MustCompile(`^(anthropic-max|openai-plus|xai-grok|antigravity-pool)$|-oauth$`)
	effortTierRE = regexp.MustCompile(`-(low|medium|high)$`)
)

// knownVendorVars are the Claude/Anthropic credential variables, unset for
// a gateway launch so the plan login never reaches the gateway.
var knownVendorVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN",
	"CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR", "CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR", "CLAUDE_CODE_SESSION_ACCESS_TOKEN",
	"CLAUDE_CODE_SESSIONS_OAUTH_TOKEN", "ANTHROPIC_IDENTITY_TOKEN", "ANTHROPIC_IDENTITY_TOKEN_FILE", "ANTHROPIC_CUSTOM_HEADERS",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
}

// gatewayKeyVarOK: the gateway key must come from a plain variable that is
// not a vendor credential, so a plan token can never pass as the key.
func gatewayKeyVarOK(name string) bool {
	return envNameRE.MatchString(name) && !vendorVarRE.MatchString(name)
}

// planError is a launch plan that refuses, with the reason.
func planError(msg string) (*engine.LaunchPlan, error) {
	return nil, &engine.PlanError{Reason: msg}
}

// Both continuation previews and launches must use the installed
// version's permission tables. The route card uses interactive flags.
func (c *Core) launchManifest(ctx context.Context, h string) (harness.Manifest, bool) {
	man, ok := harness.ManifestFor(h)
	if ok && man.Modes.OlderBefore != "" {
		if a, found := harness.Lookup(h); found {
			if bin := harness.Locate(c.Harness, a); bin != "" {
				man = man.ForVersion(c.versionFor(ctx, h, bin))
			}
		}
	}
	return man, ok
}

// ChatMode previews the permissions for a turn in the current checkout.
// Do not prepare credentials, create output files or authorize a launch.
func (c *Core) ChatMode(ctx context.Context, h, perm string, pass []string) engine.ModeInfo {
	man, ok := c.launchManifest(ctx, h)
	if !ok || ctx.Err() != nil || perm == "" {
		return engine.ModeInfo{}
	}
	if man.YoloIn(pass) {
		perm = "yolo"
	}
	if perm == "yolo" {
		if man.DirIn(pass) != "" || c.checkYolo() != nil {
			return engine.ModeInfo{Note: "yolo blocked"}
		}
		if man.ModeIn(pass) != "" {
			return engine.ModeInfo{Note: "yolo with custom flags"}
		}
	} else if man.ModeIn(pass) != "" {
		return engine.ModeInfo{Note: "conflicting permission flag"}
	}
	_, ran, note, ok := man.ModeFlags(perm, true)
	if !ok {
		return engine.ModeInfo{Note: note}
	}
	return engine.ModeInfo{Mode: ran, Note: note}
}

// LaunchPlan works out how to start a route: the command, the environment
// it needs and where its answer goes. Every launch passes here, so the
// gateway rule is checked here too, for pinned routes and routes a front
// end chose: a plan login is never sent through a gateway.
// perm is the permission mode asked for ("" is ask). When the CLI can't do
// it, the next stricter mode it can do is used and the plan says so; a CLI
// that can do nothing as strict is refused.
func (c *Core) LaunchPlan(ctx context.Context, r engine.Route, mode string, perm string, pass []string, prompt string) (*engine.LaunchPlan, error) {
	return c.launchPlan(ctx, r, mode, perm, pass, prompt, "", "", false)
}

// ContinuePlan is the print plan for a follow-up: the same run as
// LaunchPlan's, carrying on the CLI's own session id instead of starting
// a new one. A CLI whose manifest has no session.continue is refused.
func (c *Core) ContinuePlan(ctx context.Context, r engine.Route, perm string, pass []string, prompt, session string) (*engine.LaunchPlan, error) {
	if session == "" {
		return nil, &UsageError{"a follow-up needs the session to carry on"}
	}
	return c.launchPlan(ctx, r, "print", perm, pass, prompt, session, "", false)
}

// tools, when set, is the MCP config file offering a caller's tools: the
// run is in answer mode with the CLI's completion flags in place of the
// mode's (harness.Completion). onStdin leaves the prompt off the command
// line, for a run that is sent it there.
func (c *Core) launchPlan(ctx context.Context, r engine.Route, mode string, perm string, pass []string, prompt, session, tools string, onStdin bool) (*engine.LaunchPlan, error) {
	h, m, e := r.Harness, r.Model, r.Effort
	if mode != "interactive" && mode != "print" {
		return nil, &UsageError{"--mode must be interactive or print"}
	}
	if h == "" {
		return nil, &UsageError{"the launch plan needs a route with a harness"}
	}
	if mode == "print" && prompt == "" {
		return nil, &UsageError{"a print plan needs a prompt"}
	}
	cclass, pool := r.CostClass, r.EntitlementPool
	// Which CLI runs which model with which login is your choice; AFK
	// launches what you route to. The one refusal left is credential
	// safety: a plan login is never sent to a gateway (another party's
	// server).
	if strings.HasSuffix(r.LaunchClass, "-gateway") && (cclass == "subscription" || planPoolRE.MatchString(pool)) {
		return planError("the " + pool + " plan login is never sent through a gateway")
	}
	if r.IsLocal() && (cclass == "subscription" || planPoolRE.MatchString(pool)) {
		return planError("the " + pool + " plan login is never used for a local model")
	}

	if err := c.admitCost(ctx, r, pass); err != nil {
		return nil, err
	}
	if perm == "" {
		perm = "ask"
	}
	man, ok := c.launchManifest(ctx, h)
	if !ok {
		return planError("no launch for " + h + " here (is it installed?)")
	}
	var cont []string
	if session != "" {
		if cont = man.ContinueArgv(session); cont == nil {
			return planError(h + " can't carry on a conversation from a one-shot run")
		}
	}
	// The CLI's own skip-permissions flag given through --pass is yolo,
	// so it gets the same trust check, and the plan says yolo.
	passNote := ""
	if perm != "yolo" && man.YoloIn(pass) {
		perm, passNote = "yolo", "--pass gave "+h+"'s own skip-permissions flag, so this runs as yolo"
	}
	// AFK sets the mode. Any other flag of the CLI's that changes it would
	// run after AFK's own and win, with the plan still naming the stricter
	// mode, so --pass takes one only in a yolo run.
	if perm != "yolo" {
		if f := man.ModeIn(pass); f != "" {
			return nil, &UsageError{"--pass can't take " + h + "'s " + f + ": it changes the permission mode, which afk sets with --mode (read-only, ask, edits, auto or yolo); only a yolo run takes it"}
		}
	}
	// Trust is checked again for every yolo plan (a retry, or a card
	// left open while trust was removed), against the settings now.
	if perm == "yolo" {
		if err := c.checkYolo(); err != nil {
			return nil, err
		}
		if d := man.DirIn(pass); d != "" {
			return nil, &UsageError{"yolo checks trust for the directory afk runs in, so it can't take " + h + "'s " + d + " in --pass; run afk from that directory instead"}
		}
	}
	stepNote := ""
	if c.OwnWorktree && perm == "edits" && c.repoAllows("auto") {
		if up, ok := man.EditsStepUp(mode == "print"); ok {
			perm, stepNote = up, h+": no edits mode, so it runs in "+up+" inside this run's own worktree"
		}
	}
	modeFlags, ran, modeNote, ok := man.ModeFlags(perm, mode == "print")
	if ok && stepNote != "" {
		if modeNote != "" {
			stepNote += " (" + strings.TrimPrefix(modeNote, h+": ") + ")"
		}
		modeNote = stepNote
	}
	if !ok {
		if modeNote == "" {
			modeNote = perm + " is not a permission mode (read-only, ask, edits, auto or yolo)"
		}
		return planError(modeNote)
	}
	if passNote != "" {
		modeNote = passNote
	}
	if tools != "" {
		if ran != "answer" {
			return planError("a call with tools runs in answer mode")
		}
		f := man.CompletionFlags(tools)
		if f == nil {
			return planError(h + " can't take a caller's tools")
		}
		modeFlags, modeNote = f, ""
	}
	if ran == "answer" && man.Modes.AnswerOnly != "" {
		if err := c.answerVersionOK(ctx, h, man.Modes.AnswerOnly); err != nil {
			return planError(err.Error())
		}
	}

	// A one-shot run, or one without a terminal, never shows the CLI's own "trust this folder?"
	// question, so the settings a directory carries (hooks, permission
	// rules, environment, MCP servers) would load unasked. Outside a
	// trusted repository the CLI is kept to your own settings where it
	// has a flag for that, and the plan says so either way.
	configNote := ""
	// An answer-mode run loads no settings at all, so there is nothing
	// of the directory's to keep out.
	if ran != "answer" && (mode == "print" || c.NoTerminal) && (man.Modes.ProjectConfig == "" || man.Modes.ProjectConfig == "unknown") {
		if flags, note := c.projectConfig(man); note != "" {
			modeFlags, configNote = append(modeFlags, flags...), note
		}
	}

	set, from, refs, unset, err := c.launchEnv(r)
	if err != nil {
		return planError(err.Error())
	}
	// The CLI's own auto-compaction off (session.no_compact), so AFK, not
	// the CLI, decides when a session starts afresh. An answer-mode run
	// has no session to keep. Settings that can't be read leave it on.
	if len(man.Context.NoCompactEnv) > 0 && ran != "answer" && c.noCompact() {
		if set == nil {
			set = map[string]string{}
		}
		for k, v := range man.Context.NoCompactEnv {
			set[k] = v
		}
	}
	// MCP tokens kept in a secret store reach this CLI only, read when it
	// starts (secrets.go).
	for k, v := range c.mcpTokenRefs(h) {
		if _, taken := refs[k]; !taken {
			// Answer mode disables the CLI's own MCP servers. Drop
			// inherited token variables too, but never look up their
			// values. A gateway's own credential remains in refs.
			if ran != "answer" {
				if refs == nil {
					refs = map[string]string{}
				}
				refs[k] = v
			}
			if !slices.Contains(unset, k) {
				unset = append(unset, k)
			}
		}
	}
	// AFK's own secrets stay out of the CLI's environment (secrets.go).
	secretConsumer := h
	if ran == "answer" {
		secretConsumer = "" // No synced server needs a benchmark key.
		// A synced server may instead read its bearer or stdio secrets
		// directly from the parent environment. Keep the CLI's own login,
		// home and executable lookup. BuildEnv copies gateway sources
		// before removing them and applies the route's own values last.
		for name := range c.mcpEnvVars(h) {
			switch strings.ToUpper(name) {
			case "HOME", "PATH", "USERPROFILE", "SYSTEMROOT", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME":
				continue
			}
			if gatewayKeyVarOK(strings.ToUpper(name)) && !slices.Contains(unset, name) {
				unset = append(unset, name)
			}
		}
	}
	for _, n := range c.ownSecretVars(secretConsumer) {
		if !slices.Contains(unset, n) {
			unset = append(unset, n)
		}
	}
	sort.Strings(unset)
	cxout := ""
	if mode == "print" && h == "codex" {
		f, err := os.CreateTemp("", "afk-cli-cx.*")
		if err != nil {
			return nil, err
		}
		cxout = f.Name()
		f.Close()
	}
	if onStdin {
		prompt = ""
	}
	argv := c.launchArgv(h, m, e, mode, modeFlags, prompt, cxout, pass, cont)
	if argv == nil {
		if cxout != "" {
			os.Remove(cxout)
		}
		return planError("no launch for " + h + " here (is it installed?)")
	}
	var answer json.RawMessage = []byte("null")
	if mode == "print" {
		if h == "codex" {
			answer, _ = json.Marshal(map[string]any{"format": "text-file", "file": cxout})
		} else {
			answer = []byte(`{"format":"json","file":null}`)
		}
	}
	cwd := c.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return &engine.LaunchPlan{
		Schema: engine.SchemaLaunchPlan, OK: true, Argv: argv,
		EnvSet: set, EnvFrom: from, EnvRef: refs, EnvUnset: unset, Cwd: cwd, Answer: answer,
		Mode: ran, ModeNote: modeNote, ConfigNote: configNote,
		InstructionsNote: c.instructionsNote(ctx, h),
	}, nil
}

// noCompact is session.no_compact: whether AFK turns the CLI's own
// auto-compaction off. Settings that can't be read leave it on, its
// default.
func (c *Core) noCompact() bool {
	s, err := c.LoadSettings("")
	return err != nil || s.SessionNoCompact
}

// projectConfig is what a one-shot run does about the settings the
// working directory carries: nothing in a trusted repository; elsewhere
// the CLI's flags that keep it to your own settings, or, when it has none,
// only a note that says so.
func (c *Core) projectConfig(man harness.Manifest) (flags []string, note string) {
	// Settings that can't be read say nothing about trust, so the
	// directory counts as untrusted.
	root, ok := "", false
	s, err := c.LoadSettings(c.cwd())
	if err == nil {
		root, ok = config.Trusted(s, c.Home, c.trustDir())
	}
	if ok {
		return nil, ""
	}
	how := "this directory isn't in a git repository you trust"
	if err != nil {
		how = "afk couldn't read your settings to see whether this directory is trusted"
	} else if root != "" {
		how = root + " isn't trusted (afk trust add " + root + ")"
	}
	if len(man.Modes.UserConfig) > 0 {
		return append([]string{}, man.Modes.UserConfig...), man.Name + " runs with your own settings only, without this directory's (hooks, permission rules, MCP servers): " + how
	}
	return nil, "afk can't keep " + man.Name + " from loading this directory's own settings (hooks, permission rules, MCP servers), and " + how
}

// launchEnv is the environment a route needs. A gateway route runs claude
// against the gateway with the gateway's own key, from a config directory
// of its own, with every Claude/Anthropic variable unset, so the plan login
// is never sent to the gateway. env_from names the variable a secret is
// copied from at spawn time; no secret value is ever in the plan.
func (c *Core) launchEnv(r engine.Route) (set, from, refs map[string]string, unset []string, err error) {
	set, from, unset = map[string]string{}, map[string]string{}, []string{}
	if r.IsLocal() {
		set, from, unset, err = c.localEnv(r)
		return set, from, nil, unset, err
	}
	if !strings.HasSuffix(r.LaunchClass, "-gateway") {
		return set, from, nil, unset, nil
	}
	if r.GatewayURL == "" {
		return nil, nil, nil, nil, &UsageError{"this route goes through the model gateway and none is configured (add one with afk config, or set AFK_GATEWAY_URL)"}
	}
	if r.Harness != "claude" {
		return nil, nil, nil, nil, &UsageError{r.Harness + " cannot use the gateway without exposing its own plan login"}
	}
	// The key goes only to an address you configured: a config.toml
	// gateway's url, or the one from AFK_GATEWAY_URL (or an older
	// router.json). A route that names any other address (a route made
	// before the config changed, or one handed in from elsewhere) is
	// refused rather than given a key, whichever variable would supply it.
	s, err := c.LoadSettings("")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	name, g, found := s.GatewayFor(r.GatewayURL)
	yours := s.GatewayURL != "" && strings.TrimRight(r.GatewayURL, "/") == strings.TrimRight(s.GatewayURL, "/")
	if !found && !yours {
		var urls []string
		for _, n := range sortedNames(s.Gateways) {
			urls = append(urls, n+" = "+redactedURL(s.Gateways[n].URL))
		}
		if s.GatewayURL != "" && len(urls) == 0 {
			urls = append(urls, redactedURL(s.GatewayURL))
		}
		known := "none is configured"
		if len(urls) > 0 {
			known = strings.Join(urls, ", ")
		}
		return nil, nil, nil, nil, &UsageError{"the route's gateway " + redactedURL(r.GatewayURL) + " is not one you configured (" + known + "); route again so the gateway's own key is used"}
	}
	ref, err := c.gatewayKeyRef(name, g, found)
	if err != nil {
		return nil, nil, nil, nil, &UsageError{err.Error()}
	}
	set["ANTHROPIC_BASE_URL"] = r.GatewayURL
	set["CLAUDE_CONFIG_DIR"] = filepath.Join(c.stateDir(), "gateway-claude")
	if ref.Kind == "env" {
		if c.getenv(ref.Arg) == "" {
			return nil, nil, nil, nil, &UsageError{"the gateway needs its key in $" + ref.Arg + " (export it, or name another variable in AFK_GATEWAY_KEY_ENV)"}
		}
		from["ANTHROPIC_AUTH_TOKEN"] = ref.Arg
		return set, from, nil, c.vendorUnset(set, from), nil
	}
	// A key from a file, a command, 1Password or the keychain is read
	// when the CLI starts (launch.ResolveRefs); the plan names only where
	// it is.
	// The target is unset too, so a plan consumer that doesn't know
	// env_ref never sends the token already in its environment to the
	// gateway; AFK unsets it first and then sets it from the reference.
	refs = map[string]string{"ANTHROPIC_AUTH_TOKEN": ref.String()}
	return set, from, refs, c.vendorUnset(set, from), nil
}

// gatewayKeyRef is where the key of a gateway is: AFK_GATEWAY_KEY_ENV
// when set (the explicit override), else the key of the config.toml
// gateway (any reference form), else $AFK_GATEWAY_KEY. A variable may
// never be a vendor's own (CLAUDE_*, ANTHROPIC_*, OPENAI_*, ...).
func (c *Core) gatewayKeyRef(name string, g config.Gateway, found bool) (config.SecretRef, error) {
	ref := config.SecretRef{Kind: "env", Arg: "AFK_GATEWAY_KEY"}
	if v := c.getenv("AFK_GATEWAY_KEY_ENV"); v != "" {
		ref.Arg = v
	} else if found && g.Key != "" {
		r, err := config.ParseSecretRef(g.Key)
		if err != nil {
			return config.SecretRef{}, errors.New("gateway " + name + ": " + err.Error())
		}
		ref = r
	}
	if ref.Kind == "env" && !gatewayKeyVarOK(ref.Arg) {
		return config.SecretRef{}, errors.New("AFK_GATEWAY_KEY_ENV must name a plain variable that is not a vendor credential (not CLAUDE_*, ANTHROPIC_*, OPENAI_*, ...)")
	}
	return ref, nil
}

func (c *Core) stateDir() string {
	return statedir.Dir(c.Home, c.getenv)
}

// vendorUnset is every Claude/Anthropic variable, known or in the
// environment, except the ones the launch sets itself.
func (c *Core) vendorUnset(set map[string]string, from ...map[string]string) []string {
	names := map[string]bool{}
	for _, n := range knownVendorVars {
		names[n] = true
	}
	environ := os.Environ
	if c.Environ != nil {
		environ = c.Environ
	}
	for _, kv := range environ() {
		n, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(n, "CLAUDE_CODE_") || strings.HasPrefix(n, "ANTHROPIC_") {
			names[n] = true
		}
	}
	unset := []string{}
	for n := range names {
		if _, ok := set[n]; ok {
			continue
		}
		if slices.ContainsFunc(from, func(m map[string]string) bool { _, ok := m[n]; return ok }) {
			continue
		}
		unset = append(unset, n)
	}
	sort.Strings(unset)
	return unset
}

// localEnv runs claude against a local engine's Anthropic Messages API,
// from a config directory of its own with every Claude/Anthropic variable
// unset, so no plan login is involved. The engine needs no key; the token
// is a placeholder the API requires. Every model Claude Code would ask for
// (its fast model, subagents) is the local one, since the engine has no
// other.
func (c *Core) localEnv(r engine.Route) (set, from map[string]string, unset []string, err error) {
	if r.Harness != "claude" {
		return nil, nil, nil, &UsageError{r.Harness + " can't run a local model here; only claude can"}
	}
	if !router.IsLoopbackURL(r.EngineURL) {
		return nil, nil, nil, &UsageError{"a local route runs only on an engine on this machine, not " + redactedURL(r.EngineURL) + "; an engine elsewhere is a [gateway]"}
	}
	if r.Model == "" {
		return nil, nil, nil, &UsageError{"a local route needs a model"}
	}
	set = map[string]string{
		"ANTHROPIC_BASE_URL": strings.TrimRight(r.EngineURL, "/"), "ANTHROPIC_AUTH_TOKEN": "local",
		"CLAUDE_CONFIG_DIR": filepath.Join(c.stateDir(), "local-claude"),
	}
	for _, n := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
		set[n] = r.Model
	}
	from = map[string]string{}
	return set, from, c.vendorUnset(set, from), nil
}

func sortedNames(m map[string]config.Gateway) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// redactedURL is an address without any user info, for messages.
func redactedURL(s string) string {
	r := engine.Route{GatewayURL: s}.Redacted()
	return r.GatewayURL
}

// PromptArgument keeps a leading dash from being interpreted as an option.
// Callers that preview the exact argument use this same transformation.
func PromptArgument(prompt string) string {
	if strings.HasPrefix(prompt, "-") {
		return " " + prompt
	}
	return prompt
}

// launchArgv is the command for a route. In print mode each CLI writes
// JSON, so errors reported with exit 0 are still seen. Arguments passed
// through go before the prompt, so a CLI never reads them as prompt text.
// cont, for a print run only, is what the CLI's manifest adds to carry on
// a session (session.continue). It goes after everything passed through
// and before the prompt, so a manifest (or an override of one) can give
// any CLI a continue command.
func (c *Core) launchArgv(h, model, effort, mode string, modeFlags []string, prompt, cxout string, pass []string, cont []string) []string {
	a, ok := harness.Lookup(h)
	if !ok {
		return nil
	}
	bin := harness.Locate(c.Harness, a)
	if bin == "" {
		return nil
	}
	prompt = PromptArgument(prompt)
	print := mode == "print"
	argv := []string{bin}
	add := func(s ...string) { argv = append(argv, s...) }
	switch h {
	case "claude":
		if model != "" {
			add("--model", model)
		}
		if effort != "" {
			add("--effort", effort)
		}
		add(modeFlags...)
		if print {
			// stream-json, unlike json, carries Claude's rate_limit_event:
			// the plan's own usage and reset time, with no login read.
			add("-p", "--output-format", "stream-json", "--verbose")
		}
		add(pass...)
		add(cont...)
		if prompt != "" {
			add("--", prompt)
		}
	case "codex":
		if print {
			add("exec", "--skip-git-repo-check", "--json", "-o", cxout)
		}
		if model != "" {
			add("-m", model)
		}
		if effort != "" {
			add("-c", `model_reasoning_effort="`+effort+`"`)
		}
		add(modeFlags...)
		add(pass...)
		// codex exec resume <id>: the run's own flags come first.
		add(cont...)
		if prompt != "" {
			add("--", prompt)
		}
	case "opencode":
		if print {
			add("run", "--format", "json")
			if model != "" {
				add("-m", model)
			}
			add(modeFlags...)
			add(pass...)
			add(cont...)
			add("--", prompt)
		} else {
			if model != "" {
				add("-m", model)
			}
			add(modeFlags...)
			add(pass...)
			if prompt != "" {
				add("--prompt=" + prompt)
			}
		}
	case "grok":
		if model != "" {
			add("-m", model)
		}
		if effort != "" {
			add("--effort", effort)
		}
		add(modeFlags...)
		if print {
			add("--output-format", "json")
			add(pass...)
			add(cont...)
			add("--single=" + prompt)
		} else {
			add(pass...)
			if prompt != "" {
				add("--", prompt)
			}
		}
	case "agy":
		m := model
		// Antigravity model names carry the effort tier; keep it in step.
		if m != "" && (effort == "low" || effort == "medium" || effort == "high") {
			m = effortTierRE.ReplaceAllString(m, "") + "-" + effort
		}
		if m != "" {
			add("--model", m)
		}
		if effort != "" {
			add("--effort", effort)
		}
		add(modeFlags...)
		if print {
			add("--output-format", "json")
			add(pass...)
			add(cont...)
			add("-p", prompt)
		} else {
			add(pass...)
			if prompt != "" {
				add("-i", prompt)
			}
		}
	case "pi":
		if model != "" {
			add("--model", model)
		}
		if effort != "" {
			add("--thinking", effort)
		}
		// Pi never asks; its modes are tool allowlists.
		add(modeFlags...)
		if print {
			add("-p", "--mode", "json")
		}
		add(pass...)
		add(cont...)
		if prompt != "" {
			add("--", prompt)
		}
	default:
		return nil
	}
	return argv
}

// answerVersionOK is whether the installed CLI is the version its answer
// flags were checked on.
func (c *Core) answerVersionOK(ctx context.Context, h, want string) error {
	a, ok := harness.Lookup(h)
	if !ok {
		return fmt.Errorf("no launch for %s here (is it installed?)", h)
	}
	bin := harness.Locate(c.Harness, a)
	if bin == "" {
		return fmt.Errorf("no launch for %s here (is it installed?)", h)
	}
	v := c.versionFor(ctx, h, bin)
	if !answerVersionIn(v, want) {
		if v == "" {
			v = "a version it wouldn't say"
		}
		return fmt.Errorf("%s is %s, and AFK checked how to run it with its tools off on %s only; a newer one could have a tool AFK doesn't switch off. Until AFK is updated for it, a key with no folder can't reach %s (an override can set modes.answer_only)", h, v, strings.Join(strings.Fields(strings.ReplaceAll(want, ",", " ")), " and "), h)
	}
	return nil
}

// answerVersionIn is whether version text v names one of the versions
// in want, a list separated by spaces or commas.
func answerVersionIn(v, want string) bool {
	for _, w := range strings.Fields(strings.ReplaceAll(want, ",", " ")) {
		if v != "" && versionIs(v, w) {
			return true
		}
	}
	return false
}

// versionIs: the version text names want as a whole version, so 0.172.0
// is not 0.172.01 or 10.172.0.
func versionIs(text, want string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], want)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isVersionChar(text[j-1])
		end := j + len(want)
		after := end == len(text) || !isVersionChar(text[end])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isVersionChar(b byte) bool { return b == '.' || (b >= '0' && b <= '9') }

// repoAllows reports whether the repository's own permissions.default
// lets a run go as far as mode: a project may only make runs stricter,
// so a step up never passes it. It is read once, before the run's first
// attempt, so a CLI that edits the file can't lift it for a later one.
// Settings that can't be read, or a mode that isn't one, allow nothing.
func (c *Core) repoAllows(mode string) bool {
	c.repoCapOnce.Do(func() {
		s, err := c.LoadSettings(c.cwd())
		if err != nil {
			c.repoCap = "read-only"
			return
		}
		c.repoCap = c.repoMode(s)
	})
	return c.repoCap == "" || harness.ModeRank(c.repoCap) >= harness.ModeRank(mode)
}

// repoMode is the strictest permissions.default of the repository a run
// is in, s being the settings for its folder. A run in AFK's worktree of
// a checkout (TrustDir) also takes the checkout's: the worktree is made
// from the last commit, so a .afk/config.json not committed yet is only
// there. "" is none; "read-only" when the checkout's can't be read or a
// mode isn't one.
func (c *Core) repoMode(s Settings) string {
	modes := []string{s.RepoMode}
	if c.TrustDir != "" && filepath.Clean(c.TrustDir) != filepath.Clean(c.cwd()) {
		t, err := c.LoadSettings(c.TrustDir)
		if err != nil {
			return "read-only"
		}
		modes = append(modes, t.RepoMode)
	}
	out := ""
	for _, m := range modes {
		switch {
		case m == "":
		case harness.ModeRank(m) < 0:
			return "read-only"
		case out == "" || harness.ModeRank(m) < harness.ModeRank(out):
			out = m
		}
	}
	return out
}

// A card may stay open past a price refresh or a change of account.
// Repeat the exact membership and price checks when building the launch.
type costDenied struct{ reason string }

func (e *costDenied) Error() string { return e.reason }
func (c *Core) admitCost(ctx context.Context, r engine.Route, pass []string) error {
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		return &costDenied{err.Error()}
	}
	if s.ZeroSpend && r.IsLocal() {
		for _, arg := range pass {
			flag, _, _ := strings.Cut(arg, "=")
			switch flag {
			case "--settings", "--setting-sources", "--model":
				return &costDenied{"cannot override local settings or model via --pass with route.zero_spend"}
			}
		}
	}
	free := r.Harness == "opencode" && !r.IsGateway() && (r.CostClass == "free" || r.EntitlementPool == "opencode-free")
	if s.ZeroSpend && !r.IsLocal() && !free {
		return &costDenied{"route.zero_spend requires a local engine or a verified free model"}
	}
	if !free {
		return nil
	}
	for _, arg := range pass {
		if strings.HasPrefix(arg, "-m") || strings.HasPrefix(arg, "--model") || strings.HasPrefix(arg, "--server") || strings.HasPrefix(arg, "--attach") || strings.HasPrefix(arg, "--agent") {
			return &costDenied{"cannot override the destination of a verified free route via --pass"}
		}
	}
	var a harness.Account
	if c.Accounts != nil {
		a, _ = c.Accounts(ctx, "opencode")
	} else {
		a, _ = harness.AskWith(ctx, c.Harness, "opencode", harness.AskOptions{ModelDir: c.Cwd})
	}
	if !a.ModelsKnown || !slices.Contains(a.Models, r.Model) {
		return &costDenied{"OpenCode did not list this model in the launch directory. Check opencode models in this project"}
	}
	if !s.BenchSourceOn("modelsdev") || modelprice.Load(c.Home, c.getenv).Cost(r.Model, c.now()) != modelprice.Free {
		return &costDenied{"This OpenCode model no longer has a verified zero price. Run afk bench sync and check afk bench models"}
	}
	return nil
}
