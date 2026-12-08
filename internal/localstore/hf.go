// Package localstore downloads model weights and keeps them in AFK's
// model folder, and talks to engines that keep their own models
// (Ollama) to pull and load them.
package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// HFBase is where Hugging Face answers; tests point it elsewhere.
var HFBase = "https://huggingface.co"

// HFFile is one file of a Hugging Face repo at a revision, as its tree
// lists it. SHA256 is set for files kept in LFS, which model weights
// are; a small file kept in git has only its git blob id.
type HFFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

type hfEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		OID  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs"`
}

// validRepo is "owner/name" with Hugging Face's characters only, so a
// repo can't walk out of the URL path or the model folder.
func validRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
		for _, r := range p {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return false
			}
		}
	}
	return true
}

func validRevision(rev string) bool {
	if rev == "" || len(rev) > 128 || strings.Contains(rev, "..") {
		return false
	}
	for _, r := range rev {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// validSHA256 is a lowercase hex sha256, the only name AFK gives a blob.
func validSHA256(s string) bool { return len(s) == 64 && isHex(s) }

// IsCommit is a full 40-hex git commit id.
func IsCommit(s string) bool { return len(s) == 40 && isHex(s) }

func isHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// safeRel reports whether p is a relative path that stays inside the
// folder it is joined to.
func safeRel(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return false
	}
	c := path.Clean(p)
	return c == p && c != "." && c != ".." && !strings.HasPrefix(c, "../")
}

func hfGet(ctx context.Context, c *http.Client, u, token string, extra http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "afk")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extra {
		req.Header[k] = v
	}
	return c.Do(req)
}

// ErrRefused marks a read Hugging Face refused: a gated or private repo,
// or a token it doesn't take. ErrNotFound marks a repo or file it doesn't
// have. Callers tell them apart from Hugging Face being down.
var (
	ErrRefused  = errors.New("refused by Hugging Face")
	ErrNotFound = errors.New("not found on Hugging Face")
)

// marked is err, answering errors.Is for kind without changing its text.
type marked struct {
	error
	kind error
}

func (m marked) Is(target error) bool { return target == m.kind }
func (m marked) Unwrap() error        { return m.error }

func hfStatusErr(resp *http.Response, what string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	msg := strings.TrimSpace(cleanText(string(b), 512))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		why := "a gated model needs its terms accepted on huggingface.co and your Hugging Face token (afk local sources token, or HF_TOKEN); a private or missing repo is refused the same way"
		if resp.Request != nil && resp.Request.Header.Get("Authorization") != "" {
			why = "your Hugging Face token may be expired or wrong, or its account hasn't accepted a gated model's terms; a private or missing repo is refused the same way"
		}
		if msg != "" {
			return marked{fmt.Errorf("%s: Hugging Face refused (%s: %s); %s", what, resp.Status, msg, why), ErrRefused}
		}
		return marked{fmt.Errorf("%s: Hugging Face refused (%s); %s", what, resp.Status, why), ErrRefused}
	case http.StatusNotFound:
		return marked{fmt.Errorf("%s: not found on Hugging Face", what), ErrNotFound}
	}
	return fmt.Errorf("%s: Hugging Face answered %s %s", what, resp.Status, msg)
}

// MetaTimeout bounds one request for a repo's metadata (a file-list
// page, a revision): unlike a weight download, it is small.
var MetaTimeout = 2 * time.Minute

// Tree lists the files of repo at rev, recursively.
func Tree(ctx context.Context, c *http.Client, repo, rev, token string) ([]HFFile, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("%q isn't a Hugging Face repo name (owner/name)", repo)
	}
	if !validRevision(rev) {
		return nil, fmt.Errorf("%q isn't a revision", rev)
	}
	u := HFBase + "/api/models/" + repo + "/tree/" + url.PathEscape(rev) + "?recursive=true"
	var es []hfEntry
	// The list comes in pages, each naming the next in its Link header.
	for page := 0; u != ""; page++ {
		if page >= 200 {
			return nil, fmt.Errorf("%s@%s: the file list runs past 200 pages", repo, rev)
		}
		// Each page within its own deadline: a server that sends the
		// headers and then stalls mid-list never holds the pull.
		pctx, cancel := context.WithTimeout(ctx, MetaTimeout)
		resp, err := hfGet(pctx, c, u, token, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			err := hfStatusErr(resp, repo+"@"+rev)
			resp.Body.Close()
			cancel()
			return nil, err
		}
		var part []hfEntry
		err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&part)
		resp.Body.Close()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("%s@%s: unreadable file list: %v", repo, rev, err)
		}
		es = append(es, part...)
		next, ok := nextLink(resp.Header.Get("Link"), HFBase)
		if !ok {
			return nil, fmt.Errorf("%s@%s: the file list's next page isn't on %s, so AFK stopped rather than pull part of it", repo, rev, HFBase)
		}
		u = next
	}
	var out []HFFile
	for _, e := range es {
		if e.Type != "file" || !safeRel(e.Path) {
			continue
		}
		f := HFFile{Path: e.Path, Size: e.Size}
		if e.LFS != nil {
			f.SHA256 = strings.ToLower(e.LFS.OID)
			if masked(e.LFS.OID) {
				// A gated repo's list, read without access, hides each
				// file's hash behind asterisks.
				return nil, marked{fmt.Errorf("%s@%s: the repo is gated: accept its terms on huggingface.co with the account your Hugging Face token belongs to (afk local sources token stores one, or set HF_TOKEN)", repo, rev), ErrRefused}
			}
			if !validSHA256(f.SHA256) {
				return nil, fmt.Errorf("%s@%s: %s has a sha256 %q that isn't one", repo, rev, e.Path, e.LFS.OID)
			}
			if e.LFS.Size > 0 {
				f.Size = e.LFS.Size
			}
		}
		if f.Size < 0 {
			return nil, fmt.Errorf("%s@%s: %s has a size of %d", repo, rev, e.Path, f.Size)
		}
		out = append(out, f)
	}
	return out, nil
}

