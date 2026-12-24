package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

func TestSignInWriterHandoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signin.json")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		hold := make(chan struct{})
		first := make(chan error, 1)
		go func() {
			first <- updateSignIns(t.Context(), path, func(doc *signIns) bool {
				<-hold
				doc.Cleared++
				return true
			})
		}()
		synctest.Wait()
		// Keep filesystem timestamps on the same clock as synctest.
		if err := os.Chtimes(path+".lock", start, start); err != nil {
			t.Fatal(err)
		}
		second := make(chan error, 1)
		go func() {
			second <- updateSignIns(t.Context(), path, func(doc *signIns) bool {
				if doc.Cleared != 1 {
					t.Error("did not read the first writer's update")
				}
				return false
			})
		}()
		synctest.Wait()
		if err := updateSignIns(t.Context(), path+".other", func(*signIns) bool { return false }); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cancelled := make(chan error, 1)
		go func() {
			cancelled <- updateSignIns(ctx, path, func(*signIns) bool { t.Error("cancelled update ran"); return true })
		}()
		synctest.Wait()
		cancel()
		if err := <-cancelled; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		close(hold)
		for _, ch := range []chan error{first, second} {
			if err := <-ch; err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("in-process handoff waited %v", elapsed)
		}
		if _, ok := signInWriters.Load(path); ok {
			t.Fatal("idle writer retained")
		}
	})
}

func TestSignInWriterSharesWaitBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signin.json")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		// A probe is queued locally, then encounters a foreign lock.
		pending := make(chan struct{})
		signInWriters.Store(path, pending)
		defer signInWriters.Delete(path)
		go func() {
			time.Sleep(1550 * time.Millisecond)
			if err := os.Mkdir(path+".lock", 0700); err != nil {
				t.Error(err)
			}
			if err := os.Chtimes(path+".lock", time.Now(), time.Now()); err != nil {
				t.Error(err)
			}
			signInWriters.Delete(path)
			close(pending)
		}()
		never := func(*signIns) bool { t.Error("entered a locked file"); return false }
		if err := updateSignIns(t.Context(), path, never); !errors.Is(err, statefile.ErrBusy) {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 2*time.Second {
			t.Fatalf("waited %v", elapsed)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := updateSignIns(ctx, path, never); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 2*time.Second+time.Millisecond {
			t.Fatalf("late cancellation at %v", elapsed)
		}
		if _, ok := signInWriters.Load(path); ok {
			t.Fatal("failed acquisition retained")
		}
	})
}

func TestSignInWriterAcrossProcesses(t *testing.T) {
	const helper = "AFK_TEST_CHILD_SIGNIN_LOCK"
	if path := os.Getenv(helper); path != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		err := updateSignIns(ctx, path, func(*signIns) bool { t.Error("entered while parent held the lock"); return false })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "signin.json")
	err := updateSignIns(t.Context(), path, func(*signIns) bool {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSignInWriterAcrossProcesses$")
		cmd.Env = append(os.Environ(), helper+"="+path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child: %v %s", err, out)
		}
		if _, err := os.Stat(filepath.Join(path+".lock", "owner")); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
}
