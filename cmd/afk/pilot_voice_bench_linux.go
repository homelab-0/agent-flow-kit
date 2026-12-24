package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Eight Linux paths of up to 4095 bytes can expand sixfold in JSON.
const maxVoiceBoard = 256 << 10

// Detect accidental edits to otherwise valid measurements. The state
// directory must still be trusted by the local user.
func encodeVoiceBoard(b voice.Board) ([]byte, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		voice.Board
		CRC32 uint32
	}{b, crc32.ChecksumIEEE(raw)})
}

func (o voiceOptions) boardPath() (string, error) {
	if !voice.ValidLanguage(o.language) {
		return "", errors.New("use a language code such as en, or auto")
	}
	home, _ := os.UserHomeDir()
	dir := statedir.Dir(home, os.Getenv)
	if !filepath.IsAbs(dir) {
		return "", errors.New("no AFK state folder for voice scores")
	}
	return filepath.Join(dir, "voice", o.language+".json"), nil
}

func (o voiceOptions) benchmark(ctx context.Context, out, errs io.Writer) error {
	path, err := o.boardPath()
	if err != nil {
		return err
	}
	if len(o.models) < 1 || len(o.models) > voice.MaxModels {
		return errors.New("compare one to eight models")
	}
	suite, err := voice.ReadSuite(o.samples)
	if err != nil {
		return err
	}
	board := suite.Board(o.language)
	// Pin every candidate before giving the first sample to any helper.
	// A path replacement between trials cannot redirect later recordings.
	var candidates []voice.Whisper
	for _, model := range o.models {
		if err := ctx.Err(); err != nil {
			return err
		}
		w, err := voice.NewWhisper(o.whisper, model, o.language)
		if err != nil {
			return err
		}
		defer w.Close()
		files, err := w.Stamps()
		if err != nil || !utf8.ValidString(w.Model) {
			return errors.New("cannot identify speech files")
		}
		for _, r := range board.Scores {
			if r.Files.Helper != files.Helper {
				return errors.New("whisper-cli changed during the benchmark")
			}
			if r.Files.Model == files.Model {
				return errors.New("each --model must be a different file")
			}
		}
		candidates = append(candidates, w)
		board.Scores = append(board.Scores, voice.Score{Model: w.Model, Files: files})
	}
	for i, w := range candidates {
		fmt.Fprintf(errs, "Testing %d/%d · %q · CPU only\n", i+1, len(candidates), w.Model)
		row, err := suite.Measure(ctx, w)
		if err != nil {
			return err
		}
		row.Model, row.Files = w.Model, board.Scores[i].Files
		board.Scores[i] = row
	}
	for i, w := range candidates {
		if after, err := w.Stamps(); err != nil || after != board.Scores[i].Files {
			return errors.New("speech files changed during the benchmark")
		}
	}
	board.Rank()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !board.Valid(o.language, time.Now()) {
		return errors.New("incomplete speech measurements")
	}
	data, err := encodeVoiceBoard(board)
	if err != nil || len(data) > maxVoiceBoard || statefile.WriteJSON(path, data) != nil {
		return errors.New("cannot save speech scores")
	}
	if err := printVoiceBoard(out, board); err != nil {
		return err
	}
	if !board.Eligible(board.Scores[0]) {
		return errors.New("no model qualified for --auto")
	}
	return nil
}

func printVoiceBoard(out io.Writer, b voice.Board) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Voice · %s · local CPU · %s · %d speech (%d exact), %d noise · %d trials each\n", b.Language, b.Measured.Format("2006-01-02 15:04 UTC"), b.Speech, b.Exact, b.Noise, b.Repeats)
	text.WriteString("Word error   Median      p95   Exact misses   False starts   Model\n")
	for _, r := range b.Scores {
		status := "eligible"
		if !b.Eligible(r) {
			status = "excluded"
		}
		fmt.Fprintf(&text, "%9.2f%%  %7s  %7s   %12d   %12d   %q · %s\n", 100*float64(r.Edits)/float64(b.Words), r.Median.Round(time.Millisecond), r.P95.Round(time.Millisecond), r.Misses, r.FalseStarts, r.Model, status)
	}
	text.WriteString("Auto requires ≤20% word error, no exact misses and no false starts on these clips.\nLowest word error wins, then lower p95. Changed files are skipped at launch.\n")
	if _, err := io.WriteString(out, text.String()); err != nil {
		return errors.New("could not display speech scores")
	}
	return nil
}

func (o voiceOptions) loadBoard() (voice.Board, error) {
	path, err := o.boardPath()
	if err != nil {
		return voice.Board{}, err
	}
	data, err := voice.ReadSmallFile(path, maxVoiceBoard)
	var b voice.Board
	if err != nil || json.Unmarshal(data, &b) != nil || !b.Valid(o.language, time.Now()) {
		return voice.Board{}, errors.New("no current scores for this language. Run afk pilot voice bench --help")
	}
	// Only accept the exact format we write. In particular, encoding/json
	// otherwise makes absent or null measurements look like zero errors.
	encoded, err := encodeVoiceBoard(b)
	if err != nil || !bytes.Equal(data, encoded) {
		return voice.Board{}, errors.New("invalid speech scores. Rerun afk pilot voice bench")
	}
	b.Rank()
	return b, nil
}

func (o voiceOptions) recognizer(errs io.Writer) (voice.Whisper, error) {
	if !o.auto {
		return voice.NewWhisper(o.whisper, o.model, o.language)
	}
	b, err := o.loadBoard()
	if err != nil {
		return voice.Whisper{}, err
	}
	for _, r := range b.Scores {
		if !b.Eligible(r) {
			continue
		}
		// Resolve the executable from the user's arguments or PATH only. The
		// board never supplies a command. Keep the checked descriptors for use.
		w, err := voice.NewWhisper(o.whisper, r.Model, o.language)
		if err == nil {
			files, err := w.Stamps()
			if err == nil && files == r.Files {
				fmt.Fprintf(errs, "Auto · %q · %.2f%% word error · p95 %s · %d speech clips · CPU\n", r.Model, 100*float64(r.Edits)/float64(b.Words), r.P95.Round(time.Millisecond), b.Speech)
				return w, nil
			}
			w.Close()
		}
		fmt.Fprintf(errs, "Skipping %q · model or whisper-cli unavailable or changed\n", r.Model)
	}
	return voice.Whisper{}, errors.New("no eligible unchanged speech model. Check --whisper or rerun afk pilot voice bench")
}
