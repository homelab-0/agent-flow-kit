package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

// A route from an older afk (a run record, its JSON) names the gateway
// litellm_base_url; it is read as GatewayURL, and redacting keeps both
// names in step.
func TestARouteReadsTheGatewaysOlderName(t *testing.T) {
	var r Route
	if err := json.Unmarshal([]byte(`{"harness":"claude","litellm_base_url":"https://u:p@gw.example/v1?k=1"}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.GatewayURL != "https://u:p@gw.example/v1?k=1" {
		t.Fatalf("GatewayURL %q", r.GatewayURL)
	}
	b, _ := json.Marshal(r.Redacted())
	if strings.Contains(string(b), "u:p") || !strings.Contains(string(b), `"gateway_url":"https://gw.example/v1"`) || !strings.Contains(string(b), `"litellm_base_url":"https://gw.example/v1"`) {
		t.Fatalf("redacted %s", b)
	}
	var n Route
	if err := json.Unmarshal([]byte(`{"gateway_url":"https://a","litellm_base_url":"https://b"}`), &n); err != nil || n.GatewayURL != "https://a" {
		t.Fatalf("the new name wins: %q %v", n.GatewayURL, err)
	}
}
