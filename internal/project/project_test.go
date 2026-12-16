package project

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		name = filepath.Join(root, name)
		if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestNearestProject(t *testing.T) {
	root := fixture(t, map[string]string{"go.mod": "module app", "web/package.json": `{"scripts":{"test":"echo PRIVATE_SCRIPT"}}`, "web/src/main.js": "", "other/code.go": ""})
	for _, tc := range []struct {
		folder, preset string
		parent         bool
	}{
		{".", "go", false}, {"web", "npm", false}, {"web/src", "npm", true}, {"other", "go", true},
	} {
		info := Inspect(filepath.Join(root, tc.folder), root)
		if !info.Git || info.Above != tc.parent || len(info.Suites) != 1 || info.Suites[0].Preset != tc.preset || strings.Contains(fmt.Sprint(info), "PRIVATE_SCRIPT") {
			t.Fatalf("%s: %+v", tc.folder, info)
		}
	}
	for _, boundary := range []string{"", filepath.Join(root, "other"), t.TempDir()} {
		if len(Inspect(filepath.Join(root, "other"), boundary).Suites) != 0 {
			t.Fatal("crossed project boundary")
		}
	}
}

func TestConventions(t *testing.T) {
	for _, tc := range []struct {
		name, file, text, preset string
		blocked                  bool
	}{
		{"node", "package.json", `{"scripts":{"test":"node test.js"}}`, "npm", false},
		{"placeholder", "package.json", `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`, "", true},
		{"case-sensitive", "package.json", `{"scripts":{"Test":"x"}}`, "", true},
		{"no-test", "package.json", `{"scripts":{"check":"tsc"}}`, "", true},
		{"bad-json", "package.json", "}", "", true},
		{"huge", "package.json", strings.Repeat(" ", 129<<10) + `{"scripts":{"test":"run"}}`, "", true},
		{"pytest", "pyproject.toml", "[tool.pytest.ini_options]\naddopts='PRIVATE'", "python", false},
		{"pyproject", "pyproject.toml", "# [tool.pytest.ini_options]", "", true},
		{"py-files", "tests/test_SECRET.py", "", "python", false},
		{"conftest", "conftest.py", "", "python", false},
		{"pytest-ini", "pytest.ini", "", "python", false},
		{"workspace", "go.work", "", "", true},
		{"no-lock", "Cargo.toml", "", "rust", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t, map[string]string{tc.file: tc.text})
			info := Inspect(root, root)
			if len(info.Suites) != 1 || info.Suites[0].Preset != tc.preset || (info.Suites[0].Blocked != "") != tc.blocked || strings.Contains(fmt.Sprint(info), "SECRET") || strings.Contains(fmt.Sprint(info), "PRIVATE") {
				t.Fatalf("%+v", info)
			}
		})
	}
}

func TestMixedAndMissingTools(t *testing.T) {
	root := fixture(t, map[string]string{"go.mod": "", "Cargo.toml": "", "Cargo.lock": "", "pytest.ini": "", "package.json": `{"scripts":{"test":"test"}}`})
	p := Inspect(root, root)
	if len(p.Suites) != 4 {
		t.Fatalf("%+v", p)
	}
	for _, s := range p.Suites {
		if s.Preset == "" || s.Blocked != "" {
			t.Fatal(s)
		}
	}
	t.Setenv("PATH", t.TempDir())
	p.CheckTools()
	for _, s := range p.Suites {
		if s.Blocked == "" {
			t.Fatal(s)
		}
	}
}

func TestNoLinkedMarkers(t *testing.T) {
	root := fixture(t, nil)
	target := fixture(t, map[string]string{"package.json": `{"scripts":{"test":"run"}}`, "test_a.py": ""})
	if err := os.Symlink(filepath.Join(target, "package.json"), filepath.Join(root, "package.json")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "tests")); err != nil {
		t.Fatal(err)
	}
	if p := Inspect(root, root); len(p.Suites) != 0 {
		t.Fatal(p)
	}
}

func TestValidateOriginalPythonFileBeyondSample(t *testing.T) {
	root := fixture(t, nil)
	for i := range 150 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("test_%03d.py", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	names, err := dir.Readdirnames(-1)
	dir.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a copy where the original marker is beyond the sample.
	selected := Inspect(root, root).Suites[0]
	selected.testFile = names[len(names)-1]
	if !selected.Matches(root, root) {
		t.Fatal("lost a marker outside the first 128 entries")
	}
	if err = os.Remove(filepath.Join(root, selected.testFile)); err != nil {
		t.Fatal(err)
	}
	if selected.Matches(root, root) {
		t.Fatal("substituted a different test file")
	}
}
