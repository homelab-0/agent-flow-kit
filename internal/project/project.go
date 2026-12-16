// Package project recognizes local test conventions without running
// tools. Only fixed labels and preset IDs are displayed.
package project

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
	"github.com/pelletier/go-toml/v2"
)

type Info struct {
	Git    bool
	Above  bool
	Suites []Suite
}

type Suite struct {
	Name, Marker, Preset, Blocked string
	LevelsUp                      int
	// An exact relative name for validating filename-based discovery.
	// Private to this process. Never display it or include it in a prompt.
	testFile string
}

func (s Suite) String() string { return s.Name + " · " + s.Marker }

// Matches checks the original evidence directly. A fresh export may have
// a different directory order from the one sampled during discovery.
func (s Suite) Matches(dir, root string) bool {
	return slices.Contains(inspect(dir, root, s).Suites, s)
}

// Inspect starts at the launch directory. Never combine a nested
// package with the parent project's tests. Empty root means no Git repo.
func Inspect(dir, root string) Info { return inspect(dir, root, Suite{}) }

func inspect(dir, root string, want Suite) Info {
	var p Info
	if root == "" {
		return p
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return p
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return p
	}
	p.Git = true
	for depth := 0; depth < 16; depth++ {
		p.Above = depth > 0
		name := ""
		if depth == want.LevelsUp {
			name = want.testFile
		}
		p.Suites = at(dir, name)
		for i := range p.Suites {
			p.Suites[i].LevelsUp = depth
		}
		if len(p.Suites) > 0 || dir == root {
			break
		}
		dir = filepath.Dir(dir)
	}
	return p
}

func regular(dir, name string) bool {
	fi, err := os.Lstat(filepath.Join(dir, name))
	return err == nil && fi.Mode().IsRegular()
}

// Only inspect small regular manifests. Do not follow a link or read
// through a substituted file. Cap the read even if it grows.
func manifest(dir, name string) []byte {
	const limit = 128 << 10
	root, err := os.OpenRoot(dir + string(filepath.Separator) + ".")
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil
	}
	f, err := statefile.OpenRegular(root, name, info)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return nil
	}
	return b
}

func at(dir, expected string) []Suite {
	var out []Suite
	add := func(name, marker, preset, block string) {
		out = append(out, Suite{Name: name, Marker: marker, Preset: preset, Blocked: block})
	}
	if regular(dir, "go.mod") {
		add("Go", "go.mod", "go", "")
	} else if regular(dir, "go.work") {
		add("Go", "go.work", "", "Open a module folder to check it.")
	}
	if regular(dir, "package.json") {
		var pkg map[string]json.RawMessage
		var scripts map[string]json.RawMessage
		var test string
		switch {
		case json.Unmarshal(manifest(dir, "package.json"), &pkg) != nil || pkg == nil:
			add("Node", "package.json", "", "Cannot read a small valid package.json.")
		case json.Unmarshal(pkg["scripts"], &scripts) != nil || json.Unmarshal(scripts["test"], &test) != nil || strings.TrimSpace(test) == "":
			add("Node", "package.json", "", "No npm test script found.")
		case strings.Contains(strings.ToLower(test), "no test specified"):
			add("Node", "package.json", "", "The npm test script looks like a placeholder.")
		default:
			add("Node", "package.json · scripts.test", "npm", "")
		}
	}
	if regular(dir, "Cargo.toml") {
		block := ""
		if !regular(dir, "Cargo.lock") {
			block = "No Cargo.lock here for locked tests."
		}
		add("Rust", "Cargo.toml", "rust", block)
	}
	byName := func() bool {
		name := pytestName(dir, expected)
		if name == "" {
			return false
		}
		add("Python", "pytest-style file names", "python", "")
		out[len(out)-1].testFile = name
		return true
	}
	switch {
	case regular(dir, "pytest.ini"):
		add("Python", "pytest.ini", "python", "")
	case regular(dir, "conftest.py"):
		add("Python", "conftest.py", "python", "")
	case regular(dir, "pyproject.toml"):
		var data struct {
			Tool struct {
				Pytest map[string]any `toml:"pytest"`
			} `toml:"tool"`
		}
		if toml.Unmarshal(manifest(dir, "pyproject.toml"), &data) == nil && data.Tool.Pytest != nil {
			add("Python", "pyproject.toml · tool.pytest", "python", "")
		} else if !byName() {
			add("Python", "pyproject.toml", "", "No pytest convention found.")
		}
	default:
		byName()
	}
	return out
}

// Look only at the first few entries of the folder and tests/. Never
// walk the tree, read test bodies or print names supplied by a project.
func pytestName(dir, expected string) string {
	if expected != "" {
		parent := filepath.Dir(expected)
		if fi, err := os.Lstat(filepath.Join(dir, parent)); err == nil && fi.IsDir() && regular(dir, expected) {
			return expected
		}
		return ""
	}
	for _, folder := range []string{dir, filepath.Join(dir, "tests")} {
		fi, err := os.Lstat(folder)
		if err != nil || !fi.IsDir() {
			continue
		}
		// A trailing /. requires a directory even if the name was swapped.
		f, err := os.Open(folder + string(filepath.Separator) + ".")
		if err != nil {
			continue
		}
		if actual, err := f.Stat(); err != nil || !os.SameFile(actual, fi) {
			f.Close()
			continue
		}
		entries, _ := f.ReadDir(128)
		f.Close()
		for _, e := range entries {
			n := e.Name()
			if (strings.HasPrefix(n, "test_") && strings.HasSuffix(n, ".py") || strings.HasSuffix(n, "_test.py")) && regular(folder, n) {
				if folder == dir {
					return n
				}
				return filepath.Join("tests", n)
			}
		}
	}
	return ""
}

// CheckTools checks PATH only when the user opens the panel. It cannot
// predict whether dependencies will be present in a clean copy.
func (p *Info) CheckTools() {
	for i, s := range p.Suites {
		if s.Blocked != "" {
			continue
		}
		tool := s.Preset
		if tool == "rust" {
			tool = "cargo"
		}
		if _, err := exec.LookPath(tool); err != nil {
			p.Suites[i].Blocked = tool + " not found on PATH."
		}
	}
}
