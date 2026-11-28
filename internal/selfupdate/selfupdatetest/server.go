// Package selfupdatetest is a stand-in for AFK's GitHub releases, for
// tests of the updater and of install.sh.
package selfupdatetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Release is what the server has for one version.
type Release struct {
	Version string
	Binary  []byte // what the archive's afk holds
	OS      string
	Arch    string
	// BadSum publishes a checksum that doesn't match the archive, NoSum
	// leaves the archive out of the checksums file, and Bundle is served
	// as the cosign bundle when set.
	BadSum bool
	NoSum  bool
	Bundle []byte
	// Archive, when set, is served as the archive instead of one built
	// from Binary (its checksum is the real one).
	Archive []byte
	// Unpublished is a release that is tagged and has no files yet,
	// NoArchive one whose checksums file is up and whose archive isn't,
	// and BundleStatus an HTTP status the bundle's URL answers with
	// instead of the bundle.
	Unpublished  bool
	NoArchive    bool
	BundleStatus int
}

// Archive is a release archive holding one afk.
func Archive(t testing.TB, bin []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		body []byte
		mode int64
	}{{"LICENSE", []byte("license\n"), 0o644}, {"afk", bin, 0o755}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Server serves releases the way GitHub does: /releases/latest redirects
// to the newest tag, and /releases/download/v<version>/ has the archive,
// the checksums file and, when given, its bundle. The last release is
// the newest.
func Server(t testing.TB, releases ...Release) *httptest.Server {
	t.Helper()
	srv, _ := Logged(t, releases...)
	return srv
}

// Logged is Server, with the paths that were asked for so far.
func Logged(t testing.TB, releases ...Release) (*httptest.Server, func() []string) {
	t.Helper()
	files := map[string][]byte{}
	status := map[string]int{}
	latest := ""
	for _, r := range releases {
		latest = r.Version
		if r.Unpublished {
			continue
		}
		dir := "/releases/download/v" + r.Version + "/"
		name := fmt.Sprintf("afk_%s_%s_%s.tar.gz", r.Version, r.OS, r.Arch)
		archive := r.Archive
		if archive == nil {
			archive = Archive(t, r.Binary)
		}
		sum := sha256.Sum256(archive)
		if r.BadSum {
			sum = sha256.Sum256([]byte("something else"))
		}
		sums := "0000000000000000000000000000000000000000000000000000000000000000  afk_" + r.Version + "_other_arch.tar.gz\n"
		if !r.NoSum {
			sums += hex.EncodeToString(sum[:]) + "  " + name + "\n"
		}
		if !r.NoArchive {
			files[dir+name] = archive
		}
		files[dir+"afk_"+r.Version+"_checksums.txt"] = []byte(sums)
		if r.Bundle != nil {
			files[dir+"afk_"+r.Version+"_checksums.txt.sigstore.json"] = r.Bundle
		}
		if r.BundleStatus != 0 {
			status[dir+"afk_"+r.Version+"_checksums.txt.sigstore.json"] = r.BundleStatus
		}
	}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		asked = append(asked, req.URL.Path)
		mu.Unlock()
		if code := status[req.URL.Path]; code != 0 {
			http.Error(w, "unavailable", code)
			return
		}
		switch {
		case req.URL.Path == "/releases/latest" && latest != "":
			http.Redirect(w, req, "/releases/tag/v"+latest, http.StatusFound)
		case req.URL.Path == "/releases/tag/v"+latest:
			fmt.Fprintln(w, "release page")
		default:
			if b, ok := files[req.URL.Path]; ok {
				w.Write(b)
				return
			}
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}
}

// ArchiveOf is a release archive with the given entries, for archives a
// release would never hold.
func ArchiveOf(t testing.TB, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := []byte(h.Uname) // the entry's content travels in Uname
		h.Uname = ""
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
