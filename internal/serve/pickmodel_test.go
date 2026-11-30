package serve

import (
	"context"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
)

// A harness call that leaves the model to AFK runs on that CLI even when
// the CLI reports no models, refuses a CLI that isn't installed, and means
// nothing on a router key.
func TestPickModel(t *testing.T) {
	r := newRig(t, true)
	ctx := context.Background()
	claude := apikey.Key{Name: "acp", Kind: apikey.KindHarness, Harness: "claude", Dir: t.TempDir(), Mode: "edits"}
	if o := r.backend.Run(ctx, Call{Key: claude, Prompt: "hi"}); o.OK {
		t.Errorf("claude names no default, so a call with no model should be refused: %+v", o)
	}
	o := r.backend.Run(ctx, Call{Key: claude, Prompt: "hi", PickModel: true})
	if !o.OK || o.Route.Harness != "claude" {
		t.Fatalf("PickModel on claude: %+v", o)
	}
	missing := claude
	missing.Harness = "opencode"
	if o := r.backend.Run(ctx, Call{Key: missing, Prompt: "hi", PickModel: true}); o.OK || !strings.Contains(o.Error, "not installed") {
		t.Errorf("a CLI that isn't here: %+v", o)
	}
	router := apikey.Key{Name: "acp", Kind: apikey.KindRouter, Dir: t.TempDir(), Mode: "edits"}
	if o := r.backend.Run(ctx, Call{Key: router, Model: "afk/nope", Prompt: "hi", PickModel: true}); o.OK || o.Status != 404 {
		t.Errorf("PickModel on a router key skipped the model check: %+v", o)
	}
}
