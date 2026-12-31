package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain is also the whisper-cli of these tests. What it says is what it was given.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) != "whisper-cli.exe" {
		os.Exit(m.Run())
	}
	model, _ := os.ReadFile(os.Args[2])
	sound, _ := io.ReadAll(os.Stdin)
	dir, _ := os.Getwd()
	if string(model) == "hangs" {
		time.Sleep(time.Minute)
	}
	fmt.Println(string(model), len(sound), filepath.Base(dir), len(os.Getenv("AFK_TEST_SECRET")), slices.Contains(os.Args, "--audio-ctx"))
}

func TestWhisperWindows(t *testing.T) {
	t.Setenv("AFK_TEST_SECRET", "secret")
	dir := filepath.Join(t.TempDir(), "program")
	program, model := filepath.Join(dir, "whisper-cli.exe"), filepath.Join(dir, "model.bin")
	self, err := os.ReadFile(os.Args[0])
	if err = errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(program, self, 0o700), os.WriteFile(model, []byte("model"), 0o600)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, path := range []string{"", ".", `;.;program`} {
		t.Setenv("PATH", path)
		if _, err := NewWhisper("", model, "en"); err != ErrNoWhisper {
			t.Fatalf("PATH %q: %v", path, err)
		}
	}
	t.Setenv("PATH", "."+string(filepath.ListSeparator)+dir)
	if _, err := NewWhisper("", model+"x", "en"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	w, err := NewWhisper("", model, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{program, model} {
		if os.WriteFile(path, nil, 0o600) == nil || os.Remove(path) == nil || os.Rename(path, path+"x") == nil {
			t.Error("could be changed:", path)
		}
	}
	t.Chdir(t.TempDir()) // or it could keep the folder from being renamed
	if os.Rename(dir, dir+"x") == nil {
		t.Error("the folder could be renamed")
	}
	clip := Audio{pcm: []byte(strings.Repeat("\x1a\r\n\x01", 1000))} // what a text file would lose
	ready, stop := w.warm()
	for kind, by := range map[bool]Transcriber{false: w, true: ready} {
		want := fmt.Sprintln("model", len(clip.padded().WAV()), "program", 0, kind)
		if text, err := by.Transcribe(t.Context(), clip); err != nil || text != want {
			t.Errorf("%q, %v, not %q", text, err, want)
		}
	}
	stop()
	w.Close()

	if err := os.WriteFile(model, []byte("hangs"), 0o600); err != nil {
		t.Fatal("still held:", err)
	}
	if w, err = NewWhisper(program, model, "en"); err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	began := time.Now()
	if _, err := w.Transcribe(ctx, clip); err != context.DeadlineExceeded || time.Since(began) > 3*time.Second {
		t.Error(err, time.Since(began))
	}
}
