package later_test

import (
	"testing"

	_ "github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	_ "github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/later"
	_ "github.com/homelab-0/agent-flow-kit/internal/pilot/live"
)

// A broken pattern panics here, on every system.
func TestPatterns(*testing.T) { later.Warm() }
