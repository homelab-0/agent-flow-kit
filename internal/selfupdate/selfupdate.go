// Package selfupdate fetches an AFK release from GitHub for an afk that
// the install script put in place: the archive for this machine, checked
// against the release's SHA-256 checksums before anything is unpacked.
//
// The checksums file and the archive come from the same release, so the
// checksum catches a damaged or swapped download, not a release that was
// replaced as a whole. The checksums file is signed with cosign for that;
// the caller verifies the bundle when cosign is installed (see Release).
package selfupdate

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Repo is where AFK's releases are.
const Repo = "https://github.com/homelab-0/agent-flow-kit"

// Identity and Issuer are what a release's cosign bundle must name: this
// repository's release workflow, run on a tag.
const (
	Identity = `^https://github.com/homelab-0/agent-flow-kit/\.github/workflows/release\.yml@refs/tags/`
	Issuer   = "https://token.actions.githubusercontent.com"
)

const (
	maxSmall   = 1 << 20   // the checksums file and its bundle
	maxArchive = 200 << 20 // an archive, and the binary inside it
)

// Source is where releases are read from. The zero value is GitHub.
type Source struct {
	Base   string       // Repo when empty
	Client *http.Client // a client with a timeout when nil
}

func (s Source) base() string {
	if s.Base != "" {
		return strings.TrimRight(s.Base, "/")
	}
	return Repo
}

func (s Source) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return errors.New("a redirect left https")
			}
			return nil
		},
	}
}

var tagRE = regexp.MustCompile(`/releases/tag/v(\d+\.\d+\.\d+)$`)

// Latest is the newest release's version, without the v. It asks for the
// releases/latest page and reads the tag from where that redirects, so
// no API token or rate limit is involved. A release candidate is never
// "latest".
func (s Source) Latest(ctx context.Context) (string, error) {
	c := *s.client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base()+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	m := tagRE.FindStringSubmatch(strings.TrimRight(loc, "/"))
	if resp.StatusCode < 300 || resp.StatusCode > 399 || m == nil {
		return "", fmt.Errorf("%s/releases/latest didn't name a release (HTTP %d)", s.base(), resp.StatusCode)
	}
	return m[1], nil
}

// Release is one release's binary for one platform, already checked
// against the checksums file.
type Release struct {
	Version   string
	Archive   string // the archive's file name
	URL       string // where the archive came from
	Sum       string // its SHA-256, as the checksums file has it
	Binary    []byte // the afk executable from the archive
	Checksums []byte // the checksums file
	// ChecksumsName is the checksums file's name, and Bundle its cosign
	// signature bundle (nil when the release has none). Verifying the
	// bundle is the caller's: it needs the cosign program.
	ChecksumsName string
	Bundle        []byte
	// BundleErr is why the bundle couldn't be downloaded, when the
	// release may well have one. A caller that verifies signatures stops
	// on it; one that has no cosign to verify with has no use for the
	// bundle, and goes on.
	BundleErr error
}

// ArchiveName is the release archive for a platform.
func ArchiveName(version, goos, goarch string) (string, error) {
	switch goos {
	case "linux", "darwin":
	default:
		return "", fmt.Errorf("there is no release archive AFK can unpack for %s", goos)
	}
	switch goarch {
	case "amd64", "arm64":
	default:
		return "", fmt.Errorf("there is no release for %s/%s", goos, goarch)
	}
	return fmt.Sprintf("afk_%s_%s_%s.tar.gz", version, goos, goarch), nil
}

// ArchiveURL is where a platform's archive for a version is.
func (s Source) ArchiveURL(version, goos, goarch string) (string, error) {
	name, err := ArchiveName(version, goos, goarch)
	if err != nil {
		return "", err
	}
	return s.base() + "/releases/download/v" + version + "/" + name, nil
}

// Fetch downloads a version's archive for a platform and returns its
// binary. It fails, with nothing unpacked, when the archive isn't listed
// in the release's checksums file or its SHA-256 differs.
func (s Source) Fetch(ctx context.Context, version, goos, goarch string) (Release, error) {
	name, err := ArchiveName(version, goos, goarch)
	if err != nil {
		return Release{}, err
	}
	dir := s.base() + "/releases/download/v" + version + "/"
	r := Release{Version: version, Archive: name, URL: dir + name, ChecksumsName: "afk_" + version + "_checksums.txt"}
	if r.Checksums, err = s.get(ctx, dir+r.ChecksumsName, maxSmall); err != nil {
		if notFound(err) {
			// GitHub names a release as soon as it is tagged; its files
			// are uploaded by the release workflow some minutes later.
			return Release{}, fmt.Errorf("%w: afk %s has no %s yet", ErrNotPublished, version, r.ChecksumsName)
		}
		return Release{}, err
	}
	if r.Sum = sumFor(r.Checksums, name); r.Sum == "" {
		return Release{}, fmt.Errorf("%s doesn't list %s", r.ChecksumsName, name)
	}
	archive, err := s.get(ctx, r.URL, maxArchive)
	if err != nil {
		if notFound(err) {
			// The release's files go up one at a time, the checksums
			// file among the first.
			return Release{}, fmt.Errorf("%w: afk %s has no %s yet", ErrNotPublished, version, name)
		}
		return Release{}, err
	}
	got := sha256.Sum256(archive)
	if hex.EncodeToString(got[:]) != r.Sum {
		return Release{}, fmt.Errorf("%s doesn't match its SHA-256 in %s, so it wasn't unpacked", name, r.ChecksumsName)
	}
	if r.Binary, err = binaryFrom(archive); err != nil {
		return Release{}, fmt.Errorf("%s: %w", name, err)
	}
	// A release without a bundle still updates, and the caller says the
	// signature wasn't checked. A bundle that couldn't be downloaded is
	// another matter: that is not a release without one, and the caller
	// that would have verified it is told why it can't.
	switch b, err := s.get(ctx, dir+r.ChecksumsName+".sigstore.json", maxSmall); {
	case err == nil:
		r.Bundle = b
	case !notFound(err):
		r.BundleErr = err
	}
	return r, nil
}

