package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/selfupdate"
)

// afkPackage is AFK's own npm package, and afkModule what go install
// builds it from.
const (
	afkPackage = "@homelab0/afk"
	afkModule  = "github.com/homelab-0/agent-flow-kit/cmd/afk"
)

const updateHelp = `Usage: afk update [--check] [-y] [--dry-run]

Updates afk itself, the way it was installed: the install script, npm,
bun, pnpm, mise, Homebrew or go install. It shows what it will do first
and asks once; -y skips the question.

An afk from the install script is replaced by AFK itself: it downloads
the release archive from GitHub and checks it against the release's
SHA-256 checksums, and against the cosign signature when cosign is
installed.

  --check     say whether a newer afk is out, and change nothing
  --dry-run   show the command, and run nothing

To update an agent CLI, use: afk harness update <name>
`

// isUpdateCommand says whether argv is "afk update" and not a prompt that
// starts with the word (afk update the README).
func isUpdateCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "update" {
		return false
	}
	for _, a := range argv[1:] {
		switch a {
		case "--check", "-y", "--yes", "--dry-run", "-h", "--help", "help":
		default:
			return false
		}
	}
	return true
}

// selfInstall works out how this afk was installed from where its
// executable lives: the method, and what to run for a version ("" when
// AFK can't update it itself, with why in note).
func selfInstall(exe, resolved, home string) (method string, command func(v string) []string, note string) {
	paths := []string{filepath.ToSlash(exe), filepath.ToSlash(resolved)}
	has := func(sub string) bool {
		for _, p := range paths {
			if strings.Contains(p, sub) {
				return true
			}
		}
		return false
	}
	gobin := filepath.ToSlash(filepath.Join(home, "go", "bin")) + "/"
	switch {
	case has("/_npx/"):
		return "npx", nil, "this afk was started with npx, which keeps its own copy. Run: npx " + afkPackage + "@latest"
	case has("/installs/npm-homelab0-afk/"):
		// mise's npm backend, wherever its data folder is. mise upgrade
		// stays inside the version the config asks for, so an afk set to
		// an exact version never moves. mise use -g sets your global mise
		// config to the new version and installs it; a project's own
		// mise.toml that pins afk keeps its version there.
		return "mise", func(v string) []string { return []string{"mise", "use", "-g", "npm:" + afkPackage + "@" + v} }, ""
	case has("/mise/installs/go/"):
		// go install with mise's Go: which Go (and so which bin folder)
		// a go install now lands in depends on the folder it runs from,
		// so AFK says what to run instead of guessing.
		return "go", nil, "this afk was built with go install under a Go that mise manages. From the folder you installed it in, run: go install " + afkModule + "@latest"
	case has("/mise/installs/") && !has("/node_modules/"):
		// Another mise backend (github, ubi, aqua): AFK doesn't know
		// which tool name it was installed as. npm under mise's Node
		// falls through to npm below.
		return "mise", nil, "this afk was installed with a mise backend AFK can't update itself. Update it with mise, for example: mise use -g <tool>@latest"
	case has("/.bun/"):
		return "bun", func(v string) []string { return []string{"bun", "add", "-g", afkPackage + "@" + v} }, ""
	case has("/pnpm/"):
		return "pnpm", func(v string) []string { return []string{"pnpm", "add", "-g", afkPackage + "@" + v} }, ""
	case has("/mise/installs/node/") && nodePrefix(resolved) != "":
		// npm with a Node that mise manages: the npm on PATH may be
		// another Node's, so the install names this one's prefix.
		prefix := nodePrefix(resolved)
		return "npm", func(v string) []string {
			return []string{"npm", "install", "-g", "--prefix", prefix, afkPackage + "@" + v}
		}, ""
	case has("/node_modules/"):
		return "npm", func(v string) []string { return []string{"npm", "install", "-g", afkPackage + "@" + v} }, ""
	case has("/Cellar/") || has("/Caskroom/"):
		return "Homebrew", func(string) []string { return []string{"brew", "upgrade", "afk"} }, ""
	case has("/scoop/apps/"):
		// Scoop won't update an app while it is running, and afk would
		// be running it.
		return "Scoop", nil, "this afk was installed with Scoop, which can't update an app that is running. Close afk and run: scoop update afk"
	case home != "" && has(gobin):
		return "go", func(v string) []string { return []string{"go", "install", afkModule + "@v" + v} }, ""
	}
	for _, sys := range []string{"/usr/bin/", "/usr/sbin/", "/bin/", "/sbin/", "/usr/lib/", "/usr/libexec/", "/nix/store/"} {
		for _, p := range paths {
			if strings.HasPrefix(p, sys) {
				return "a system package", nil, "this afk is in " + strings.TrimSuffix(sys, "/") + ", which your system's package manager looks after. Update it there"
			}
		}
	}
	return "self-managed", nil, "this afk wasn't installed with the install script, npm, bun, pnpm, Homebrew or go install, so AFK can't replace it. Get the new one from " + selfupdate.Repo + "/releases, or install it with: npm install -g " + afkPackage
}

