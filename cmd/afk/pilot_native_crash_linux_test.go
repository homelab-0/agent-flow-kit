package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// crashState has the settings of one process that decide on its crash dumps.
type crashState struct {
	limit    unix.Rlimit
	filter   string
	dumpable int
}

func readCrashState(t *testing.T) (s crashState) {
	t.Helper()
	filter, err := os.ReadFile("/proc/self/coredump_filter")
	if err != nil {
		t.Fatal(err)
	}
	s.filter = strings.TrimSpace(string(filter))
	if s.dumpable, err = unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &s.limit); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s crashState) set(t *testing.T) {
	t.Helper()
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &s.limit); err != nil {
		t.Error(err)
	}
	// The filter is only writable while the process is dumpable.
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 1, 0, 0, 0); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile("/proc/self/coredump_filter", []byte("0x"+s.filter), 0); err != nil {
		t.Error(err)
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, uintptr(s.dumpable), 0, 0, 0); err != nil {
		t.Error(err)
	}
}

// keepCrashState puts the settings of the test process back when t ends. Pilot never does.
func keepCrashState(t *testing.T) {
	t.Helper()
	before := readCrashState(t)
	t.Cleanup(func() {
		before.set(t)
		if now := readCrashState(t); now != before {
			t.Errorf("the test process has %+v, not %+v", now, before)
		}
	})
}

// exposed is as unsafe as the hard limit allows, whatever the computer's defaults are.
func (s crashState) exposed() crashState {
	return crashState{unix.Rlimit{Cur: min(1, s.limit.Max), Max: s.limit.Max}, "00000033", 1}
}

func (s crashState) String() string {
	return fmt.Sprintf("limit %d filter %s dumpable %d", s.limit.Cur, s.filter, s.dumpable)
}

const crashRole = "AFK_PRIVATE_CRASH_ROLE"

// crashChild runs one role of TestPilotNativeCrashChild in a process of its own.
func crashChild(t *testing.T, role, path string, files ...*os.File) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestPilotNativeCrashChild$", "-test.v")
	cmd.ExtraFiles = files
	cmd.Env = []string{crashRole + "=" + role, "PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + t.TempDir(), "GORACE=atexit_sleep_ms=0"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestPilotNativeCrashChild") {
		t.Fatalf("%s: %v\n%s", role, err, out)
	}
	return string(out)
}

func TestPilotNativeCrashChild(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	role := os.Getenv(crashRole)
	switch role {
	case "":
		t.Skip("only for the other tests")
	case "report", "relay":
		fmt.Println(role, readCrashState(t))
		if role == "relay" {
			fmt.Print(crashChild(t, "report", self))
		}
		return
	}
	readCrashState(t).exposed().set(t)
	exposed := readCrashState(t)
	if exposed.filter != "00000033" || exposed.dumpable != 1 {
		t.Fatalf("can't start with %v", exposed)
	}
	switch role {
	case "protect":
		crashProtects(t, self, exposed)
	case "refuse":
		// The filter now belongs to root, and making it writable again would weaken this.
		if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		err := nativeCrashOff()
		now := readCrashState(t)
		if now.dumpable != 0 || now.limit.Cur != 0 || (err == nil) != (now.filter == "00000000") {
			t.Fatalf("%v with %v", err, now)
		}
		if os.Geteuid() != 0 && !errors.Is(err, os.ErrPermission) {
			t.Fatalf("got %v", err)
		}
	default:
		t.Fatal("no role", role)
	}
}

