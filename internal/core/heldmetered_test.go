package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		yours      bool
		served     bool
		runs       bool
		want       string // the cost class the turn runs as, or a part of the refusal
	}{
		"turned metered":                      {info: paid, cost: "free", want: "billed per token now"},
		"turned metered, metered allowed":     {info: paid, toml: "\n[route]\nallow_metered = true\n", cost: "free", runs: true, want: router.MeteredPool},
		"metered, typed by you":               {info: paid, cost: router.MeteredPool, yours: true, runs: true, want: router.MeteredPool},
		"metered, typed by you, served":       {info: paid, cost: router.MeteredPool, yours: true, served: true, want: "is billed per token (the gateway"},
		"metered, picked when it was allowed": {info: paid, cost: router.MeteredPool, want: "is billed per token (the gateway"},
		"pinned by hand, not as metered":      {info: paid, cost: "free", runs: false, want: "billed per token now"},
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
			held := engine.Route{Harness: "claude", Model: "m", EntitlementPool: "litellm-local", CostClass: tc.cost, LaunchClass: "claude-gateway", GatewayURL: srv.URL, MeteredByYou: tc.yours, Pinned: name == "pinned by hand, not as metered"}
			// As a conversation keeps it: read back from JSON, so Raw is set
			// and what is written out comes from Raw.
			b, _ := json.Marshal(held)
			if err := json.Unmarshal(b, &held); err != nil || held.Raw == nil {
				t.Fatal(err)
			}
			held.Raw["is_free"] = tc.cost == "free"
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
			if out, _ := json.Marshal(res.Route); !strings.Contains(string(out), `"cost_class":"`+tc.want+`"`) || strings.Contains(string(out), `"is_free":true`) != (tc.want == "free") {
				t.Errorf("the run is written out as %s", out)
			}
			if cv.Route.CostClass != tc.cost || cv.Route.Raw["cost_class"] != tc.cost {
				t.Errorf("the conversation's own route was changed: %q", cv.Route.CostClass)
			}
		})
	}
}

// The conversation as AFK keeps it: a first turn you typed yourself, whose
// route comes back in the follow-up.
func TestATypedMeteredGatewayConversation(t *testing.T) {
	for name, tc := range map[string]struct {
		pricedFirst bool
		runs        bool
		// sticky: the follow-up names the model again, as the composer's
		// /model pin does on every turn.
		sticky bool
		alias  bool
	}{
		"qualified pin held, now paid":         {sticky: true, alias: true},
		"typed while metered":                  {pricedFirst: true, runs: true},
		"typed while free, now paid":           {pricedFirst: false, runs: false},
		"typed while metered, pin held":        {pricedFirst: true, runs: true, sticky: true},
		"typed while free, now paid, pin held": {pricedFirst: false, runs: false, sticky: true},
	} {
		t.Run(name, func(t *testing.T) {
			priced := tc.pricedFirst
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					io.WriteString(w, `{"object":"list","data":[{"id":"m"}]}`)
				case "/model/info":
					price := ""
					if priced {
						price = `,"input_cost_per_token":2.7e-7,"output_cost_per_token":1.1e-6`
					}
					io.WriteString(w, `{"data":[{"model_name":"m","litellm_params":{"model":"deepseek/deepseek-v4.1-flash"},"model_info":{"mode":"chat"`+price+`}}]}`)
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
			writeConfig(t, c, "\n[local]\nengines = \"off\"\n\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\nkind = \"litellm\"\ncost = \"free\"\n")
			model := "m"
			if tc.alias {
				model = "gateway/m"
			}
			first, err := c.Print(context.Background(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Harness: "claude", Model: model}}, nil)
			if err != nil || !first.OK || !first.Route.IsGateway() || first.Route.MeteredByYou != tc.pricedFirst {
				t.Fatalf("the first turn: %+v %v", first.Route, err)
			}
			// What the conversation keeps, read back as it is stored.
			b, _ := json.Marshal(first.Route)
			var held engine.Route
			if err := json.Unmarshal(b, &held); err != nil {
				t.Fatal(err)
			}
			priced = true
			if err := os.Remove(filepath.Join(c.Home, ".local", "state", "afk", "gateway-models.json")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			n := len(*ran)
			var flags engine.RouteFlags
			if tc.sticky {
				flags = engine.RouteFlags{Harness: "claude", Model: model}
			}
			res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Flags: flags, Continue: &Conversation{Route: held, Session: claudeSession}}, nil)
			if tc.runs {
				if err != nil || !res.Continued || res.Route.CostClass != router.MeteredPool || !res.Route.MeteredByYou {
					t.Fatalf("should have carried on: %+v %v", res.Route, err)
				}
				return
			}
			var nr *NoRouteError
			if !errors.As(err, &nr) || !strings.Contains(nr.Msg, "billed per token now") || len(*ran) != n {
				t.Fatalf("should have been refused: %v", err)
			}
		})
	}
}

// The models listed are the gateway in use's: a conversation on another
// gateway is not checked against them.
func TestAHeldRouteOnAnotherGatewayIsNotCheckedAgainstThisOne(t *testing.T) {
	if !sameGateway("http://gw:4000/", "http://gw:4000") || sameGateway("http://a:4000", "http://b:4000") || sameGateway("", "") {
		t.Error("sameGateway")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"m"}]}`)
		case "/model/info":
			io.WriteString(w, `{"data":[{"model_name":"m","litellm_params":{"model":"deepseek/deepseek-v4.1-flash"},"model_info":{"input_cost_per_token":2.7e-7,"output_cost_per_token":1.1e-6}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, _, signals := printCore(t, talks)
	c.Live = true
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": signals, "AFK_SKIP_BENCHMARK_AUTOSYNC": "1", "GWK": "k"}
	c.Getenv = func(k string) string { return env[k] }
	c.Environ = func() []string { return []string{"PATH=/usr/bin", "GWK=k"} }
	writeConfig(t, c, "\n[local]\nengines = \"off\"\n\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\nkind = \"litellm\"\ndefault = true\n\n[gateway.other]\nurl = \"http://other:4000\"\nkey = \"env:GWK\"\n")
	held := engine.Route{Harness: "claude", Model: "m", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "http://other:4000"}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: &Conversation{Route: held, Session: claudeSession}}, nil)
	if err != nil || !res.Continued || res.Route.CostClass != "free" {
		t.Fatalf("a conversation on another gateway took this one's price: %+v %v", res.Route, err)
	}
}
