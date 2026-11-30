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
	// ls never installs; these keep it that way if a mise version
	// thinks otherwise.
	cmd.Env = append(os.Environ(), "MISE_AUTO_INSTALL=0", "MISE_EXEC_AUTO_INSTALL=0", "MISE_NOT_FOUND_AUTO_INSTALL=0", "MISE_YES=0")
	cmd.Stdin = nil
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

const miseCacheFor = 30 * time.Second

var miseCache struct {
	mu   sync.Mutex
	key  string
	at   time.Time
	list []miseTool
}

// miseTools is mise's list of current tools, asked at most once every
// 30 seconds. With no mise to ask, or no answer, it reads the installs
// folder next to shimDir instead (when given): each version folder there
// is a tool mise downloaded.
func miseTools(e Env, shimDir string) []miseTool {
	bin := miseBinary(e, shimDir)
	key := bin + "\x00" + e.Home + "\x00" + shimDir
	miseCache.mu.Lock()
	defer miseCache.mu.Unlock()
	if miseCache.key == key && time.Since(miseCache.at) < miseCacheFor {
		return miseCache.list
	}
	var list []miseTool
	if bin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		dir := e.Home
		if dir == "" {
			dir = os.TempDir()
		}
		out, err := miseList(ctx, bin, dir)
		cancel()
		if err == nil {
			list = parseMiseList(out)
		}
	}
	if list == nil && shimDir != "" {
		list = installsOnDisk(filepath.Join(filepath.Dir(shimDir), "installs"))
	}
	miseCache.key, miseCache.at, miseCache.list = key, time.Now(), list
	return list
}

// resetMiseCache forgets mise's last answer (tests).
func resetMiseCache() {
	miseCache.mu.Lock()
	miseCache.key, miseCache.list = "", nil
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

// miseBinary finds mise itself: what a shim in shimDir points at, else
// mise on PATH or in the usual places.
func miseBinary(e Env, shimDir string) string {
	if shimDir != "" {
		if ents, err := os.ReadDir(shimDir); err == nil {
			for _, ent := range ents {
				r := resolve(filepath.Join(shimDir, ent.Name()))
				if isMiseExe(r) && isExecutable(e.OS, r) {
					return r
				}
			}
		}
	}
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
			if isExecutable(e.OS, p) {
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

// isMiseShim says whether p is a mise shim: a file in a folder named
// shims that is mise itself (a link to it, a copy, or a script that runs
// it).
func isMiseShim(p string) bool {
	dir := filepath.Dir(p)
	if filepath.Base(dir) != "shims" {
		return false
	}
	if isMiseExe(resolve(p)) {
		return true
	}
	return strings.Contains(filepath.ToSlash(dir), "/mise/")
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
	if !shim && !strings.Contains(slash, "/mise/") && !strings.Contains(res, "/mise/") && !isMiseExe(res) {
		return MiseInfo{}, false
	}
	shimDir := ""
	if shim {
		shimDir = filepath.Dir(bin)
	}
	name := filepath.Base(bin)
	if e.OS == "windows" {
		name = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".cmd"), ".bat")
	}
	tools := miseTools(e, shimDir)
	// A path inside an install folder names its tool outright.
	for _, t := range tools {
		if t.Installed && t.InstallPath != "" && (inside(slash, t.InstallPath) || inside(res, t.InstallPath)) {
			return MiseInfo{Tool: t.Tool, Version: t.Version, Bin: bin}, true
		}
	}
	for _, t := range tools {
		if !t.Installed || t.InstallPath == "" {
			continue
		}
		if real := findExe(e.OS, t.InstallPath, name); real != "" {
			return MiseInfo{Tool: t.Tool, Version: t.Version, Bin: real}, true
		}
	}
	return MiseInfo{}, false
}

func inside(p, dir string) bool {
	dir = strings.TrimSuffix(filepath.ToSlash(dir), "/")
	return dir != "" && strings.HasPrefix(p, dir+"/")
}

// binDirs are where mise tools keep their executables, relative to the
// tool's install folder.
var binDirs = []string{"", "bin", ".mise-bins", "node_modules/.bin"}

// findExe looks for an executable named name in a tool's install folder:
// the usual places first, then up to three folders down (node_modules
// skipped, it is huge and its .bin was already looked at).
func findExe(goos, root, name string) string {
	for _, d := range binDirs {
		for _, n := range exeNames(goos, name) {
			if p := filepath.Join(root, d, n); isExecutable(goos, p) {
				return p
			}
		}
	}
	found := ""
	base := strings.Count(filepath.ToSlash(filepath.Clean(root)), "/")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return fs.SkipDir
		}
		depth := strings.Count(filepath.ToSlash(p), "/") - base
		if d.IsDir() {
			if p != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") || depth >= 3) {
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
