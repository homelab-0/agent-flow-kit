package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type fake func(context.Context, Audio) (string, error)

func (f fake) Transcribe(ctx context.Context, a Audio) (string, error) { return f(ctx, a) }

func tone(d time.Duration) Audio {
	pcm := make([]byte, int(d*bytesPerSec/time.Second))
	for i := range pcm {
		pcm[i] = byte(i%7 + 1)
	}
	return Audio{pcm: pcm}
}

func TestTranscribeChecksText(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		blank     bool
	}{
		{raw: "\n Open the\n door.\r\n", want: "Open the door."},
		{raw: "a\x1b]52;c;eA==\x07b\x1b[2J", want: "a]52;c;eA==b[2J"},
		{raw: "pay \u202eevil\u2066\U000e0041\u200b", want: "pay evil"},
		{raw: "می\u200cخواهم", want: "می\u200cخواهم"},
		{raw: " [BLANK_AUDIO]\n", blank: true},
		{raw: "(upbeat music)", blank: true},
		{raw: "(gunshot) [silence] *cough* ♪", blank: true},
		{raw: "(cough), (sigh)", blank: true},
		{raw: "— [music]，*cough*…", blank: true},
		{raw: "(music), Stop.", want: "(music), Stop."},
		{raw: "**cough** Stop **sigh**", want: "**cough** Stop **sigh**"},
		{raw: "**cough**, **sigh**", blank: true},
		{raw: "(music) Stop.", want: "(music) Stop."},
		{raw: " ... \u200d", blank: true},
		{raw: "\u3164\uffa0", blank: true},
		{raw: "a\u034f\U000e0100b", want: "ab"},
		{raw: "", blank: true},
		{raw: "bad \xff"},
		{raw: strings.Repeat("a", maxTranscript+1)},
	} {
		got, err := Transcribe(t.Context(), fake(func(context.Context, Audio) (string, error) { return tc.raw, nil }), tone(time.Second))
		if got != tc.want || (err == nil) != (tc.want != "") || errors.Is(err, ErrNoSpeech) != tc.blank {
			t.Errorf("%.40q: got %q, %v", tc.raw, got, err)
		}
	}
}

func TestSoundLabelMessage(t *testing.T) {
	if _, err := clean("(cough),"); !errors.Is(err, ErrNoSpeech) || !strings.Contains(err.Error(), "sound annotations") {
		t.Fatal(err)
	}
	if _, err := clean("[BLANK_AUDIO]"); err != ErrNoSpeech {
		t.Fatal(err)
	}
}

func TestTranscribeSkipsSilenceAndLateResults(t *testing.T) {
	never := fake(func(context.Context, Audio) (string, error) { t.Error("called"); return "Thank you.", nil })
	for _, a := range []Audio{{}, {pcm: make([]byte, 32000)}} {
		if _, err := Transcribe(t.Context(), never, a); !errors.Is(err, ErrNoSpeech) {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	late := fake(func(context.Context, Audio) (string, error) { cancel(); return "late", nil })
	for range 2 { // cancelled during the call, then before it
		if got, err := Transcribe(ctx, late, tone(time.Second)); got != "" || !errors.Is(err, context.Canceled) {
			t.Error(got, err)
		}
	}
}

func TestReadWAV(t *testing.T) {
	good := tone(time.Second).WAV()
	edit := func(f func([]byte) []byte) []byte { return f(bytes.Clone(good)) }
	// An odd-sized metadata chunk between the format and the samples.
	extra := edit(func(b []byte) []byte {
		return append(append(b[:36:36], "LIST\x03\x00\x00\x00abc\x00"...), b[36:]...)
	})
	for name, data := range map[string][]byte{"plain": good, "metadata": extra, "limit": tone(MaxDuration).WAV()} {
		a, err := ReadWAV(bytes.NewReader(data))
		if err != nil || a.Duration() < time.Second || !bytes.HasSuffix(data, a.pcm) || bytes.Contains(a.WAV(), []byte("LIST")) {
			t.Error(name, a.Duration(), err)
		}
	}
	for name, data := range map[string][]byte{
		"empty":     nil,
		"other":     []byte("OggS and more than twelve bytes"),
		"truncated": good[:len(good)-1],
		"no data":   good[:36],
		"stereo":    edit(func(b []byte) []byte { b[22] = 2; return b }),
		"rate":      edit(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[24:], 48000); return b }),
		"float":     edit(func(b []byte) []byte { b[20] = 3; return b }),
		"huge size": edit(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[40:], 1<<32-1); return b }),
		"short fmt": edit(func(b []byte) []byte { b[16] = 4; return b }),
		"no fmt":    edit(func(b []byte) []byte { copy(b[12:], "junk"); return b }),
		"over":      tone(MaxDuration + time.Second/10).WAV(),
		"oversized": make([]byte, maxWAV+100),
	} {
		if a, err := ReadWAV(bytes.NewReader(data)); err == nil || len(a.pcm) > 0 {
			t.Error("accepted", name)
		}
	}
}

// The package must stay unable to open a connection of its own.
func TestNoNetworkImports(t *testing.T) {
	// Inspect voice and its only shared AFK dependencies. The process, suspend
	// and turn helpers must stay independent of configuration and routing.
	const afk = "github.com/homelab-0/agent-flow-kit/"
	checkOffline(t, ".", afk+"internal/procgroup", afk+"internal/pilot/suspend", afk+"internal/pilot/turn")
	checkOffline(t, "../../procgroup")
	checkOffline(t, "../suspend")
	checkOffline(t, "../turn")
}

func checkOffline(t *testing.T, dir string, allowed ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			path := strings.Trim(i.Path.Value, `"`)
			if path == "net" || strings.HasPrefix(path, "net/") || strings.Contains(path, "agent-flow-kit") && !slices.Contains(allowed, path) {
				t.Error(file, "imports", path)
			}
		}
	}
}
