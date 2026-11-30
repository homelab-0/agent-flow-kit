package harness

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/progstat"
)

// mise puts a shim on PATH for every tool its config asks for, including
// "lazy" tools it has not downloaded yet: running the shim downloads the
// tool first (and, with auto_update, may upgrade it). Some Linux
// distributions ship a system mise config that asks for dozens of agent
// CLIs that way. So a mise shim alone says nothing about whether a CLI is
// here, and running one to ask for its version can install it.
//
// AFK never runs a shim to find out. It asks `mise ls --current --json`,
// which only reads, and counts a shim as installed only when a tool mise
// reports as installed holds an executable of that name.

// miseTool is one entry of `mise ls --current --json`.
type miseTool struct {
	Tool        string `json:"-"`
	Version     string `json:"version"`
	InstallPath string `json:"install_path"`
	Installed   bool   `json:"installed"`
}

// MiseInfo is what mise says about the tool that provides a CLI.
type MiseInfo struct {
	Tool    string // the tool's name in mise ("http:kiro-cli")
	Version string
	Bin     string // the real executable inside the tool's install folder
}

// miseList runs `mise ls --current --json`. Tests replace it.
var miseList = func(ctx context.Context, miseBin, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, miseBin, "ls", "--current", "--json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), quietMiseEnv...)
	cmd.Stdin = nil
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// quietMiseEnv keeps mise from installing, upgrading or going online
// while AFK only asks a CLI something (its version, its sign-in): a
// mise shim or command wrapper would otherwise download a lazy tool or
// run its auto_update first. It means nothing to a CLI mise doesn't run.
var quietMiseEnv = []string{
	"MISE_OFFLINE=1", "MISE_AUTO_INSTALL=0", "MISE_EXEC_AUTO_INSTALL=0",
	"MISE_NOT_FOUND_AUTO_INSTALL=0", "MISE_TASK_RUN_AUTO_INSTALL=0",
}

// QuietEnv is the environment for a command that only asks a CLI
// something: this process's own, with quietMiseEnv on top, and without a
// terminal's pane identity, so the CLI's hooks (Claude Code runs its
// SessionStart hooks even to list models) don't report into AFK's tab.
func QuietEnv() []string { return append(progstat.ScrubPane(os.Environ()), quietMiseEnv...) }

const miseCacheFor = 30 * time.Second

// miseCache holds mise's last answer for one machine (mise and home), and
// which tool provides each executable name, for 30 seconds.
var miseCache struct {
	mu    sync.Mutex
	key   string
	at    time.Time
	list  []miseTool
	asked bool // mise answered (list may still be empty)
	found map[string]MiseInfo
}

// miseTools is mise's list of current tools, asked at most once every 30
// seconds. hint is a mise to use when none is on PATH (what a shim
// links to). ok is false when there is no mise to ask or it didn't answer.
// It runs from the home folder, so the global and system configs count
// and a project's mise.toml (which may not be trusted) doesn't.
func miseTools(e Env, hint string) ([]miseTool, bool) {
	key := e.Home + "\x00" + e.Path
	miseCache.mu.Lock()
	defer miseCache.mu.Unlock()
	if miseCache.key == key && time.Since(miseCache.at) < miseCacheFor {
		return miseCache.list, miseCache.asked
	}
	var list []miseTool
	asked := false
	bin := miseBinary(e)
	if bin == "" {
		bin = hint
	}
	if bin == "" {
		// Nothing to ask; a later lookup through a shim may know
		// where mise is, so this isn't kept.
		return nil, false
	}
	{
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		dir := e.Home
		if dir == "" {
			dir = os.TempDir()
		}
		out, err := miseList(ctx, bin, dir)
		cancel()
		if err == nil {
			list = parseMiseList(out)
			asked = list != nil
		}
	}
	miseCache.key, miseCache.at, miseCache.list, miseCache.asked = key, time.Now(), list, asked
	miseCache.found = map[string]MiseInfo{}
	return list, asked
}

// resetMiseCache forgets mise's last answer (tests).
func resetMiseCache() {
	miseCache.mu.Lock()
	miseCache.key, miseCache.list, miseCache.asked, miseCache.found = "", nil, false, nil
	miseCache.mu.Unlock()
}

func parseMiseList(out []byte) []miseTool {
	var m map[string][]miseTool
	if json.Unmarshal(out, &m) != nil {
		return nil
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	list := []miseTool{}
	for _, n := range names {
		for _, t := range m[n] {
			t.Tool = n
			list = append(list, t)
		}
	}
	return list
}

// installsOnDisk lists every version folder under a mise installs folder
// as an installed tool. The tool's name is its folder's ("http-kiro-cli"),
// which is what mise names it on disk.
func installsOnDisk(dir string) []miseTool {
	tools, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	list := []miseTool{}
	for _, t := range tools {
		if !t.IsDir() || strings.HasPrefix(t.Name(), ".") {
			continue
		}
		vers, err := os.ReadDir(filepath.Join(dir, t.Name()))
		if err != nil {
			continue
		}
		for _, v := range vers {
			if v.Name() == "latest" || strings.HasPrefix(v.Name(), ".") {
				continue
			}
			p := filepath.Join(dir, t.Name(), v.Name())
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				list = append(list, miseTool{Tool: t.Name(), Version: v.Name(), InstallPath: p, Installed: true})
			}
		}
	}
	return list
}

// miseBinary finds mise itself: on PATH, else in the usual places.
func miseBinary(e Env) string {
	dirs := []string{}
	for _, d := range filepath.SplitList(e.Path) {
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	dirs = append(dirs, filepath.Join(e.Home, ".local/bin"), "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin")
	for _, d := range dirs {
		for _, n := range exeNames(e.OS, "mise") {
			p := filepath.Join(d, n)
			if isExecutable(e.OS, p) && isMiseExe(resolve(p)) {
				return p
			}
		}
	}
	return ""
}

func isMiseExe(p string) bool {
	b := strings.TrimSuffix(strings.ToLower(filepath.Base(p)), ".exe")
	return b == "mise"
}

// isMiseShim says whether p is mise standing in for a CLI: a shim (a
// file in mise's shims folder, linked to mise or a copy of it) or a
// command wrapper (any link to mise under another name). Running one can
// install or upgrade the tool behind it before it runs.
func isMiseShim(p string) bool {
	if isMiseExe(p) {
		return false
	}
	if isMiseExe(resolve(p)) {
		return true
	}
	dir := filepath.Dir(p)
	return filepath.Base(dir) == "shims" && strings.Contains(filepath.ToSlash(dir), "/mise/")
}

// MiseProvider says which tool mise installed bin from, when mise
// manages it: bin is a mise shim, a mise command wrapper, or lives in a
// mise installs folder. ok is false when mise has no installed tool that
// holds an executable named like bin; for a shim that means the CLI is
// not here (a lazy tool mise would download on first run).
func MiseProvider(e Env, bin string) (MiseInfo, bool) {
	slash := filepath.ToSlash(bin)
	res := filepath.ToSlash(resolve(bin))
	shim := isMiseShim(bin)
	if !shim && !strings.Contains(slash, "/mise/") && !strings.Contains(res, "/mise/") {
		return MiseInfo{}, false
	}
	name := filepath.Base(bin)
	if e.OS == "windows" {
		name = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(name), ".exe"), ".cmd"), ".bat")
	}
	hint := ""
	if r := resolve(bin); isMiseExe(r) {
		hint = r
	}
	tools, asked := miseTools(e, hint)
	if !asked {
		// No answer from mise: for a shim, the installs folder next to
		// the shims folder says what was downloaded.
		if !shim {
			return MiseInfo{}, false
		}
		if filepath.Base(filepath.Dir(bin)) != "shims" {
			// A command wrapper, with nothing to check it against:
			// it stays, as it was before AFK asked mise.
			return MiseInfo{Bin: slash}, true
		}
		tools = installsOnDisk(filepath.Join(filepath.Dir(filepath.Dir(bin)), "installs"))
		// Which of several downloaded versions the shim would run
		// depends on config this can't read, so the version stays
		// unknown.
		// The folder's name isn't mise's name for the tool either
		// ("http-kiro-cli" for "http:kiro-cli"), so no update command
		// is made from it.
		mi, ok := provider(e.OS, tools, name, "", "", true)
		mi.Version, mi.Tool = "", ""
		return mi, ok
	}
	miseCache.mu.Lock()
	hit, seen := miseCache.found[slash]
	miseCache.mu.Unlock()
	if seen {
		return hit, hit.Tool != ""
	}
	mi, ok := provider(e.OS, tools, name, slash, res, shim)
	miseCache.mu.Lock()
	// Only into the answer this was worked out from.
	if miseCache.found != nil && miseCache.key == e.Home+"\x00"+e.Path {
		miseCache.found[slash] = mi
	}
	miseCache.mu.Unlock()
	return mi, ok
}

