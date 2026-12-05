package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

func TestPackCommandWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"pack":                                  true,
		"packs":                                 true,
		"pack list":                             true,
		"pack --json":                           true,
		"pack list --json":                      true,
		"pack show acme":                        true,
		"pack remove acme":                      true,
		"pack update":                           true,
		"pack update acme -y":                   true,
		"pack add https://github.com/acme/pack": true,
		"pack add git@github.com:acme/pack.git -y": true,
		"pack my bags for the trip":                false,
		"pack add some sugar to the recipe":        false,
		"pack show me how packing works":           false,
		"pack remove the old tests":                false,
		"pack update the readme please":            false,
		"pack update readme":                       true,
		"pack update The README":                   false,
		"pack add http://insecure.example/p":       true, // the command, which refuses http
		// A flag makes it a mistyped command, not a prompt.
		"pack remove acme -y":                       true,
		"pack show acme --json":                     true,
		"pack list -y":                              true,
		"pack update acme --bogus":                  true,
		"pack remove the old tests - they're stale": false,
		"pack update acme beta -y":                  true,
	} {
		if got := isPackCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v, want %v", argv, got, want)
		}
	}
	// A folder on this machine, as one argument (it may hold spaces).
	dir := filepath.Join(t.TempDir(), "my packs", "acme")
	if !isPackCommand([]string{"pack", "add", dir, "--ref", "v1"}) {
		t.Errorf("pack add %s --ref v1 isn't the command", dir)
	}
}

func packRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	for n, body := range files {
		os.WriteFile(filepath.Join(dir, n), []byte(body), 0o644)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "one")
	return dir
}

func TestPackAddAsksAndTheConfigTabShowsIt(t *testing.T) {
	src := packRepo(t, map[string]string{
		config.PackFile: "name = \"acme\"\ndescription = \"Acme's rules\"\n",
		"rules.toml":    "[[route.rule]]\nname = \"no free for clients\"\ntask = [\"coding\"]\nnever = [\"free\"]\n",
		"bench.toml":    "[bench.custom.acme-evals]\nurl = \"https://acme.example/b.json\"\ntasks = [\"coding_complex\"]\n",
	})
	c := panelCore(t)
	s := newPanelSource(c, "")
	m := s.packManager()
	ctx := context.Background()
	var out, errb bytes.Buffer

	// Not a terminal and no -y: it shows what the pack brings, then
	// changes nothing.
	if code := packRun(ctx, m, c, []string{"add", src}, &out, &errb, false, nil); code == 0 {
		t.Fatal("installed without a yes")
	}
	for _, want := range []string{"acme", "1 route rule, 1 leaderboard", "no free for clients", "https://acme.example/b.json", "data only"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
	if list, _ := m.List(); len(list) != 0 {
		t.Fatalf("installed: %v", list)
	}
	// A no at the prompt changes nothing either.
	out.Reset()
	if code := packRun(ctx, m, c, []string{"add", src}, &out, &errb, true, func(string) bool { return false }); code == 0 {
		t.Fatal("installed after a no")
	}
	out.Reset()
	if code := packRun(ctx, m, c, []string{"add", src}, &out, &errb, true, func(string) bool { return true }); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	// A remove with a flag it doesn't take is refused, and the pack stays.
	errb.Reset()
	if code := packRun(ctx, m, c, []string{"remove", "acme", "-y"}, &out, &errb, true, nil); code != 2 || !strings.Contains(errb.String(), "takes one pack name") {
		t.Errorf("remove acme -y: exit %d, %q", code, errb.String())
	}
	if list, _ := m.List(); len(list) != 1 {
		t.Errorf("the pack went: %v", list)
	}

	v, err := s.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, r := range v.Rows {
		rows[r[0]] = r[1]
	}
	if !strings.Contains(rows["pack.acme"], "1 route rule, 1 leaderboard") {
		t.Errorf("pack row: %q", rows["pack.acme"])
	}
	if e := v.Edit["pack.acme"]; e.Remove != "pack.acme" || e.Action == "" {
		t.Errorf("pack row edit: %+v", e)
	}
	if _, ok := rows["pack rule.acme.no free for clients"]; !ok {
		t.Errorf("the pack's rule isn't shown: %v", rows)
	}
	if _, ok := v.Edit["pack rule.acme.no free for clients"]; ok {
		t.Error("a pack's rule can be edited as if it were yours")
	}
	if _, ok := rows[packNew]; !ok {
		t.Error("no row to add a pack")
	}

	// x x removes it.
	if _, err := s.ConfigRemove(ctx, "pack.acme"); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.List(); len(list) != 0 {
		t.Fatalf("still installed: %v", list)
	}

	// Added from the tab: the fetch waits on a yes that names what was
	// shown.
	if _, err := s.ConfigSet(ctx, packNew, src); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Config(ctx)
	e, ok := v.Edit[packInstall+"acme)"]
	if !ok || e.Token == "" || !strings.Contains(e.Confirm, "no free for clients") {
		t.Fatalf("install row: %+v", e)
	}
	if _, err := s.ConfigSet(ctx, packInstall+"acme)", "yes"); err == nil {
		t.Error("a yes that doesn't name the fetch installed it")
	}
	if _, err := s.ConfigSet(ctx, packNew, src); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Config(ctx)
	e = v.Edit[packInstall+"acme)"]
	if _, err := s.ConfigSet(ctx, packInstall+"acme)", e.Token); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.List(); len(list) != 1 {
		t.Fatalf("not installed from the tab: %v", list)
	}
	if msg, err := s.ConfigSet(ctx, "pack.acme", "yes"); err != nil || !strings.Contains(msg, "up to date") {
		t.Errorf("update check: %q %v", msg, err)
	}
}

func TestSplitPackAdd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Packs", "acme")
	os.MkdirAll(dir, 0o755)
	for in, want := range map[string][2]string{
		"https://github.com/acme/pack":      {"https://github.com/acme/pack", ""},
		"https://github.com/acme/pack v1.2": {"https://github.com/acme/pack", "v1.2"},
		dir:                                 {dir, ""},
		dir + " release/v1":                 {dir, "release/v1"},
	} {
		if u, r := splitPackAdd(in); u != want[0] || r != want[1] {
			t.Errorf("%q: %q %q", in, u, r)
		}
	}
}

