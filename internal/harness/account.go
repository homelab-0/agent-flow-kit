package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Account is what one harness says about this account right now: the plan,
// the models it can run, and every kind of usage it reports. Each field is
// what the CLI itself printed. A field the CLI doesn't report stays empty,
// and UsageNote says why there is no usage figure; nothing is estimated.
type Account struct {
	Harness string `json:"harness"`
	// Plan is the plan or tier name, as the CLI words it ("pro",
	// "max_20x").
	Plan string `json:"plan,omitempty"`
	// Models are the models this account can run, in the CLI's order.
	// ModelsKnown is false when the CLI gave no list: that is "AFK
	// doesn't know", not "it has none". An answer with no model in it
	// counts as no list too: the text formats can't tell an empty list
	// from a notice or an error, and "known, none" would take the CLI
	// out of routing.
	Models       []string `json:"models,omitempty"`
	ModelsKnown  bool     `json:"models_known,omitempty"`
	DefaultModel string   `json:"default_model,omitempty"`
	// Windows are the plan's usage windows (5-hour, weekly, ...).
	Windows []Window `json:"windows,omitempty"`
	// ModelWindows are the limits the plan puts on some of its models
	// alone (each has Model set): Claude's weekly Fable limit. They are
	// kept apart from Windows so that nothing reading Windows, an older
	// AFK included, takes one for the plan's own figure.
	ModelWindows []Window `json:"model_windows,omitempty"`
	// Extra is usage beyond the plan's windows: credits, overage.
	Extra *Extra `json:"extra,omitempty"`
	// UsageNote says, in a few words for the person, why Windows is
	// empty.
	UsageNote string `json:"usage_note,omitempty"`
	// UsageSource is where Windows and Extra came from: "" for the CLI
	// itself, SourceVendor for the vendor's usage service.
	UsageSource string `json:"usage_source,omitempty"`
	// UsageCommandSpent is set when the CLI answered its usage command
	// as a prompt (a turn ran). AFK then never runs that command on this
	// install again.
	UsageCommandSpent bool `json:"usage_command_spent,omitempty"`
	// At is when the CLI was asked (unix seconds).
	At int64 `json:"at"`
	// cliAnswered: the CLI itself answered a usage request (Claude Code's
	// get_usage), so the vendor lookup, which would ask the same service
	// with the same login, is not made.
	cliAnswered bool
}

// Window is one usage window of a plan.
type Window struct {
	// Minutes is the window's length (300 for 5 hours, 10080 for a week);
	// 0 when the CLI didn't say.
	Minutes int     `json:"minutes,omitempty"`
	UsedPct float64 `json:"used_pct"`
	// ResetsAt is when the window resets (unix seconds), 0 unknown.
	ResetsAt int64 `json:"resets_at,omitempty"`
	// Scope names the models the window is for, when the CLI splits its
	// plan into groups ("Gemini Models"); "" for the whole plan.
	Scope string `json:"scope,omitempty"`
	// Model names the models a limit of their own covers, as the vendor
	// names them ("Fable", "Opus"): such a window caps only those models,
	// on top of the plan's own windows, and never stands for the whole
	// plan. "" for a window over the plan (or a Scope group).
	Model string `json:"model,omitempty"`
	// Observed is when a kept limit was read (unix seconds), where it is
	// kept apart from the report it came in; 0 means as of the report.
	Observed int64 `json:"observed,omitempty"`
	// Label is the vendor's name for a limit over the whole plan that is
	// not a 5-hour or weekly window: the monthly credit or spend cap a
	// business or enterprise seat has ("Monthly credit limit", "Usage
	// credits", "Premium requests"). "" for an ordinary window.
	Label string `json:"label,omitempty"`
	// Period is how often such a limit resets, when the vendor says
	// ("monthly"); Minutes stays 0 for it, as a month has no fixed
	// length.
	Period string `json:"period,omitempty"`
	// Amount is what was used of the limit, as the vendor reported it
	// ("120.50 of 1000 credits", "57.32 of 1500.00 USD"); "" when it
	// gave only a share.
	Amount string `json:"amount,omitempty"`
}