// provider finds the installed tool that provides name: the one whose
// install folder holds slash or res, else, for a shim or wrapper only,
// one whose name matches the CLI's (searched deeply), else any tool with
// it in a usual bin folder. An ordinary file is mise's only when it is
// inside an install folder.
func provider(goos string, tools []miseTool, name, slash, res string, shim bool) (MiseInfo, bool) {
	for _, t := range tools {
		if t.Installed && t.InstallPath != "" && (inside(goos, slash, t.InstallPath) || inside(goos, res, t.InstallPath)) {
			return MiseInfo{Tool: t.Tool, Version: t.Version, Bin: slash}, true
		}
	}
	if !shim {
		return MiseInfo{}, false
	}
	for _, deep := range []bool{true, false} {
		for _, t := range tools {
			if !t.Installed || t.InstallPath == "" || deep != namesCLI(t.Tool, name) {
				continue
			}
			if real := findExe(goos, t.InstallPath, name, deep); real != "" {
				// A CLI npm put under mise's node is not node: node's
				// version is not the CLI's.
				v := t.Version
				if runtimes[t.Tool] {
					v = ""
				}
				return MiseInfo{Tool: t.Tool, Version: v, Bin: real}, true
			}
		}
	}
	return MiseInfo{}, false
}

// namesCLI says whether a mise tool's name is about the CLI called name:
// "qwen" for qwen, "http:kiro-cli" for kiro-cli, "cursor-agent".
func namesCLI(tool, name string) bool {
	t := strings.ToLower(tool)
	if i := strings.LastIndexAny(t, ":/"); i >= 0 {
		t = t[i+1:]
	}
	n := strings.ToLower(name)
	return t == n || strings.HasPrefix(t, n+"-") || strings.HasPrefix(n, t+"-")
}

