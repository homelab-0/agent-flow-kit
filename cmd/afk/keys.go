package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
)

const keysUsage = `afk keys — AFK's own API keys, for afk serve

A gateway (LiteLLM and the like) or any OpenAI- or Anthropic-compatible
client calls afk serve with one of these keys.

  afk keys [--json]
      every key: its kind, what it reaches, its limits

  afk keys add <name> [options]
      make a key and print it. It is shown this once (unless --keep);
      the keys file holds only a hash. Without --agent or --harness it is a router
      key: the caller asks for afk/auto (or afk/coding, afk/review, ...)
      and AFK picks the CLI and model, as afk -p does.

      --agent             afk/agent only, direct Chat Completions without a CLI
      --harness <cli>     a harness key instead: it reaches that one CLI,
                          the caller names the model (grok/<model>), and
                          AFK makes no routing decision
      --models a,b        the only models a harness key may name
      --per-minute N      requests a minute   (0 turns a limit off)
      --per-day N         requests a day
      --concurrent N      runs at the same time
      --no-limits         all three off
      --dir <folder>      let calls work in this folder (see below)
      --mode <mode>       read-only (default), edits, auto or yolo
      --keep              also keep a copy of the secret in AFK's secret
                          store (your OS keychain or AFK's vault, as
                          serve.<name>), so afk keys show can print it again

  afk keys show <name> [--reveal]
      one key; --reveal prints the copy kept with --keep

  afk keys set <name> [the options of add] [--no-dir] [--no-keep]
      change a key's limits, models or folder; --no-keep deletes the
      kept copy

  afk keys rotate <name> [--keep]
                              a new secret; the old one stops at once. A
                              kept copy is updated
  afk keys revoke <name>      stop the key working, keep its record
  afk keys rm <name>          delete the key

What a call may do. By default a call can only answer: the CLI runs in
a new empty folder that is deleted afterwards, with its tools, MCP
servers, skills and hooks switched off, so it can't read or change any
of your files. Only Claude Code and Codex can be run that way; a key
with no folder can't reach the others. --dir and --mode let one key's
calls do agent work in one folder instead.

Limits. A new router key starts at 10 a minute, 500 a day and 2 at once;
a harness key at 6, 200 and 1; an agent key at 60, 5000 and 2, since
each step of its caller's tool loop is one request. A call over a limit
gets HTTP 429, so a gateway moves on to its next provider.
`

func keysEnv() (store *apikey.Store, paths config.Paths) {
	home, _ := os.UserHomeDir()
	paths = config.PathsFor(home, os.Getenv)
	return &apikey.Store{Path: apikey.PathFor(paths.State, os.Getenv)}, paths
}

type keyFlags struct {
	agent             bool
	json              bool
	harness           string
	models            []string
	modelsSet         bool
	perMinute, perDay *int
	concurrent        *int
	noLimits          bool
	dir, mode         string
	dirSet, modeSet   bool
	noDir             bool
	keep, noKeep      bool
	reveal            bool
	args              []string
}

