package selfupdate_test

import (
	"bytes"
	"context"
	"errors"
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
	// A release without a bundle still fetches; the caller decides.
	if rel, err := (selfupdate.Source{Base: bad.URL}).Fetch(ctx, "0.6.0", "windows", "amd64"); err == nil {
		t.Errorf("windows gave %+v", rel)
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
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(state, selfupdate.ReceiptName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("install.sh\n" + bin + "\n")
	if !selfupdate.ByScript(state, "", bin) {
		t.Error("the receipt names this binary")
	}
	if selfupdate.ByScript(state, filepath.Join(t.TempDir(), "afk")) {
		t.Error("another afk isn't the one the script installed")
	}
	for _, body := range []string{"", "something\n" + bin + "\n", "install.sh\n", "install.sh\nrelative/afk\n"} {
		write(body)
		if selfupdate.ByScript(state, bin) {
			t.Errorf("receipt %q was taken", body)
		}
	}

	if runtime.GOOS == "windows" {
		return
	}
	// A link to the installed file is the installed file, and so is the
	// file reached through a linked folder.
	write("install.sh\n" + bin + "\n")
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
	write("install.sh\n" + filepath.Join(linked, "afk") + "\n")
	if !selfupdate.ByScript(state, bin) {
		t.Error("a receipt through a linked folder doesn't name the file")
	}
	// The named path later became a link to someone else's afk: the
	// receipt doesn't claim that file.
	theirs := filepath.Join(t.TempDir(), "afk")
	if err := os.WriteFile(theirs, []byte("a package manager's"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, bin); err != nil {
		t.Fatal(err)
	}
	write("install.sh\n" + bin + "\n")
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
	for _, want := range []string{"afk 9.9.9", "SHA-256", "cosign isn't installed", "isn't on your PATH"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if !selfupdate.ByScript(filepath.Join(home, ".local", "state", "afk"), target) {
		rec, _ := os.ReadFile(filepath.Join(home, ".local", "state", "afk", selfupdate.ReceiptName))
		t.Errorf("the receipt doesn't name the install: %q", rec)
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
	for _, want := range []string{"verify-blob", "--bundle", "release\\.yml@refs/tags/", "token.actions.githubusercontent.com", "afk_9.9.9_checksums.txt"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("cosign wasn't given %q: %s", want, args)
		}
	}
	home, out, err = run(srv.URL, "exit 1")
	if err == nil || !strings.Contains(out, "nothing was installed") {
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
