package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	MaxModels = 8
	maxClips  = 32
	trials    = 3
)

// A Suite holds a bounded snapshot. Every model hears identical samples.
// Neither these samples nor the references are part of the saved board.
type Suite struct {
	clips                       []clip
	speech, noise, words, exact int
}

type clip struct {
	audio    Audio
	want     []string
	critical bool
}

// ReadSuite takes pairs of name.wav and name.txt from a trusted folder.
func ReadSuite(dir string) (Suite, error) {
	var s Suite
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return s, errors.New("cannot open the samples folder")
	}
	folder := os.NewFile(uintptr(fd), dir)
	defer folder.Close()
	files, err := folder.ReadDir(1025)
	if err != nil && err != io.EOF || len(files) > 1024 {
		return s, errors.New("use a samples folder with at most 1024 entries")
	}
	slices.SortFunc(files, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".wav") {
			continue
		}
		if len(s.clips) == maxClips {
			return s, errors.New("use at most 32 WAV clips")
		}
		path := fmt.Sprintf("/proc/self/fd/%d/%s", fd, f.Name())
		a, err := ReadWAVFile(path)
		if err != nil {
			return s, fmt.Errorf("%q: %w", f.Name(), err)
		}
		ref, err := ReadSmallFile(strings.TrimSuffix(path, ".wav")+".txt", maxTranscript)
		if err != nil || !utf8.Valid(ref) {
			return s, fmt.Errorf("%q needs a matching UTF-8 .txt reference (up to 8 KiB)", f.Name())
		}
		// Editors can prefix UTF-8 text with a BOM. It must not turn a
		// control label into ordinary words that count toward accuracy.
		text := strings.TrimSpace(strings.TrimPrefix(string(ref), "\uFEFF"))
		if strings.ContainsRune(text, '\uFEFF') {
			return s, fmt.Errorf("%q has a misplaced byte order mark", f.Name())
		}
		c := clip{audio: a}
		if text == "[noise]" {
			s.noise++
		} else {
			if a.silent() {
				return s, fmt.Errorf("%q is silent", f.Name())
			}
			text, c.critical = strings.CutPrefix(text, "[exact]")
			// Reserve square brackets for labels. A zero-width prefix or
			// an embedded control must never demote one to ordinary words.
			if strings.ContainsAny(text, "[]") {
				return s, fmt.Errorf("%q has an invalid control label. Use [noise] alone or [exact] followed by speech", f.Name())
			}
			if c.critical {
				s.exact++
			}
			c.want = words(text)
			if len(c.want) == 0 || len(c.want) > 256 {
				return s, fmt.Errorf("%q needs 1 to 256 reference words", f.Name())
			}
			s.speech++
			s.words += len(c.want)
		}
		s.clips = append(s.clips, c)
	}
	if s.speech < 3 {
		return s, errors.New("use at least three speech clips with .wav and matching .txt files")
	}
	return s, nil
}

func ValidLanguage(lang string) bool { return language.MatchString(lang) }

// ReadSmallFile applies the same device and FIFO protections to references
// and cached results as to audio.
func ReadSmallFile(path string, limit int64) ([]byte, error) {
	f, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("file too large")
	}
	return b, err
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		// Preserve meaningful distinctions such as £5 vs $5, -5 vs 5,
		// 50% vs 50, and C++ vs C while tolerating sentence punctuation.
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) &&
			!unicode.IsSymbol(r) && !strings.ContainsRune("-%#@&/", r)
	})
}