// PeriodMonthly is Window.Period for a limit that resets every month.
const PeriodMonthly = "monthly"

// Extra is usage a plan allows beyond its windows.
type Extra struct {
	// Enabled: the account can keep going on credits or overage.
	Enabled bool `json:"enabled"`
	// Blocked: the CLI says the account can't use them right now (a
	// workspace stop), though they are on.
	Blocked bool `json:"blocked,omitempty"`
	// Unlimited: no balance applies.
	Unlimited bool `json:"unlimited,omitempty"`
	// Balance is the credit balance as the CLI printed it ("" unknown).
	Balance string `json:"balance,omitempty"`
	// Spent and Limit are what was used of a spending cap, in Currency
	// ("" unknown).
	Spent    string `json:"spent,omitempty"`
	Limit    string `json:"limit,omitempty"`
	Currency string `json:"currency,omitempty"`
	// FreeResets is how many free full resets of the plan's limits the
	// account holds and can spend in its CLI (Codex grants them); 0 when
	// none or not reported.
	FreeResets int `json:"free_resets,omitempty"`
}

// Reporter is one harness's own way of saying what the account has. Each
// harness that reports anything has one, in its own file; how a CLI is
// asked changes with its releases, and stays in that file.
type Reporter interface {
	// Report asks the CLI at bin. It must spend no plan quota, read no
	// credential file and return within the context's deadline. (Only a
	// VendorReporter's VendorUsage may read the CLI's login, and only
	// when the person turned that on.)
	Report(ctx context.Context, e Env, bin string) Account
}

// reporters are the harnesses with a Reporter of their own. A harness not
// listed here gets the generic one, which reads the model list its
// manifest names.
var reporters = map[string]Reporter{}

func registerReporter(name string, r Reporter) { reporters[name] = r }

// ReportLimit is how long one harness may take to report.
const ReportLimit = 8 * time.Second

// Ask asks an installed harness what this account has, from the CLI
// alone. ok is false when the harness isn't known or isn't installed.
func Ask(ctx context.Context, e Env, name string) (Account, bool) {
	return AskWith(ctx, e, name, AskOptions{})
}

// AskWith is Ask with what the person allowed beyond the CLI itself.
func AskWith(ctx context.Context, e Env, name string, opt AskOptions) (Account, bool) {
	a, ok := Lookup(name)
	if !ok {
		return Account{}, false
	}
	bin := Locate(e, a)
	if bin == "" {
		return Account{}, false
	}
	r, own := reporters[a.Name]
	if !own {
		r = manifestReporter{a.Manifest, opt.ModelDir}
	}
	rctx, cancel := context.WithTimeout(ctx, ReportLimit)
	if opt.NoUsageCommand {
		rctx = context.WithValue(rctx, noUsageCommandKey{}, true)
	}
	rep := r.Report(rctx, e, bin)
	cancel()
	if opt.NoUsageCommand {
		rep.UsageCommandSpent = true
	}
	// The CLI's own figures come first. The vendor is asked only for a
	// harness the person switched on, and only when the CLI gave none.
	if vr, can := r.(VendorReporter); can && opt.VendorUsage && len(rep.Windows) == 0 && ctx.Err() == nil {
		vr.VendorUsage(ctx, e, &rep)
	}
	rep.Harness = a.Name
	if rep.At == 0 {
		rep.At = time.Now().Unix()
	}
	if len(rep.Windows) == 0 && rep.UsageNote == "" {
		rep.UsageNote = a.Display + " doesn't report plan usage"
	}
	return rep, true
}

// manifestReporter is the generic Reporter: the model list command in the
// manifest, and nothing about usage.
type manifestReporter struct {
	m   Manifest
	dir string
}

func (r manifestReporter) Report(ctx context.Context, _ Env, bin string) Account {
	var rep Account
	rep.Models, rep.ModelsKnown = listModelsIn(ctx, bin, r.m.ModelList, r.dir)
	return rep
}

