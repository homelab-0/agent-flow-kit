package serve

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

var claudeProjectKey = regexp.MustCompile(`[^A-Za-z0-9]`)

// dropClaudeLeftovers removes the folder Claude Code makes for a project
// under its config folder (projects/<the path, with every other character
// a dash>) when a run in the throwaway folder dir left nothing in it but
// empty folders: Claude makes projects/<key>/memory even with session
// persistence off. A folder holding any file is left alone.
func dropClaudeLeftovers(home string, getenv func(string) string, dirs ...string) {
	conf := ""
	if getenv != nil {
		conf = getenv("CLAUDE_CONFIG_DIR")
	}
	if conf == "" {
		if home == "" {
			return
		}
		conf = filepath.Join(home, ".claude")
	}
	seen := map[string]bool{}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		key := claudeProjectKey.ReplaceAllString(d, "-")
		if seen[key] {
			continue
		}
		seen[key] = true
		p := filepath.Join(conf, "projects", key)
		if onlyEmptyDirs(p) {
			_ = os.RemoveAll(p)
		}
	}
}

// onlyEmptyDirs is whether p is a folder whose tree holds no file (and no
// link or anything else that isn't a folder).
func onlyEmptyDirs(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() {
		return false
	}
	clean := true
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			clean = false
			return fs.SkipAll
		}
		return nil
	})
	return clean
}