// Word edits (insertions, deletions and substitutions) with one row of
// working memory. Rows are bounded by the reference length.
func edits(want, got []string) int {
	row := make([]int, len(want)+1)
	for j := range row {
		row[j] = j
	}
	for i, w := range got {
		prev := row[0]
		row[0] = i + 1
		for j, v := range want {
			sub := prev
			if w != v {
				sub++
			}
			prev, row[j+1] = row[j+1], min(sub, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(want)]
}

// Stamps bind a measurement to the actual pinned helper and model, even
// when one of the paths traverses a symlink. These are freshness checks,
// not protection against a malicious user with write access to state.
type Stamps struct{ Helper, Model string }

func (w Whisper) Stamps() (Stamps, error) {
	var id [2]string
	for i, f := range []*os.File{w.binary, w.model} {
		var st unix.Stat_t
		if unix.Fstat(int(f.Fd()), &st) != nil {
			return Stamps{}, errors.New("cannot identify speech files")
		}
		id[i] = fileStamp(st)
	}
	return Stamps{id[0], id[1]}, nil
}

// A Btrfs subvolume can acquire a different device number after remount.
// Only persist file metadata that survives a change of mount order.
func fileStamp(st unix.Stat_t) string {
	return fmt.Sprintf("%d:%d:%d:%d", st.Ino, st.Size, st.Mtim.Nano(), st.Ctim.Nano())
}

type Score struct {
	Model                      string
	Files                      Stamps
	Edits, Misses, FalseStarts int
	Median, P95                time.Duration
}

type Board struct {
	Version                              int
	Language                             string
	Measured                             time.Time
	Speech, Noise, Words, Repeats, Exact int
	Scores                               []Score
}

func (s Suite) Board(lang string) Board {
	return Board{Version: 1, Language: lang, Measured: time.Now().UTC(), Speech: s.speech, Noise: s.noise, Exact: s.exact, Words: s.words * trials, Repeats: trials}
}

func (s Suite) Measure(ctx context.Context, t Transcriber) (Score, error) {
	if s.speech == 0 {
		return Score{}, errors.New("empty speech benchmark")
	}
	var r Score
	var times []time.Duration
	for range trials {
		for _, c := range s.clips {
			start := time.Now()
			text, err := Transcribe(ctx, t, c.audio)
			elapsed := time.Since(start)
			if err != nil && !errors.Is(err, ErrNoSpeech) {
				return Score{}, err
			}
			if len(c.want) == 0 {
				if err == nil {
					r.FalseStarts++
				}
				continue
			}
			times = append(times, elapsed)
			n := edits(c.want, words(text))
			r.Edits += n
			if c.critical && n > 0 {
				r.Misses++
			}
		}
	}
	slices.Sort(times)
	r.Median = times[len(times)/2]
	if len(times)%2 == 0 {
		r.Median = (times[len(times)/2-1] + r.Median) / 2
	}
	r.P95 = times[(len(times)*95-1)/100]
	return r, nil
}

func (b Board) Eligible(r Score) bool {
	return r.Misses == 0 && r.FalseStarts == 0 && r.Edits*5 <= b.Words
}

// Every row has the same reference word count and number of trials.
func (b Board) Rank() {
	slices.SortStableFunc(b.Scores, func(a, c Score) int {
		if b.Eligible(a) != b.Eligible(c) {
			if b.Eligible(a) {
				return -1
			}
			return 1
		}
		if a.Edits != c.Edits {
			return a.Edits - c.Edits
		}
		if a.P95 != c.P95 {
			if a.P95 < c.P95 {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Model, c.Model)
	})
}

func (b Board) Valid(lang string, now time.Time) bool {
	if b.Version != 1 || !ValidLanguage(lang) || b.Language != lang || b.Measured.After(now) || now.Sub(b.Measured) > 30*24*time.Hour {
		return false
	}
	if b.Repeats != trials || b.Speech < 3 || b.Speech > maxClips || b.Noise < 0 || b.Noise > maxClips-b.Speech ||
		b.Exact < 0 || b.Exact > b.Speech || b.Words%trials != 0 || b.Words < b.Speech*trials || b.Words > b.Speech*trials*256 || len(b.Scores) == 0 || len(b.Scores) > MaxModels {
		return false
	}
	for _, r := range b.Scores {
		if !filepath.IsAbs(r.Model) || r.Files.Helper == "" || r.Files.Model == "" || r.Files.Helper != b.Scores[0].Files.Helper ||
			r.Edits < 0 || r.Edits > maxTranscript*maxClips*trials || r.Misses < 0 || r.Misses > b.Exact*trials || r.Misses > r.Edits ||
			r.FalseStarts < 0 || r.FalseStarts > b.Noise*trials || r.Median <= 0 || r.P95 < r.Median || r.P95 > 5*time.Minute {
			return false
		}
	}
	return true
}
