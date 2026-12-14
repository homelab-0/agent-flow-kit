package modelprice

import (
	"testing"
	"time"
)

func TestExactCurrentProviderPrice(t *testing.T) {
	now := time.Now()
	data := []byte(`{"opencode":{"id":"opencode","models":{
 "big-pickle":{"id":"big-pickle","cost":{"input":0,"output":0,"cache_read":0}},
 "foo-free":{"id":"foo-free","cost":{"input":0,"output":2}},
 "cached":{"id":"cached","cost":{"input":0,"output":0,"cache_write":1}},
 "tiny":{"id":"tiny","cost":{"input":1e-400,"output":0}},
 "missing":{"id":"missing","cost":{"input":0}},
 "empty":{"id":"empty","cost":{"input":null,"output":0}},
 "alias":{"id":"other","cost":{"input":0,"output":0}},
 "old":{"id":"old","status":"deprecated","cost":{"input":0,"output":0}},
 "tier":{"id":"tier","cost":{"input":0,"output":0,"over_200k":{"input":2}}}
 }},"another":{"models":{"foo-free":{"cost":{"input":0,"output":0}}}}}`)
	s := Parse(data, now)
	for id, want := range map[string]string{"opencode/big-pickle": Free, "opencode/foo-free": Metered, "opencode/cached": Metered, "opencode/tiny": Unknown, "opencode/missing": Unknown, "opencode/empty": Unknown, "opencode/alias": Unknown, "opencode/old": Unknown, "opencode/tier": Unknown, "another/foo-free": Unknown, "opencode/big-pickle-free": Unknown} {
		if got := s.Cost(id, now); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}
	for _, ts := range []time.Time{now.Add(MaxAge), now.Add(-time.Minute)} {
		if s.Cost("opencode/big-pickle", ts) != Unknown {
			t.Fatal("stale price")
		}
	}
}
