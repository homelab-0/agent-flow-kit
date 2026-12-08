package localsources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// LMStudio is the id of the source that lists LM Studio's picks.
const LMStudio = "lmstudio"

// KindPicks is models an engine's vendor picked, by the name that
// engine downloads them under.
const KindPicks = "picks"

// LMStudioPicksURL is where LM Studio's own app reads its list of staff
// picks. LM Studio doesn't document it, so it can change or go away.
const LMStudioPicksURL = "https://lmstudio.ai/api/v1/models?action=staff-picks"

// LMSModel is one model on LM Studio's list. Every figure is LM
// Studio's own: AFK measured none of it.
type LMSModel struct {
	// Key is owner/name, what lms get takes.
	Key         string `json:"key"`
	Description string `json:"description,omitempty"`
	Downloads   int64  `json:"downloads,omitempty"`
	Likes       int64  `json:"likes,omitempty"`
	// Formats are "gguf" and "mlx" as LM Studio lists them.
	Formats []string `json:"formats,omitempty"`
	Archs   []string `json:"architectures,omitempty"`
	// Params are the sizes the model comes in ("4B", "12B").
	Params []string `json:"params,omitempty"`
	// MinMemory is the least memory LM Studio says its smallest
	// download needs, in bytes (0: not said).
	MinMemory int64 `json:"min_memory_bytes,omitempty"`
	ToolUse   bool  `json:"tool_use,omitempty"`
	// Vision is "yes", "some" (only some of its sizes) or "".
	Vision    string `json:"vision,omitempty"`
	Reasoning bool   `json:"reasoning,omitempty"`
	// MaxContext is the longest context among its sizes, in tokens.
	MaxContext int64 `json:"max_context,omitempty"`
	// Updated is when LM Studio last changed the entry.
	Updated time.Time `json:"updated,omitzero"`
}

// LMSList is LM Studio's list as AFK keeps it.
type LMSList struct {
	Schema    string     `json:"schema"`
	FetchedAt time.Time  `json:"fetched_at"`
	Models    []LMSModel `json:"models"`
}

const (
	lmsListSchema = "afk-lmstudio-list/1"
	// LMSListAge is how long a kept list is shown before AFK reads LM
	// Studio's again.
	LMSListAge = 24 * time.Hour
	// lmsListMax is how many models AFK keeps of the list, and
	// lmsBodyMax how much of an answer it reads.
	lmsListMax = 300
	lmsBodyMax = 8 << 20
)

// LMSRetry is how long AFK waits after a read of the list failed before
// it reads again by itself; asking for a read (u, afk local sources
// refresh) doesn't wait.
const LMSRetry = time.Hour

// lmsTriedPath is a file whose time is the last failed read.
func lmsTriedPath(cacheDir string) string { return LMSListPath(cacheDir) + ".tried" }

// LMSTriedLately says a read failed less than LMSRetry ago.
func LMSTriedLately(cacheDir string, now time.Time) bool {
	fi, err := os.Stat(lmsTriedPath(cacheDir))
	return err == nil && !fi.ModTime().After(now.Add(time.Minute)) && now.Sub(fi.ModTime()) < LMSRetry
}

// LMSListPath is where the list is kept.
func LMSListPath(cacheDir string) string { return filepath.Join(cacheDir, "lmstudio-picks.json") }

// Stale reports whether the list is old enough to read again.
func (l LMSList) Stale(now time.Time) bool {
	return l.FetchedAt.IsZero() || now.Sub(l.FetchedAt) > LMSListAge || l.FetchedAt.After(now.Add(time.Hour))
}

// lmsKeyRE is a model's name on LM Studio's list: owner/name, the only
// shape AFK hands to lms get from this list.
var lmsKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}/[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)

// ValidLMSKey says key is a name from LM Studio's list AFK shows.
func ValidLMSKey(key string) bool { return lmsKeyRE.MatchString(key) && !strings.Contains(key, "..") }

