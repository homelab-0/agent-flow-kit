package runrec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestWriteRecord(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AFK_STATE_DIR", "")
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	id, err := Reserve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, id+".json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the id is claimed on disk at once: %v", err)
	}
	if !regexp.MustCompile(`^r-[0-9a-f]{4}$`).MatchString(id) {
		t.Errorf("id %q", id)
	}
	var r engine.Route
	_ = json.Unmarshal([]byte(`{"harness":"claude","model":"m","effective_score":78.1}`), &r)
	files, before := 3, 78
	solved := Solved
	path, err := Write(dir, Record{ID: id, Where: "here", Route: r, Exit: 0, DurationS: 1421, PoolBefore: &before, FilesChanged: &files, Outcome: &solved})
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, id+".json") {
		t.Errorf("path %s", path)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	b, _ := os.ReadFile(path)
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["schema"] != "afk-run/1" || got["outcome"] != "solved" || got["pool_after"] != nil || got["commits"] != nil ||
		got["route"].(map[string]any)["effective_score"] != 78.1 || got["duration_s"] != 1421.0 {
		t.Errorf("record %s", b)
	}
	for _, k := range []string{"id", "started_at", "ended_at", "where", "route", "exit", "duration_s", "pool_before", "pool_after", "files_changed", "commits", "outcome"} {
		if _, ok := got[k]; !ok {
			t.Errorf("record lacks %s", k)
		}
	}
	seen := map[string]bool{id: true}
	for i := 0; i < 50; i++ {
		n, err := Reserve(dir)
		if err != nil || seen[n] {
			t.Fatalf("reserve %d: %q %v", i, n, err)
		}
		seen[n] = true
	}
}

