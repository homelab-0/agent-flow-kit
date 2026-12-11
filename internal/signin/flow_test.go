//go:build !windows

package signin

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

var (
	paste  = harness.Remote{Login: []string{"fake", "login"}, Kind: "paste", LinkHosts: []string{"claude.ai"}}
	device = harness.Remote{Login: []string{"fake", "login"}, Kind: "device", LinkHosts: []string{"auth.openai.com"}, CodeAfter: "one-time code"}
)

// relay runs script with sh in place of the CLI.
func relay(script string) *Relay {
	r := New()
	r.command = func(ctx context.Context, _ string, _ []string) *exec.Cmd {
		return command(ctx, "/bin/sh", []string{"-c", script})
	}
	r.linkFor = 2 * time.Second
	return r
}

type ends struct {
	mu  sync.Mutex
	got []Flow
}

func (e *ends) add(f Flow) { e.mu.Lock(); e.got = append(e.got, f); e.mu.Unlock() }
func (e *ends) n() int     { e.mu.Lock(); defer e.mu.Unlock(); return len(e.got) }

func start(t *testing.T, r *Relay, rem harness.Remote, signedIn bool, e *ends) Flow {
	t.Helper()
	f, err := r.Start(Start{CLI: "fake", Bin: "fake", Remote: rem,
		Check: func(context.Context) (bool, bool) { return signedIn, true },
		Ended: e.add})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func until(t *testing.T, r *Relay, id string, ok func(Flow) bool) Flow {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, found := r.Get(id)
		if found && ok(f) {
			return f
		}
		if time.Now().After(deadline) {
			t.Fatalf("sign-in stuck at %+v", f)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waiting(f Flow) bool { return f.State == Waiting }
func done(f Flow) bool    { return f.State.Done() }

func TestPasteSignIn(t *testing.T) {
	r := relay(`echo "visit:"; echo "https://claude.ai/oauth/authorize?tok"; printf "Paste code here if prompted > "; read code; [ "$code" = "good#code" ]`)
	e := &ends{}
	f := start(t, r, paste, true, e)
	w := until(t, r, f.ID, waiting)
	if w.Link != "https://claude.ai/oauth/authorize?tok" || !w.NeedsCode || w.Code != "" {
		t.Fatalf("waiting: %+v", w)
	}
	if err := r.Code(f.ID, "  good#code \n"); err != nil {
		t.Fatal(err)
	}
	if err := r.Code(f.ID, "again"); err == nil {
		t.Fatal("a second code was taken")
	}
	end := until(t, r, f.ID, done)
	if end.State != SignedIn || end.Link != "" || e.n() != 1 {
		t.Fatalf("end: %+v, %d ends", end, e.n())
	}
}

func TestPasteWrongCode(t *testing.T) {
	r := relay(`echo "https://claude.ai/oauth/authorize?tok"; read code; echo "OAuth error: invalid code"; exit 1`)
	e := &ends{}
	f := start(t, r, paste, true, e)
	until(t, r, f.ID, waiting)
	if err := r.Code(f.ID, "bad"); err != nil {
		t.Fatal(err)
	}
	end := until(t, r, f.ID, done)
	if end.State != Failed || !strings.Contains(end.Error, "didn't take that code") {
		t.Fatalf("end: %+v", end)
	}
}

func TestDeviceSignIn(t *testing.T) {
	r := relay(`echo "1. Open this link"; echo "   https://auth.openai.com/codex/device"; echo "2. Enter this one-time code"; echo "   ABCD-EFGH2"; sleep 0.3`)
	e := &ends{}
	f := start(t, r, device, true, e)
	w := until(t, r, f.ID, waiting)
	if w.Code != "ABCD-EFGH2" || w.NeedsCode {
		t.Fatalf("waiting: %+v", w)
	}
	if err := r.Code(f.ID, "x"); !errors.Is(err, ErrNoCode) {
		t.Fatalf("code on a device sign-in: %v", err)
	}
	if end := until(t, r, f.ID, done); end.State != SignedIn || end.Code != "" {
		t.Fatalf("end: %+v", end)
	}
}

func TestDeviceCheckSaysNo(t *testing.T) {
	r := relay(`echo "https://auth.openai.com/codex/device"; echo "one-time code"; echo "ABCD-EFGH2"`)
	f := start(t, r, device, false, &ends{})
	if end := until(t, r, f.ID, done); end.State != Failed || !strings.Contains(end.Error, "isn't signed in") {
		t.Fatalf("end: %+v", end)
	}
}

func TestNoLinkInTime(t *testing.T) {
	r := relay(`echo "starting"; sleep 30`)
	r.linkFor = 200 * time.Millisecond
	began := time.Now()
	f := start(t, r, paste, true, &ends{})
	end := until(t, r, f.ID, done)
	if end.State != Failed || !strings.Contains(end.Error, "no sign-in link") || time.Since(began) > 4*time.Second {
		t.Fatalf("end: %+v after %v", end, time.Since(began))
	}
}

func TestExitWithoutLink(t *testing.T) {
	r := relay(`echo "https://evil.example/oauth/authorize?x and more"; echo "error: no network"; exit 2`)
	f := start(t, r, paste, true, &ends{})
	end := until(t, r, f.ID, done)
	if end.State != Failed || !strings.Contains(end.Error, "error: no network") {
		t.Fatalf("end: %+v", end)
	}
}

func TestOneAtATimeAndCancel(t *testing.T) {
	r := relay(`echo "https://claude.ai/oauth/authorize?tok"; sleep 30`)
	e := &ends{}
	f := start(t, r, paste, true, e)
	until(t, r, f.ID, waiting)
	if _, err := r.Start(Start{CLI: "fake", Bin: "fake", Remote: paste}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	if cur, ok := r.Current(); !ok || cur.ID != f.ID {
		t.Fatalf("current: %+v %v", cur, ok)
	}
	if err := r.Cancel(f.ID); err != nil {
		t.Fatal(err)
	}
	end := until(t, r, f.ID, done)
	if end.State != Canceled || end.Link != "" {
		t.Fatalf("end: %+v", end)
	}
	time.Sleep(100 * time.Millisecond)
	if e.n() != 1 {
		t.Fatalf("%d ends", e.n())
	}
	if _, ok := r.Current(); ok {
		t.Fatal("still current")
	}
	// A new sign-in may start now.
	g := start(t, r, paste, true, e)
	r.Stop()
	until(t, r, g.ID, done)
}

func TestBadCodes(t *testing.T) {
	r := New()
	for _, c := range []string{"", "   ", "a\nb", "a\x1bb", strings.Repeat("x", 513)} {
		if err := r.Code("si-x", c); !errors.Is(err, ErrBadCode) {
			t.Errorf("%q: %v", c, err)
		}
	}
	if err := r.Code("si-x", "fine"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestFailedDeviceSignInDoesNotRepeatTheCode(t *testing.T) {
	r := relay(`echo "https://auth.openai.com/codex/device"; echo "one-time code"; echo "ABCD-EFGH2"; sleep 0.2; exit 4`)
	f := start(t, r, device, true, &ends{})
	end := until(t, r, f.ID, done)
	if end.State != Failed || strings.Contains(end.Error, "ABCD") || !strings.Contains(end.Error, "exited 4") {
		t.Fatalf("end: %+v", end)
	}
	if err := r.Cancel(f.ID); !errors.Is(err, ErrEnded) {
		t.Fatalf("cancel after the end: %v", err)
	}
}

func TestAHelperHoldingOutputDoesNotFailTheSignIn(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out WaitDelay")
	}
	r := relay(`echo "https://auth.openai.com/codex/device"; echo "one-time code"; echo "ABCD-EFGH2"; (sleep 30 &); exit 0`)
	f := start(t, r, device, true, &ends{})
	deadline := time.Now().Add(10 * time.Second)
	for {
		g, _ := r.Get(f.ID)
		if g.State.Done() {
			if g.State != SignedIn {
				t.Fatalf("end: %+v", g)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stuck: %+v", g)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAPartCodeIsRefusedAndAnotherTaken(t *testing.T) {
	rem := paste
	rem.PastePattern, rem.PasteHint = `[^#\s]+#[^#\s]+`, "copy all of it"
	r := relay(`echo "https://claude.ai/oauth/authorize?tok"; read code; [ "$code" = "a#b" ]`)
	f := start(t, r, rem, true, &ends{})
	until(t, r, f.ID, waiting)
	if err := r.Code(f.ID, "ab"); !errors.Is(err, ErrPartCode) || !strings.Contains(err.Error(), "copy all of it") {
		t.Fatalf("part code: %v", err)
	}
	if err := r.Code(f.ID, "a#b"); err != nil {
		t.Fatal(err)
	}
	if end := until(t, r, f.ID, done); end.State != SignedIn {
		t.Fatalf("end: %+v", end)
	}
}
