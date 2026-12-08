package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/gguf"
)

// HFRepo is one model repo a Hugging Face search found.
type HFRepo struct {
	ID        string    `json:"id"`
	Downloads int64     `json:"downloads"`
	Likes     int64     `json:"likes"`
	Updated   time.Time `json:"updated,omitzero"`
	// Gated says Hugging Face asks for its terms to be accepted first.
	Gated    bool     `json:"gated,omitempty"`
	Pipeline string   `json:"pipeline,omitempty"`
	Tags     []string `json:"-"`
}

// SearchGGUF asks Hugging Face for GGUF model repos matching words,
// most downloaded first.
func SearchGGUF(ctx context.Context, c *http.Client, words string, limit int, token string) ([]HFRepo, error) {
	words = strings.TrimSpace(words)
	if words == "" || len(words) > 200 {
		return nil, errors.New("search for one to 200 characters")
	}
	return listGGUF(ctx, c, words, "downloads", limit, token)
}

// Sorts of a list of GGUF repos: what is trending on Hugging Face now,
// and the most downloaded.
const (
	SortTrending  = "trending"
	SortDownloads = "downloads"
)

// ListGGUF asks Hugging Face for its GGUF model repos, trending first.
// A Hugging Face that doesn't take that order gives the most downloaded
// instead; the sort returned says which it was.
func ListGGUF(ctx context.Context, c *http.Client, limit int, token string) ([]HFRepo, string, error) {
	rs, err := listGGUF(ctx, c, "", "trendingScore", limit, token)
	if err == nil {
		return rs, SortTrending, nil
	}
	var bad badSort
	if !errors.As(err, &bad) {
		return nil, "", err
	}
	rs, err = listGGUF(ctx, c, "", "downloads", limit, token)
	return rs, SortDownloads, err
}

// badSort is Hugging Face refusing the request itself (HTTP 400).
type badSort struct{ error }

