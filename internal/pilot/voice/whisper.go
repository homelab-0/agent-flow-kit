//go:build linux || windows

package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"time"
)

const transcribeLimit = 2 * time.Minute

var (
	errLimit    = errors.New("recording limit reached")
	errLanguage = errors.New("use a language code such as en, or auto")
	errSlow     = errors.New("transcription took over two minutes. Try a smaller model")
	// errIncomplete only comes from Windows.
	errIncomplete = errors.New("whisper-cli.exe can't start, as a file that it needs is missing or of another kind. Leave it in the folder that it came in, and install Microsoft's Visual C++ Redistributable")
	language      = regexp.MustCompile(`^([a-z]{2,3}|auto)$`)
)

// Whisper runs whisper.cpp's whisper-cli once per transcript, on the CPU.
type Whisper struct {
	Path, Model, language string
	binary, model         *os.File
}

func (w Whisper) Close() {
	w.binary.Close()
	w.model.Close()
}

// fromStdin is what whisper-cli needs to read a WAV file from standard input. It does
// so only after the model has loaded, and then prints text only through --output-txt.
func (w Whisper) fromStdin(model string, options []string) []string {
	return append([]string{"--model", model, "--file", "-", "--language", w.language,
		"--no-gpu", "--no-timestamps", "--no-prints", "--output-txt"}, options...)
}

// transcript runs cmd, which is whisper-cli for one clip, and returns its text.
func transcript(ctx context.Context, cmd *exec.Cmd) (string, error) {
	limited, cancel := context.WithTimeout(ctx, transcribeLimit)
	defer cancel()
	out, logs := &capture{max: 64 << 10}, &tail{}
	cmd.Stdout, cmd.Stderr = out, logs
	err := runGroup(limited, cmd)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case limited.Err() != nil:
		return "", errSlow
	case out.over:
		return "", errors.New("whisper-cli printed too much text")
	case err == errIncomplete:
		return "", err
	case err != nil:
		return "", fmt.Errorf("whisper-cli failed (%s). Check that the model works with your whisper.cpp version", outcome(err))
	case len(bytes.TrimSpace(out.buf.Bytes())) == 0 && bytes.Contains(logs.buf, []byte("error:")):
		// Some versions exit 0 after failing to read the audio.
		return "", errors.New("whisper-cli could not read the recording")
	}
	return out.buf.String(), nil
}

// padded is at least 1.1 seconds long. Older whisper.cpp versions ignore clips under
// a second, and a short "yes" has to count.
func (a Audio) padded() Audio {
	if short := bytesPerSec*11/10 - len(a.pcm); short > 0 {
		a.pcm = append(bytes.Clone(a.pcm), make([]byte, short)...)
	}
	return a
}

// outcome omits program output and paths, which could carry private text.
func outcome(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.Error()
	}
	if err == nil {
		return "exit status 0"
	}
	return "could not run it"
}

// capture keeps up to max bytes and reports the first, all and the excess ones.
type capture struct {
	buf               bytes.Buffer
	max               int
	first, more, full func()
	over              bool
}

func (c *capture) Write(p []byte) (int, error) {
	if len(p) > 0 && c.buf.Len() == 0 && c.first != nil {
		c.first()
	}
	if len(p) > 0 && c.more != nil {
		c.more()
	}
	if room := c.max - c.buf.Len(); len(p) > room {
		c.buf.Write(p[:room])
		c.over = true
		if c.full != nil {
			c.full()
		}
		return room, errLimit
	}
	return c.buf.Write(p)
}

// tail drains a stream, keeping the end of it.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	t.buf = t.buf[max(0, len(t.buf)-4096):]
	return len(p), nil
}
