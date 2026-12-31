package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const tinyModel, baseModel = "ggml-tiny.en-q5_1.bin", "ggml-base.en-q5_1.bin"

// benched is a model as a benchmark saw it. The file must still be there.
type benched struct {
	path   string
	failed bool
	stamp  string // replaces the one of the file, unless empty
}

// scores saves one benchmark of all rows, with the whisper-cli of f.
func (f speechFiles) scores(t *testing.T, age time.Duration, rows ...benched) {
	t.Helper()
	b := voice.Board{Version: 1, Language: "en", Measured: time.Now().Add(-age), Speech: 3, Words: 9, Repeats: 3}
	for _, row := range rows {
		w, err := voice.NewWhisper("", row.path, "en")
		if err != nil {
			t.Fatal(err)
		}
		files, err := w.Stamps()
		w.Close()
		if err != nil {
			t.Fatal(err)
		}
		if row.stamp != "" {
			files.Model = row.stamp
		}
		score := voice.Score{Model: row.path, Files: files, Median: 1, P95: 1}
		if row.failed {
			score.Edits = b.Words
		}
		b.Scores = append(b.Scores, score)
	}
	data, err := encodeVoiceBoard(b)
	if err != nil {
		t.Fatal(err)
	}
	o := voiceOptions{language: "en"}
	path, err := o.boardPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(t, path, string(data))
	if _, err := o.loadBoard(); (err == nil) != (age == 0) {
		t.Fatal("bad fixture:", err)
	}
}

// elsewhere writes a model outside the folder that Pilot looks in. Every body of four
// letters has the same size.
func (f speechFiles) elsewhere(t *testing.T, folder, name, body string) string {
	t.Helper()
	path := filepath.Join(f.bin, folder, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(t, path, body)
	return path
}

func (f speechFiles) move(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, filepath.Join(f.models, filepath.Base(path))); err != nil {
		t.Fatal(err)
	}
}

