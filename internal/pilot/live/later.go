package live

import (
	"regexp"
	"sync"
)

// patterns are the ones too costly to build before the voice panel needs them:
// every start of afk would pay for them, "afk pilot stop" included.
var patterns []func() *regexp.Regexp

// later builds a pattern when it is first used.
func later(pattern string) func() *regexp.Regexp {
	built := sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(pattern) })
	patterns = append(patterns, built) // only package variables call later, one at a time
	return built
}

// Later is later for the words of another front end. Only package variables may
// call it.
func Later(pattern string) func() *regexp.Regexp { return later(pattern) }

// Warm builds all patterns, for a front end that has no Session.
func Warm() { warm() }

// warm builds them all, so that the first request does not wait for them.
func warm() {
	for _, pattern := range patterns {
		pattern()
	}
}
