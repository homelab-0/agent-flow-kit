package voice

import (
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// stillOpen names those of paths that this process holds a descriptor for.
func stillOpen(t *testing.T, paths ...string) (held []string) {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		// The folder's own descriptor is gone by now, so skip errors.
		if to, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && slices.Contains(paths, to) {
			held = append(held, to)
		}
	}
	slices.Sort(held)
	return held
}

// FindRecorder holds two programs open. Both must be let go, also when only
// the first was found and there is no Recorder to close.
func TestRecorderReleasesPrograms(t *testing.T) {
	// The garbage collector closes forgotten files, which would hide a leak.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	for _, tc := range []struct{ name, dump, record, err string }{
		{name: "recorded", dump: "cat DIR/graph", record: loud + "exec sleep 60\n"},
		{name: "no microphone", dump: "echo '[]'", record: loud, err: "no default microphone"},
		{name: "lookup failed", dump: "exit 1", record: loud, err: "could not list microphones"},
		{name: "recorder failed", dump: "cat DIR/graph", record: loud + "exit 1\n", err: "stopped early"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubGraph(t, dir, "headset")
			dump := script(t, dir, "pw-dump", strings.ReplaceAll(tc.dump, "DIR", dir))
			record := script(t, dir, "pw-record", tc.record)
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			r, err := FindRecorder()
			if err != nil {
				t.Fatal(err)
			}
			r.limit = 10 * time.Second
			finish := make(chan struct{})
			a, err := r.Record(t.Context(), finish, func() {
				if tc.err == "" {
					close(finish)
				}
			})
			if tc.err == "" && (err != nil || len(a.pcm) == 0) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Error("want", tc.err, "got", err, len(a.pcm))
			}
			// Both stay pinned until Close, which shows that stillOpen sees them.
			if held := stillOpen(t, dump, record); !slices.Equal(held, []string{dump, record}) {
				t.Error("before Close only", held)
			}
			r.Close()
			if held := stillOpen(t, dump, record); len(held) > 0 {
				t.Error("still open after Close", held)
			}
		})
	}

	t.Run("no pw-dump", func(t *testing.T) {
		dir := t.TempDir()
		record := script(t, dir, "pw-record", "exit 1")
		// AFK refuses programs from a relative PATH entry. One there makes
		// pw-dump unavailable and leaves the refusing ones behind it on PATH.
		t.Chdir(t.TempDir())
		script(t, ".", "pw-dump", "exit 1")
		t.Setenv("PATH", dir+":.:"+os.Getenv("PATH"))
		if _, err := FindRecorder(); err == nil || !strings.Contains(err.Error(), "pw-dump not found") {
			t.Fatal(err)
		}
		if held := stillOpen(t, record); len(held) > 0 {
			t.Error("still open without a recorder", held)
		}
	})
}

// The path shown for consent belongs to the program that is held open, not to
// whatever PATH leads to by then.
func TestListerPathIsPinned(t *testing.T) {
	dir, later := t.TempDir(), t.TempDir()
	stubGraph(t, dir, "headset")
	stubGraph(t, later, "laptop")
	r := stubRecorder(t, script(t, dir, "pw-record", "exit 1"), time.Second)
	t.Setenv("PATH", later+":"+os.Getenv("PATH"))
	if got := r.ListerPath(); got != dir+"/pw-dump" {
		t.Error(got)
	}
	if in, err := r.lister.defaultInput(t.Context()); err != nil || in.ID != "headset" {
		t.Error(in, err)
	}
}
