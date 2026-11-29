package usagehist

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func rd(pool, window string, used float64, resets, at string) Reading {
	return Reading{Pool: pool, Window: window, UsedPct: used, ResetsAt: resets, ObservedAt: at}
}

func TestAddKeepsNewReadingsOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", File)
	a := rd("anthropic-max", "weekly", 40, "2026-11-08T09:00:00Z", "2026-11-07T10:00:00Z")
	if err := Add(p, []Reading{a, {Pool: "x", Window: "5h"}}); err != nil {
		t.Fatal(err)
	}
	// The same observation again, then a new one.
	b := rd("anthropic-max", "weekly", 55, "2026-11-08T09:00:00Z", "2026-11-07T20:00:00Z")
	if err := Add(p, []Reading{a}); err != nil {
		t.Fatal(err)
	}
	if err := Add(p, []Reading{a, b}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(got) != 2 || got[0].UsedPct != 40 || got[1].UsedPct != 55 || got[0].Schema != Schema {
		t.Fatalf("%+v %v", got, err)
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("history mode %v %v", info.Mode(), err)
	}
}

func TestLoadKeepsTheRangeAndBothFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, File)
	old := rd("openai-plus", "5h", 10, "2026-10-31T05:00:00Z", "2026-10-31T04:30:00Z")
	if err := Add(p, []Reading{old}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	if err := Add(p, []Reading{rd("openai-plus", "5h", 70, "2026-11-02T05:00:00Z", "2026-11-02T04:30:00Z")}); err != nil {
		t.Fatal(err)
	}
	all, _ := Load(p, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	nov, _ := Load(p, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if len(all) != 2 || len(nov) != 1 || nov[0].UsedPct != 70 {
		t.Errorf("all %+v, november %+v", all, nov)
	}
	if none, err := Load(filepath.Join(dir, "missing"), time.Time{}, time.Now()); none != nil || err != nil {
		t.Errorf("missing history: %v %v", none, err)
	}
}

func TestAddFindsTheLastReadingInALongHistory(t *testing.T) {
	p := filepath.Join(t.TempDir(), File)
	var rs []Reading
	for i := 0; i < 4000; i++ {
		rs = append(rs, rd("p"+strings.Repeat("x", i%7), "5h", float64(i), "2026-11-02T05:00:00Z", time.Date(2026, 11, 1, 0, 0, i, 0, time.UTC).Format(time.RFC3339)))
	}
	if err := Add(p, rs); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	if info.Size() <= tail {
		t.Fatalf("history only %d bytes", info.Size())
	}
	last := rs[len(rs)-1]
	if err := Add(p, []Reading{last}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(p); after.Size() != info.Size() {
		t.Error("the newest reading was added a second time")
	}
}

// A line cut short by a crash doesn't swallow the next reading, and the
// history rolls over to .1 when it grows past MaxSize.
func TestAddAfterACutLineAndRollOver(t *testing.T) {
	p := filepath.Join(t.TempDir(), File)
	if err := os.WriteFile(p, []byte(`{"schema":"afk-usage-reading/1","pool":"x"`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := rd("anthropic-max", "5h", 30, "2026-11-02T05:00:00Z", "2026-11-02T04:00:00Z")
	if err := Add(p, []Reading{a}); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(p, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(got) != 1 || got[0].UsedPct != 30 {
		t.Fatalf("after a cut line: %+v", got)
	}
	if err := os.WriteFile(p, append(bytes.Repeat([]byte("x"), MaxSize), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Add(p, []Reading{a}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(p + ".1"); err != nil || info.Size() <= MaxSize {
		t.Fatalf("not rolled over: %v", err)
	}
	if got, _ := Load(p, time.Time{}, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)); len(got) != 1 {
		t.Errorf("after rolling over: %+v", got)
	}
}