func listGGUF(ctx context.Context, c *http.Client, words, sort string, limit int, token string) ([]HFRepo, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := url.Values{}
	if words != "" {
		q.Set("search", words)
	}
	q.Set("filter", "gguf")
	q.Set("sort", sort)
	q.Set("direction", "-1")
	q.Set("limit", strconv.Itoa(limit))
	// Hugging Face leaves gated out of a list unless asked, and with
	// expand it sends only what is named.
	for _, f := range []string{"downloads", "likes", "lastModified", "createdAt", "gated", "private", "pipeline_tag", "tags"} {
		q.Add("expand[]", f)
	}
	ctx, cancel := context.WithTimeout(ctx, MetaTimeout)
	defer cancel()
	resp, err := hfGet(ctx, c, HFBase+"/api/models?"+q.Encode(), token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusBadRequest && words == "" {
		return nil, badSort{hfStatusErr(resp, "the list")}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, hfStatusErr(resp, "the search")
	}
	var raw []struct {
		ID           string          `json:"id"`
		Downloads    int64           `json:"downloads"`
		Likes        int64           `json:"likes"`
		LastModified time.Time       `json:"lastModified"`
		CreatedAt    time.Time       `json:"createdAt"`
		Gated        json.RawMessage `json:"gated"`
		Private      bool            `json:"private"`
		Pipeline     string          `json:"pipeline_tag"`
		Tags         []string        `json:"tags"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("unreadable search answer: %v", err)
	}
	var out []HFRepo
	for _, r := range raw {
		if !validRepo(r.ID) || r.Private {
			continue
		}
		g := strings.TrimSpace(string(r.Gated))
		up := r.LastModified
		if up.IsZero() {
			up = r.CreatedAt
		}
		out = append(out, HFRepo{ID: r.ID, Downloads: r.Downloads, Likes: r.Likes, Updated: up,
			Gated: g != "" && g != "false" && g != "null", Pipeline: cleanText(r.Pipeline, 64), Tags: r.Tags})
	}
	return out, nil
}

// cleanText keeps printable text only, cut to n bytes: what Hugging
// Face sends goes to a terminal.
func cleanText(s string, n int) string { return gguf.Clean(s, n) }

// Quant is one quantization of a GGUF repo: its file, or the parts of a
// split file, and their size.
type Quant struct {
	Name  string   `json:"quant"`
	Files []string `json:"files"`
	Bytes int64    `json:"bytes"`
}

var (
	splitRE = regexp.MustCompile(`(?i)-(\d{5})-of-(\d{5})\.gguf$`)
	ggufRE  = regexp.MustCompile(`(?i)\.gguf$`)
	quantRE = regexp.MustCompile(`(?i)(?:^|[-_.])((?:UD-)?(?:I?Q[1-8](?:_[A-Z0-9]+)*|BF16|F16|F32|MXFP4(?:_MOE)?|TQ[12]_0))$`)
)

// QuantName is the quantization a GGUF file's name (or its folder's)
// says, the way llama.cpp's repo:QUANT picks a file; "" when it says
// none.
func QuantName(p string) string {
	base := ggufRE.ReplaceAllString(splitRE.ReplaceAllString(path.Base(p), ".gguf"), "")
	if m := quantRE.FindStringSubmatch(base); m != nil {
		return strings.ToUpper(m[1])
	}
	if dir := path.Dir(p); dir != "." {
		if m := quantRE.FindStringSubmatch(path.Base(dir)); m != nil {
			return strings.ToUpper(m[1])
		}
	}
	return ""
}

// sideFile reports whether a GGUF file is a companion of the model, not
// the model: a draft or multi-token-prediction head some repos keep in
// a folder of its own (MTP/mtp-*.gguf), or an older copy kept beside
// the current one (*_Old). Listed as quantizations they hide the real
// ones under the same names.
func sideFile(p string) bool {
	segs := strings.Split(strings.ToLower(p), "/")
	base := strings.TrimSuffix(segs[len(segs)-1], ".gguf")
	for _, d := range segs[:len(segs)-1] {
		if d == "mtp" || d == "draft" || d == "old" || strings.HasSuffix(d, "_old") || strings.HasSuffix(d, "-old") {
			return true
		}
	}
	return strings.HasPrefix(base, "mtp-") || strings.HasPrefix(base, "draft-") || strings.HasSuffix(base, "_old") || strings.HasSuffix(base, "-old")
}

// notModelName reports a GGUF file that by its name isn't a model.
func notModelName(p string) bool {
	base := strings.ToLower(path.Base(p))
	return strings.Contains(base, "mmproj") || strings.Contains(base, "imatrix") || strings.HasPrefix(base, "ggml-vocab")
}

// Quants are a repo's GGUF models by quantization, smallest first.
// Vision projectors (mmproj) aren't models and are left out; a split
// file counts only with all its parts.
func Quants(files []HFFile) []Quant {
	type part struct {
		f     HFFile
		i, of int
	}
	groups := map[string][]part{}
	var order []string
	// Side files are left out only when the repo has a model besides
	// them: a repo that keeps its only models in such a folder shows them.
	sides := false
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f.Path), ".gguf") && !sideFile(f.Path) && !notModelName(f.Path) {
			sides = true
			break
		}
	}
	for _, f := range files {
		base := strings.ToLower(path.Base(f.Path))
		// Vision projectors, importance matrices and vocabulary-only
		// files are GGUF too, but not models.
		if !strings.HasSuffix(base, ".gguf") || notModelName(f.Path) || gguf.Clean(f.Path, len(f.Path)) != f.Path {
			continue
		}
		if sides && sideFile(f.Path) {
			continue
		}
		key, i, of := f.Path, 1, 1
		if m := splitRE.FindStringSubmatch(f.Path); m != nil {
			i, _ = strconv.Atoi(m[1])
			of, _ = strconv.Atoi(m[2])
			key = splitRE.ReplaceAllString(f.Path, "") + "#" + m[2]
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], part{f, i, of})
	}
	var out []Quant
	for _, k := range order {
		ps := groups[k]
		sort.Slice(ps, func(a, b int) bool { return ps[a].i < ps[b].i })
		if len(ps) != ps[0].of {
			continue
		}
		q := Quant{Name: QuantName(ps[0].f.Path)}
		for j, p := range ps {
			// A size Hugging Face reports as zero or negative, or parts whose sum
			// won't fit in an int64, make the quantization unusable.
			if p.i != j+1 || p.f.Size <= 0 || q.Bytes > math.MaxInt64-p.f.Size {
				q.Files = nil
				break
			}
			q.Files = append(q.Files, p.f.Path)
			q.Bytes += p.f.Size
		}
		if len(q.Files) == 0 {
			continue
		}
		if q.Name == "" {
			q.Name = ggufRE.ReplaceAllString(path.Base(ps[0].f.Path), "")
		}
		out = append(out, q)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Bytes < out[b].Bytes })
	return out
}

// HeaderReadLimits are how much of a file AFK reads for its header: a
// first try, and one more for a model whose vocabulary makes the header
// longer.
var HeaderReadLimits = []int64{16 << 20, 128 << 20}

// Header reads a GGUF file's header from Hugging Face: only its first
// megabytes, never the weights.
func Header(ctx context.Context, c *http.Client, repo, rev, file, token string) (*gguf.Header, error) {
	if !validRepo(repo) || !validRevision(rev) || !safeRel(file) {
		return nil, fmt.Errorf("refusing to read %s@%s/%s", repo, rev, file)
	}
	segs := strings.Split(file, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u := HFBase + "/" + repo + "/resolve/" + url.PathEscape(rev) + "/" + strings.Join(segs, "/")
	var last error
	for _, n := range HeaderReadLimits {
		h, err := readHeader(ctx, c, u, token, n)
		if err == nil {
			return h, nil
		}
		last = err
		if !errors.Is(err, gguf.ErrShort) {
			break
		}
	}
	return nil, fmt.Errorf("%s: %w", file, last)
}

func readHeader(ctx context.Context, c *http.Client, u, token string, n int64) (*gguf.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, MetaTimeout)
	defer cancel()
	hdr := http.Header{}
	hdr.Set("Range", "bytes=0-"+strconv.FormatInt(n-1, 10))
	resp, err := hfGet(ctx, c, u, token, hdr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, hfStatusErr(resp, "the header")
	}
	// A server that ignores Range sends the whole file: read no more
	// than n of it either way, and close the rest unread.
	return gguf.Read(io.LimitReader(resp.Body, n), true)
}

// ValidRepo says repo is a Hugging Face repo name (owner/name) AFK reads.
func ValidRepo(repo string) bool { return validRepo(repo) }

// ValidRevision says rev is a branch, tag or commit name AFK reads.
func ValidRevision(rev string) bool { return validRevision(rev) }
