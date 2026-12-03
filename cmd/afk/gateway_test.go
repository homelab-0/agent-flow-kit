package main

import "testing"

// A model name may hold colons and dots; the row key still reads back.
func TestGatewayModelRowKey(t *testing.T) {
	for _, m := range []string{"qwen3:4b", "deepseek-v4.1-flash", "a:b:c"} {
		for _, f := range []string{"is", "cost"} {
			gw, model, field, ok := parseGatewayModelRow(gatewayModelRow("homelab", m, f))
			if !ok || gw != "homelab" || model != m || field != f {
				t.Errorf("%s %s: %q %q %q %v", m, f, gw, model, field, ok)
			}
		}
	}
	if k := gatewayModelRow("homelab", "deepseek-v4.1-flash", "cost"); k != `gateway.homelab.models."deepseek-v4.1-flash".cost` {
		t.Errorf("key %s", k)
	}
	if _, _, _, ok := parseGatewayModelRow("gateway.homelab.url"); ok {
		t.Error("a gateway row read as a model row")
	}
}

// "afk gateway" with its commands is the command; a prompt that starts
// with the word is a prompt.
func TestIsGatewayCommand(t *testing.T) {
	for argv, want := range map[string]bool{"gateway": true, "gateway models": true, "gateway set x is y": true, "gateway --json": true, "gateway timeouts in the proxy": false, "fix gateway": false} {
		if got := isGatewayCommand(splitWords(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func splitWords(s string) []string {
	var out []string
	w := ""
	for _, r := range s + " " {
		if r == ' ' {
			if w != "" {
				out = append(out, w)
			}
			w = ""
			continue
		}
		w += string(r)
	}
	return out
}