func (f speechFiles) upgrade(t *testing.T) {
	t.Helper()
	f.write(t, f.bin+"/whisper-cli", "#!/bin/sh\ntouch "+f.bin+"/transcribed\n")
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// A failure follows a file to Pilot's folder as well as its name and size can tell. It
// only ever leaves a model out. Without a model, the error fits the last benchmark.
func TestPilotNativeSpeechFollowsAFailure(t *testing.T) {
	const tiny, base = "Unmeasured · tiny.en-q5_1", "Unmeasured · base.en-q5_1"
	for _, tc := range []struct {
		name  string
		set   func(t *testing.T, f speechFiles)
		label string
		want  error
	}{
		// The same model again, under another stamp.
		{"failed, then moved here", func(t *testing.T, f speechFiles) {
			path := f.elsewhere(t, "", tinyModel, "tiny")
			f.scores(t, 0, benched{path: path, failed: true})
			f.move(t, path)
		}, "", errBadSpeechModel},
		{"failed, then copied here", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
			f.model(t, "tiny")
		}, "", errBadSpeechModel},
		{"failed, then copied next to another", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
			f.model(t, "tiny")
			f.model(t, "base")
		}, base, nil},
		{"both failed, then copied here", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true}, benched{path: f.elsewhere(t, "", baseModel, "base"), failed: true})
			f.model(t, "tiny")
			f.model(t, "base")
		}, "", errBadSpeechModel},

		// It can't be told from the one that failed, so it needs a benchmark of its own.
		{"failed, then replaced by one of the same size", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.model(t, "tiny"), failed: true})
			f.write(t, filepath.Join(f.models, tinyModel), "good")
		}, "", errBadSpeechModel},
		{"one of two alike failed", func(t *testing.T, f speechFiles) {
			good, bad := f.elsewhere(t, "a", tinyModel, "good"), f.elsewhere(t, "b", tinyModel, "tiny")
			f.scores(t, 0, benched{path: good}, benched{path: bad, failed: true})
			f.move(t, good)
			// On a coarse file clock, the move alone may not change the stamp.
			if err := os.Chtimes(filepath.Join(f.models, tinyModel), time.Time{}, time.Unix(1e9, 0)); err != nil {
				t.Fatal(err)
			}
		}, "", errLostSpeechModel},

		// A different model, or scores that say nothing about this one.
		{"failed, then replaced by one of another size", func(t *testing.T, f speechFiles) {
			path := filepath.Join(f.models, tinyModel)
			f.write(t, path, "broken")
			f.scores(t, 0, benched{path: path, failed: true})
			f.model(t, "tiny")
		}, tiny, nil},
		{"another name failed", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", baseModel, "base"), failed: true})
			f.model(t, "tiny")
		}, tiny, nil},
		{"failed with another whisper-cli", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
			f.model(t, "tiny")
			f.upgrade(t)
		}, tiny, nil},
		{"failed long ago", func(t *testing.T, f speechFiles) {
			f.scores(t, 31*24*time.Hour, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
			f.model(t, "tiny")
		}, tiny, nil},
		{"failed with a malformed stamp", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{f.elsewhere(t, "", tinyModel, "tiny"), true, "1:4:2"})
			f.model(t, "tiny")
		}, tiny, nil},
		{"broken scores", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
			f.write(t, filepath.Join(f.state, "voice", "en.json"), "{}")
			f.model(t, "tiny")
		}, tiny, nil},

		// Only the measured file itself counts as measured or as proof of a pass.
		{"passed, then moved here", func(t *testing.T, f speechFiles) {
			path := f.elsewhere(t, "", tinyModel, "tiny")
			f.scores(t, 0, benched{path: path})
			f.move(t, path)
		}, tiny, nil},
		{"this file passed under a lost link, one alike failed", func(t *testing.T, f speechFiles) {
			link := filepath.Join(f.bin, tinyModel)
			if err := os.Symlink(f.model(t, "tiny"), link); err != nil {
				t.Fatal(err)
			}
			f.scores(t, 0, benched{path: link}, benched{path: f.elsewhere(t, "b", tinyModel, "fail"), failed: true})
			remove(t, link)
		}, tiny, nil},
		{"measured, with a private suffix", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", "ggml-small-client-names.bin", "tiny")})
		}, "Measured · your own model", nil},

		// There is nothing to use.
		{"passed elsewhere, then whisper-cli changed", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", baseModel, "base")})
			f.upgrade(t)
		}, "", errLostSpeechModel},
		{"passed elsewhere, now without whisper-cli", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", baseModel, "base")})
			t.Setenv("PATH", t.TempDir())
		}, "", errLostSpeechModel},
		{"passed, but is gone", func(t *testing.T, f speechFiles) {
			path := f.elsewhere(t, "", baseModel, "base")
			f.scores(t, 0, benched{path: path})
			remove(t, path)
		}, "", errLostSpeechModel},
		{"passed, but is gone, and tiny failed", func(t *testing.T, f speechFiles) {
			path := f.elsewhere(t, "", baseModel, "base")
			f.scores(t, 0, benched{path: path}, benched{path: f.model(t, "tiny"), failed: true})
			remove(t, path)
		}, "", errLostSpeechModel},
		{"failed elsewhere, nothing here", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", tinyModel, "tiny"), failed: true})
		}, "", errBadSpeechModel},
		{"failed elsewhere, another here, now without whisper-cli", func(t *testing.T, f speechFiles) {
			f.scores(t, 0, benched{path: f.elsewhere(t, "", baseModel, "base"), failed: true})
			f.model(t, "tiny")
			t.Setenv("PATH", t.TempDir())
		}, "", errBadSpeechModel},
		{"passed elsewhere long ago", func(t *testing.T, f speechFiles) {
			f.scores(t, 31*24*time.Hour, benched{path: f.elsewhere(t, "", baseModel, "base")})
		}, "", errNoSpeechModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpeechFiles(t) // it also checks that no file is left open and that nothing ran
			tc.set(t, f)
			w, label, err := findRecognizer(func() error { return nil })
			if err != tc.want || label != tc.label || (w == nil) != (err != nil) {
				t.Errorf("%q, %v, want %q, %v", label, err, tc.label, tc.want)
			}
			if w != nil {
				// Nothing else shows the language before whisper-cli runs.
				if got := reflect.ValueOf(w).FieldByName("language").String(); got != "en" {
					t.Errorf("opened for %q, not for English", got)
				}
				w.Close()
			}
		})
	}
}

