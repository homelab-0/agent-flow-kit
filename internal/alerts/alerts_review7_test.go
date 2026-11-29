package alerts

import (
	"path/filepath"
	"testing"
	"time"
)

// Two windows of one length that reset 16 minutes apart (13:00 and
// 13:16), each told at 80%. The 13:00 window reaches 96% and its reset is
// reported a minute off (13:01), within a quarter of an hour of both
// records. Only the closest record is that window's: the other stays, and
// the 13:16 window's own 95% is told when it comes.
func TestARecordBesideTheClosestStaysWhenAnAlertIsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	a, b := t0.Add(60*time.Minute), t0.Add(76*time.Minute)
	if got := lookAt(t, path, ChannelCheck, t0, wR(85, t0, a)); got != "p/5h/used:80" {
		t.Fatalf("12:00, the window that resets 13:00: %q", got)
	}
	now := t0.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(85, now, b)); got != "p/5h/used:80" {
		t.Fatalf("12:01, the window that resets 13:16: %q", got)
	}
	now = t0.Add(2 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(96, now, a.Add(time.Minute))); got != "p/5h/used:95" {
		t.Fatalf("12:02, the 13:00 window at 96%% (reset said 13:01): %q", got)
	}
	now = t0.Add(3 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(96, now, b)); got != "p/5h/used:95" {
		t.Errorf("12:03: the window that resets 13:16 is at 96%% and was only told at 80%%: got %q, want it told", got)
	}
	now = t0.Add(4 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(97, now, a)); got != "" {
		t.Errorf("12:04: the 13:00 window was told at 95%% and is told again: %q", got)
	}
}

// The same two windows the other way round: 13:00 and 13:17, each told at
// 80%. The 13:00 window is told at 95% with its reset said two minutes
// off. The 13:17 window, still at 85%, is not told at 80% a second time.
func TestARecordBesideTheClosestIsNotToldAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	a, b := t0.Add(60*time.Minute), t0.Add(77*time.Minute)
	if got := lookAt(t, path, ChannelCheck, t0, wR(85, t0, b)); got != "p/5h/used:80" {
		t.Fatalf("12:00, the window that resets 13:17: %q", got)
	}
	now := t0.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(85, now, a)); got != "p/5h/used:80" {
		t.Fatalf("12:01, the window that resets 13:00: %q", got)
	}
	now = t0.Add(2 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(96, now, a.Add(2*time.Minute))); got != "p/5h/used:95" {
		t.Fatalf("12:02, the 13:00 window at 96%% (reset said 13:02): %q", got)
	}
	now = t0.Add(3 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(85, now, b.Add(time.Minute))); got != "" {
		t.Errorf("12:03: the window that resets 13:17 was told at 80%% at 12:00 and is told again: %q", got)
	}
}

// A figure with no reset that was read before the one on record (an older
// reading that comes up again when the newer source stops answering) is
// no news about the window the record is of. It isn't written down, so
// it isn't given either: one that is given and not written would be told
// on every look.
func TestAnOlderReadingIsNotToldOnEveryLook(t *testing.T) {
	for _, ch := range []string{ChannelCheck, ChannelDesktop} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
		if got := lookAt(t, path, ch, at(15, 0), wR(85, at(15, 0), time.Time{})); got != "p/5h/used:80" {
			t.Fatalf("%s 15:00: %q", ch, got)
		}
		older := wR(96, at(14, 30), time.Time{}) // read at 14:30
		told := 0
		for m := 1; m <= 6; m++ {
			if got := lookAt(t, path, ch, at(15, m), older); got != "" {
				told++
			}
		}
		if told != 0 {
			t.Errorf("%s: a figure read before the one on record was told %d times in 6 minutes", ch, told)
		}
		// A newer reading at the same share is this window's, and is told.
		if got := lookAt(t, path, ch, at(15, 7), wR(96, at(15, 7), time.Time{})); got != "p/5h/used:95" {
			t.Errorf("%s 15:07, read now: %q", ch, got)
		}
		if got := lookAt(t, path, ch, at(15, 8), wR(96, at(15, 7), time.Time{})); got != "" {
			t.Errorf("%s 15:08: told again: %q", ch, got)
		}
	}
}

