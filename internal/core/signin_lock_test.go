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

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Cancel deterministically at the first context check inside the disk lock.
type cancelOnOwnership struct {
	context.Context
	cancel context.CancelFunc
	owner  string
}

func (c cancelOnOwnership) Err() error {
	if _, err := os.Stat(c.owner); err == nil {
		c.cancel()
	}
	return c.Context.Err()
}

func TestSignInWriterCancelledAfterAcquisition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signin.json")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	owned := cancelOnOwnership{ctx, cancel, filepath.Join(path+".lock", "owner")}
	err := updateSignIns(owned, path, func(*signIns) bool {
		t.Fatal("cancelled probe modified the cache")
		return true
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Fatal("disk lock was not released", err)
	}
}

// A change at probe completion can be undone while another writer holds
// the lock. A change during the wait is invisible at probe completion.
func TestSignInWriterFreshness(t *testing.T) {
	for _, file := range []string{"login", "binary"} {
		for _, when := range []string{"during-probe", "while-queued"} {
			t.Run(file+"/"+when, func(t *testing.T) {
				home, bin, _, _ := loginStub(t, false)
				c := &Core{Home: home, Harness: harness.Env{Home: home, BinDir: bin}}
				a, _ := harness.Lookup("claude")
				path := signInPath(home, nil)
				target := filepath.Join(home, ".claude", ".credentials.json")
				if err := os.WriteFile(target, []byte("fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
				asked := c.beforeSignIn(a)
				if file == "binary" {
					target = asked.bin
				}
				synctest.Test(t, func(t *testing.T) {
					pending := make(chan struct{})
					signInWriters.Store(path, pending)
					if when == "during-probe" {
						if err := os.Rename(target, target+".old"); err != nil {
							t.Fatal(err)
						}
					}
					var fresh bool
					go func() {
						fresh = c.keepSignIn(t.Context(), "claude", a, signInEntry{In: false}, asked)
					}()
					synctest.Wait()
					from, to := target, target+".old"
					if when == "during-probe" {
						from, to = to, from
					}
					err := os.Rename(from, to)
					signInWriters.Delete(path)
					close(pending)
					synctest.Wait()
					if err != nil {
						t.Fatal(err)
					}
					if fresh || len(readSignIns(path).Answers) != 0 {
						t.Fatal("cached a stale result")
					}
				})
			})
		}
	}
}

func TestSignInMemoFreshness(t *testing.T) {
	for _, changed := range []bool{true, false} {
		home, bin, signOut, calls := loginStub(t, changed)
		c := &Core{Home: home, Live: true, Harness: harness.Env{Home: home, BinDir: bin}}
		if !changed {
			// A regular file cannot contain the cache directory.
			c.Getenv = func(name string) string {
				if name == "AFK_SIGNIN_FILE" {
					return filepath.Join(bin, "claude", "signin.json")
				}
				return ""
			}
		}
		signOut(true)
		probe := c.signedIn(true)
		probe(t.Context(), "claude")
		signOut(false)
		in, known := probe(t.Context(), "claude")
		if !known || in != changed || (calls() == 2) != changed {
			t.Fatalf("changed=%v in=%v known=%v calls=%d", changed, in, known, calls())
		}
	}
}

// Run a scan after disk publication, before the probe can memoize.
type scanAfterSave struct {
	context.Context
	path string
	scan func()
}

func (s *scanAfterSave) Err() error {
	if _, err := os.Stat(s.path); err == nil && s.scan != nil {
		if _, err := os.Stat(s.path + ".lock"); os.IsNotExist(err) {
			scan := s.scan
			s.scan = nil
			scan()
		}
	}
	return s.Context.Err()
}

func TestSignInMemoCannotUndoScan(t *testing.T) {
	home, bin, signOut, calls := loginStub(t, false)
	c := &Core{Home: home, Live: true, Harness: harness.Env{Home: home, BinDir: bin}}
	signOut(true)
	probe := c.signedIn(true)
	ctx := &scanAfterSave{t.Context(), signInPath(home, nil), func() {
		signOut(false)
		if err := c.ForgetAccounts(); err != nil {
			t.Fatal(err)
		}
	}}
	probe(ctx, "claude")
	if in, known := probe(t.Context(), "claude"); !in || !known || calls() != 2 {
		t.Fatal("a pre-scan answer reappeared in the memo")
	}
}

func TestSignInMemoRejectsNewPathMatch(t *testing.T) {
	home, bin, _, _ := loginStub(t, false)
	first := t.TempDir()
	c := &Core{Home: home, Harness: harness.Env{Home: home, Path: first + string(os.PathListSeparator) + bin}}
	a, _ := harness.Lookup("claude")
	asked := c.beforeSignIn(a)
	path := signInPath(home, nil)
	synctest.Test(t, func(t *testing.T) {
		held := make(chan struct{})
		signInWriters.Store(path, held)
		var fresh bool
		go func() { fresh = c.keepSignIn(t.Context(), "claude", a, signInEntry{}, asked) }()
		synctest.Wait()
		err := os.WriteFile(filepath.Join(first, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0755)
		signInWriters.Delete(path)
		close(held)
		synctest.Wait()
		if err != nil || fresh {
			t.Fatal("preferred CLI changed while queued", err)
		}
	})
}

func TestSignInWriterNeverRunsMiseUnderLock(t *testing.T) {
	home, bin, _, _ := loginStub(t, false)
	c := &Core{Home: home, Harness: harness.Env{Home: home, BinDir: bin, Path: bin}}
	a, _ := harness.Lookup("claude")
	asked := c.beforeSignIn(a)
	path := signInPath(home, nil)
	marker := filepath.Join(home, "ran-mise")
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte("#!/bin/sh\ntouch \""+marker+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		pending := make(chan struct{})
		signInWriters.Store(path, pending)
		go c.keepSignIn(t.Context(), "claude", a, signInEntry{In: true}, asked)
		synctest.Wait()
		if err := os.Remove(asked.bin); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("mise", asked.bin); err != nil {
			t.Fatal(err)
		}
		signInWriters.Delete(path)
		close(pending)
		synctest.Wait()
		if _, err := os.Stat(marker); !os.IsNotExist(err) || len(readSignIns(path).Answers) != 0 {
			t.Fatal("ran mise or accepted a changed binary while locked")
		}
	})
}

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