func TestLoadSkipsPlaceholdersOldAndForeignRecords(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if _, err := Reserve(dir); err != nil { // an empty placeholder
		t.Fatal(err)
	}
	if _, err := Write(dir, Record{ID: "r-new1", EndedAt: Stamp(now)}); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, Record{ID: "r-old1", EndedAt: Stamp(now.Add(-400 * 24 * time.Hour))}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "r-other.json"), []byte(`{"schema":"afk-run/9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Load(dir, now.Add(-180*24*time.Hour))
	if len(got) != 1 || got[0].ID != "r-new1" {
		t.Fatalf("loaded %+v", got)
	}
	if Load(filepath.Join(dir, "missing"), now) != nil {
		t.Error("a missing dir should be no records")
	}
	// The ones left out are counted: the other schema's and one that
	// isn't JSON. A placeholder and a record from before aren't.
	if err := os.WriteFile(filepath.Join(dir, "r-torn.json"), []byte(`{"schema":"afk-run/1",`), 0o600); err != nil {
		t.Fatal(err)
	}
	all, skipped, err := LoadAllCounted(dir, now.Add(-180*24*time.Hour))
	if len(all) != 1 || all[0].ID != "r-new1" || skipped != 2 || err != nil {
		t.Errorf("loaded %+v, skipped %d, %v", all, skipped, err)
	}
	if all, skipped, err := LoadAllCounted(filepath.Join(dir, "missing"), now); all != nil || skipped != 0 || err != nil {
		t.Errorf("a missing dir: %+v, %d, %v", all, skipped, err)
	}
	// A folder that is there and can't be listed is not "no records".
	if all, _, err := LoadAllCounted(filepath.Join(dir, "r-new1.json"), now); all != nil || err == nil {
		t.Errorf("a dir that can't be listed: %+v, %v", all, err)
	}
	if Load(filepath.Join(dir, "r-new1.json"), now) != nil {
		t.Error("Load of a dir that can't be listed should be no records")
	}
}

func TestLoadOrdersBySessionEndNotFileTime(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for _, r := range []Record{
		{ID: "r-aa01", EndedAt: Stamp(now.Add(-time.Hour))},
		{ID: "r-aa02", EndedAt: Stamp(now.Add(-48 * time.Hour))},
	} {
		if _, err := Write(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	// The older session was rated later, so its file is newer.
	_ = os.Chtimes(filepath.Join(dir, "r-aa02.json"), now, now)
	_ = os.Chtimes(filepath.Join(dir, "r-aa01.json"), now.Add(-time.Hour), now.Add(-time.Hour))
	got := Load(dir, now.Add(-180*24*time.Hour))
	if len(got) != 2 || got[0].ID != "r-aa01" {
		t.Fatalf("order %+v", got)
	}
}

func TestHashPrompt(t *testing.T) {
	a, b := HashPrompt("fix the flaky retry test"), HashPrompt("  fix the flaky retry test\n")
	if a == "" || a != b || !strings.HasPrefix(a, "sha256:") || len(a) != len("sha256:")+32 {
		t.Errorf("hashes %q %q", a, b)
	}
	if HashPrompt("fix the flaky retry tests") == a || HashPrompt(" \n") != "" || HashPrompt("continue") != "" {
		t.Error("another task, or none, got the same hash")
	}
}

func TestAStalePlaceholderIsCleared(t *testing.T) {
	dir := t.TempDir()
	old, _ := Reserve(dir)
	fresh, _ := Reserve(dir)
	then := time.Now().Add(-StalePlaceholder - time.Hour)
	os.Chtimes(filepath.Join(dir, old+".json"), then, then)
	Load(dir, time.Time{})
	if _, err := os.Stat(filepath.Join(dir, old+".json")); !os.IsNotExist(err) {
		t.Error("a stale placeholder was kept")
	}
	if _, err := os.Stat(filepath.Join(dir, fresh+".json")); err != nil {
		t.Error("a live run's id was cleared")
	}
}

func TestTitleOf(t *testing.T) {
	long := strings.Repeat("word ", 30)
	for in, want := range map[string]string{
		"":                                "",
		"\n\n  \n":                        "",
		"fix the  flaky\ttest":            "fix the flaky test",
		"\n\n  first line\nsecond line\n": "first line",
		long:                              strings.TrimRight(string([]rune(strings.TrimSpace(long))[:TitleMax-1]), " ") + "…",
		strings.Repeat("é", TitleMax):     strings.Repeat("é", TitleMax),
		strings.Repeat("é", TitleMax+1):   strings.Repeat("é", TitleMax-1) + "…",
	} {
		if got := TitleOf(in); got != want {
			t.Errorf("TitleOf(%q) = %q, want %q", in, got, want)
		}
		if n := utf8.RuneCountInString(TitleOf(in)); n > TitleMax {
			t.Errorf("TitleOf(%q) is %d characters", in, n)
		}
	}
}

func TestConcurrentRatingAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	const id = "r-7788"
	if _, err := Write(dir, Record{ID: id}); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	go func() { _, err := Rate(dir, id, Solved); errs <- err }()
	go func() { _, err := AttachCheckpoint(dir, id, "digest"); errs <- err }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	r, err := Get(dir, id)
	if err != nil || r.Checkpoint != "digest" || r.Outcome == nil || *r.Outcome != Solved {
		t.Fatal(r, err)
	}
}

func TestRateAfterFailedSave(t *testing.T) {
	for _, mode := range []string{"original", "replaced", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			d := t.TempDir()
			id, info, err := ReserveTracked(d)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(d, id+".json")
			switch mode {
			case "replaced":
				if err := os.Rename(path, path+".bak"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Rate(d, id, Solved); err == nil {
				t.Fatal("allowed remote recovery")
			}
			_, err = RateReserved(d, Record{ID: id, Title: "retry"}, info, Solved)
			if mode != "original" {
				if err == nil {
					t.Fatal("overwrote unknown file")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r, err := Get(d, id)
			if err != nil || r.Title != "retry" || r.Outcome == nil || *r.Outcome != Solved {
				t.Fatal(r, err)
			}
		})
	}
}
