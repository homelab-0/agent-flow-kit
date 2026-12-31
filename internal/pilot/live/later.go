package live

import regexp "github.com/homelab-0/agent-flow-kit/internal/pilot/later"

// later is for the patterns that are called to get them.
func later(pattern string) func() *regexp.Regexp {
	r := regexp.MustCompile(pattern)
	return func() *regexp.Regexp { return r }
}

// Later is later for the words of another front end. Only package variables may
// call it.
func Later(pattern string) func() *regexp.Regexp { return later(pattern) }

// Warm builds all patterns, for a front end that has no Session.
func Warm() { regexp.Warm() }

// warm builds them all, so that the first request does not wait for them.
func warm() { regexp.Warm() }
