package core

import "testing"

// modes.answer_only can name more than one checked version.
func TestAnswerVersionIn(t *testing.T) {
	for _, c := range []struct {
		v, want string
		ok      bool
	}{
		{"codex-cli 0.174.0", "0.172.0 0.174.0", true},
		{"codex-cli 0.172.0", "0.172.0 0.174.0", true},
		{"codex-cli 0.172.0", "0.172.0,0.174.0", true},
		{"codex-cli 0.175.0", "0.172.0 0.174.0", false},
		{"codex-cli 0.1740.0", "0.174.0", false},
		{"", "0.174.0", false},
	} {
		if got := answerVersionIn(c.v, c.want); got != c.ok {
			t.Errorf("answerVersionIn(%q, %q) = %v", c.v, c.want, got)
		}
	}
}
