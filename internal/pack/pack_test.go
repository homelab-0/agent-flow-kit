package pack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
}

// repo makes a git repository holding files, committed.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	commitAll(t, dir, files, "one")
	return dir
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitAll(t *testing.T, dir string, files map[string]string, msg string) string {
	t.Helper()
	for n, body := range files {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", msg)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

func manager(t *testing.T) *Manager {
	t.Helper()
	root := t.TempDir()
	return &Manager{Dir: filepath.Join(root, "packs"), Lock: filepath.Join(root, "afk.lock")}
}

const rules = "[[route.rule]]\nname = \"no free for clients\"\nnever = [\"free\"]\n"

func TestAddUpdateRemove(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n", "rules.toml": rules})
	m := manager(t)
	ctx := context.Background()

	p, err := m.PlanAdd(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Manifest.Name != "acme" || len(p.Contents.Rules) != 1 || len(p.Files) != 2 {
		t.Fatalf("plan: %+v", p)
	}
	if err := m.Apply(p); err != nil {
		t.Fatal(err)
	}
	in, ok, err := m.Find("acme")
	if err != nil || !ok || in.URL != src || len(in.Commit) != 40 || in.Version != "" {
		t.Fatalf("lock: %+v %v %v", in, ok, err)
	}
	if ok, err := m.Verify(in); !ok || err != nil {
		t.Errorf("verify after install: %v %v", ok, err)
	}
	// A second add of the same pack is refused, and leaves no folder.
	if _, err := m.PlanAdd(ctx, src, ""); err == nil || !strings.Contains(err.Error(), "installed already") {
		t.Errorf("second add: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(m.Dir, ".stage-*")); len(left) != 0 {
		t.Errorf("staging left behind: %v", left)
	}

	// Nothing new: the update plan has the same commit and hash.
	up, _, err := m.PlanUpdate(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if up.Commit != in.Commit || !up.SameContent(in.Integrity) {
		t.Errorf("no-op update: %s %s", up.Commit, up.Integrity)
	}
	up.Discard()

	// A new commit: the plan says what changed, and applying it moves
	// the pin.
	next := commitAll(t, src, map[string]string{"rules.toml": rules + "\n[[route.rule]]\nname = \"reviews on plans\"\nuse = [\"plan\"]\n"}, "two")
	up, _, err = m.PlanUpdate(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if up.Commit != next || up.Old != in.Commit || !strings.Contains(up.Stat, "rules.toml") || len(up.Before.Rules) != 1 || len(up.Contents.Rules) != 2 {
		t.Fatalf("update plan: %+v", up)
	}
	if err := m.Apply(up); err != nil {
		t.Fatal(err)
	}
	in2, _, _ := m.Find("acme")
	if in2.Commit != next || in2.Integrity == in.Integrity {
		t.Errorf("after update: %+v", in2)
	}
	_, c, err := config.ReadPack(filepath.Join(m.Dir, "acme"))
	if err != nil || len(c.Rules) != 2 {
		t.Errorf("installed files: %v %v", c, err)
	}

	// A file changed by hand no longer verifies.
	os.WriteFile(filepath.Join(m.Dir, "acme", "rules.toml"), []byte(rules), 0o644)
	if ok, _ := m.Verify(in2); ok {
		t.Error("a changed pack still verifies")
	}

	if err := m.Remove("acme"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := m.Find("acme"); ok {
		t.Error("still in afk.lock")
	}
	if _, err := os.Stat(filepath.Join(m.Dir, "acme")); !os.IsNotExist(err) {
		t.Errorf("folder left: %v", err)
	}
	if err := m.Remove("acme"); err == nil {
		t.Error("removing a pack that isn't there succeeded")
	}
}

func TestRefPinsATag(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n", "rules.toml": rules})
	first := gitIn(t, src, "rev-parse", "HEAD")
	gitIn(t, src, "tag", "v1")
	commitAll(t, src, map[string]string{"README.md": "later\n"}, "two")
	m := manager(t)
	p, err := m.PlanAdd(context.Background(), src, "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Discard()
	if p.Commit != first {
		t.Errorf("--ref v1 checked out %s, want %s", p.Commit, first)
	}
	if _, err := m.PlanAdd(context.Background(), src, "no-such-ref"); err == nil {
		t.Error("a missing ref was accepted")
	}
}

func TestBadPackIsNotInstalled(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n", "bench.toml": "[bench.custom.x]\nurl = \"https://a.example/b.json\"\nkey = \"env:HOME\"\n"})
	m := manager(t)
	if _, err := m.PlanAdd(context.Background(), src, ""); err == nil || !strings.Contains(err.Error(), "can't send a key") {
		t.Errorf("got %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(m.Dir, "*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if list, _ := m.List(); len(list) != 0 {
		t.Errorf("listed: %v", list)
	}
}

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"https://github.com/acme/pack", "ssh://git@github.com/acme/pack.git", "git@github.com:acme/pack.git", t.TempDir(), "github.com:acme/pack", "work-gh:acme/pack.git", "git@my_host:acme/pack", "https://git.example:8443/acme/pack"} {
		if err := CheckURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-uhelp", "--upload-pack=touch /tmp/x", "ext::sh -c touch% /tmp/x", "http://github.com/acme/pack", "file:///etc", "fd::3", "relative/path", "git@github.com:-oProxyCommand=x", "https://a\n.example", "https://me:token@github.com/acme/pack", "ssh://-oProxyCommand=x/acme", "ssh://git:secret@github.com/acme/pack", "https://github.com/acme/pack?access_token=x", "https://github.com/acme/pack#x", "git@-oProxyCommand=x:acme/pack", "-git@github.com:acme/pack", `\\host\share\pack`, "//host/share/pack"} {
		if err := CheckURL(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, bad := range []string{"-x", "a..b", "x.lock", "a b"} {
		if err := CheckRef(bad); err == nil {
			t.Errorf("ref %q was accepted", bad)
		}
	}
}

func TestHashIgnoresGitAndSeesEveryFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), []byte("1"), 0o644)
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("x"), 0o644)
	h1, files, err := Hash(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("y"), 0o644)
	if h2, _, _ := Hash(dir); h2 != h1 {
		t.Error(".git changed the hash")
	}
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "b"), []byte("2"), 0o644)
	if h3, _, _ := Hash(dir); h3 == h1 {
		t.Error("a new file didn't change the hash")
	}
}

func TestParseSource(t *testing.T) {
	commit := strings.Repeat("0123abcd", 5)
	u, c, ok := ParseSource("git:git@github.com:acme/pack.git@" + commit)
	if !ok || u != "git@github.com:acme/pack.git" || c != commit {
		t.Errorf("%q %q %v", u, c, ok)
	}
	for _, bad := range []string{"npm:x@1", "git:/srv/p@--output=/tmp/x", "git:/srv/p@HEAD", "git:/srv/p@0123abcd"} {
		if _, _, ok := ParseSource(bad); ok {
			t.Errorf("%q parsed as a pack's source", bad)
		}
	}
}

func TestApplyRefusesWhatWasNotShown(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n", "rules.toml": rules})
	m := manager(t)
	ctx := context.Background()

	// The fetched files changed after the plan was made.
	p, err := m.PlanAdd(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(p.stage, "rules.toml"), []byte("[[route.rule]]\nname = \"x\"\nuse = [\"free\"]\n"), 0o644)
	if err := m.Apply(p); err == nil || !strings.Contains(err.Error(), "changed since they were shown") {
		t.Errorf("a changed fetch was installed: %v", err)
	}
	p.Discard()

	// Two adds of the same pack: the second finds the first installed.
	a, err := m.PlanAdd(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.PlanAdd(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(a); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(b); err == nil || !strings.Contains(err.Error(), "installed meanwhile") {
		t.Errorf("second add: %v", err)
	}
	b.Discard()

	// An update planned from a commit the pack has since left.
	commitAll(t, src, map[string]string{"README.md": "x\n"}, "two")
	u1, _, err := m.PlanUpdate(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	u2, _, err := m.PlanUpdate(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(u1); err != nil {
		t.Fatal(err)
	}
	commitAll(t, src, map[string]string{"README.md": "y\n"}, "three")
	if err := m.Apply(u2); err != nil {
		// u2 started from the same commit u1 did; the pack has moved on.
		if !strings.Contains(err.Error(), "changed meanwhile") {
			t.Errorf("stale update: %v", err)
		}
	} else {
		t.Error("a stale update was applied")
	}
	u2.Discard()
}

func TestABadLockLineIsNeverFetchedOrWalked(t *testing.T) {
	m := manager(t)
	l, _ := config.ReadLock(m.Lock)
	l.Put(config.Install{Name: "acme", Kind: "pack", Source: "git:/srv/acme@--output=/tmp/x", Integrity: "sha256-AAAA"})
	l.Put(config.Install{Name: "../../etc", Kind: "pack", Source: "git:/srv/x@" + strings.Repeat("a", 40), Integrity: "sha256-AAAA"})
	if err := config.WriteLock(m.Lock, l); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, in := range list {
		if in.Problem == "" {
			t.Errorf("%q has no problem", in.Name)
		}
		if ok, err := m.Verify(in); ok || err == nil {
			t.Errorf("%q verified", in.Name)
		}
	}
	if _, _, err := m.PlanUpdate(context.Background(), "acme"); err == nil {
		t.Error("an update ran from a bad source")
	}
}

// TestMain keeps your own git config out of these tests: the fixtures'
// commits and AFK's clones both run with an empty global config and no
// system config.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "afk-pack-gitconfig")
	if err != nil {
		panic(err)
	}
	empty := filepath.Join(dir, "gitconfig")
	os.WriteFile(empty, nil, 0o644)
	os.Setenv("GIT_CONFIG_GLOBAL", empty)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestAPackIsWrittenFromObjectsOnly(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n", "docs/readme.md": "hi\n"})
	m := manager(t)
	p, err := m.PlanAdd(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Discard()
	if b, err := os.ReadFile(filepath.Join(p.stage, "docs", "readme.md")); err != nil || string(b) != "hi\n" {
		t.Errorf("written: %q %v", b, err)
	}

	// A symbolic link in the tree makes the pack one AFK won't take.
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "rules.toml")); err != nil {
		t.Skip("no symlinks here")
	}
	gitIn(t, src, "add", "-A")
	gitIn(t, src, "commit", "-q", "-m", "link")
	m2 := manager(t)
	if _, err := m2.PlanAdd(context.Background(), src, ""); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("a pack with a link: %v", err)
	}
}

func TestCheckPackPath(t *testing.T) {
	for _, bad := range []string{"../x", "a/../../x", ".git/config", "a/.GIT/hooks/x", "/etc/x", `a\b`, "git~1/x", ".git./x", "", ".../x", ".. /x", "a/b.", "a /x", ".g\u200cit/config"} {
		if checkPackPath(bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, ok := range []string{"rules.toml", "docs/a b/README.md", ".github/workflows/ci.yml", ".gitignore"} {
		if err := checkPackPath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

// A whole commit id is that commit, even when someone pushes a branch
// named after it; an abbreviated one that is also a branch is refused.
func TestAPinnedCommitCantBeMovedByABranch(t *testing.T) {
	needGit(t)
	src := repo(t, map[string]string{config.PackFile: "name = \"acme\"\n"})
	first := strings.TrimSpace(gitIn(t, src, "rev-parse", "HEAD"))
	second := commitAll(t, src, map[string]string{"rules.toml": rules}, "two")
	gitIn(t, src, "branch", first, second)
	gitIn(t, src, "branch", first[:12], second)
	m := manager(t)
	ctx := context.Background()
	p, err := m.PlanAdd(ctx, src, first)
	if err != nil {
		t.Fatal(err)
	}
	if p.Commit != first {
		t.Errorf("--ref %s installed %s", first, p.Commit)
	}
	p.Discard()
	if _, err := m.PlanAdd(ctx, src, first[:12]); err == nil || !strings.Contains(err.Error(), "both") {
		t.Errorf("an ambiguous short ref: %v", err)
	}
}

func TestRemoveByAQuotedPackNameIsRefused(t *testing.T) {
	m := manager(t)
	if err := m.Remove(`"acme"`); err == nil || !strings.Contains(err.Error(), "without quotes") {
		t.Errorf("remove \"acme\": %v", err)
	}
}

// The ssh your git config names is the one AFK runs, without a prompt.
func TestTheSSHFromGitConfigIsKept(t *testing.T) {
	needGit(t)
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(cfg, []byte("[core]\n\tsshCommand = ssh -i ~/.ssh/work\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	env := strings.Join(gitEnv(context.Background(), t.TempDir()), "\n")
	if !strings.Contains(env, "GIT_SSH_COMMAND=ssh -i ~/.ssh/work -o BatchMode=yes") {
		t.Errorf("env: %s", env)
	}
}