// The size is only taken from a complete stamp, as voice writes it.
func TestPilotNativeSpeechStampSize(t *testing.T) {
	f := newSpeechFiles(t)
	w, err := voice.NewWhisper("", f.model(t, "tiny"), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	files, err := w.Stamps()
	if got := stampSize(files.Model); err != nil || got != "4" {
		t.Errorf("%q %v for four bytes", got, err)
	}
	if got := stampSize("18446744073709551615:9223372036854775807:-1:-2"); got != "9223372036854775807" {
		t.Errorf("%q for extreme values", got)
	}
	for _, bad := range []string{"", "4", ":4::", "1:4:2", "1:4:2:3:4", "1::2:3", "1:0:2:3", "1:04:2:3", "1:+4:2:3", "1:-4:2:3",
		"1: 4:2:3", "1:4.0:2:3", "1:0x4:2:3", "x:4:2:3", "-1:4:2:3", "1:4:x:3", "1:4:2:", " 1:4:2:3", "1:4:2:3\n", "1:4:2:3\n1:4:2:3"} {
		if got := stampSize(bad); got != "" {
			t.Errorf("%q for %q", got, bad)
		}
		// Two sizes that can't be read are not the same size.
		b := voice.Board{Words: 9, Scores: []voice.Score{{Model: "/" + tinyModel, Files: voice.Stamps{Helper: "same", Model: bad}, Edits: 9}}}
		if seemsToFail(b, tinyModel, voice.Stamps{Helper: "same", Model: "other"}) {
			t.Errorf("%q counts as alike", bad)
		}
	}
}

// Only a published name is shown. Anything added to one can be private.
func TestPilotNativeSpeechModelNames(t *testing.T) {
	for _, name := range []string{"tiny", "tiny.en", "tiny.en-q5_1", "base-q8_0", "small.en-tdrz", "medium.en-q5_0", "large-v1", "large-v2-q5_0", "large-v3", "large-v3-turbo-q8_0"} {
		if got := modelName("/private/ggml-" + name + ".bin"); got != " · "+name {
			t.Errorf("%q for %s", got, name)
		}
	}
	for _, name := range []string{"model.bin", "ggml-small-client-names.bin", "ggml-tiny.en-q5_1-simone.bin", "ggml-tiny.en-simone.bin", "ggml-tiny.simone.bin",
		"ggml-tiny2.bin", "ggml-large-v3-acme.bin", "ggml-large-v3-turbo-q5_0.acme.bin", "ggml-large-acme.bin", "my-ggml-tiny.bin", "ggml-tiny.bin.bak", "ggml-tiny.bin\n", "GGML-TINY.bin", "ggml-.bin"} {
		if got := modelName("/private/" + name); got != " · your own model" {
			t.Errorf("%q for %q", got, name)
		}
	}
	for _, name := range unmeasuredModels {
		if modelName(name) == " · your own model" {
			t.Error("Pilot doesn't know its own", name)
		}
	}
}

// Each error says what is wrong and names the command that helps, and blames nothing that
// can be fine.
func TestPilotNativeSpeechErrorsHelp(t *testing.T) {
	all := []error{errNoSpeechModel, errBadSpeechModel, errLostSpeechModel}
	for _, err := range all {
		if text := err.Error(); !strings.Contains(text, "afk pilot voice bench") || !strings.HasSuffix(text, "press Start") {
			t.Error(text)
		}
		if slices.ContainsFunc(all, func(other error) bool { return other != err && errors.Is(other, err) }) {
			t.Error("not distinct:", err)
		}
	}
	// Without whisper-cli every model is unusable, whatever its benchmark says.
	for _, err := range all {
		if text := err.Error(); !strings.Contains(text, "whisper-cli") || !strings.Contains(text, "on your PATH") {
			t.Errorf("no word about whisper-cli in %q", text)
		}
	}
	for text, err := range map[string]error{
		"Install":    errNoSpeechModel, // it can be there
		"failed":     errLostSpeechModel,
		"not pass":   errLostSpeechModel,
		"no speech ": errLostSpeechModel,
		"missing":    errBadSpeechModel,
		"not found":  errBadSpeechModel,
		"no longer":  errBadSpeechModel,
	} {
		if strings.Contains(err.Error(), text) {
			t.Errorf("%q in %q", text, err)
		}
	}
}