func crashProtects(t *testing.T, self string, exposed crashState) {
	// Without protection, a helper has all of its memory in a dump.
	if out := crashChild(t, "report", self); !strings.Contains(out, "report "+exposed.String()) {
		t.Fatalf("a helper starts with something other than %v:\n%s", exposed, out)
	}
	safe := crashState{unix.Rlimit{Max: exposed.limit.Max}, "00000000", 0}
	for range 2 { // the second time, the filter is no longer writable
		if err := nativeCrashOff(); err != nil {
			t.Fatal(err)
		}
		if now := readCrashState(t); now != safe {
			t.Fatalf("%v, not %v", now, safe)
		}
	}
	other := make(chan int)
	go func() {
		runtime.LockOSThread() // and never unlock it, so that this thread is no other's
		dumpable, _ := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		other <- dumpable
	}()
	if <-other != 0 {
		t.Error("another thread is dumpable")
	}

	// Pilot lists its files, and opens and runs them by descriptor.
	if files, err := os.ReadDir("/proc/self/fd"); err != nil || len(files) < 3 {
		t.Errorf("%d files, %v", len(files), err)
	}
	fd, err := unix.Open(self, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	pinned := os.NewFile(uintptr(fd), "pinned")
	defer pinned.Close()
	path := fmt.Sprintf("/proc/self/fd/%d", fd)
	if err := unix.Access(path, unix.X_OK); err != nil {
		t.Error(err)
	}
	if f, err := os.Open(path); err != nil {
		t.Error(err)
	} else {
		f.Close()
	}
	// A helper and what it starts have no memory in a dump, even if one is made of them.
	out := crashChild(t, "relay", "/proc/self/fd/3", pinned)
	for _, who := range []string{"relay", "report"} {
		if !strings.Contains(out, who+" limit 0 filter 00000000 ") {
			t.Errorf("%s is not protected:\n%s", who, out)
		}
	}
	t.Log(out)
}

// These change only processes of their own.
func TestPilotNativeCrashOff(t *testing.T) {
	before := readCrashState(t)
	for _, role := range []string{"protect", "refuse"} {
		t.Run(role, func(t *testing.T) { t.Log(crashChild(t, role, os.Args[0])) })
	}
	if now := readCrashState(t); now != before {
		t.Errorf("changed the test process from %v to %v", before, now)
	}
}

func TestPilotNativeCrashKeep(t *testing.T) {
	before := readCrashState(t)
	t.Run("changes", func(t *testing.T) {
		keepCrashState(t)
		if err := nativeCrashOff(); err != nil {
			t.Fatal(err)
		}
		if now := readCrashState(t); now.limit.Cur != 0 || now.filter != "00000000" || now.dumpable != 0 {
			t.Fatal("not protected:", now)
		}
	})
	if now := readCrashState(t); now != before {
		t.Errorf("%v, not %v", now, before)
	}
}

func TestPilotNativeCrashSteps(t *testing.T) {
	broken := errors.New("/home/someone/secret")
	type answer struct {
		safe bool
		err  error
	}
	for name, test := range map[string]struct {
		reads []answer // of the second step
		set   error
		calls string
		fails bool
	}{
		"changed":          {reads: []answer{{}, {safe: true}}, calls: "read set read last"},
		"safe already":     {reads: []answer{{safe: true}}, calls: "read last"},
		"unreadable":       {reads: []answer{{err: broken}}, calls: "read", fails: true},
		"refused":          {reads: []answer{{}}, set: broken, calls: "read set", fails: true},
		"without effect":   {reads: []answer{{}, {}}, calls: "read set read", fails: true},
		"unreadable after": {reads: []answer{{}, {safe: true, err: broken}}, calls: "read set read", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			first := false
			err := nativeCrashSteps(
				nativeCrashStep{func() (bool, error) { return first, nil }, func() error { first = true; return nil }},
				nativeCrashStep{func() (bool, error) {
					calls = append(calls, "read")
					now := test.reads[0]
					test.reads = test.reads[1:]
					return now.safe, now.err
				}, func() error { calls = append(calls, "set"); return test.set }},
				nativeCrashStep{safe: func() (bool, error) { calls = append(calls, "last"); return true, nil }})
			if got := strings.Join(calls, " "); got != test.calls || (err != nil) != test.fails || !first {
				t.Fatalf("%q, %v", got, err)
			}
			if err != nil && (strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "did not open")) {
				t.Fatalf("says %q", err)
			}
			if test.set != nil && !errors.Is(err, test.set) {
				t.Fatalf("lost the reason: %v", err)
			}
		})
	}
}

// Files stand in for a kernel without the setting, or with another format.
func TestPilotNativeCrashFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "filter")
	if err := nativeCrashSteps(nativeCrashFilter(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("without the file: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("made the file: %v", err)
	}
	for text, ok := range map[string]bool{"": false, "none\n": false, "00000000\n": true, "00000033\n": false, "00000100\n": false} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		// Only the kernel turns a written 0 into eight digits. Here it changes the first one.
		if err := nativeCrashSteps(nativeCrashFilter(path)); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
}
