package serve

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

var claudeProjectKey = regexp.MustCompile(`[^A-Za-z0-9]`)

// dropClaudeLeftovers removes the folder Claude Code makes for a project
// under its config folder (projects/<the path, with every other character
// a dash>) when a run in the throwaway folder dir left nothing in it but
// empty folders: Claude makes projects/<key>/memory even with session
// persistence off. A folder holding any file is left alone.
func dropClaudeLeftovers(home string, getenv func(string) string, dirs ...string) {
	// Claude's own config folder, and the ones AFK gives it for gateway
	// and local routes.
	var confs []string
	if getenv != nil && getenv("CLAUDE_CONFIG_DIR") != "" {
		confs = append(confs, getenv("CLAUDE_CONFIG_DIR"))
	} else if home != "" {
		confs = append(confs, filepath.Join(home, ".claude"))
	}
	if home != "" {
		st := statedir.Dir(home, getenv)
		confs = append(confs, filepath.Join(st, "gateway-claude"), filepath.Join(st, "local-claude"))
	}
	for _, conf := range confs {
		for _, d := range dirs {
			if d == "" {
				continue
			}
			p := filepath.Join(conf, "projects", claudeProjectKey.ReplaceAllString(d, "-"))
			if onlyEmptyDirs(p) {
				_ = os.RemoveAll(p)
			}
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
