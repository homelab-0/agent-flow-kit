package selfupdate_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/selfupdate"
	"github.com/homelab-0/agent-flow-kit/internal/selfupdate/selfupdatetest"
)

func TestLatestReadsTheTagFromTheRedirect(t *testing.T) {
	srv := selfupdatetest.Server(t,
		selfupdatetest.Release{Version: "0.5.0", Binary: []byte("old"), OS: "linux", Arch: "amd64"},
		selfupdatetest.Release{Version: "0.6.0", Binary: []byte("new"), OS: "linux", Arch: "amd64"})
	v, err := selfupdate.Source{Base: srv.URL}.Latest(context.Background())
	if err != nil || v != "0.6.0" {
		t.Fatalf("latest: %q %v", v, err)
	}
	// A server with no release says so instead of guessing.
	empty := selfupdatetest.Server(t)
	if v, err := (selfupdate.Source{Base: empty.URL}).Latest(context.Background()); err == nil {
		t.Fatalf("no release gave %q", v)
	}
	// A redirect that isn't to a release's tag names no version.
	for _, to := range []string{"/login", "/releases/tag/v1.2.3-rc.1", "/releases/tag/v1.2.3/../../x", "/releases/tag/1.2.3", "https://example.invalid/releases/tag/v1.2"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
		}))
		if v, err := (selfupdate.Source{Base: srv.URL}).Latest(context.Background()); err == nil {
			t.Errorf("a redirect to %s gave version %q", to, v)
		}
		srv.Close()
	}
}

func TestFetchChecksTheArchiveBeforeUnpackingIt(t *testing.T) {
	ctx := context.Background()
	good := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", Binary: []byte("#!/bin/sh\necho new\n"), OS: "linux", Arch: "arm64", Bundle: []byte(`{"bundle":true}`)})
	rel, err := selfupdate.Source{Base: good.URL}.Fetch(ctx, "0.6.0", "linux", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if string(rel.Binary) != "#!/bin/sh\necho new\n" || rel.Archive != "afk_0.6.0_linux_arm64.tar.gz" || len(rel.Sum) != 64 ||
		rel.ChecksumsName != "afk_0.6.0_checksums.txt" || string(rel.Bundle) != `{"bundle":true}` {
		t.Fatalf("release: %+v", rel)
	}
	// Another platform's archive isn't on this server.
	if _, err := (selfupdate.Source{Base: good.URL}).Fetch(ctx, "0.6.0", "linux", "amd64"); err == nil {
		t.Error("an archive the checksums file doesn't list was accepted")
	}

	bad := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", Binary: []byte("x"), OS: "linux", Arch: "arm64", BadSum: true})
	if _, err := (selfupdate.Source{Base: bad.URL}).Fetch(ctx, "0.6.0", "linux", "arm64"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("a wrong checksum: %v", err)
	}
	unlisted := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", Binary: []byte("x"), OS: "linux", Arch: "arm64", NoSum: true})
	if _, err := (selfupdate.Source{Base: unlisted.URL}).Fetch(ctx, "0.6.0", "linux", "arm64"); err == nil || !strings.Contains(err.Error(), "doesn't list") {
		t.Errorf("an unlisted archive: %v", err)
	}
	// There is no archive AFK can unpack for Windows.
	if rel, err := (selfupdate.Source{Base: bad.URL}).Fetch(ctx, "0.6.0", "windows", "amd64"); err == nil {
		t.Errorf("windows gave %+v", rel)
	}
}

// The checksum is checked before anything in the archive is read: an
// archive that isn't one, with a checksum that doesn't match, fails on
// the checksum.
func TestFetchChecksTheSumBeforeReadingTheArchive(t *testing.T) {
	srv := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", OS: "linux", Arch: "arm64", Archive: []byte("not an archive at all"), BadSum: true})
	_, err := selfupdate.Source{Base: srv.URL}.Fetch(context.Background(), "0.6.0", "linux", "arm64")
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("got %v, want the checksum to fail first", err)
	}
}