// ErrNotPublished is a release that is tagged and has no files yet.
var ErrNotPublished = errors.New("the release is still being published")

// statusError is a download that got an HTTP status other than 200.
type statusError struct {
	name string
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("couldn't download %s: HTTP %d", e.name, e.code)
}

func notFound(err error) bool {
	var se *statusError
	return errors.As(err, &se) && se.code == http.StatusNotFound
}

func (s Source) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't download %s: %w", path.Base(url), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{name: path.Base(url), code: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("couldn't download %s: %w", path.Base(url), err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than AFK accepts", path.Base(url))
	}
	return b, nil
}

// sumFor is the SHA-256 a checksums file gives for a file name.
func sumFor(checksums []byte, name string) string {
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			if _, err := hex.DecodeString(f[0]); err == nil {
				return strings.ToLower(f[0])
			}
		}
	}
	return ""
}

// binaryFrom reads the afk executable out of a release archive.
func binaryFrom(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("not a gzip archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("there is no afk in the archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg || path.Clean(h.Name) != "afk" {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxArchive+1))
		if err != nil {
			return nil, err
		}
		if len(b) == 0 || len(b) > maxArchive {
			return nil, errors.New("the afk in the archive has an impossible size")
		}
		return b, nil
	}
}

// Replace puts a new executable where the running one is: it writes a
// file beside it and renames that over it, so there is never a moment
// with half a binary. The afk that is running keeps its old file until
// it exits.
func Replace(target string, bin []byte) error {
	dir := filepath.Dir(target)
	f, err := os.CreateTemp(dir, ".afk-new-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(bin); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		return err
	}
	done = true
	return nil
}

// ReceiptName is the file the install script leaves in AFK's state
// directory. It has three lines: the word "install.sh", the path afk was
// installed to, and the SHA-256 of the afk that was put there.
const ReceiptName = "install"

// ByScript says whether the install script put this executable where it
// is, going by the script's receipt in AFK's state directory.
//
// The receipt claims the file it names and nothing else. Folders on the
// way to it may be links (a ~/.local on another disk), and a link that
// leads to the file counts as the file. But when the named path has
// itself become a link to something else, say to a package manager's
// afk, or now holds another file (an afk you built yourself and put in
// the same place), the receipt no longer claims anything: that file was
// never the script's to replace.
func ByScript(stateDir string, paths ...string) bool {
	named, same := receipt(stateDir, paths)
	return named && same
}

// Replaced says whether the script's receipt names this executable's
// path and the file there is no longer the one it recorded: something
// else was put where the script installed afk. AFK doesn't replace that
// file; it can say that running the script again would.
func Replaced(stateDir string, paths ...string) bool {
	named, same := receipt(stateDir, paths)
	return named && !same
}

// receipt reads the script's receipt: whether it names one of these
// paths as a regular file, and whether that file is still the one whose
// SHA-256 it recorded.
func receipt(stateDir string, paths []string) (named, same bool) {
	// A relative state directory (no home directory is known) would be
	// read from wherever afk happens to run, a repository included.
	if !filepath.IsAbs(stateDir) {
		return false, false
	}
	b, err := os.ReadFile(filepath.Join(stateDir, ReceiptName))
	if err != nil || len(b) > 8192 {
		return false, false
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "install.sh" {
		return false, false
	}
	want := filepath.Clean(strings.TrimSpace(lines[1]))
	if want == "." || !filepath.IsAbs(want) {
		return false, false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(want))
	if err != nil {
		return false, false
	}
	want = filepath.Join(dir, filepath.Base(want))
	fi, err := os.Lstat(want)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxArchive {
		return false, false
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		named = named || p == want
	}
	if !named {
		return false, false
	}
	bin, err := os.ReadFile(want)
	if err != nil {
		return true, false
	}
	sum := sha256.Sum256(bin)
	return true, strings.EqualFold(strings.TrimSpace(lines[2]), hex.EncodeToString(sum[:]))
}

// WriteReceipt records that the afk at target, holding bin, is the
// install script's to update: what the script writes when it installs,
// kept current after AFK replaces the binary itself.
func WriteReceipt(stateDir, target string, bin []byte) error {
	if !filepath.IsAbs(stateDir) || !filepath.IsAbs(target) {
		return errors.New("the receipt needs absolute paths")
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	sum := sha256.Sum256(bin)
	body := "install.sh\n" + target + "\n" + hex.EncodeToString(sum[:]) + "\n"
	path := filepath.Join(stateDir, ReceiptName)
	tmp, err := os.CreateTemp(stateDir, ".install-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
