package config

import (
	"testing"
	"time"
)

// A span under a minute would be shown as nothing in the Config tab, so
// it is not taken.
func TestUnusedWithinIsWholeMinutes(t *testing.T) {
	for span, ok := range map[string]bool{"20s": false, "90s": false, "0m": false, "8d": false, "1m": true, "90m": true, "6h": true, "1d12h": true, "7d": true} {
		_, err := Parse("config.toml", []byte("version = 1\n[alerts]\nunused_within = \""+span+"\"\n"))
		if (err == nil) != ok {
			t.Errorf("%s: %v", span, err)
		}
		if d, perr := ParseSpan(span); ok && (perr != nil || FormatSpan(d) == "") {
			t.Errorf("%s is shown as %q", span, FormatSpan(d))
		}
	}
	if got := FormatSpan(90 * time.Minute); got != "90m" {
		t.Errorf("90m is shown as %q", got)
	}
}