// viaNpm says whether npm is where an install method's releases come
// from. Every other method reads the newest version from GitHub, so an
// afk from the install script or go install needs no npm.
func viaNpm(method string) bool {
	switch method {
	case "npm", "bun", "pnpm", "npx", "mise":
		return true
	}
	return false
}

// selfPaths is this executable as started and with links followed.
func selfPaths() (exe, resolved string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	resolved, err = filepath.EvalSymlinks(exe)
	if err != nil {
		resolved = exe
	}
	return exe, resolved
}

// updateCmd is `afk update`.
func updateCmd(argv []string, stdout, stderr io.Writer) int {
	info, ok := debug.ReadBuildInfo()
	have, _, _ := buildVersion(info, ok)
	exe, resolved := selfPaths()
	home, _ := os.UserHomeDir()
	return selfUpdate(hostOps(), have, exe, resolved, home, argv, stdout, stderr)
}

func selfUpdate(o hops, have, exe, resolved, home string, argv []string, stdout, stderr io.Writer) int {
	var check, yes, dry bool
	for _, a := range argv {
		switch a {
		case "--check":
			check = true
		case "-y", "--yes":
			yes = true
		case "--dry-run":
			dry = true
		default:
			fmt.Fprint(stdout, updateHelp)
			return 0
		}
	}
	ctx := context.Background()
	method, command, note := selfInstall(exe, resolved, home)
	// The install script leaves its receipt in $XDG_STATE_HOME/afk (or
	// ~/.local/state/afk): AFK_STATE_DIR moves AFK's own state, not that.
	state := statedir.Dir(home, func(k string) string {
		if k == "AFK_STATE_DIR" {
			return ""
		}
		return o.env.Getenv(k)
	})
	script := selfupdate.ByScript(state, exe, resolved)
	switch {
	case script:
		method, command, note = "the install script", nil, ""
	case method == "self-managed" && selfupdate.Replaced(state, exe, resolved):
		note = "the install script put an afk here, and this isn't that file any more: something else was put in its place, so AFK won't replace it. To have afk update look after it again, run the install script again (see " + selfupdate.Repo + "#install)"
	}
	var newest string
	if viaNpm(method) {
		in, err := npmVersion(ctx, o, afkPackage, "latest")
		if err != nil {
			fmt.Fprintln(stderr, "afk update: couldn't look up the newest afk:", err)
			return 1
		}
		newest = in.Version
	} else {
		v, err := o.releases.Latest(ctx)
		if err != nil {
			fmt.Fprintln(stderr, "afk update: couldn't look up the newest afk:", err)
			return 1
		}
		newest = v
	}
	latest, okL := versionOf(plainVersion, newest)
	cur, okC := versionOf(anyVersion, have)
	if okL && okC && !versionLess(cur, latest) {
		fmt.Fprintf(stdout, "afk %s is the newest.\n", strings.TrimPrefix(have, "v"))
		return 0
	}
	if viaNpm(method) && command != nil && !script {
		if plat, ok := npmPlatformPackage(runtime.GOOS, runtime.GOARCH); ok && !npmServes(ctx, o, plat, newest) {
			// npm lists a version before every mirror serves its files.
			// The wrapper alone would install, and afk would then find
			// its platform package missing.
			fmt.Fprintf(stdout, "afk %s is out, but npm isn't serving %s@%s yet. Try again in a few minutes.\n", newest, plat, newest)
			if check {
				return 0
			}
			if !dry {
				fmt.Fprintln(stdout, "Nothing was changed.")
				return 1
			}
		}
	}
	fmt.Fprintf(stdout, "afk %s is out; this is %s.\n", newest, strings.TrimPrefix(have, "v"))
	if check {
		return 0
	}
	if script {
		return scriptUpdate(ctx, o, newest, state, exe, resolved, yes, dry, stdout, stderr)
	}
	if command == nil {
		fmt.Fprintln(stderr, "afk update: "+note)
		return 1
	}
	cmd := command(newest)
	fmt.Fprintf(stdout, "It was installed with %s, so afk update will run:\n  %s\n", method, strings.Join(cmd, " "))
	if dry {
		fmt.Fprintln(stdout, "(dry run: nothing was run)")
		return 0
	}
	if !yes {
		if !o.isTTY {
			fmt.Fprintln(stderr, "afk update: nobody to ask here; run it again with -y to go ahead")
			return 2
		}
		if !o.confirm("Go ahead?") {
			fmt.Fprintln(stdout, "Nothing was changed.")
			return 1
		}
	}
	out, code, err := o.run(ctx, cmd)
	if err != nil || code != 0 {
		if why, ok := miseRefusal(out); method == "mise" && err == nil && ok {
			return miseRefused(ctx, o, why, newest, yes, stdout, stderr)
		}
		failed(stderr, cmd, out, code, err)
		return 1
	}
	if !pinsVersion(method) {
		// Homebrew installs what its own index has, which can trail the
		// release for a while, and it says so itself (exit 0 with "already
		// installed"), so the end of what it printed is shown: the start
		// is its own auto-update.
		if said := lastLines(out, 6, 1024); said != "" {
			fmt.Fprintln(stdout, said)
		}
		fmt.Fprintf(stdout, "%s finished. Start afk again; afk version shows what %s installed.\n", strings.Join(cmd, " "), method)
		return 0
	}
	if method == "mise" {
		return miseAfter(ctx, o, out, newest, stdout)
	}
	fmt.Fprintf(stdout, "Updated to afk %s. Start afk again to use it.\n", newest)
	return 0
}

