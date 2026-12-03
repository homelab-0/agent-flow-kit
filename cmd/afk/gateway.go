package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

const gatewayUsage = `afk gateway: what the gateway's models are and what they cost

  afk gateway models [--json]             each model the gateway lists: what it is,
                                          what it costs, and whether routing can pick it
  afk gateway set <model> is <name>       the model behind the gateway's name, such
                                          as gpt-6-astra or Qwen/Qwen3.6-27B
  afk gateway set <model> cost <cost>     free, metered, subscription or unknown
  afk gateway unset <model> is|cost       back to what the gateway reports

Routing picks a gateway model only when AFK knows what model it is and
what it costs: from the gateway (LiteLLM's /model/info, OpenRouter's
prices, a vLLM server's weights) or from you. A name AFK only guessed
from is shown as a suggestion and counts once you set it. A metered
model also needs route.allow_metered. The settings go in config.toml
under [gateway.<name>.models."<model>"], for the gateway in use; the
Config tab has the same rows.
`

// isGatewayCommand is "afk gateway" alone or with one of its commands. A
// prompt that starts with "gateway" and anything else stays a prompt.
func isGatewayCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "gateway" {
		return false
	}
	if len(argv) == 1 || strings.HasPrefix(argv[1], "-") {
		return true
	}
	return slices.Contains([]string{"models", "set", "unset", "help"}, argv[1])
}

func gatewayCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Fprint(stdout, gatewayUsage)
		return 0
	}
	c := core.New()
	switch argv[0] {
	case "models", "--json":
		if argv[0] == "models" {
			argv = argv[1:]
		}
		asJSON := false
		for _, a := range argv {
			switch a {
			case "--json":
				asJSON = true
			case "-h", "--help":
				fmt.Fprint(stdout, gatewayUsage)
				return 0
			default:
				fmt.Fprintf(stderr, "afk gateway models: unknown option %q\n", a)
				return 2
			}
		}
		return gatewayModels(c, asJSON, stdout, stderr)
	case "set", "unset":
		want := 4
		if argv[0] == "unset" {
			want = 3
		}
		if len(argv) != want || !slices.Contains(config.GatewayModelFields, argv[2]) {
			fmt.Fprint(stderr, gatewayUsage)
			return 2
		}
		value := ""
		if argv[0] == "set" {
			value = argv[3]
			if strings.TrimSpace(value) == "" {
				fmt.Fprintln(stderr, "afk gateway set: give a value, or use afk gateway unset")
				return 2
			}
		}
		msg, err := gatewaySetModel(c, argv[1], argv[2], value)
		if err != nil {
			fmt.Fprintln(stderr, "afk gateway:", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	}
	fmt.Fprintf(stderr, "afk gateway: unknown command %q\n%s", argv[0], gatewayUsage)
	return 2
}

// gatewayInUse is the config.toml name of the gateway routing uses.
func gatewayInUse(c *core.Core) (string, error) {
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		return "", err
	}
	if s.GatewayURL == "" {
		return "", errors.New("no gateway is set up; add one on the Config tab or in config.toml under [gateway.<name>]")
	}
	name, _, ok := s.GatewayFor(s.GatewayURL)
	if !ok {
		return "", errors.New("the gateway in use comes from AFK_GATEWAY_URL; add it to config.toml under [gateway.<name>] to set its models")
	}
	return name, nil
}

// gatewaySetModel writes one model's setting for the gateway in use.
func gatewaySetModel(c *core.Core, model, field, value string) (string, error) {
	name, err := gatewayInUse(c)
	if err != nil {
		return "", err
	}
	if err := config.SetGatewayModel(config.PathsFor(c.Home, os.Getenv), name, model, field, value); err != nil {
		return "", err
	}
	if value == "" {
		return fmt.Sprintf("gateway %s: %s's %s is back to what the gateway reports", name, model, gatewayFieldNoun(field)), nil
	}
	return fmt.Sprintf("gateway %s: %s %s = %s · saved", name, model, field, value), nil
}

