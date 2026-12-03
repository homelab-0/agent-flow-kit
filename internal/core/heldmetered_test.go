package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// A conversation on a gateway model is checked against what the model
// costs now, every turn: one that turned pay-per-token since it began
// doesn't carry on there while pay-per-token routes are off.
func TestAHeldGatewayRouteThatTurnedMetered(t *testing.T) {
	paid := `{"data":[{"model_name":"m","litellm_params":{"model":"deepseek/deepseek-v4.1-flash"},"model_info":{"input_cost_per_token":2.7e-7,"output_cost_per_token":1.1e-6}}]}`
	silent := `{"data":[{"model_name":"m","litellm_params":{"model":"openai/m"}}]}`
	for name, tc := range map[string]struct {
		info, toml string
		cost       string // the cost class the conversation began with
		pinned     bool
		served     bool
		runs       bool
		want       string // the cost class the turn runs as, or a part of the refusal
	}{
		"turned metered":                      {info: paid, cost: "free", want: "billed per token now"},
		"turned metered, metered allowed":     {info: paid, toml: "\n[route]\nallow_metered = true\n", cost: "free", runs: true, want: router.MeteredPool},
		"metered, typed by you":               {info: paid, cost: router.MeteredPool, pinned: true, runs: true, want: router.MeteredPool},
		"metered, typed by you, served":       {info: paid, cost: router.MeteredPool, pinned: true, served: true, want: "billed per token now"},
		"metered, picked when it was allowed": {info: paid, cost: router.MeteredPool, want: "billed per token now"},
		"no price reported":                   {info: silent, cost: "free", runs: true, want: "free"},
		"set free by you":                     {info: paid, toml: "\n[gateway.gw.models.m]\ncost = \"free\"\n", cost: router.MeteredPool, runs: true, want: "free"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					io.WriteString(w, `{"object":"list","data":[{"id":"m"}]}`)
				case "/model/info":
					io.WriteString(w, tc.info)
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			c, ran, signals := printCore(t, talks)
			c.Live = true
			env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": signals, "AFK_SKIP_BENCHMARK_AUTOSYNC": "1", "GWK": "k"}
			c.Getenv = func(k string) string { return env[k] }
			c.Environ = func() []string { return []string{"PATH=/usr/bin", "GWK=k"} }
			writeConfig(t, c, "\n[local]\nengines = \"off\"\n\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\nkind = \"litellm\"\n"+tc.toml)
			held := engine.Route{Harness: "claude", Model: "m", EntitlementPool: "litellm-local", CostClass: tc.cost, LaunchClass: "claude-gateway", GatewayURL: srv.URL, Pinned: tc.pinned}
			// As a conversation keeps it: read back from JSON, so Raw is set
			// and what is written out comes from Raw.
			b, _ := json.Marshal(held)
			if err := json.Unmarshal(b, &held); err != nil || held.Raw == nil {
				t.Fatal(err)
			}
			cv := &Conversation{Route: held, Session: claudeSession}
			res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding", NotYourPin: tc.served}}, nil)
			if !tc.runs {
				var nr *NoRouteError
				if !errors.As(err, &nr) || !strings.Contains(nr.Msg, tc.want) || len(*ran) != 0 {
					t.Fatalf("should have been refused (%q): ran %q, %v", tc.want, *ran, err)
				}
				return
			}
			if err != nil || !res.Continued || !res.Route.IsGateway() || res.Route.CostClass != tc.want {
				t.Fatalf("should have carried on as %s: %+v, %v", tc.want, res, err)
			}
			if out, _ := json.Marshal(res.Route); !strings.Contains(string(out), `"cost_class":"`+tc.want+`"`) {
				t.Errorf("the run is written out as %s", out)
			}
			if cv.Route.CostClass != tc.cost || cv.Route.Raw["cost_class"] != tc.cost {
				t.Errorf("the conversation's own route was changed: %q", cv.Route.CostClass)
			}
		})
	}
}