func parseKeyFlags(argv []string) (keyFlags, error) {
	var f keyFlags
	num := func(name, v string) (*int, error) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%s takes a count, or 0 for off", name)
		}
		return &n, nil
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, val, hasVal := strings.Cut(a, "=")
		next := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return argv[i], nil
		}
		var err error
		var v string
		switch name {
		case "--agent":
			if hasVal {
				return f, errors.New("--agent takes no value")
			}
			f.agent = true
		case "--json":
			f.json = true
		case "--no-limits":
			f.noLimits = true
		case "--no-dir":
			f.noDir = true
		case "--keep":
			f.keep = true
		case "--no-keep":
			f.noKeep = true
		case "--reveal":
			f.reveal = true
		case "--harness":
			f.harness, err = next()
		case "--models":
			if v, err = next(); err == nil {
				f.modelsSet = true
				for _, m := range strings.Split(v, ",") {
					if m = strings.TrimSpace(m); m != "" {
						f.models = append(f.models, m)
					}
				}
			}
		case "--per-minute":
			if v, err = next(); err == nil {
				f.perMinute, err = num(name, v)
			}
		case "--per-day":
			if v, err = next(); err == nil {
				f.perDay, err = num(name, v)
			}
		case "--concurrent":
			if v, err = next(); err == nil {
				f.concurrent, err = num(name, v)
			}
		case "--dir":
			f.dir, err = next()
			f.dirSet = true
		case "--mode":
			f.mode, err = next()
			f.modeSet = true
		default:
			if strings.HasPrefix(a, "-") && len(a) > 1 {
				return f, fmt.Errorf("unknown option %s", a)
			}
			f.args = append(f.args, a)
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

// limits applies the limit flags to base.
func (f keyFlags) limits(base apikey.Limits) apikey.Limits {
	if f.noLimits {
		base = apikey.Limits{}
	}
	if f.perMinute != nil {
		base.PerMinute = *f.perMinute
	}
	if f.perDay != nil {
		base.PerDay = *f.perDay
	}
	if f.concurrent != nil {
		base.Concurrent = *f.concurrent
	}
	return base
}

func (f keyFlags) limitsGiven() bool {
	return f.noLimits || f.perMinute != nil || f.perDay != nil || f.concurrent != nil
}

func keysCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help") {
		fmt.Fprint(stdout, keysUsage)
		return 0
	}
	sub := "list"
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		sub, argv = argv[0], argv[1:]
	}
	f, err := parseKeyFlags(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk keys:", err)
		return 2
	}
	if f.agent && (sub != "add" && sub != "new" && sub != "create" || f.harness != "" || f.modelsSet || f.dirSet || f.modeSet || f.noDir) {
		fmt.Fprintln(stderr, "afk keys: --agent is for add only, without a harness, models, folder or mode")
		return 2
	}
	store, paths := keysEnv()
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk keys:", err)
		return 1
	}
	if f.keep && f.noKeep {
		fmt.Fprintln(stderr, "afk keys: --keep and --no-keep together")
		return 2
	}
	if f.keep && sub != "add" && sub != "new" && sub != "create" && sub != "rotate" {
		fmt.Fprintln(stderr, "afk keys: --keep goes with add or rotate, when the secret is new")
		return 2
	}
	if f.noKeep && sub != "set" && sub != "limits" {
		fmt.Fprintln(stderr, "afk keys: --no-keep goes with set")
		return 2
	}
	if f.reveal && sub != "show" {
		fmt.Fprintln(stderr, "afk keys: --reveal goes with show")
		return 2
	}
	ctx := context.Background()
	kept := keysSecretStore(paths)
	// A locked passphrase vault asks at the terminal for a kept copy.
	defer askPassphraseWith(stdSecretIO(), stderr)()
	name := func() (string, bool) {
		if len(f.args) != 1 {
			fmt.Fprintf(stderr, "afk keys %s: name one key\n", sub)
			return "", false
		}
		return f.args[0], true
	}
	switch sub {
	case "list", "ls":
		keys, err := store.List()
		if err != nil {
			return fail(err)
		}
		if f.json {
			docs := keyDocs(keys)
			ks := keptSet(kept)
			for i, k := range keys {
				docs[i]["kept"] = ks[k.Name]
			}
			return printJSON(stdout, stderr, map[string]any{"schema": "afk-keys-list/1", "keys": docs})
		}
		if len(keys) == 0 {
			fmt.Fprintln(stdout, "No keys yet. Make one with: afk keys add <name>   (afk keys --help)")
			return 0
		}
		ks := keptSet(kept)
		for _, k := range keys {
			line := keyLine(k)
			if ks[k.Name] {
				line += " · kept"
			}
			fmt.Fprintln(stdout, line)
		}
		return 0
	case "show":
		n, ok := name()
		if !ok {
			return 2
		}
		k, err := store.Get(n)
		if err != nil {
			return fail(err)
		}
		if f.reveal {
			v, err := keptKey(ctx, kept, k.Name)
			if err != nil {
				return fail(err)
			}
			if !k.Active() {
				fmt.Fprintf(stderr, "afk keys: %s is revoked, so this secret doesn't work until afk keys rotate %s\n", k.Name, k.Name)
			}
			fmt.Fprintln(stdout, v)
			return 0
		}
		if f.json {
			doc := keyDoc(k)
			doc["kept"] = isKept(kept, k.Name)
			return printJSON(stdout, stderr, doc)
		}
		line := keyLine(k)
		if isKept(kept, k.Name) {
			line += " · kept"
		}
		fmt.Fprintln(stdout, line)
		return 0
	case "add", "new", "create":
		n, ok := name()
		if !ok {
			return 2
		}
		kind := apikey.KindRouter
		if f.agent {
			kind = apikey.KindAgent
		}
		if f.harness != "" {
			kind = apikey.KindHarness
			if err := checkKeyHarness(f.harness); err != nil {
				return fail(err)
			}
		}
		dir, err := keyDir(f.dir)
		if err != nil {
			return fail(err)
		}
		lim := f.limits(apikey.DefaultLimits(kind))
		if f.keep {
			// Asked before the key is made, so a wrong passphrase leaves
			// nothing half done.
			if err := openForKeep(ctx, kept, n); err != nil {
				return fail(err)
			}
		}
		k, token, err := store.Create(apikey.New{Name: n, Kind: kind, Harness: f.harness, Models: f.models, Limits: &lim, Dir: dir, Mode: f.mode})
		if err != nil {
			return fail(err)
		}
		if f.keep {
			if err := keepKey(ctx, kept, k.Name, token); err != nil {
				fmt.Fprintf(stderr, "afk keys: the key was made, but no copy could be kept (%v); copy it now\n", err)
				f.keep = false
				forgetKept(ctx, kept, k.Name, stderr)
			}
		} else {
			// A stale copy left by a key of the same name deleted by hand.
			forgetKept(ctx, kept, k.Name, stderr)
		}
		if kind == apikey.KindHarness {
			display, vendor := keyHarnessNames(f.harness)
			for _, l := range serve.HarnessKeyWarning(display, vendor, k.Limits) {
				fmt.Fprintln(stderr, l)
			}
			if s, err := core.New().LoadSettings(""); err == nil && !s.ServePlanRuns {
				fmt.Fprintln(stderr, "This key won't answer yet: your CLIs' own sign-ins are switched off for afk serve.")
				fmt.Fprintln(stderr, "Turn them on with: afk config set serve.plan_runs true")
			}
			if man, ok := harness.ManifestFor(f.harness); ok && dir == "" && !man.CanAnswer(true) {
				fmt.Fprintf(stderr, "This key won't answer as it is: %s can't be run with its tools switched off, which a key with no folder needs.\n", display)
				fmt.Fprintf(stderr, "Give it a folder: afk keys set %s --dir <folder>\n", n)
			}
			fmt.Fprintln(stderr)
		}
		return printNewKey(stdout, stderr, k, token, f.json, "made", f.keep)
	case "rotate":
		n, ok := name()
		if !ok {
			return 2
		}
		if _, err := store.Get(n); err != nil {
			return fail(err)
		}
		// A locked vault never stops a rotation (the old secret may be
		// out); the copy is deleted instead.
		canWrite := true
		if f.keep || isKept(kept, n) {
			canWrite = openForKeep(ctx, kept, n) == nil
		}
		k, token, err := store.Rotate(n)
		if err != nil {
			return fail(err)
		}
		current := afterRotate(ctx, kept, k.Name, token, f.keep, canWrite, stderr)
		return printNewKey(stdout, stderr, k, token, f.json, "rotated", current)
	case "revoke":
		n, ok := name()
		if !ok {
			return 2
		}
		k, err := store.Revoke(n)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Revoked %s. It no longer works; afk keys rotate %s brings it back with a new secret.\n", k.Name, k.Name)
		return 0
	case "rm", "remove", "delete":
		n, ok := name()
		if !ok {
			return 2
		}
		if err := store.Delete(n); err != nil {
			return fail(err)
		}
		forgetKept(ctx, kept, n, stderr)
		fmt.Fprintf(stdout, "Deleted %s.\n", n)
		return 0
	case "set", "limits":
		n, ok := name()
		if !ok {
			return 2
		}
		k, err := store.Get(n)
		if err != nil {
			return fail(err)
		}
		if f.harness != "" {
			return fail(errors.New("a key's harness can't be changed; make another key"))
		}
		var edit apikey.Edit
		if f.limitsGiven() {
			limits := f.limits(k.Limits)
			edit.Limits = &limits
		}
		if f.modelsSet {
			edit.Models = &f.models
		}
		if f.dirSet {
			dir, err := keyDir(f.dir)
			if err != nil {
				return fail(err)
			}
			edit.Dir = &dir
		}
		if f.modeSet {
			edit.Mode = &f.mode
		}
		if f.noDir {
			empty := ""
			edit.Dir, edit.Mode = &empty, &empty
		}
		if edit != (apikey.Edit{}) {
			if k, err = store.Edit(n, edit); err != nil {
				return fail(err)
			}
		} else if !f.noKeep {
			fmt.Fprintln(stderr, "afk keys set: nothing to change (see afk keys --help)")
			return 2
		}
		if f.noKeep {
			// Last, so a refused change above leaves the copy as it was.
			had, err := kept.Delete(ctx, keptName(k.Name))
			if err != nil {
				return fail(err)
			}
			if had {
				fmt.Fprintf(stderr, "Deleted the kept copy of %s; the key still works.\n", k.Name)
			} else {
				fmt.Fprintf(stderr, "AFK kept no copy of %s.\n", k.Name)
			}
		}
		if f.json {
			return printJSON(stdout, stderr, keyDoc(k))
		}
		fmt.Fprintln(stdout, keyLine(k))
		return 0
	}
	fmt.Fprintf(stderr, "afk keys: unknown command %q\n\n%s", sub, keysUsage)
	return 2
}

