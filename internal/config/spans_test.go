package config

import (
	"testing"
	"time"
)

// A span under a minute would be shown as nothing in the Config tab, so
// it can't be set, and one already in a file counts as the next minute.
func TestUnusedWithinIsWholeMinutes(t *testing.T) {
	// Setting it takes whole minutes only.
	for span, ok := range map[string]bool{"20s": false, "90s": false, "0m": false, "8d": false, "soon": false, "1m": true, "90m": true, "6h": true, "1d12h": true, "7d": true} {
		if err := WholeMinutes(span); (err == nil) != ok {
			t.Errorf("setting %s: %v", span, err)
		}
	}
	// A file that already holds a shorter span still loads, and the span
	// is read as the next whole minute, which is what is shown.
	for span, want := range map[string]string{"20s": "1m", "90s": "2m", "1m": "1m", "90m": "90m", "6h": "6h", "1d12h": "1d12h", "7d": "7d"} {
		f, err := Parse("config.toml", []byte("version = 1\n[alerts]\nunused_within = \""+span+"\"\n"))
		if err != nil {
			t.Errorf("a file with %s doesn't load: %v", span, err)
			continue
		}
		got := f.Config.Alerts.settings().UnusedWithin
		if got%time.Minute != 0 || FormatSpan(got) != want {
			t.Errorf("%s is read as %v and shown as %q, want %q", span, got, FormatSpan(got), want)
		}
	}
	for _, span := range []string{"0m", "8d", "soon", "-1h"} {
		if _, err := Parse("config.toml", []byte("version = 1\n[alerts]\nunused_within = \""+span+"\"\n")); err == nil {
			t.Errorf("a file with %s loads", span)
		}
	}
}

// The rule holds where a value is saved, by `afk config set` and by the
// Config tab alike, and a value it refuses leaves the file as it was.
func TestSavingUnusedWithinTakesWholeMinutesOnly(t *testing.T) {
	home := t.TempDir()
	paths := PathsFor(home, nil)
	if _, err := SetKey(paths, "alerts.unused_within", "90m", false); err != nil {
		t.Fatal(err)
	}
	for _, span := range []string{"20s", "90s", "1m30s", "0m", "8d"} {
		if _, err := SetKey(paths, "alerts.unused_within", span, false); err == nil {
			t.Errorf("%s was saved", span)
		}
		if _, err := SetKeys(paths, [][2]string{{"alerts.unused", "40"}, {"alerts.unused_within", span}}, false); err == nil {
			t.Errorf("%s was saved along with another key", span)
		}
	}
	s, err := Resolve(Env{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if s.Alerts.UnusedWithin != 90*time.Minute || s.Alerts.Unused != 25 {
		t.Errorf("after the refused saves: within %v, unused %d", s.Alerts.UnusedWithin, s.Alerts.Unused)
	}
}
