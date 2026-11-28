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
	files := map[string][]byte{}
	latest := ""
	for _, r := range releases {
		latest = r.Version
		dir := "/releases/download/v" + r.Version + "/"
		name := fmt.Sprintf("afk_%s_%s_%s.tar.gz", r.Version, r.OS, r.Arch)
		archive := Archive(t, r.Binary)
		sum := sha256.Sum256(archive)
		if r.BadSum {
			sum = sha256.Sum256([]byte("something else"))
		}
		sums := "0000000000000000000000000000000000000000000000000000000000000000  afk_" + r.Version + "_other_arch.tar.gz\n"
		if !r.NoSum {
			sums += hex.EncodeToString(sum[:]) + "  " + name + "\n"
		}
		files[dir+name] = archive
		files[dir+"afk_"+r.Version+"_checksums.txt"] = []byte(sums)
		if r.Bundle != nil {
			files[dir+"afk_"+r.Version+"_checksums.txt.sigstore.json"] = r.Bundle
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
	return srv
}