// runtimes are mise tools that host other CLIs (npm -g under mise's
// node): a CLI found in one is not the runtime, and upgrading the
// runtime is not how the CLI updates.
var runtimes = map[string]bool{"node": true, "bun": true, "deno": true, "python": true, "go": true, "ruby": true, "java": true, "rust": true}

func inside(goos, p, dir string) bool {
	dir = strings.TrimSuffix(filepath.ToSlash(dir), "/")
	if dir == "" || p == "" {
		return false
	}
	if goos == "windows" {
		return len(p) > len(dir) && strings.EqualFold(p[:len(dir)+1], dir+"/")
	}
	return strings.HasPrefix(p, dir+"/")
}

// binDirs are where mise tools keep their executables, relative to the
// tool's install folder.
var binDirs = []string{"", "bin", ".mise-bins", "node_modules/.bin"}

// findExe looks for an executable named name in a tool's install folder:
// the usual places first, then, when deep, up to three folders down
// (node_modules skipped: it is huge and its .bin was already looked at).
func findExe(goos, root, name string, deep bool) string {
	for _, d := range binDirs {
		for _, n := range exeNames(goos, name) {
			if p := filepath.Join(root, d, n); isExecutable(goos, p) {
				return p
			}
		}
	}
	if !deep {
		return ""
	}
	found := ""
	base := strings.Count(filepath.ToSlash(filepath.Clean(root)), "/")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return fs.SkipDir
		}
		depth := strings.Count(filepath.ToSlash(p), "/") - base
		if d.IsDir() {
			if p != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") || depth > 3) {
				return fs.SkipDir
			}
			return nil
		}
		for _, n := range exeNames(goos, name) {
			if d.Name() == n && isExecutable(goos, p) {
				found = p
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}
