package router

import (
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// takesPictures reports whether the candidate's CLI can be given pictures
// and its model is known to look at them: from the CLI's manifest for its
// own models, and from what the gateway or the local engine says for
// theirs. What nobody says counts as no.
func (r *Router) takesPictures(c Candidate) bool {
	man, ok := harness.ManifestFor(c.Harness)
	if !ok || man.Pictures.Input == "" {
		return false
	}
	if native(c) {
		return man.Pictures.TakesPictures(c.Model, c.CanonicalModel)
	}
	if r.Probe == nil {
		return false
	}
	if c.LaunchClass == LocalLaunch {
		le, _ := r.Probe.localEngineAt(c.engineURL)
		return contains(le.Pictures, c.Model)
	}
	sees := r.Probe.gateway().ModelInfo[c.Model].Pictures
	return sees != nil && *sees
}

// RouteTakesPictures is takesPictures for a route already decided, such as
// one pinned by name.
func (r *Router) RouteTakesPictures(rt engine.Route) bool {
	return r.takesPictures(Candidate{
		Harness: rt.Harness, LaunchClass: rt.LaunchClass, Model: rt.Model, CanonicalModel: rt.CanonicalModel, engineURL: rt.EngineURL,
	})
}