// checkKeyHarness: a harness key is for a CLI AFK launches.
func checkKeyHarness(h string) error {
	for _, r := range core.Routable {
		if r == h {
			return nil
		}
	}
	return fmt.Errorf("%s is not a CLI AFK runs (one of %s)", h, strings.Join(core.Routable, ", "))
}

func keyHarnessNames(h string) (display, vendor string) {
	if a, ok := harness.Lookup(h); ok {
		return a.Display, a.Vendor
	}
	return h, ""
}

// keyDir is a --dir as an absolute path.
func keyDir(d string) (string, error) {
	if d == "" {
		return "", nil
	}
	if d == "~" || strings.HasPrefix(d, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		d = filepath.Join(home, strings.TrimPrefix(d, "~"))
	}
	return filepath.Abs(d)
}

func printNewKey(stdout, stderr io.Writer, k apikey.Key, token string, asJSON bool, what string, kept bool) int {
	if asJSON {
		doc := keyDoc(k)
		doc["key"] = token
		doc["kept"] = kept
		return printJSON(stdout, stderr, doc)
	}
	if kept {
		fmt.Fprintf(stderr, "Key %s %s. A copy is in AFK's secret store (%s); afk keys show %s --reveal prints it again:\n\n", k.Name, what, keptName(k.Name), k.Name)
	} else {
		fmt.Fprintf(stderr, "Key %s %s. This is the only time it is shown:\n\n", k.Name, what)
	}
	fmt.Fprintln(stdout, token)
	fmt.Fprintf(stderr, "\n%s\n", keyLine(k))
	fmt.Fprintf(stderr, "Model to ask for: %s\n", keyModelHint(k))
	return 0
}

