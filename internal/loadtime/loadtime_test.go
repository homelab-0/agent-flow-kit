package loadtime

import (
	"os"
	"testing"
	"time"
)

func TestAddOfForget(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Of(Read(dir), "ollama", "qwen3:8b"); ok {
		t.Fatal("an estimate with nothing timed")
	}
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for i, s := range []float64{30, 9, 8, 7, 10, 6} {
		if err := Add(dir, Record{Engine: "ollama", Model: "qwen3:8b", Seconds: s, Source: "load", At: base.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := Add(dir, Record{Engine: "llamacpp", Model: "a", Seconds: 2, Source: "bench", At: base}); err != nil {
		t.Fatal(err)
	}
	rs := Read(dir)
	if len(rs) != keep+1 {
		t.Fatalf("kept %d timings: %+v", len(rs), rs)
	}
	// The median of the latest three (7, 10, 6), whatever case the name.
	e, ok := Of(rs, "ollama", "Qwen3:8B")
	if !ok || e.Seconds != 7 || e.N != 3 || !e.At.Equal(base.Add(5*time.Minute)) {
		t.Errorf("estimate = %+v %v", e, ok)
	}
	all := All(rs)
	if len(all) != 2 || all[Key{"llamacpp", "a"}].Seconds != 2 || all[Key{"ollama", "qwen3:8b"}].Seconds != 7 {
		t.Errorf("all = %+v", all)
	}
	if err := Forget(dir, "ollama", "qwen3:8b"); err != nil {
		t.Fatal(err)
	}
	if rs := Read(dir); len(rs) != 1 || rs[0].Engine != "llamacpp" {
		t.Errorf("after forget: %+v", rs)
	}
	if err := Add(dir, Record{Engine: "", Model: "x", Seconds: 1}); err == nil {
		t.Error("kept a record with no engine")
	}
}

func TestUnreadableFileStartsAgain(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Read(dir) != nil {
		t.Error("read a broken file")
	}
	if err := Add(dir, Record{Engine: "ollama", Model: "m", Seconds: 3, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if rs := Read(dir); len(rs) != 1 {
		t.Errorf("got %+v", rs)
	}
}

func TestText(t *testing.T) {
	for s, want := range map[float64]string{0.4: "under a second", 8.4: "about 8 s", 89: "about 89 s", 271: "about 5 min"} {
		if got := Text(s); got != want {
			t.Errorf("Text(%v) = %q, want %q", s, got, want)
		}
	}
}