func gatewayModels(c *core.Core, asJSON bool, stdout, stderr io.Writer) int {
	r, s, err := c.Router(context.Background(), c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, "afk gateway models:", err)
		return 1
	}
	gw := r.Probe.Harnesses[router.GatewayKey]
	models := r.GatewayModels()
	if models == nil {
		models = []router.GatewayModel{}
	}
	if asJSON {
		return printJSON(stdout, stderr, map[string]any{"gateway": redactHost(s.GatewayURL), "online": gw.Online, "note": gw.UsageNote, "models": models})
	}
	switch {
	case s.GatewayURL == "":
		fmt.Fprintln(stdout, "No gateway is set up. Add one on the Config tab (afk status --tab config) or in config.toml.")
		return 0
	case !gw.Online:
		note := gw.UsageNote
		if note == "" {
			note = "no answer"
		}
		fmt.Fprintf(stdout, "The gateway at %s is down: %s.\n", redactHost(s.GatewayURL), note)
		return 1
	}
	listed := fmt.Sprintf("%d models", len(gw.Models))
	if len(gw.Models) == 1 {
		listed = "1 model"
	}
	fmt.Fprintf(stdout, "Gateway %s: %s listed.\n\n", redactHost(s.GatewayURL), listed)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MODEL\tIS\tCOST\tSCORES\tROUTING")
	unscored := 0
	for _, m := range models {
		is := "unknown"
		if m.Is != "" {
			is = m.Is + " (" + m.IsFrom + ")"
		} else if m.Suggested != "" {
			is = "looks like " + m.Suggested + "?"
		}
		cost := m.Cost
		if m.CostFrom != "" {
			cost += " (" + m.CostFrom + ")"
		}
		if m.Info != nil && m.Info.InPerMTok != nil && m.Info.OutPerMTok != nil && (*m.Info.InPerMTok > 0 || *m.Info.OutPerMTok > 0) {
			cost += fmt.Sprintf(" $%g/$%g per M", *m.Info.InPerMTok, *m.Info.OutPerMTok)
		}
		scores := "none"
		if m.Scored {
			scores = m.ScoresFrom
		} else if m.Routable {
			unscored++
		}
		routing := "can be picked"
		if m.Cost == router.GatewayCostMetered {
			routing = "can be picked with route.allow_metered"
		}
		if !m.Routable {
			routing = "only with --model: " + m.Why
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.Name, is, cost, scores, routing)
	}
	_ = tw.Flush()
	switch covered := len(gw.Models) - len(models); {
	case covered == 1:
		fmt.Fprintln(stdout, "\n1 more is in AFK's catalog or makes embeddings, and isn't listed here.")
	case covered > 1:
		fmt.Fprintf(stdout, "\n%d more are in AFK's catalog or make embeddings, and aren't listed here.\n", covered)
	}
	if unscored > 0 {
		// Scores come from the catalog, then from what the leaderboards
		// list by name, which a sync fills in.
		hint := "afk bench sync reads the leaderboards again"
		if r.Catalog == nil || len(r.Catalog.Models) == 0 {
			hint = "run afk bench sync to score them from the leaderboards"
		}
		if !s.BenchSourceOr("artificialanalysis", false) {
			hint += "; Artificial Analysis lists more models, and needs your own key (Benchmarks tab, Sources view)"
		}
		what := fmt.Sprintf("%d models AFK knows have no scores, and rank", unscored)
		if unscored == 1 {
			what = "1 model AFK knows has no scores, and ranks"
		}
		fmt.Fprintf(stdout, "\n%s below every scored route: %s.\n", what, hint)
	}
	fmt.Fprintln(stdout, "\nSet what a model is or costs: afk gateway set <model> is <name> | cost <free|metered|subscription|unknown>")
	return 0
}

// gatewayFieldNoun names a gateway model field in a sentence: "is" reads as
// "identity", so a message never says "the model's is is back".
func gatewayFieldNoun(field string) string {
	if field == "is" {
		return "identity"
	}
	return field
}