// listModels runs a manifest's model list command.
func listModels(ctx context.Context, bin string, ml ModelList) ([]string, bool) {
	return listModelsIn(ctx, bin, ml, "")
}

func listModelsIn(ctx context.Context, bin string, ml ModelList, dir string) ([]string, bool) {
	if len(ml.Command) < 2 {
		return nil, false
	}
	out, ok := runEnvDir(ctx, bin, dir, nil, nil, ml.Command[1:]...)
	if !ok {
		return nil, false
	}
	models := ParseModelList(ml.Format, out)
	return models, len(models) > 0
}

// run runs a CLI command with stdin closed and returns its stdout. ok is
// false when it failed or ran out of time.
func run(ctx context.Context, bin string, args ...string) ([]byte, bool) {
	return runIn(ctx, bin, nil, args...)
}

// runIn is run with stdin: the CLI reads in, then sees the end of input.
func runIn(ctx context.Context, bin string, in []byte, args ...string) ([]byte, bool) {
	return runEnv(ctx, bin, in, nil, args...)
}

// runEnv is runIn with more environment variables ("K=V") for the CLI.
func runEnv(ctx context.Context, bin string, in []byte, env []string, args ...string) ([]byte, bool) {
	return runEnvDir(ctx, bin, "", in, env, args...)
}

func runEnvDir(ctx context.Context, bin, dir string, in []byte, env []string, args ...string) ([]byte, bool) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(QuietEnv(), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, nil
	if in != nil {
		cmd.Stdin = bytes.NewReader(in)
	}
	// Node CLIs can leave children holding the pipe; don't wait on them.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// ParseModelList reads a model list in one of ModelListFormats. The names
// come back in the CLI's order, each once.
func ParseModelList(format string, out []byte) []string {
	var got []string
	switch format {
	case "codex-json":
		// {"models":[{"slug":"gpt-6.2-sol","visibility":"list"|"hide",...}]}
		var d struct {
			Models []struct {
				Slug       string `json:"slug"`
				Visibility string `json:"visibility"`
			} `json:"models"`
		}
		if json.Unmarshal(out, &d) != nil {
			return nil
		}
		for _, m := range d.Models {
			if m.Visibility == "" || m.Visibility == "list" {
				got = append(got, m.Slug)
			}
		}
	case "grok-text":
		// "Available models:" then "* grok-4.7 (default)" / "  grok-4.6".
		in := false
		for _, l := range strings.Split(string(out), "\n") {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(strings.ToLower(t), "available models") {
				in = true
				continue
			}
			if !in || t == "" {
				continue
			}
			t = strings.TrimSpace(strings.TrimLeft(t, "*-• "))
			if f := strings.Fields(t); len(f) > 0 {
				got = append(got, f[0])
			}
		}
	case "tsv":
		for _, l := range strings.Split(string(out), "\n") {
			id, _, _ := strings.Cut(l, "\t")
			got = append(got, strings.TrimSpace(id))
		}
	case "lines":
		for _, l := range strings.Split(string(out), "\n") {
			got = append(got, strings.TrimSpace(l))
		}
	}
	seen := map[string]bool{}
	var models []string
	for _, m := range got {
		if !modelNameRE.MatchString(m) || seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, m)
	}
	return models
}

// modelNameRE is what a model name looks like; anything else on a line
// (a heading, a notice, an error) is not taken for one.
var modelNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{1,119}$`)

// splitModelWindows parts reported windows into the plan's own and those
// on some models alone (Window.Model set).
func splitModelWindows(ws []Window) (plan, models []Window) {
	for _, w := range ws {
		if w.Model != "" {
			models = append(models, w)
		} else {
			plan = append(plan, w)
		}
	}
	return plan, models
}

// ModelKey is how a model limit's name is compared: lower case, without
// a leading "Claude" and anything after the first word, so "Fable",
// "Claude Fable" and "Fable 5" are all "fable".
func ModelKey(name string) string {
	f := strings.Fields(strings.ToLower(name))
	if len(f) > 1 && f[0] == "claude" {
		f = f[1:]
	}
	if len(f) == 0 {
		return ""
	}
	return f[0]
}
