package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// findModel takes the first of these models that the person put in AFK's data
// folder. The benchmark is only for Linux, so none is measured. An error says what to
// put where. It asks permit between the steps.
func findModel(permit func() error, models []string) (nativeRecognizer, string, error) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(config.DataDir(home, os.Getenv), "voice")
	if !filepath.IsAbs(dir) {
		return nil, "", errors.New("AFK can't find your data folder, as Windows does not say where yours are. Sign out of Windows and in again")
	}
	var failed error
	for _, model := range models {
		if err := permit(); err != nil {
			return nil, "", err
		}
		w, err := voice.NewWhisper("", filepath.Join(dir, model), "en")
		switch {
		case err == nil:
			return w, "Unmeasured · " + strings.TrimSuffix(strings.TrimPrefix(model, "ggml-"), ".bin"), nil
		case errors.Is(err, voice.ErrNoWhisper):
			return nil, "", fmt.Errorf("%w, then open a new window and start AFK Pilot again. It also needs the speech model %s in the folder %s", err, models[0], dir)
		case failed == nil && !errors.Is(err, fs.ErrNotExist):
			failed = err
		}
	}
	if failed != nil {
		return nil, "", failed
	}
	return nil, "", fmt.Errorf("AFK has no speech model. Put the file %s from whisper.cpp into the folder %s, then start AFK Pilot again", models[0], dir)
}