func keyModelHint(k apikey.Key) string {
	if k.Kind == apikey.KindAgent {
		return serve.AgentModel
	}
	if k.Kind == apikey.KindRouter {
		return "afk/auto, or afk/<task> (" + strings.Join(serve.RouterModels()[1:], ", ") + ")"
	}
	return k.Harness + "/<model> (GET /v1/models lists them)"
}

// keyLine is one key on one line.
func keyLine(k apikey.Key) string {
	what := "router · afk/auto and afk/<task>"
	if k.Kind == apikey.KindAgent {
		what = "agent · " + serve.AgentModel
	}
	if k.Kind == apikey.KindHarness {
		what = "harness · " + k.Harness
		if len(k.Models) > 0 {
			what += " (" + strings.Join(k.Models, ", ") + ")"
		}
	}
	does := "answers only"
	if k.Kind == apikey.KindAgent {
		does = "inference only, no CLI"
	} else if k.Dir != "" {
		does = k.RunMode() + " in " + k.Dir
	}
	state := ""
	if !k.Active() {
		state = " · REVOKED"
	}
	return fmt.Sprintf("%-16s %s  %s · %s · %s%s", k.Name, k.Hint(), what, k.Limits, does, state)
}

func keyDoc(k apikey.Key) map[string]any {
	doc := map[string]any{
		"name": k.Name, "id": k.ID, "kind": k.Kind, "active": k.Active(), "created": k.Created,
		"limits": k.Limits, "mode": k.RunMode(),
	}
	if k.Dir == "" {
		// A key with no folder runs in answer mode, whatever it says.
		doc["mode"] = "answer"
	}
	if k.Kind == apikey.KindAgent {
		// An agent key never starts a CLI, so it has no run mode at all.
		doc["mode"] = "inference"
	}
	if k.Harness != "" {
		doc["harness"] = k.Harness
	}
	if len(k.Models) > 0 {
		doc["models"] = k.Models
	}
	if k.Dir != "" {
		doc["dir"] = k.Dir
	}
	if k.Rotated != nil {
		doc["rotated"] = k.Rotated
	}
	if k.Revoked != nil {
		doc["revoked"] = k.Revoked
	}
	return doc
}

func keyDocs(keys []apikey.Key) []map[string]any {
	out := []map[string]any{}
	for _, k := range keys {
		out = append(out, keyDoc(k))
	}
	return out
}
