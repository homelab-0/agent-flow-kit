package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
)

func TestSharedPlanSlotCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AFK_STATE_DIR", dir)
	finish, err := bg.ReservePlan(dir, "testpool", bg.Limits{Concurrent: 1}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if queueCmd([]string{"slots", "--json"}, &out, &out) != 0 || !strings.Contains(out.String(), "testpool") {
		t.Fatalf("slots: %s", out.String())
	}
	slots, err := bg.ActiveSlots(dir)
	if err != nil || len(slots) != 1 {
		t.Fatal(slots, err)
	}
	args := []string{"release", slots[0].ID}
	if queueCmd(args, &out, &out) != 2 {
		t.Fatal("missing stop confirmation accepted")
	}
	if queueCmd(append(args, "--confirmed-stopped"), &out, &out) != 1 {
		t.Fatal("released slot with live owner")
	}
	if err := finish(true); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if queueCmd([]string{"slots"}, &out, &out) != 0 || !strings.Contains(out.String(), "No active") {
		t.Fatal(out.String())
	}
}