func TestFetchTellsAMissingBundleFromOneItCouldNotGet(t *testing.T) {
	ctx := context.Background()
	rel := selfupdatetest.Release{Version: "0.6.0", Binary: []byte("afk"), OS: "linux", Arch: "arm64"}
	// A release without a bundle still fetches; the caller decides.
	none := selfupdatetest.Server(t, rel)
	got, err := selfupdate.Source{Base: none.URL}.Fetch(ctx, "0.6.0", "linux", "arm64")
	if err != nil || got.Bundle != nil {
		t.Errorf("no bundle: %v, bundle %q", err, got.Bundle)
	}
	// A bundle the server failed to send is not "unsigned": the release
	// is fetched, and it says why there is no bundle to verify.
	rel.Bundle, rel.BundleStatus = []byte("{}"), 503
	down := selfupdatetest.Server(t, rel)
	got, err = selfupdate.Source{Base: down.URL}.Fetch(ctx, "0.6.0", "linux", "arm64")
	if err != nil || got.Bundle != nil || got.BundleErr == nil || !strings.Contains(got.BundleErr.Error(), "503") || string(got.Binary) != "afk" {
		t.Errorf("a bundle that couldn't be downloaded: %v, bundle %q, bundle error %v", err, got.Bundle, got.BundleErr)
	}
}

// GitHub names a release before the release workflow has uploaded its
// files. That is its own error, so the caller can say "try again".
func TestFetchSaysWhenAReleaseHasNoFilesYet(t *testing.T) {
	srv := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.7.0", OS: "linux", Arch: "arm64", Unpublished: true})
	if v, err := (selfupdate.Source{Base: srv.URL}).Latest(context.Background()); err != nil || v != "0.7.0" {
		t.Fatalf("latest: %q %v", v, err)
	}
	_, err := selfupdate.Source{Base: srv.URL}.Fetch(context.Background(), "0.7.0", "linux", "arm64")
	if !errors.Is(err, selfupdate.ErrNotPublished) {
		t.Errorf("got %v", err)
	}
	// The files go up one at a time: the checksums file can be there
	// before the archive it lists.
	half := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.7.0", Binary: []byte("afk"), OS: "linux", Arch: "arm64", NoArchive: true})
	_, err = selfupdate.Source{Base: half.URL}.Fetch(context.Background(), "0.7.0", "linux", "arm64")
	if !errors.Is(err, selfupdate.ErrNotPublished) || !strings.Contains(err.Error(), ".tar.gz") {
		t.Errorf("checksums up, archive not: %v", err)
	}
}

func TestFetchRefusesAnAfkThatIsNotAFile(t *testing.T) {
	for name, entries := range map[string][]tar.Header{
		"a link named afk":   {{Name: "afk", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		"a hard link":        {{Name: "afk", Typeflag: tar.TypeLink, Linkname: "LICENSE"}},
		"a folder named afk": {{Name: "afk/", Typeflag: tar.TypeDir}},
		"an empty afk":       {{Name: "afk", Typeflag: tar.TypeReg}},
		"no afk":             {{Name: "LICENSE", Typeflag: tar.TypeReg, Uname: "x"}},
		"afk somewhere else": {{Name: "bin/afk", Typeflag: tar.TypeReg, Uname: "x"}, {Name: "../afk", Typeflag: tar.TypeReg, Uname: "x"}},
	} {
		srv := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", OS: "linux", Arch: "arm64", Archive: selfupdatetest.ArchiveOf(t, entries...)})
		if rel, err := (selfupdate.Source{Base: srv.URL}).Fetch(context.Background(), "0.6.0", "linux", "arm64"); err == nil {
			t.Errorf("%s: unpacked %q", name, rel.Binary)
		}
	}
	// "./afk" is the same file.
	srv := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.6.0", OS: "linux", Arch: "arm64",
		Archive: selfupdatetest.ArchiveOf(t, tar.Header{Name: "./afk", Typeflag: tar.TypeReg, Uname: "real"})})
	if rel, err := (selfupdate.Source{Base: srv.URL}).Fetch(context.Background(), "0.6.0", "linux", "arm64"); err != nil || string(rel.Binary) != "real" {
		t.Errorf("./afk: %q %v", rel.Binary, err)
	}
}

