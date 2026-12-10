package config

import (
	"testing"
	"time"
)

func TestParseIdle(t *testing.T) {
	for v, want := range map[string]time.Duration{"": DefaultIdle, "off": 0, "30m": 30 * time.Minute, "1h": time.Hour, "24h": 24 * time.Hour} {
		if got, err := ParseIdle(v); err != nil || got != want {
			t.Errorf("ParseIdle(%q) = %v, %v", v, got, err)
		}
	}
	for _, v := range []string{"30s", "25h", "10", "soon", "-5m"} {
		if _, err := ParseIdle(v); err == nil {
			t.Errorf("ParseIdle(%q) took it", v)
		}
	}
}
