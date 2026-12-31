package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Turn is one more message to a run that stays open (PrintRequest.Turns).
type Turn struct {
	Text     string
	Pictures [][]byte
}

// CanStayOpen reports whether a CLI takes messages with pictures one after
// another in one process. Any other is started again for each.
func CanStayOpen(harnessName string) bool {
	man, ok := harness.ManifestFor(harnessName)
	return ok && man.Pictures.Input == "claude-messages"
}

// pictureType is a picture's media type, "" for data that is none the
// models take.
func pictureType(b []byte) string {
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return t
	}
	return ""
}

func checkPictures(pics [][]byte) error {
	for i, b := range pics {
		if pictureType(b) == "" {
			return &UsageError{fmt.Sprintf("picture %d is not a PNG, JPEG, GIF or WebP", i+1)}
		}
	}
	return nil
}

// given is how one run gets its pictures: flags, and either messages
// written to its stdin or files that clean removes.
type given struct {
	flags []string
	feed  feeder
	clean func()
	// refused is why a later turn wasn't sent, which ended the run.
	refused *atomic.Pointer[string]
}

// feeder writes a run's stdin until ctx ends, and sets again before each
// turn after the first.
type feeder func(ctx context.Context, in io.WriteCloser, again *atomic.Bool)

// feederKey is where a run's context holds its feeder.
type feederKey struct{}

func givePictures(h string, req PrintRequest) (given, error) {
	g := given{clean: func() {}, refused: new(atomic.Pointer[string])}
	if len(req.Pictures) == 0 && req.Turns == nil {
		return g, nil
	}
	if req.Turns != nil && !CanStayOpen(h) {
		return g, fmt.Errorf("%s can't stay open for more turns", h)
	}
	man, _ := harness.ManifestFor(h)
	switch man.Pictures.Input {
	case "claude-messages":
		g.flags = man.Pictures.Flags
		g.feed = func(ctx context.Context, in io.WriteCloser, again *atomic.Bool) {
			defer in.Close()
			for t, more := (Turn{req.Prompt, req.Pictures}), true; more; {
				if _, err := in.Write(claudeMessage(t)); err != nil || req.Turns == nil {
					return
				}
				select {
				case t, more = <-req.Turns:
					if err := checkPictures(t.Pictures); err != nil {
						why := err.Error()
						g.refused.Store(&why)
						return
					}
					if more {
						again.Store(true)
					}
				case <-ctx.Done():
					return
				}
			}
		}
	case "files":
		// A private folder (0700), gone when the run has ended.
		dir, err := os.MkdirTemp("", "afk-pictures-")
		if err != nil {
			return g, err
		}
		g.clean = func() { _ = os.RemoveAll(dir) }
		for i, b := range req.Pictures {
			p := filepath.Join(dir, fmt.Sprintf("%d.%s", i+1, strings.TrimPrefix(pictureType(b), "image/")))
			if err := os.WriteFile(p, b, 0o600); err != nil {
				g.clean()
				return g, err
			}
			for _, f := range man.Pictures.Flags {
				g.flags = append(g.flags, strings.ReplaceAll(f, "{file}", p))
			}
		}
	default:
		return g, fmt.Errorf("AFK doesn't know how to give %s pictures", h)
	}
	return g, nil
}

// claudeMessage is a turn as one line of Claude Code's stream-json input.
func claudeMessage(t Turn) []byte {
	content := []any{}
	for _, b := range t.Pictures {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": pictureType(b), "data": b, // []byte is written as base64
		}})
	}
	content = append(content, map[string]any{"type": "text", "text": t.Text})
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	return append(b, '\n')
}

// nextTurn drops the turn before, but for the plan usage it reported.
func (w *capped) nextTurn() {
	var usage []byte
	for line := range bytes.Lines(w.Output()) {
		if bytes.Contains(line, []byte(`"rate_limit_event"`)) {
			usage = bytes.Clone(line)
		}
	}
	*w = capped{max: w.max, keepLines: w.keepLines, sent: w.sent}
	w.Buffer.Write(usage)
}
