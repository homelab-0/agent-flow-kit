package router

import (
	"encoding/json"
	"strings"
	"testing"
)

// The pools JSON names the gateway's entry "gateway", and carries it as
// "litellm_gateway" too until the release after next.
func TestPoolsJSONCarriesTheGatewaysOlderName(t *testing.T) {
	p := &Probe{Schema: PoolsSchema, Harnesses: map[string]HarnessState{GatewayKey: {Online: true}, "claude": {Installed: true}}}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Harnesses map[string]HarnessState `json:"harnesses"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Harnesses["gateway"].Online || !out.Harnesses["litellm_gateway"].Online || !out.Harnesses["claude"].Installed {
		t.Fatalf("%s", b)
	}
	if len(p.Harnesses) != 2 {
		t.Fatal("marshalling changed the probe")
	}
	if strings.Count(string(b), `"schema"`) != 1 {
		t.Fatalf("%s", b)
	}
}
