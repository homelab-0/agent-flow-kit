package voice

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// Speaker holds the trusted local reader shown at opt-in until readback
// is switched off. No text goes on the command line.
type Speaker struct {
	Path   string
	binary *os.File
}

func FindSpeaker() (*Speaker, error) {
	path, f, err := pinCommand("espeak-ng")
	if err != nil {
		return nil, errors.New("readback needs espeak-ng on PATH")
	}
	return &Speaker{Path: path, binary: f}, nil
}

func (s *Speaker) Close() { s.binary.Close() }

// Read uses plain stdin mode. Drop inline phoneme delimiters and never
// enable SSML, embedded commands or file input.
func (s *Speaker) Read(ctx context.Context, text string) error {
	if len(text) > 4096 {
		return errors.New("answer too long for readback")
	}
	limited, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.Command("/proc/self/fd/3", "--stdin")
	cmd.Args[0] = s.Path
	cmd.ExtraFiles = []*os.File{s.binary}
	cmd.Dir = "/"
	cmd.Env = append(environment("XDG_RUNTIME_DIR", "PIPEWIRE_RUNTIME_DIR"), "LANG=C.UTF-8")
	cmd.Stdin = strings.NewReader(strings.NewReplacer("[", " ", "]", " ").Replace(text))
	if _, err := procgroup.Run(limited, cmd, nil, 0); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("readback failed or timed out")
	}
	return nil
}