func TestReplaceSwapsTheBinaryInOneStep(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "afk")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := selfupdate.Replace(target, []byte("new")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(target)
	st, _ := os.Stat(target)
	if string(b) != "new" || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o755) {
		t.Fatalf("after: %q %v", b, st.Mode())
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 1 {
		t.Fatalf("something was left behind: %v", left)
	}
	if err := selfupdate.Replace(filepath.Join(dir, "missing", "afk"), []byte("x")); err == nil {
		t.Error("a folder that isn't there was written to")
	}
	// A rename that fails (the target is a folder with something in it)
	// leaves no temporary file behind.
	blocked := filepath.Join(dir, "taken")
	if err := os.MkdirAll(filepath.Join(blocked, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := selfupdate.Replace(blocked, []byte("x")); err == nil {
		t.Error("a folder was replaced by a file")
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("a failed replace left something behind: %v", left)
	}
}

func TestByScriptGoesByTheReceipt(t *testing.T) {
	state := t.TempDir()
	bin := filepath.Join(t.TempDir(), "afk")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if selfupdate.ByScript(state, bin) {
		t.Fatal("no receipt, but it says the script installed it")
	}
	sumX := sha256.Sum256([]byte("x"))
	sum := hex.EncodeToString(sumX[:])
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(state, selfupdate.ReceiptName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("install.sh\n" + bin + "\n" + sum + "\n")
	if !selfupdate.ByScript(state, "", bin) {
		t.Error("the receipt names this binary")
	}
	if selfupdate.ByScript(state, filepath.Join(t.TempDir(), "afk")) {
		t.Error("another afk isn't the one the script installed")
	}
	for _, body := range []string{
		"", "something\n" + bin + "\n" + sum + "\n", "install.sh\n", "install.sh\nrelative/afk\n" + sum + "\n",
		"install.sh\n" + bin + "\n", "install.sh\n" + bin + "\n\n", "install.sh\n" + bin + "\n" + strings.Repeat("0", 64) + "\n",
	} {
		write(body)
		if selfupdate.ByScript(state, bin) {
			t.Errorf("receipt %q was taken", body)
		}
	}
	// WriteReceipt writes what ByScript reads.
	if err := selfupdate.WriteReceipt(state, bin, []byte("x")); err != nil || !selfupdate.ByScript(state, bin) {
		t.Errorf("a written receipt isn't read back: %v", err)
	}
	// Another file put at the same path later (an afk built by hand) is
	// not the script's: the receipt names the binary it installed.
	if err := os.WriteFile(bin, []byte("built from source by hand"), 0o755); err != nil {
		t.Fatal(err)
	}
	if selfupdate.ByScript(state, bin) {
		t.Error("a stale receipt claimed another file at the same path")
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	// With no home directory the state folder is a relative path, which
	// would be read from wherever afk runs. That is never a receipt.
	t.Chdir(filepath.Dir(state))
	if selfupdate.ByScript(filepath.Base(state), bin) {
		t.Error("a receipt in the current directory was taken")
	}
	if err := selfupdate.WriteReceipt(filepath.Base(state), bin, []byte("x")); err == nil {
		t.Error("a receipt was written to a relative folder")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// A link to the installed file is the installed file, and so is the
	// file reached through a linked folder.
	alias := filepath.Join(t.TempDir(), "afk-alias")
	if err := os.Symlink(bin, alias); err != nil {
		t.Fatal(err)
	}
	if !selfupdate.ByScript(state, alias) {
		t.Error("a link to the installed afk isn't taken as it")
	}
	linked := filepath.Join(t.TempDir(), "bin")
	if err := os.Symlink(filepath.Dir(bin), linked); err != nil {
		t.Fatal(err)
	}
	write("install.sh\n" + filepath.Join(linked, "afk") + "\n" + sum + "\n")
	if !selfupdate.ByScript(state, bin) {
		t.Error("a receipt through a linked folder doesn't name the file")
	}
	// The named path later became a link to someone else's afk: the
	// receipt doesn't claim that file, even one with the same content.
	theirs := filepath.Join(t.TempDir(), "afk")
	if err := os.WriteFile(theirs, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, bin); err != nil {
		t.Fatal(err)
	}
	write("install.sh\n" + bin + "\n" + sum + "\n")
	if selfupdate.ByScript(state, bin, theirs) {
		t.Error("the receipt claimed a file its path only links to")
	}
}

// install.sh against a stand-in for GitHub: it installs a release whose
// checksum matches, leaves a receipt, and installs nothing otherwise.
func TestInstallScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a POSIX shell script")
	}
	for _, tool := range []string{"sh", "curl", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(base string, extra ...string) (string, string, error) {
		home := t.TempDir()
		cmd := exec.Command("sh", script)
		cmd.Env = append([]string{"HOME=" + home, "PATH=" + pathWithout(t, "cosign"), "AFK_BASE_URL=" + base, "TMPDIR=" + t.TempDir()}, extra...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		return home, out.String() + errb.String(), err
	}
	rel := selfupdatetest.Release{Version: "9.9.9", Binary: []byte("#!/bin/sh\necho afk 9.9.9\n"), OS: runtime.GOOS, Arch: runtime.GOARCH}
	good := selfupdatetest.Server(t, rel)

	home, out, err := run(good.URL)
	if err != nil {
		t.Fatalf("install failed: %v\n%s", err, out)
	}
	target := filepath.Join(home, ".local", "bin", "afk")
	b, err := os.ReadFile(target)
	if err != nil || string(b) != string(rel.Binary) {
		t.Fatalf("installed %q %v\n%s", b, err, out)
	}
	if st, _ := os.Stat(target); st.Mode().Perm()&0o111 == 0 {
		t.Errorf("not executable: %v", st.Mode())
	}
	for _, want := range []string{"afk 9.9.9", "SHA-256", "cosign isn't installed", "isn't on your PATH", `"afk update" downloads from GitHub, not from ` + good.URL} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if !selfupdate.ByScript(filepath.Join(home, ".local", "state", "afk"), target) {
		rec, _ := os.ReadFile(filepath.Join(home, ".local", "state", "afk", selfupdate.ReceiptName))
		t.Errorf("the receipt doesn't name the install: %q", rec)
	}

	// The receipt stops claiming the path once another file is there.
	if err := os.WriteFile(target, []byte("built by hand"), 0o755); err != nil {
		t.Fatal(err)
	}
	if selfupdate.ByScript(filepath.Join(home, ".local", "state", "afk"), target) {
		t.Error("the receipt claims a file the script didn't install")
	}
	if !selfupdate.Replaced(filepath.Join(home, ".local", "state", "afk"), target) {
		t.Error("the receipt names this path and another file is there: that isn't reported")
	}

	// The same under every shell here that might be sh.
	for _, shell := range []string{"bash", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		h := t.TempDir()
		cmd := exec.Command(shell, script)
		cmd.Env = []string{"HOME=" + h, "PATH=" + pathWithout(t, "cosign"), "AFK_BASE_URL=" + good.URL, "TMPDIR=" + t.TempDir()}
		if out, err := cmd.CombinedOutput(); err != nil || !selfupdate.ByScript(filepath.Join(h, ".local", "state", "afk"), filepath.Join(h, ".local", "bin", "afk")) {
			t.Errorf("under %s: %v\n%s", shell, err, out)
		}
	}

	// A release from before afk update knew about this script: the
	// script says to run it again instead of promising afk update.
	older := selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.5.0", Binary: []byte("#!/bin/sh\necho afk 0.5.0\n"), OS: runtime.GOOS, Arch: runtime.GOARCH})
	if _, out, err := run(older.URL); err != nil || strings.Contains(out, "Later,") || !strings.Contains(out, "run this script again") {
		t.Errorf("an older release: %v\n%s", err, out)
	}

	// The newest release is tagged and its files aren't up yet.
	early := selfupdatetest.Server(t, selfupdatetest.Release{Version: "9.9.10", OS: runtime.GOOS, Arch: runtime.GOARCH, Unpublished: true})
	if _, out, err := run(early.URL); err == nil || !strings.Contains(out, "may not be up yet") {
		t.Errorf("a release with no files yet: %v\n%s", err, out)
	}
	// Its checksums file is up and its archive isn't.
	half := selfupdatetest.Server(t, selfupdatetest.Release{Version: "9.9.10", Binary: []byte("afk"), OS: runtime.GOOS, Arch: runtime.GOARCH, NoArchive: true})
	if h, out, err := run(half.URL); err == nil || !strings.Contains(out, "may not all be up yet") {
		t.Errorf("a release with only its checksums up: %v\n%s", err, out)
	} else if _, serr := os.Lstat(filepath.Join(h, ".local", "bin", "afk")); serr == nil {
		t.Error("something was installed from a release with no archive")
	}

	// An afk in the archive that is a link, or empty, is not installed.
	for name, entry := range map[string]tar.Header{
		"a link":  {Name: "afk", Typeflag: tar.TypeSymlink, Linkname: script},
		"nothing": {Name: "afk", Typeflag: tar.TypeReg},
	} {
		odd := selfupdatetest.Server(t, selfupdatetest.Release{Version: "9.9.9", OS: runtime.GOOS, Arch: runtime.GOARCH, Archive: selfupdatetest.ArchiveOf(t, entry)})
		h, out, err := run(odd.URL)
		if _, serr := os.Lstat(filepath.Join(h, ".local", "bin", "afk")); err == nil || serr == nil {
			t.Errorf("an archive whose afk is %s was installed: %v\n%s", name, err, out)
		}
	}

	// A folder where afk would go: nothing is installed, and nothing is
	// dropped into that folder.
	taken := t.TempDir()
	if err := os.Mkdir(filepath.Join(taken, "afk"), 0o755); err != nil {
		t.Fatal(err)
	}
	h, out, err := run(good.URL, "AFK_INSTALL_DIR="+taken)
	inside, _ := os.ReadDir(filepath.Join(taken, "afk"))
	if _, rerr := os.Stat(filepath.Join(h, ".local", "state", "afk", selfupdate.ReceiptName)); err == nil || len(inside) != 0 || rerr == nil || !strings.Contains(out, "is a folder") {
		t.Errorf("afk is a folder: %v, inside %v\n%s", err, inside, out)
	}

	// A relative AFK_INSTALL_DIR, with a CDPATH that would send cd to a
	// folder of the same name somewhere else.
	work, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(elsewhere, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	h = t.TempDir()
	cmd := exec.Command("sh", script)
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + h, "PATH=" + pathWithout(t, "cosign"), "AFK_BASE_URL=" + good.URL, "TMPDIR=" + t.TempDir(), "CDPATH=" + elsewhere, "AFK_INSTALL_DIR=bin"}
	rout, err := cmd.CombinedOutput()
	realWork, _ := filepath.EvalSymlinks(work)
	want := filepath.Join(realWork, "bin", "afk")
	if err != nil || !selfupdate.ByScript(filepath.Join(h, ".local", "state", "afk"), want) || !strings.Contains(string(rout), "to "+want+"\n") || !strings.Contains(string(rout), `PATH="`+filepath.Dir(want)+":") {
		rec, _ := os.ReadFile(filepath.Join(h, ".local", "state", "afk", selfupdate.ReceiptName))
		t.Errorf("a relative folder with CDPATH set: %v\nreceipt %q\n%s", err, rec, rout)
	}
	if left, _ := os.ReadDir(filepath.Join(elsewhere, "bin")); len(left) != 0 {
		t.Errorf("afk went where CDPATH pointed: %v", left)
	}

	// A named version and another folder.
	dir := filepath.Join(t.TempDir(), "tools")
	if _, out, err := run(good.URL, "AFK_VERSION=v9.9.9", "AFK_INSTALL_DIR="+dir); err != nil {
		t.Fatalf("a named version: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "afk")); err != nil {
		t.Errorf("AFK_INSTALL_DIR: %v", err)
	}

	// A state folder that can't be written: afk is installed, and the
	// script says afk update won't know it instead of promising it will.
	blocked := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(blocked, []byte("a file where the folder should be"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(t.TempDir(), "bin")
	_, out, err = run(good.URL, "XDG_STATE_HOME="+blocked, "AFK_INSTALL_DIR="+dir)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 || !strings.Contains(out, "receipt could not be written") || strings.Contains(out, "Later,") {
		t.Errorf("no receipt: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "afk")); err != nil {
		t.Errorf("afk should still be installed: %v", err)
	}

	// A checksum that doesn't match installs nothing.
	rel.BadSum = true
	bad := selfupdatetest.Server(t, rel)
	home, out, err = run(bad.URL)
	if err == nil || !strings.Contains(out, "nothing was installed") {
		t.Errorf("a wrong checksum: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "afk")); err == nil {
		t.Error("an archive with a wrong checksum was installed")
	}
	// A version that isn't there, and one that isn't a version.
	if _, out, err := run(good.URL, "AFK_VERSION=1.2.3"); err == nil {
		t.Errorf("a missing version installed:\n%s", out)
	}
	if _, out, err := run(good.URL, "AFK_VERSION=1.2.3;rm"); err == nil || !strings.Contains(out, "not a version") {
		t.Errorf("a bad version: %v\n%s", err, out)
	}
}

// With cosign installed, a release whose signature it rejects is not
// installed, and one it accepts is.
func TestInstallScriptVerifiesWithCosign(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a POSIX shell script")
	}
	for _, tool := range []string{"sh", "curl", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	script, _ := filepath.Abs("../../install.sh")
	rel := selfupdatetest.Release{Version: "9.9.9", Binary: []byte("#!/bin/sh\necho afk\n"), OS: runtime.GOOS, Arch: runtime.GOARCH, Bundle: []byte("{}")}
	srv := selfupdatetest.Server(t, rel)
	run := func(base, cosign string) (string, string, error) {
		home, bin := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "cosign"), []byte("#!/bin/sh\n"+cosign+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", script)
		cmd.Env = []string{"HOME=" + home, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "AFK_BASE_URL=" + base, "TMPDIR=" + t.TempDir()}
		out, err := cmd.CombinedOutput()
		return home, string(out), err
	}
	// The stub records its arguments so the test can see what was asked.
	home, out, err := run(srv.URL, `echo "$@" > "$HOME/cosign-args"; exit 0`)
	if err != nil || !strings.Contains(out, "Verified the signature") {
		t.Fatalf("accepted signature: %v\n%s", err, out)
	}
	args, _ := os.ReadFile(filepath.Join(home, "cosign-args"))
	// The script and afk update must ask cosign for the same signer.
	for _, want := range []string{"verify-blob", "--bundle", "--certificate-identity-regexp " + selfupdate.Identity + " ", "--certificate-oidc-issuer " + selfupdate.Issuer + " ", "afk_9.9.9_checksums.txt"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("cosign wasn't given %q: %s", want, args)
		}
	}
	// What cosign said is shown, so a signature that doesn't match can
	// be told from a cosign that couldn't reach Sigstore.
	home, out, err = run(srv.URL, "echo 'error: getting TUF root: connection refused' >&2; exit 1")
	if err == nil || !strings.Contains(out, "nothing was installed") || !strings.Contains(out, "cosign: error: getting TUF root") {
		t.Errorf("rejected signature: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "afk")); err == nil {
		t.Error("a release cosign rejected was installed")
	}
	// With cosign installed, a release with no signature is not installed.
	rel.Bundle = nil
	unsigned := selfupdatetest.Server(t, rel)
	if _, out, err := run(unsigned.URL, "exit 0"); err == nil {
		t.Errorf("an unsigned release was installed with cosign present:\n%s", out)
	}
}

// pathWithout is this process's PATH with one program taken out. A
// folder that holds the program is stood in for by a folder of links to
// everything else in it, so the tools beside it stay reachable.
func pathWithout(t *testing.T, name string) string {
	t.Helper()
	var dirs []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, name)); err != nil {
			dirs = append(dirs, d)
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		stand := t.TempDir()
		for _, e := range entries {
			if e.Name() != name {
				os.Symlink(filepath.Join(d, e.Name()), filepath.Join(stand, e.Name()))
			}
		}
		dirs = append(dirs, stand)
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// Folders with awkward names: a backslash in the name, a folder asked
// for with a trailing slash that is on PATH without it, and a relative
// folder named like an option.
func TestInstallScriptOddFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a POSIX shell script")
	}
	for _, tool := range []string{"sh", "curl", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	script, _ := filepath.Abs("../../install.sh")
	rel := selfupdatetest.Release{Version: "9.9.9", Binary: []byte("#!/bin/sh\necho afk 9.9.9\n"), OS: runtime.GOOS, Arch: runtime.GOARCH}
	srv := selfupdatetest.Server(t, rel)
	for _, shell := range []string{"sh", "bash", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		run := func(dir, path, cwd string) (string, string, error) {
			home := t.TempDir()
			cmd := exec.Command(shell, script)
			cmd.Dir = cwd
			cmd.Env = []string{"HOME=" + home, "PATH=" + path, "AFK_BASE_URL=" + srv.URL, "TMPDIR=" + t.TempDir(), "AFK_INSTALL_DIR=" + dir}
			out, err := cmd.CombinedOutput()
			return filepath.Join(home, ".local", "state", "afk"), string(out), err
		}
		// A backslash in the folder's name: sha256sum and shasum put one
		// in front of the hash when given such a name.
		dir := filepath.Join(t.TempDir(), `my\tools`)
		state, out, err := run(dir, pathWithout(t, "cosign"), "")
		real, _ := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatalf("%s, a backslash in the folder: %v\n%s", shell, err, out)
		}
		if !selfupdate.ByScript(state, filepath.Join(real, "afk")) {
			rec, _ := os.ReadFile(filepath.Join(state, selfupdate.ReceiptName))
			t.Errorf("%s: the receipt for a folder with a backslash isn't accepted: %q", shell, rec)
		}
		// A linked folder asked for with a trailing slash; PATH has it
		// without the slash.
		link := filepath.Join(t.TempDir(), "tools")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		_, out, err = run(link+"/", pathWithout(t, "cosign")+string(os.PathListSeparator)+link, "")
		if err != nil {
			t.Fatalf("%s, a trailing slash: %v\n%s", shell, err, out)
		}
		if strings.Contains(out, "isn't on your PATH") {
			t.Errorf("%s: %s is on PATH (asked for as %s/), and the script says it isn't:\n%s", shell, link, link, out)
		}
		// A relative folder whose name mkdir and cd would take for an
		// option, or for the folder cd was in before.
		for _, name := range []string{"-", "-p"} {
			work := t.TempDir()
			state, out, err = run(name, pathWithout(t, "cosign"), work)
			realWork, _ := filepath.EvalSymlinks(work)
			if err != nil || !selfupdate.ByScript(state, filepath.Join(realWork, name, "afk")) {
				t.Errorf("%s, AFK_INSTALL_DIR=%s: %v\n%s", shell, name, err, out)
			}
			// Nothing is left beside the binary.
			if left, _ := os.ReadDir(filepath.Join(realWork, name)); len(left) != 1 {
				t.Errorf("%s, AFK_INSTALL_DIR=%s: the folder holds %v", shell, name, left)
			}
		}
	}
}

// A copy that fails part way doesn't leave its half-written file in the
// install folder.
func TestInstallScriptLeavesNoHalfCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a POSIX shell script")
	}
	for _, tool := range []string{"sh", "curl", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	script, _ := filepath.Abs("../../install.sh")
	rel := selfupdatetest.Release{Version: "9.9.9", Binary: []byte("#!/bin/sh\necho afk 9.9.9\n"), OS: runtime.GOOS, Arch: runtime.GOARCH}
	srv := selfupdatetest.Server(t, rel)
	// A cp that writes some of the file and then fails, as a full disk
	// would have it.
	bin := t.TempDir()
	cp := "#!/bin/sh\nfor last; do :; done\nprintf half > \"$last\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "cp"), []byte(cp), 0o755); err != nil {
		t.Fatal(err)
	}
	home, dir := t.TempDir(), t.TempDir()
	cmd := exec.Command("sh", script)
	cmd.Env = []string{"HOME=" + home, "PATH=" + bin + string(os.PathListSeparator) + pathWithout(t, "cosign"), "AFK_BASE_URL=" + srv.URL, "TMPDIR=" + t.TempDir(), "AFK_INSTALL_DIR=" + dir}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "couldn't write to") {
		t.Fatalf("a failed copy: %v\n%s", err, out)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Errorf("a failed copy left %v in the install folder", names)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "state", "afk", selfupdate.ReceiptName)); err == nil {
		t.Error("a receipt was written for an afk that wasn't installed")
	}
}
