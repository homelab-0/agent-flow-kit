// This isolated fixture connects the real controller to two disposable GTK
// windows in a private Wayland session. See smoke.sh. Never ships with AFK.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"golang.org/x/sys/unix"
)

type device struct {
	input *json.Decoder
	fd    int
}

func (d device) Observe(ctx context.Context) (desktop.Snapshot, error) {
	fmt.Println("observe")
	var s desktop.Snapshot
	// A cancelled observation ends this test process. No other read
	// can use the decoder after cancellation.
	done := make(chan error, 1)
	go func() { done <- d.input.Decode(&s) }()
	select {
	case err := <-done:
		return s, err
	case <-ctx.Done():
		return desktop.Snapshot{}, ctx.Err()
	}
}

func (d device) TryPost(_ context.Context, s desktop.Step) error {
	// One atomic, non-blocking write into the private input queue.
	b, err := json.Marshal(s)
	if err != nil || len(b) >= 4096 {
		return desktop.ErrTarget
	}
	n, err := unix.Write(d.fd, append(b, '\n'))
	if err != nil || n != len(b)+1 {
		return desktop.ErrUnverified
	}
	return nil
}

func main() {
	d := device{json.NewDecoder(os.Stdin), int(os.Stdout.Fd())}
	if err := unix.SetNonblock(d.fd, true); err != nil {
		panic(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, err := d.Observe(ctx)
	if err != nil {
		panic(err)
	}
	scenario := os.Args[1]
	var task desktop.Task
	script := func(_ context.Context, v desktop.View) (desktop.Proposal, error) {
		action := desktop.SetDraft
		if v.DraftReady {
			action = desktop.Preview
		}
		return desktop.Proposal{ID: v.ID, Action: action}, nil
	}
	practice := os.Getenv("AFK_LAB_MODE") == "practice"
	if practice {
		script = func(ctx context.Context, v desktop.View) (desktop.Proposal, error) {
			state := "empty"
			if v.DraftReady {
				state = "filled"
			}
			fmt.Println("PLAN", state)
			var action desktop.Action
			if err := d.input.Decode(&action); err != nil {
				return desktop.Proposal{}, err
			}
			return desktop.Proposal{ID: v.ID, Action: action}, ctx.Err()
		}
	}
	review := func(_ context.Context, s desktop.Step) bool {
		if s.Action == desktop.Preview && scenario == "stop" {
			task.Stop()
		}
		return true
	}
	r, err := task.Run(ctx, first.Target, "Team review ✓", d, script, review)
	if practice && err == desktop.ErrProposal {
		fmt.Println("rejected")
		return
	}
	want := desktop.Receipt{Verified: 2}
	var failure error
	switch scenario {
	case "stop":
		want.Verified, failure = 1, context.Canceled
	case "noop":
		want.Verified, want.Unverified, failure = 1, desktop.Preview, desktop.ErrUnverified
	case "restore":
		want.Verified, want.Unverified, failure = 0, desktop.SetDraft, desktop.ErrUnverified
	case "drift":
		want.Verified, failure = 0, desktop.ErrTarget
	case "success":
	default:
		panic("unexpected scenario")
	}
	if r != want || err != failure {
		panic(fmt.Sprintf("%s: %+v %v", scenario, r, err))
	}
	fmt.Println("end")
}