// LoadLMSList reads the kept list; ErrNotDownloaded when there is none.
func LoadLMSList(cacheDir string) (LMSList, error) {
	f, err := os.Open(LMSListPath(cacheDir))
	if errors.Is(err, os.ErrNotExist) {
		return LMSList{}, ErrNotDownloaded
	}
	if err != nil {
		return LMSList{}, err
	}
	b, err := io.ReadAll(io.LimitReader(f, lmsBodyMax+1))
	f.Close()
	if err != nil {
		return LMSList{}, err
	}
	if len(b) > lmsBodyMax {
		// Larger than any list AFK wrote: as good as none.
		return LMSList{}, ErrNotDownloaded
	}
	var l LMSList
	if err := json.Unmarshal(b, &l); err != nil || l.Schema != lmsListSchema {
		// A file AFK can't read is as good as none: the next read
		// replaces it.
		return LMSList{}, ErrNotDownloaded
	}
	// The file sits in a cache anyone with the account can write, so it
	// is cleaned like an answer from the network.
	keep := l.Models[:0]
	seen := map[string]bool{}
	for _, m := range l.Models {
		m, ok := cleanLMS(m)
		if k := strings.ToLower(m.Key); ok && !seen[k] && len(keep) < lmsListMax {
			seen[k] = true
			keep = append(keep, m)
		}
	}
	l.Models = keep
	return l, nil
}

// FetchLMSList reads LM Studio's list and keeps it. Nothing but the
// request goes to lmstudio.ai: no token and nothing about the machine.
func FetchLMSList(ctx context.Context, client *http.Client, url, cacheDir string, now time.Time) (LMSList, error) {
	ms, err := fetchLMS(ctx, client, url)
	if err == nil && len(ms) == 0 {
		// Not kept: an empty answer would hide the list for a day.
		err = errors.New("LM Studio listed no models AFK can read (its list isn't documented and may have changed)")
	}
	if err != nil {
		// Noted, so a list that is gone isn't asked for on every run.
		if os.MkdirAll(cacheDir, 0o700) == nil {
			_ = os.WriteFile(lmsTriedPath(cacheDir), nil, 0o600)
			_ = os.Chtimes(lmsTriedPath(cacheDir), now, now)
		}
		return LMSList{}, err
	}
	_ = os.Remove(lmsTriedPath(cacheDir))
	l := LMSList{Schema: lmsListSchema, FetchedAt: now.UTC(), Models: ms}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return LMSList{}, err
	}
	if err := statefile.WriteJSON(LMSListPath(cacheDir), b); err != nil {
		return LMSList{}, err
	}
	return l, nil
}

func fetchLMS(ctx context.Context, client *http.Client, url string) ([]LMSModel, error) {
	if client == nil {
		client = http.DefaultClient
	}
	// The answer is read from the address asked or another https one;
	// a redirect to plain http is not followed.
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
			return errors.New("redirected away from https")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "afk")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LM Studio answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, lmsBodyMax+1))
	if err != nil {
		return nil, err
	}
	if len(body) > lmsBodyMax {
		return nil, errors.New("LM Studio's list is larger than AFK reads")
	}
	return parseLMS(body)
}

// lmsWire is one entry as LM Studio sends it. The fields that changed
// shape between entries (vision is true, false or "mixed") are read
// loosely, so one odd entry doesn't lose the list.
type lmsWire struct {
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Downloads   any    `json:"downloads"`
	LikeCount   any    `json:"likeCount"`
	IsPrivate   any    `json:"isPrivate"`
	UpdatedAt   any    `json:"updatedAt"`
	Metadata    struct {
		Type                any   `json:"type"`
		Architectures       []any `json:"architectures"`
		CompatibilityTypes  []any `json:"compatibilityTypes"`
		ParamsStrings       []any `json:"paramsStrings"`
		MinMemoryUsageBytes any   `json:"minMemoryUsageBytes"`
		TrainedForToolUse   any   `json:"trainedForToolUse"`
		Vision              any   `json:"vision"`
		Reasoning           any   `json:"reasoning"`
		ContextLengths      []any `json:"contextLengths"`
	} `json:"metadata"`
}