// A figure with no reset and no reading time can't be called older than
// anything: it is told once and written down like any other.
func TestAFigureWithNoReadingTimeIsWrittenDown(t *testing.T) {
	st := &state{Schema: Schema, Fired: map[string]map[string]fired{}}
	now := t0
	resets := now.Add(time.Hour).UTC().Format(time.RFC3339)
	record(st, ChannelCheck, []Alert{{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 80, Resets: resets}}, now)
	bare := Alert{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 95}
	res := Result{Active: []Alert{bare}}
	if got := pending(st, ChannelCheck, res, now); len(got) != 1 {
		t.Fatalf("the 95%% figure is not given: %v", got)
	}
	record(st, ChannelCheck, []Alert{bare}, now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Threshold != 95 || f.Resets != resets {
		t.Errorf("the record is %+v, want 95%% and the reset it knew", f)
	}
	if got := pending(st, ChannelCheck, res, now.Add(time.Minute)); len(got) != 0 {
		t.Errorf("told again a minute later: %v", got)
	}
}

// A record with a reset exactly a quarter of an hour from the alert's is
// closer to it than a record with no reset at all: the known reset
// decides.
func TestAKnownResetIsCloserThanNone(t *testing.T) {
	r := func(m int) string { return t0.Add(time.Duration(m) * time.Minute).UTC().Format(time.RFC3339) }
	a := Alert{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 95, Resets: r(60)}
	f := fired{At: r(-5), Threshold: 95, Also: []fired{{At: r(0), Resets: r(75), Threshold: 80}}}
	if g, ok := f.gap(a); !ok || g <= sameWindow {
		t.Fatalf("setup: the record with no reset covers %v at %v", ok, g)
	}
	if f.shown(a) {
		t.Error("the record with no reset said the 95% was shown, and the one with a reset a quarter of an hour off holds 80%")
	}
}

// A record whose reset has just passed still follows the reset said now
// when it is the closest, with another window on record or not. The CLI
// said 13:00, then 12:58, then 13:01: one window, told once.
func TestARecordFollowsTheResetSaidNowBeforeItGivesWay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
	// The other window (resets 13:30) is told at 95% first.
	if got := lookAt(t, path, ChannelCheck, at(12, 0), wR(96, at(12, 0), at(13, 30))); got != "p/5h/used:95" {
		t.Fatalf("12:00: %q", got)
	}
	if got := lookAt(t, path, ChannelCheck, at(12, 1), wR(96, at(12, 1), at(13, 0))); got != "p/5h/used:95" {
		t.Fatalf("12:01: %q", got)
	}
	if got := lookAt(t, path, ChannelCheck, at(12, 50), wR(97, at(12, 50), at(12, 58))); got != "" {
		t.Fatalf("12:50: %q", got)
	}
	if got := lookAt(t, path, ChannelCheck, at(12, 59), wR(98, at(12, 59), at(13, 1))); got != "" {
		t.Errorf("12:59: the window that resets 13:00 was told at 95%% at 12:01 and is told again: %q", got)
	}
	// The other window's record is still there for its own alert.
	if got := lookAt(t, path, ChannelCheck, at(13, 5), wR(99, at(13, 5), at(13, 30))); got != "" {
		t.Errorf("13:05: the window that resets 13:30 is told again: %q", got)
	}
}

// What record leaves in alerts.json: the alert's own reset on the record
// it joins, and no record of a window that has ended.
func TestWhatAnAlertWritesOverTheRecordsThere(t *testing.T) {
	r := func(m int) string { return t0.Add(time.Duration(m) * time.Minute).UTC().Format(time.RFC3339) }
	now := t0
	st := &state{Schema: Schema, Fired: map[string]map[string]fired{ChannelCheck: {"p/5h/used": {
		At: r(-30), Resets: r(60), Threshold: 80,
		Also: []fired{{At: r(-200), Resets: r(-1), Threshold: 95}, {At: r(-20), Resets: r(200), Threshold: 80}},
	}}}}
	record(st, ChannelCheck, []Alert{{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 95, Resets: r(61)}}, now)
	f := st.Fired[ChannelCheck]["p/5h/used"]
	if f.Resets != r(61) || f.Threshold != 95 {
		t.Errorf("the record is %+v, want the reset the alert gave (a minute later) at 95%%", f)
	}
	if len(f.Also) != 1 || f.Also[0].Resets != r(200) {
		t.Errorf("the other records are %+v, want only the window that still runs", f.Also)
	}
	// An alert for a window none of the records is near: the record that
	// was first stays as another window, and one that has ended goes.
	st = &state{Schema: Schema, Fired: map[string]map[string]fired{ChannelCheck: {"p/5h/used": {At: r(-400), Resets: r(-2), Threshold: 95}}}}
	record(st, ChannelCheck, []Alert{{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 80, Resets: r(250)}}, now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Resets != r(250) || f.Threshold != 80 || len(f.Also) != 0 {
		t.Errorf("after an alert for a new window: %+v", f)
	}
}