// A yes to one fetch never installs another fetch of the same pack, even
// at the same commit, from another branch.
func TestTheTabsYesNamesTheRef(t *testing.T) {
	src := packRepo(t, map[string]string{config.PackFile: "name = \"acme\"\n"})
	cmd := exec.Command("git", "branch", "other")
	cmd.Dir = src
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	if _, err := s.ConfigSet(ctx, packNew, src); err != nil {
		t.Fatal(err)
	}
	v, _ := s.Config(ctx)
	shown := v.Edit[packInstall+"acme)"].Token
	if _, err := s.ConfigSet(ctx, packNew, src+" other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, packInstall+"acme)", shown); err == nil {
		t.Error("the yes to the first fetch installed the second")
	}
}

// A pack add AFK can't take is still the command, so its mistake is
// reported: as a prompt, -y would start a CLI without a route card.
func TestAMistypedPackAddIsNotAPrompt(t *testing.T) {
	for _, argv := range [][]string{
		{"pack", "add", "file:///tmp/pack", "-y"},
		{"pack", "add", "https://example.com/p", "--bogus"},
		{"pack", "add", "git@host:p", "extra"},
		{"pack", "add", "me@host:p.git", "extra"},
		{"pack", "add", "/srv/packs/team", "extra"},
		{"pack", "add", "./mypack"},
	} {
		if !isPackCommand(argv) {
			t.Errorf("%q should be the pack command", argv)
		}
	}
	for _, argv := range [][]string{
		{"pack", "my", "bags", "for", "the", "trip"},
		{"pack", "add", "more", "tests", "to", "the", "parser"},
	} {
		if isPackCommand(argv) {
			t.Errorf("%q should stay a prompt", argv)
		}
	}
}

// Bare "afk pack" lists the packs; it used to slice argv[1:] on an
// empty list and panic.
func TestBarePackListsWithoutPanic(t *testing.T) {
	c := panelCore(t)
	m := newPanelSource(c, "").packManager()
	var out, errb bytes.Buffer
	if code := packRun(context.Background(), m, c, nil, &out, &errb, false, nil); code != 0 {
		t.Fatalf("bare afk pack: exit %d, %s", code, errb.String())
	}
}
