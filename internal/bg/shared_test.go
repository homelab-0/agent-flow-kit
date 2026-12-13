package bg

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

func TestSharedPlanWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	clock := func() time.Time { return now }
	limits := Limits{Concurrent: 1, PerHour: 1}
	take := func(pool string) func(bool) error {
		done, err := ReservePlan(dir, pool, limits, clock)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	done := take("a")
	if err := take("b")(true); err != nil {
		t.Fatal(err)
	}
	if err := done(false); err != nil {
		t.Fatal(err)
	}
	done = take("a")
	blocked, err := SharedBlocked(dir, limits, now)
	if err != nil || !strings.Contains(blocked["a"], "concurrent") || !strings.Contains(blocked["b"], "per_hour") {
		t.Fatalf("%v %v", blocked, err)
	}
	now = now.Add(time.Hour)
	if _, err = ReservePlan(dir, "a", limits, clock); err == nil {
		t.Fatal("lost active slot when hourly window rolled over")
	}
	if err := done(true); err != nil {
		t.Fatal(err)
	}
	done = take("a")
	if err := done(true); err != nil {
		t.Fatal(err)
	}
	if err := done(false); err != nil {
		t.Fatal(err)
	}
	if _, err = ReservePlan(dir, "a", limits, clock); err == nil {
		t.Fatal("settled start refunded twice")
	}
	now = now.Add(time.Hour)
	if err := take("a")(false); err != nil {
		t.Fatal(err)
	}
}

func TestSharedPlanCrossProcess(t *testing.T) {
	limits := Limits{Concurrent: 1}
	if dir := os.Getenv("AFK_TEST_SHARED_PARENT"); dir != "" {
		if _, err := ReservePlan(dir, "a", limits, time.Now); err == nil || !strings.Contains(err.Error(), "concurrent") {
			t.Fatalf("expected concurrency denial, got %v", err)
		}
		return
	}
	dir := t.TempDir()
	done, err := ReservePlan(dir, "a", limits, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestSharedPlanCrossProcess$")
	child.Env = append(os.Environ(), "AFK_TEST_SHARED_PARENT="+dir)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := done(true); err != nil {
		t.Fatal(err)
	}
}

func TestSharedPlanConcurrentAdmissions(t *testing.T) {
	dir := t.TempDir()
	admitted := make(chan error, 6)
	for range 6 {
		go func() { _, err := ReservePlan(dir, "p", Limits{Concurrent: 2}, time.Now); admitted <- err }()
	}
	got := 0
	for range 6 {
		err := <-admitted
		if err == nil {
			got++
		} else if !strings.Contains(err.Error(), "concurrent") {
			t.Fatal(err)
		}
	}
	if got != 2 {
		t.Fatalf("got %d admissions, want two", got)
	}
}

func TestSharedPlanUnreadable(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"not JSON", "null", "{}", `{"attempts":[{}]}`} {
		if err := os.WriteFile(filepath.Join(dir, sharedFile), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReservePlan(dir, "p", Limits{PerHour: 1}, time.Now); err == nil {
			t.Fatalf("accepted %s", bad)
		}
		if _, err := ReservePlan(dir, "", Limits{PerHour: 1}, time.Now); err != nil {
			t.Fatal("non-plan call blocked")
		}
	}
}

func TestSharedPlanRelease(t *testing.T) {
	dir := t.TempDir()
	limits := Limits{Concurrent: 1, PerHour: 1}
	if _, err := ReservePlan(dir, "a", limits, time.Now); err != nil {
		t.Fatal(err)
	}
	slots, err := ActiveSlots(dir)
	if err != nil || len(slots) != 1 {
		t.Fatal(slots, err)
	}
	id := slots[0].ID
	if ReleaseStopped(dir, id, func(int) bool { return true }) == nil {
		t.Fatal("released active slot")
	}
	if err := ReleaseStopped(dir, id, func(int) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if slots, err := ActiveSlots(dir); err != nil || len(slots) != 0 {
		t.Fatal(slots, err)
	}
	if _, err := ReservePlan(dir, "a", limits, time.Now); err == nil || !strings.Contains(err.Error(), "per_hour") {
		t.Fatal("lost hourly charge")
	}
}

func TestSharedSlotReusedPIDCanBeReleased(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReservePlan(dir, "a", Limits{Concurrent: 1}, time.Now); err != nil {
		t.Fatal(err)
	}
	slots, err := ActiveSlots(dir)
	if err != nil || len(slots) != 1 {
		t.Fatalf("%v %v", slots, err)
	}
	always := func(int) bool { return true }
	if slots[0].Ident != "" && !OwnerAlive(slots[0], always) {
		t.Fatal("live owner reported gone")
	}
	if err := ReleaseStopped(dir, slots[0].ID, always); err == nil {
		t.Fatal("released a live owner")
	}
	// The same PID now belongs to another process: a different start time.
	old := processIdent
	processIdent = func(int) string { return "ticks:other" }
	defer func() { processIdent = old }()
	if slots[0].Ident == "" {
		t.Skip("no process start time on this platform")
	}
	if OwnerAlive(slots[0], always) {
		t.Fatal("reused PID taken for the owner")
	}
	if err := ReleaseStopped(dir, slots[0].ID, always); err != nil {
		t.Fatal(err)
	}
}

func TestSharedFutureStartDoesNotHoldHourlyCap(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ahead := func() time.Time { return now.Add(24 * time.Hour) }
	done, err := ReservePlan(dir, "a", Limits{PerHour: 1}, ahead)
	if err != nil {
		t.Fatal(err)
	}
	if err := done(true); err != nil {
		t.Fatal(err)
	}
	blocked, err := SharedBlocked(dir, Limits{PerHour: 1}, now.Add(5*time.Hour))
	if err != nil || blocked["a"] != "" {
		t.Fatalf("future start still counted: %v %v", blocked, err)
	}
}

func TestSharedSettleOutlastsAStaleLock(t *testing.T) {
	dir := t.TempDir()
	done, err := ReservePlan(dir, "a", Limits{Concurrent: 1}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	// Another writer holds the lock past the single 5 s wait, then lets go.
	lock, err := statefile.Acquire(filepath.Join(dir, sharedFile)+".lock", time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(7 * time.Second); lock.Release() }()
	if err := done(false); err != nil {
		t.Fatal(err)
	}
	if slots, _ := ActiveSlots(dir); len(slots) != 0 {
		t.Fatalf("slot still held: %v", slots)
	}
}

func TestSharedUnreadableStartTimeKeepsOwner(t *testing.T) {
	old := processIdent
	processIdent = func(int) string { return "" }
	defer func() { processIdent = old }()
	r := Reservation{ID: "x", Pool: "a", PID: os.Getpid(), Ident: "ticks:1"}
	if !OwnerAlive(r, func(int) bool { return true }) {
		t.Fatal("an unreadable start time freed a live owner")
	}
}
