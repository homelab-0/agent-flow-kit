package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

func TestPilotVoiceBench(t *testing.T) {
	dir, model, wav := voiceFixture(t)
	private := t.TempDir()
	t.Setenv("AFK_STATE_DIR", private)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	second := dir + "/second"
	write(second, "other")
	helper := dir + "/whisper-cli"
	script := "#!/bin/sh\ncase \"$(cat \"$2\")\" in model) echo 'Call Alice at five';; *) echo 'Call Alex at five';; esac\n"
	write(helper, script)
	samples := t.TempDir()
	clip, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"private", "a", "b"} {
		write(samples+"/"+name+".wav", string(clip))
		write(samples+"/"+name+".txt", "Call Alice at five.")
	}
	run := func(code int, args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		got := pilotVoice(args, &out, &errs)
		if got != code {
			t.Fatalf("%q: %d %s %s", args, got, out.String(), errs.String())
		}
		if code != 0 && strings.Contains(out.String(), "Call ") {
			t.Fatal("unrequested transcript")
		}
		return out.String()
	}
	auto := []string{"--auto", "--wav", wav}
	bench := []string{"bench", "--model", second, "--model", model, "--samples", samples}
	run(1, auto...)
	scores := run(0, bench...)
	if !strings.Contains(scores, "25.00%") || !strings.Contains(scores, "excluded") || scores != run(0, "scores") {
		t.Fatal(scores)
	}
	if text := run(0, auto...); text != "Call Alice at five\n" {
		t.Fatal(text)
	}
	if _, err := os.Stat(dir + "/recorder"); !os.IsNotExist(err) {
		t.Fatal("recorder started")
	}
	path := filepath.Join(private, "voice", "en.json")
	saved, err := os.ReadFile(path)
	if err != nil || bytes.Contains(saved, []byte("Alice")) || bytes.Contains(saved, []byte("Alex")) || bytes.Contains(saved, []byte("private")) || bytes.Contains(saved, []byte(samples)) {
		t.Fatal("state missing or contains sample data", err)
	}
	var b voice.Board
	if json.Unmarshal(saved, &b) != nil || !b.Valid("en", time.Now()) || b.Valid("fr", time.Now()) || b.Valid("en", time.Now().Add(31*24*time.Hour)) {
		t.Fatal("invalid freshness or language check")
	}
	run(1, "--auto", "--language", "fr", "--wav", wav)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	o := voiceOptions{language: "en", samples: samples, models: []string{model}}
	if err := o.benchmark(ctx, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	run(1, "bench", "--model", model, "--model", model, "--samples", samples)
	write(samples+"/a.txt", "")
	run(1, bench...)
	if after, _ := os.ReadFile(path); !bytes.Equal(after, saved) {
		t.Fatal("partial run replaced scores")
	}
	write(samples+"/a.txt", "Call Alice at five")
	write(helper, script+"# changed")
	run(1, auto...)
	run(0, bench...)
	write(model, "changed")
	run(1, auto...)  // runner-up is excluded
	run(1, bench...) // all ineligible, retire previous winner
	run(1, auto...)
	write(path, "{}")
	run(1, auto...)

	// A helper update in the middle of the benchmark must never give
	// later samples to a replacement executable.
	next := dir + "/replacement"
	write(next, "#!/bin/sh\ntouch "+dir+"/unexpected\n")
	write(helper, "#!/bin/sh\nif [ -e "+next+" ]; then mv "+next+" "+helper+"; fi\necho hello\n")
	run(1, bench...)
	if _, err := os.Stat(dir + "/unexpected"); !os.IsNotExist(err) {
		t.Fatal("unapproved replacement received audio")
	}
}

func TestPilotVoiceAutoPinned(t *testing.T) {
	dir, model, wav := voiceFixture(t)
	// This test calls the selected transcriber directly, outside the
	// standalone command's temporary core limit.
	if err := os.WriteFile(dir+"/whisper-cli", []byte("#!/bin/sh\n[ \"$(cat \"$2\")\" = model ] && echo hello\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFK_STATE_DIR", dir)
	o := voiceOptions{language: "en", auto: true}
	writeVoiceScores(t, dir, model)
	var msg strings.Builder
	picked, err := o.recognizer(&msg)
	if err != nil {
		t.Fatal(err)
	}
	defer picked.Close()
	if !strings.Contains(msg.String(), "Skipping") {
		t.Error(msg.String())
	}
	if err := os.Rename(model, model+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := transcribeFile(t.Context(), picked, wav); err != nil {
		t.Fatal(err)
	}
}

func writeVoiceScores(t *testing.T, dir, model string) {
	t.Helper()
	o := voiceOptions{language: "en"}
	w, err := voice.NewWhisper("", model, "en")
	if err != nil {
		t.Fatal(err)
	}
	stamps, err := w.Stamps()
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	board := voice.Board{Version: 1, Language: "en", Measured: time.Now(), Speech: 3, Words: 9, Repeats: 3,
		Scores: []voice.Score{{Model: dir + "/missing", Files: stamps, Median: 1, P95: 1}, {Model: model, Files: stamps, Median: 2, P95: 2}}}
	path, _ := o.boardPath()
	data, _ := json.Marshal(board)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
