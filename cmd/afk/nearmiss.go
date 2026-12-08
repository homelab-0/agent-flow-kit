package main

import (
	"fmt"
	"io"
	"strings"
)

// A few words that start with a command's name but aren't one of its
// subcommands are a prompt ("afk secret santa ideas"). A mistyped
// subcommand ("afk secret list", "afk local sourcs") is not: starting a
// run on it spends a plan on a typo. nearMiss tells the two apart for
// the commands below.

// subcommands are the commands that take subcommands and let any other
// words through as a prompt.
var subcommands = map[string][]string{
	"secret":  {"ls", "set", "rotate", "rm", "test", "import", "doctor", "vault", "unlock", "lock", "where"},
	"secrets": {"ls", "set", "rotate", "rm", "test", "import", "doctor", "vault", "unlock", "lock", "where"},
	"local": {"hw", "hardware", "models", "catalog", "sources", "engines", "engine", "pull", "load", "rm", "pulled",
		"run", "stop", "ps", "vllm", "bench", "search"},
	"gateway": {"models", "set", "unset"},
}

// subAliases are words people type for a subcommand that goes by another
// name.
var subAliases = map[string]string{"list": "ls", "show": "ls", "remove": "rm", "delete": "rm", "del": "rm", "add": "set", "status": "ps"}

// nearMiss reports the subcommand argv most likely meant, when argv is a
// command above followed by a word that isn't a subcommand but is an
// alias of one or a letter or two away, in a line too short to be a
// prompt. "" when argv should go on as it is.
func nearMiss(argv []string) string {
	if len(argv) < 2 || len(argv) > 4 {
		return ""
	}
	subs, ok := subcommands[argv[0]]
	if !ok {
		return ""
	}
	w := strings.ToLower(argv[1])
	if strings.HasPrefix(w, "-") {
		return ""
	}
	for _, s := range subs {
		if s == w {
			return ""
		}
	}
	if a, ok := subAliases[w]; ok {
		for _, s := range subs {
			if s == a {
				return s
			}
		}
	}
	best, bestD := "", 3
	for _, s := range subs {
		limit := 1
		if len(s) >= 5 {
			limit = 2
		}
		if len(s) < 4 || len(w) < 3 {
			continue // "ps", "rm", "run", "set": many short words are a letter away
		}
		if d := editDistance(w, s); d <= limit && d < bestD {
			best, bestD = s, d
		}
	}
	return best
}

// nearMissMsg prints what to run instead, and how to send the words as a
// prompt after all.
func nearMissMsg(argv []string, meant string, stderr io.Writer) {
	fmt.Fprintf(stderr, "afk %s: no command %q. Did you mean: afk %s %s\n", argv[0], argv[1], argv[0], meant)
	fmt.Fprintf(stderr, "To send these words as a prompt: afk -- %s\n", strings.Join(argv, " "))
}

// editDistance is the number of single-letter edits between a and b.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
