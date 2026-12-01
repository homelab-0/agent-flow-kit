package config

import "testing"

func TestGatewayEnvReadsTheOlderName(t *testing.T) {
	for _, tc := range []struct {
		env        map[string]string
		url, named string
	}{
		{map[string]string{"AFK_GATEWAY_URL": "http://a"}, "http://a", "AFK_GATEWAY_URL"},
		{map[string]string{"AFK_LITELLM_BASE_URL": "http://b"}, "http://b", "AFK_LITELLM_BASE_URL"},
		{map[string]string{"AFK_GATEWAY_URL": "http://a", "AFK_LITELLM_BASE_URL": "http://b"}, "http://a", "AFK_GATEWAY_URL"},
		{nil, "", "AFK_GATEWAY_URL"},
	} {
		g := func(k string) string { return tc.env[k] }
		if u, n := GatewayEnv(g), GatewayEnvName(g); u != tc.url || n != tc.named {
			t.Errorf("%v: %q %q", tc.env, u, n)
		}
	}
}
