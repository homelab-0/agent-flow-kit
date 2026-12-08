package main

import (
	"strings"
	"testing"
)

func TestNearMiss(t *testing.T) {
	for _, c := range []struct {
		argv string
		want string
	}{
		{"secret list", "ls"},
		{"secret remove gateway.x", "rm"},
		{"secret rotat x", "rotate"},
		{"local sourcs", "sources"},
		{"local model", "models"},
		{"local engins", "engines"},
		{"gateway model", "models"},
		{"secret ls", ""},
		{"secret santa ideas", ""},
		{"secret --json", ""},
		{"local news in my town", ""},
		{"local list of things to do today please", ""},
		{"local run", ""},
		{"local sun", ""},
		{"gateway drug", ""},
		{"explain this", ""},
	} {
		if got := nearMiss(strings.Fields(c.argv)); got != c.want {
			t.Errorf("nearMiss(%q) = %q, want %q", c.argv, got, c.want)
		}
	}
}
