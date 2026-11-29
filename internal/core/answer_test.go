package core

import "testing"

func TestVersionIs(t *testing.T) {
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"0.172.0", true}, {"codex-cli 0.172.0", true}, {"codex-cli 0.172.0 (abc)", true},
		{"0.172.01", false}, {"10.172.0", false}, {"0.172.0.1", false}, {"0.173.0", false}, {"", false},
		{"0.172.01 and 0.172.0", true},
	} {
		if got := versionIs(tc.text, "0.172.0"); got != tc.ok {
			t.Errorf("versionIs(%q) = %v", tc.text, got)
		}
	}
}
