package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindModel(t *testing.T) {
	data := t.TempDir()
	dir := filepath.Join(data, "afk", "voice")
	program := filepath.Join(data, "whisper-cli.exe")
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("PATH", data)
	find := func(want string) {
		t.Helper()
		w, label, err := findModel(func() error { return nil }, driveModels)
		if err != nil {
			label = err.Error()
		} else {
			w.Close()
		}
		if !strings.Contains(label, want) || err != nil && !strings.Contains(label, dir) {
			t.Errorf("%q does not say %q and where", label, want)
		}
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	find("whisper-cli.exe not found")
	put(program, "x")
	find("Put the file " + driveModels[0])
	put(filepath.Join(dir, driveModels[0]), "")
	find("no file with something in it")
	put(filepath.Join(dir, driveModels[1]), "x")
	find("Unmeasured · tiny.en-q5_1") // it starts like this for pilotSound.Lines
	put(filepath.Join(dir, driveModels[0]), "x")
	find("Unmeasured · base.en-q5_1")
}