// lastLines is the last n lines of a command's output that have
// something on them, one per line, and no more than max bytes of them.
func lastLines(b []byte, n, max int) string {
	var kept []string
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0 && len(kept) < n; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			kept = append([]string{l}, kept...)
		}
	}
	s := strings.Join(kept, "\n")
	if len(s) > max {
		// The end is what says how it went. The cut lands on a whole
		// character.
		s = strings.ToValidUTF8(s[len(s)-max:], "")
		s = "..." + s
	}
	return s
}

// pinsVersion says whether an install method's command names the version
// it installs. Homebrew takes its from its own index.
func pinsVersion(method string) bool {
	return method != "Homebrew"
}

// scriptUpdate replaces an afk the install script put in place: it
// downloads the release archive, checks it and renames the new binary
// over the old one.
func scriptUpdate(ctx context.Context, o hops, version, state, exe, resolved string, yes, dry bool, stdout, stderr io.Writer) int {
	target := resolved
	if target == "" {
		target = exe
	}
	url, err := o.releases.ArchiveURL(version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		fmt.Fprintln(stderr, "afk update:", err)
		return 1
	}
	cosign := o.look != nil
	if cosign {
		_, err := o.look("cosign")
		cosign = err == nil
	}
	fmt.Fprintf(stdout, "It was installed with the install script, so afk update will download\n  %s\n", url)
	if cosign {
		fmt.Fprintf(stdout, "check it against the release's SHA-256 checksums and their cosign signature, and replace %s.\n", target)
	} else {
		fmt.Fprintf(stdout, "check it against the release's SHA-256 checksums, and replace %s.\n", target)
	}
	if dry {
		fmt.Fprintln(stdout, "(dry run: nothing was downloaded)")
		return 0
	}
	if !yes {
		if !o.isTTY {
			fmt.Fprintln(stderr, "afk update: nobody to ask here; run it again with -y to go ahead")
			return 2
		}
		if !o.confirm("Go ahead?") {
			fmt.Fprintln(stdout, "Nothing was changed.")
			return 1
		}
	}
	rel, err := o.releases.Fetch(ctx, version, runtime.GOOS, runtime.GOARCH)
	if errors.Is(err, selfupdate.ErrNotPublished) {
		fmt.Fprintf(stderr, "afk update: afk %s was just released and its files aren't up yet. Try again in a few minutes. Nothing was changed.\n", version)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "afk update: %v. Nothing was changed.\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Checked %s against %s (SHA-256).\n", rel.Archive, rel.ChecksumsName)
	if cosign {
		if err := verifyBundle(ctx, o, rel); err != nil {
			fmt.Fprintf(stderr, "afk update: %v. Nothing was changed.\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Verified the signature on %s with cosign.\n", rel.ChecksumsName)
	} else {
		fmt.Fprintf(stdout, "cosign isn't installed, so the signature on %s wasn't checked.\n", rel.ChecksumsName)
	}
	if err := selfupdate.Replace(target, rel.Binary); err != nil {
		fmt.Fprintf(stderr, "afk update: couldn't replace %s: %v. Nothing was changed.\n", target, err)
		return 1
	}
	fmt.Fprintf(stdout, "Updated to afk %s. Start afk again to use it.\n", version)
	// The receipt names the binary it claims by its SHA-256, so it is
	// brought up to date with the one just written.
	if err := selfupdate.WriteReceipt(state, target, rel.Binary); err != nil {
		fmt.Fprintf(stderr, "afk update: afk is updated, but the install script's receipt couldn't be rewritten (%v), so the next afk update won't know this afk is the script's. Run the install script again to put that right.\n", err)
		return 3
	}
	return 0
}

// verifyBundle has cosign check that the release's checksums file was
// signed by this repository's release workflow.
func verifyBundle(ctx context.Context, o hops, rel selfupdate.Release) error {
	if rel.BundleErr != nil {
		return fmt.Errorf("the cosign signature for %s couldn't be downloaded, so it wasn't verified (%v)", rel.ChecksumsName, rel.BundleErr)
	}
	if len(rel.Bundle) == 0 {
		return fmt.Errorf("the release has no cosign signature for %s to verify", rel.ChecksumsName)
	}
	dir, err := os.MkdirTemp("", "afk-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	sums := filepath.Join(dir, rel.ChecksumsName)
	bundle := sums + ".sigstore.json"
	if err := os.WriteFile(sums, rel.Checksums, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(bundle, rel.Bundle, 0o600); err != nil {
		return err
	}
	out, code, err := o.run(ctx, []string{"cosign", "verify-blob", "--bundle", bundle,
		"--certificate-identity-regexp", selfupdate.Identity,
		"--certificate-oidc-issuer", selfupdate.Issuer, sums})
	if err != nil || code != 0 {
		why := strings.TrimSpace(firstLines(out, 6))
		if why == "" && err != nil {
			why = err.Error()
		}
		if why == "" {
			return fmt.Errorf("cosign couldn't verify that %s was signed by AFK's release workflow (it exited %d and said nothing)", rel.ChecksumsName, code)
		}
		return fmt.Errorf("cosign couldn't verify that %s was signed by AFK's release workflow. It said: %s", rel.ChecksumsName, strings.TrimSuffix(why, "."))
	}
	return nil
}

// miseAfter reports a mise update: what mise warned about (a config of
// its own that outranks the global one, say), and whether mise now
// resolves afk to the new version outside any project.
func miseAfter(ctx context.Context, o hops, out []byte, newest string, stdout io.Writer) int {
	for _, l := range strings.Split(string(out), "\n") {
		if t := strings.TrimSpace(l); strings.Contains(t, "WARN") || strings.Contains(t, "overrides") {
			fmt.Fprintln(stdout, t)
		}
	}
	cur, code, err := o.run(ctx, []string{"mise", "current", "npm:" + afkPackage})
	now := miseVersion(cur)
	if err == nil && code == 0 && now != "" && now != newest {
		fmt.Fprintf(stdout, "mise installed afk %s and set it in its global config, but still picks afk %s: another mise config outranks the global one (see what mise said above, or run: mise current npm:%s).\n", newest, now, afkPackage)
		return 1
	}
	fmt.Fprintf(stdout, "Updated to afk %s. Start afk again to use it.\n", newest)
	fmt.Fprintln(stdout, "mise's global config now pins afk to that version, so afk update moves it from here on (mise upgrade alone won't). A project whose own mise.toml pins afk keeps the version it pins.")
	return 0
}

// nodePrefix is npm's global prefix for an afk inside a Node install:
// the folder above lib/node_modules (node_modules on Windows).
func nodePrefix(resolved string) string {
	p := filepath.ToSlash(resolved)
	for _, mark := range []string{"/lib/node_modules/", "/node_modules/"} {
		if i := strings.Index(p, mark); i > 0 {
			return filepath.FromSlash(p[:i])
		}
	}
	return ""
}

// miseVersion is the version on mise current's output: the first line
// whose first word is a version (mise may warn first), or "".
func miseVersion(out []byte) string {
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) > 0 {
			if _, ok := versionOf(plainVersion, f[0]); ok {
				return f[0]
			}
		}
	}
	return ""
}

// npmPlatformPackage is the npm package that holds afk's binary for this
// OS and architecture.
func npmPlatformPackage(goos, goarch string) (string, bool) {
	osName := map[string]string{"linux": "linux", "darwin": "darwin", "windows": "win32"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if osName == "" || arch == "" {
		return "", false
	}
	return afkPackage + "-" + osName + "-" + arch, true
}

// npmServes says whether npm hands out pkg@version's files yet. Only a
// clear no (npm doesn't know the version, or its tarball is a 404) is
// false: anything AFK can't tell, such as a registry that wants a
// sign-in for a HEAD request, leaves the update to go ahead.
func npmServes(ctx context.Context, o hops, pkg, version string) bool {
	out, code, err := o.run(ctx, []string{"npm", "view", pkg + "@" + version, "dist.tarball", "--json"})
	if err != nil {
		return true
	}
	if code != 0 {
		return !bytes.Contains(out, []byte("E404"))
	}
	var url string
	if i := bytes.IndexByte(out, '"'); i >= 0 {
		out = out[i:]
	}
	if json.Unmarshal(bytes.TrimSpace(out), &url) != nil || url == "" || o.head == nil {
		return true
	}
	status, err := o.head(ctx, url)
	return err != nil || status != http.StatusNotFound
}