// nextLink is the rel="next" URL of a Link header ("" when there is no
// next page); ok is false for a next page that isn't on base, which AFK
// won't follow with its token.
func nextLink(h, base string) (string, bool) {
	for _, part := range strings.Split(h, ",") {
		segs := strings.Split(part, ";")
		if len(segs) < 2 {
			continue
		}
		next := false
		for _, p := range segs[1:] {
			if strings.ReplaceAll(strings.TrimSpace(p), " ", "") == `rel="next"` {
				next = true
			}
		}
		if !next {
			continue
		}
		u := strings.Trim(strings.TrimSpace(segs[0]), "<>")
		if strings.HasPrefix(u, base+"/") {
			return u, true
		}
		return "", false
	}
	return "", true
}

// ResolveRevision turns a branch or tag into the commit it points to
// now, so what AFK downloads is pinned. A full commit id is returned as is.
func ResolveRevision(ctx context.Context, c *http.Client, repo, rev, token string) (string, error) {
	if IsCommit(rev) {
		return rev, nil
	}
	if !validRepo(repo) || !validRevision(rev) {
		return "", fmt.Errorf("%s@%s isn't a repo and revision AFK can read", repo, rev)
	}
	ctx, cancel := context.WithTimeout(ctx, MetaTimeout)
	defer cancel()
	resp, err := hfGet(ctx, c, HFBase+"/api/models/"+repo+"/revision/"+url.PathEscape(rev), token, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", hfStatusErr(resp, repo+"@"+rev)
	}
	var v struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v); err != nil || !IsCommit(v.SHA) {
		return "", fmt.Errorf("%s@%s: Hugging Face didn't say which commit that is", repo, rev)
	}
	return v.SHA, nil
}

// Progress is told how far a download has come.
type Progress func(file string, done, total int64)

// IdleTimeout is how long a download may go without a byte.
var IdleTimeout = 2 * time.Minute

// ErrHashMismatch is a download whose bytes aren't the ones Hugging
// Face's tree names.
var ErrHashMismatch = errors.New("the downloaded file doesn't match its sha256 on Hugging Face")

// Download fetches one file to dest, resuming a dest+".part" left by an
// earlier try, and checks it against f.SHA256 before moving it into
// place. A file without a sha256 (kept in git, not LFS) is checked by
// size only.
func Download(ctx context.Context, c *http.Client, repo, rev, token string, f HFFile, dest string, progress Progress) error {
	if !validRepo(repo) || !validRevision(rev) || !safeRel(f.Path) {
		return fmt.Errorf("refusing to download %s@%s/%s", repo, rev, f.Path)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	h := sha256.New()
	var have int64
	if pf, err := os.Open(part); err == nil {
		n, cerr := io.Copy(h, pf)
		pf.Close()
		if cerr == nil && (f.Size == 0 || n <= f.Size) {
			have = n
		} else {
			h.Reset()
			_ = os.Remove(part)
		}
	}
	segs := strings.Split(f.Path, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u := HFBase + "/" + repo + "/resolve/" + url.PathEscape(rev) + "/" + strings.Join(segs, "/")
	hdr := http.Header{}
	if have > 0 {
		hdr.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	if !(f.Size > 0 && have == f.Size) {
		// A download that stalls is stopped after IdleTimeout without a
		// byte, so it can be resumed rather than hang.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		idle := time.AfterFunc(IdleTimeout, cancel)
		defer idle.Stop()
		resp, err := hfGet(ctx, c, u, token, hdr)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusPartialContent && have > 0:
		case resp.StatusCode == http.StatusOK:
			// The server sent the whole file: start over.
			have = 0
			h.Reset()
			_ = os.Remove(part)
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0:
			// The part already holds every byte.
		default:
			return hfStatusErr(resp, f.Path)
		}
		if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
			out, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				return err
			}
			buf := make([]byte, 1<<20)
			last := time.Time{}
			for {
				n, rerr := resp.Body.Read(buf)
				idle.Reset(IdleTimeout)
				if n > 0 {
					if _, werr := out.Write(buf[:n]); werr != nil {
						out.Close()
						return werr
					}
					h.Write(buf[:n])
					have += int64(n)
					if progress != nil && time.Since(last) > 500*time.Millisecond {
						progress(f.Path, have, f.Size)
						last = time.Now()
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					out.Close()
					return fmt.Errorf("%s: download stopped at %d bytes (run it again to resume): %v", f.Path, have, rerr)
				}
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
	if progress != nil {
		progress(f.Path, have, f.Size)
	}
	if f.Size > 0 && have != f.Size {
		return fmt.Errorf("%s: got %d bytes of %d (run it again to resume)", f.Path, have, f.Size)
	}
	if f.SHA256 != "" && hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		_ = os.Remove(part)
		return fmt.Errorf("%s: %w", f.Path, ErrHashMismatch)
	}
	return os.Rename(part, dest)
}

// masked is a hash Hugging Face hid: nothing but asterisks.
func masked(s string) bool {
	return s != "" && strings.Trim(s, "*") == ""
}