func parseLMS(body []byte) ([]LMSModel, error) {
	var wire []json.RawMessage
	if err := json.Unmarshal(body, &wire); err != nil {
		// Some lists come wrapped: {"models": [...]} or {"data": [...]}.
		var wrapped map[string]json.RawMessage
		if json.Unmarshal(body, &wrapped) != nil {
			return nil, errors.New("LM Studio's answer isn't a list AFK can read (its list isn't documented and may have changed)")
		}
		for _, k := range []string{"models", "data", "results"} {
			if json.Unmarshal(wrapped[k], &wire) == nil && len(wire) > 0 {
				break
			}
		}
	}
	var out []LMSModel
	seen := map[string]bool{}
	for _, raw := range wire {
		var w lmsWire
		if json.Unmarshal(raw, &w) != nil {
			continue
		}
		md := w.Metadata
		// Only chat models are listed: an embedding model is nothing an
		// agent CLI can be routed to.
		if t, ok := md.Type.(string); ok && t != "" && t != "llm" {
			continue
		}
		if w.IsPrivate == true {
			continue
		}
		m := LMSModel{
			Key:         w.Owner + "/" + w.Name,
			Description: w.Description,
			Downloads:   wholeNumber(w.Downloads),
			Likes:       wholeNumber(w.LikeCount),
			Archs:       texts(md.Architectures),
			Params:      texts(md.ParamsStrings),
			MinMemory:   wholeNumber(md.MinMemoryUsageBytes),
			ToolUse:     md.TrainedForToolUse == true,
			Reasoning:   md.Reasoning == true,
		}
		// LM Studio gives times in milliseconds.
		if ms := wholeNumber(w.UpdatedAt); ms > 0 {
			m.Updated = time.UnixMilli(ms).UTC()
		}
		for _, f := range texts(md.CompatibilityTypes) {
			switch strings.ToLower(f) {
			case "gguf":
				m.Formats = append(m.Formats, "gguf")
			case "safetensors", "mlx":
				// LM Studio runs safetensors weights with MLX.
				m.Formats = append(m.Formats, "mlx")
			}
		}
		switch v := md.Vision.(type) {
		case bool:
			if v {
				m.Vision = "yes"
			}
		case string:
			// "mixed": only some of its sizes see images.
			if v == "mixed" {
				m.Vision = "some"
			}
		}
		for _, c := range md.ContextLengths {
			m.MaxContext = max(m.MaxContext, wholeNumber(c))
		}
		m, ok := cleanLMS(m)
		if !ok || seen[strings.ToLower(m.Key)] {
			continue
		}
		seen[strings.ToLower(m.Key)] = true
		out = append(out, m)
		if len(out) == lmsListMax {
			break
		}
	}
	return out, nil
}

// cleanLMS makes an entry safe to print and to hand to lms get; false
// drops it. The text is someone else's, so it is cut to what a row
// shows and stripped of control characters.
func cleanLMS(m LMSModel) (LMSModel, bool) {
	if !ValidLMSKey(m.Key) {
		return m, false
	}
	m.Description = cutText(m.Description, 400)
	m.Archs, m.Params, m.Formats = cleanTexts(m.Archs, 8, 24), cleanTexts(m.Params, 12, 12), cleanTexts(m.Formats, 4, 12)
	switch m.Vision {
	case "", "yes", "some":
	default:
		m.Vision = ""
	}
	// Figures out of any real range are dropped, not shown.
	if m.MinMemory < 0 || m.MinMemory > 1<<50 {
		m.MinMemory = 0
	}
	if m.MaxContext < 0 || m.MaxContext > 1<<40 {
		m.MaxContext = 0
	}
	m.Downloads, m.Likes = max(m.Downloads, 0), max(m.Likes, 0)
	if y := m.Updated.Year(); y < 2020 || y > 2200 {
		m.Updated = time.Time{}
	}
	return m, true
}

func cleanTexts(in []string, most, each int) []string {
	var out []string
	for _, s := range in {
		if s = cutText(s, each); s != "" && len(out) < most {
			out = append(out, s)
		}
	}
	return out
}

// cutText is s on one line, without control characters, at most n
// characters long.
func cutText(s string, n int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return ' '
		case unicode.IsControl(r) || r == ' ' || r == ' ' || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func texts(in []any) []string {
	var out []string
	for _, x := range in {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// wholeNumber is x as a count when it is a whole, non-negative JSON
// number, else 0.
func wholeNumber(x any) int64 {
	f, ok := x.(float64)
	if !ok || f < 0 || f > 1<<53 || f != float64(int64(f)) {
		return 0
	}
	return int64(f)
}

// LMStudioInstalled says LM Studio's folder on this machine holds its
// terminal program: home/.lmstudio, or the folder its
// .lmstudio-home-pointer names.
func LMStudioInstalled(home string) bool {
	if home == "" {
		return false
	}
	dir := filepath.Join(home, ".lmstudio")
	if b, err := os.ReadFile(filepath.Join(home, ".lmstudio-home-pointer")); err == nil {
		if p := strings.TrimSpace(string(b)); filepath.IsAbs(p) {
			dir = p
		}
	}
	lms := "lms"
	if runtime.GOOS == "windows" {
		lms = "lms.exe"
	}
	fi, err := os.Stat(filepath.Join(dir, "bin", lms))
	return err == nil && fi.Mode().IsRegular()
}
