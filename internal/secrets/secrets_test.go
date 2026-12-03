package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

func TestValidName(t *testing.T) {
	for _, ok := range []string{"gateway.ai-api", "telemetry.langfuse", "x", "mcp.github_2"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Gateway.x", "gateway..x", ".x", "x.", "a b", "sk-live/abc", strings.Repeat("a", 129)} {
		if ValidName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestClean(t *testing.T) {
	if v, err := Clean("  sk-1\n"); err != nil || v != "sk-1" {
		t.Errorf("%q %v", v, err)
	}
	for _, bad := range []string{"", " \n", "a\nb", strings.Repeat("k", MaxValue+1)} {
		if _, err := Clean(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The store keeps the value in the backend and only the name in the
// index, which is private to the user.
func TestStoreKeepsValuesOutOfTheIndex(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st := &Store{B: &Memory{}, Index: filepath.Join(dir, "state", IndexFile)}
	if err := st.Set(ctx, "gateway.ai-api", "sk-live-secret\n"); err != nil {
		t.Fatal(err)
	}
	if v, err := st.Get(ctx, "gateway.ai-api"); err != nil || v != "sk-live-secret" {
		t.Fatalf("%q %v", v, err)
	}
	b, err := os.ReadFile(st.Index)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "sk-live") || !strings.Contains(string(b), "gateway.ai-api") {
		t.Errorf("index: %s", b)
	}
	if fi, _ := os.Stat(st.Index); fi.Mode().Perm() != 0o600 {
		t.Errorf("index mode %v", fi.Mode().Perm())
	}
	list, err := st.List()
	if err != nil || len(list) != 1 || list[0].Name != "gateway.ai-api" || list[0].Backend != "memory" {
		t.Errorf("list %+v %v", list, err)
	}
	had, err := st.Delete(ctx, "gateway.ai-api")
	if err != nil || !had {
		t.Errorf("delete: %v %v", had, err)
	}
	if _, err := st.Get(ctx, "gateway.ai-api"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if list, _ := st.List(); len(list) != 0 {
		t.Errorf("index after delete: %+v", list)
	}
	if had, err := st.Delete(ctx, "gateway.ai-api"); had || err != nil {
		t.Errorf("second delete: %v %v", had, err)
	}
}

// A backend that fails leaves the index alone.
func TestStoreBackendFailure(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{Err: errors.New("locked")}, Index: filepath.Join(t.TempDir(), IndexFile)}
	if err := st.Set(ctx, "gateway.x", "v"); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(st.Index); !os.IsNotExist(err) {
		t.Error("the index was written for a value that wasn't stored")
	}
}

func TestUseForTest(t *testing.T) {
	m := &Memory{}
	restore := UseForTest(m)
	if Default() != Backend(m) {
		t.Error("override not used")
	}
	restore()
	if _, ok := Default().(routed); !ok {
		t.Error("not restored")
	}
}

// slow is a backend whose writes wait for gate.
type slow struct {
	Memory
	gate chan struct{}
}

func (b *slow) Set(ctx context.Context, name, value string) error {
	<-b.gate
	return b.Memory.Set(ctx, name, value)
}

// A write that times out keeps the store locked until it returns, so a
// retry can't race it. A late success stands (it is what was asked for,
// and deleting it would lose the value stored before) and is listed.
func TestTimedOutWriteStands(t *testing.T) {
	b := &slow{gate: make(chan struct{})}
	st := &Store{B: b, Index: filepath.Join(t.TempDir(), IndexFile)}
	_ = b.Memory.Set(context.Background(), "gateway.x", "old")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := st.Set(ctx, "gateway.x", "new"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if err := st.Set(ctx2, "gateway.x", "newer"); err == nil || !strings.Contains(err.Error(), "hasn't finished") {
		t.Fatalf("a retry ran beside the pending write: %v", err)
	}
	close(b.gate)
	// Wait for the late write to return and free the store.
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case writing <- struct{}{}:
			<-writing
		default:
			if time.Now().After(deadline) {
				t.Fatal("the store stayed locked")
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		break
	}
	if v, err := st.Get(context.Background(), "gateway.x"); err != nil || v != "new" {
		t.Errorf("after the late write: %q %v", v, err)
	}
	if l, _ := st.List(); len(l) != 1 || l[0].Name != "gateway.x" {
		t.Errorf("index: %v", l)
	}
}

// A Create that answers late is taken back: nothing was there before it.
func TestTimedOutCreateIsUndone(t *testing.T) {
	b := &slow{gate: make(chan struct{})}
	st := &Store{B: b, Index: filepath.Join(t.TempDir(), IndexFile)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := st.Create(ctx, "gateway.x", "new"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err %v", err)
	}
	close(b.gate)
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case writing <- struct{}{}:
			<-writing
		default:
			if time.Now().After(deadline) {
				t.Fatal("the store stayed locked")
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		break
	}
	if _, err := st.Get(context.Background(), "gateway.x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("late create kept: %v", err)
	}
	if l, _ := st.List(); len(l) != 0 {
		t.Errorf("index: %v", l)
	}
}

func TestDeleteReportsWhatWasThere(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{}, Index: filepath.Join(t.TempDir(), IndexFile)}
	_ = st.B.Set(ctx, "gateway.unlisted", "v")
	if had, err := st.Delete(ctx, "gateway.unlisted"); !had || err != nil {
		t.Errorf("a value not in the index: %v %v", had, err)
	}
}

func TestCreateNeverReplaces(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{}, Index: filepath.Join(t.TempDir(), IndexFile)}
	if err := st.Create(ctx, "gateway.work", "first"); err != nil {
		t.Fatal(err)
	}
	if err := st.Create(ctx, "gateway.work", "second"); !errors.Is(err, ErrExists) {
		t.Fatalf("second create: %v", err)
	}
	if v, _ := st.Get(ctx, "gateway.work"); v != "first" {
		t.Errorf("value replaced: %q", v)
	}
	// A backend that can't be read is a failure, never a go-ahead.
	bad := &Store{B: &Memory{Err: errors.New("bus gone")}}
	if err := bad.Create(ctx, "gateway.work", "v"); err == nil || errors.Is(err, ErrExists) {
		t.Errorf("lookup error: %v", err)
	}
}

func TestDeleteIfLeavesALaterValue(t *testing.T) {
	ctx := context.Background()
	st := &Store{B: &Memory{}, Index: filepath.Join(t.TempDir(), IndexFile)}
	_ = st.Set(ctx, "gateway.work", "mine")
	_ = st.Set(ctx, "gateway.work", "theirs") // another afk, meanwhile
	if del, err := st.DeleteIf(ctx, "gateway.work", "mine"); del || err != nil {
		t.Fatalf("deleted a later value: %v %v", del, err)
	}
	if v, _ := st.Get(ctx, "gateway.work"); v != "theirs" {
		t.Errorf("value: %q", v)
	}
	if l, _ := st.List(); len(l) != 1 {
		t.Errorf("index lost the name: %v", l)
	}
	if del, err := st.DeleteIf(ctx, "gateway.work", "theirs"); !del || err != nil {
		t.Fatalf("own value: %v %v", del, err)
	}
	if l, _ := st.List(); len(l) != 0 {
		t.Errorf("index kept the name: %v", l)
	}
}

// While a write waits on a keychain prompt, its lock is dated afresh, so
// another afk never takes it over as a killed writer's.
func TestPendingWriteKeepsItsLock(t *testing.T) {
	old := lockStale
	lockStale = 200 * time.Millisecond
	defer func() { lockStale = old }()
	b := &slow{gate: make(chan struct{})}
	dir := t.TempDir()
	st := &Store{B: b, Index: filepath.Join(dir, IndexFile)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := st.Set(ctx, "gateway.x", "slow"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err %v", err)
	}
	// Another process: its own lock attempt, well past lockStale.
	time.Sleep(3 * lockStale)
	if l, err := statefile.Acquire(st.Index+".lock", 2*lockStale, lockStale); err == nil {
		l.Release()
		t.Fatal("a pending write's lock was taken over")
	}
	close(b.gate)
	writing <- struct{}{} // the late write has returned
	<-writing
}

// slowUndo is a backend whose writes and deletes each wait for a gate.
type slowUndo struct {
	Memory
	set, del chan struct{}
}

func (b *slowUndo) Set(ctx context.Context, name, value string) error {
	<-b.set
	return b.Memory.Set(ctx, name, value)
}

func (b *slowUndo) Delete(ctx context.Context, name string) (bool, error) {
	<-b.del
	return b.Memory.Delete(ctx, name)
}

// The lock stays fresh while a late Create is taken back, so no other afk
// writes in between and has its value deleted.
func TestUndoKeepsItsLock(t *testing.T) {
	old := lockStale
	lockStale = 200 * time.Millisecond
	defer func() { lockStale = old }()
	b := &slowUndo{set: make(chan struct{}), del: make(chan struct{})}
	st := &Store{B: b, Index: filepath.Join(t.TempDir(), IndexFile)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := st.Create(ctx, "gateway.x", "late"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err %v", err)
	}
	close(b.set) // the write lands; its undo now waits on the delete
	time.Sleep(3 * lockStale)
	if l, err := statefile.Acquire(st.Index+".lock", 2*lockStale, lockStale); err == nil {
		l.Release()
		t.Fatal("the lock was taken over while the undo was pending")
	}
	close(b.del)
	writing <- struct{}{}
	<-writing
	if _, err := st.Get(context.Background(), "gateway.x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("late create kept: %v", err)
	}
}

// A change hands back its result only after the lock is gone, so a CLI
// that exits right away never leaves the lock file behind.
func TestNoLockLeftAfterAChange(t *testing.T) {
	dir := t.TempDir()
	st := &Store{B: &Memory{}, Index: filepath.Join(dir, IndexFile)}
	for i := 0; i < 200; i++ {
		if err := st.Set(context.Background(), "gateway.x", fmt.Sprint("v-", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(st.Index + ".lock"); !os.IsNotExist(err) {
			t.Fatalf("after change %d the lock is still there: %v", i, err)
		}
	}
}
