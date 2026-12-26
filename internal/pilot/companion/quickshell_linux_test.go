package companion

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// These tests only look for quickshell. They never start what they find.

func TestMissingQuickshell(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	t.Setenv("PATH", t.TempDir())
	if _, err := quickshell(t.TempDir(), "s"); err == nil || !strings.Contains(err.Error(), "Quickshell") {
		t.Fatal(err)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	if _, err := quickshell(t.TempDir(), "s"); err == nil || !strings.Contains(err.Error(), "Wayland") {
		t.Fatal(err)
	}
}

// A Quickshell in a relative PATH folder is not run, and the error says so
// instead of claiming that there is none. That holds even where Go is told to
// accept such a folder.
func TestRelativeQuickshellIsExplained(t *testing.T) {
	const relative, missing = "relative folder in PATH", "not found on PATH"
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{dir, bin} {
		if err := os.WriteFile(filepath.Join(folder, "quickshell"), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	for _, debug := range []string{"", "execerrdot=0"} {
		t.Setenv("GODEBUG", debug)
		t.Setenv("PATH", "bin")
		if got, err := exec.LookPath("quickshell"); got != filepath.Join("bin", "quickshell") || (err == nil) != (debug != "") {
			t.Fatalf("GODEBUG=%s does not do what this test needs: %q, %v", debug, got, err)
		}
		for path, want := range map[string]string{
			"bin":                      relative,
			"./bin":                    relative,
			".":                        relative,
			":":                        relative, // an empty entry is the current folder
			"none:bin":                 relative,
			"bin:" + bin:               relative, // the first match decides
			"none":                     missing,
			"":                         missing,
			filepath.Join(dir, "none"): missing,
		} {
			t.Setenv("PATH", path)
			private := t.TempDir()
			cmd, err := quickshell(private, "s")
			if cmd != nil || err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("GODEBUG=%s PATH=%s: %v, %v, want %q", debug, path, cmd, err, want)
			}
			if left, err := os.ReadDir(private); err != nil || len(left) != 0 {
				t.Errorf("GODEBUG=%s PATH=%s: wrote %v, %v", debug, path, left, err)
			}
		}
		for _, path := range []string{bin, bin + ":bin", "none:" + bin} {
			t.Setenv("PATH", path)
			if cmd, err := quickshell(t.TempDir(), "s"); err != nil || cmd.Path != filepath.Join(bin, "quickshell") {
				t.Errorf("GODEBUG=%s PATH=%s: %v, %v", debug, path, cmd, err)
			}
		}
	}
}

func TestHelperEnvironmentIsAllowlisted(t *testing.T) {
	want := []string{"HOME=/h=1", "USER=u", "PATH=/bin", "LANG=C", "WAYLAND_DISPLAY=w", "DBUS_SESSION_BUS_ADDRESS=d",
		"XDG_RUNTIME_DIR=/r", "XDG_DATA_DIRS=/d", "XDG_CACHE_HOME=/c", "XDG_STATE_HOME=/s", "XDG_CURRENT_DESKTOP=x",
		"XDG_SESSION_TYPE=wayland", "QT_SCALE_FACTOR=2", "QT_QUICK_BACKEND=software", "GBM_BACKEND=g", "DRI_PRIME=1",
		"LC_ALL=C", "LIBGL_ALWAYS_SOFTWARE=1", "__EGL_VENDOR_LIBRARY_DIRS=/e", "__GLX_VENDOR_LIBRARY_NAME=m",
		"MESA_LOADER_DRIVER_OVERRIDE=z", "FONTCONFIG_FILE=/f"}
	env := []string{"ANTHROPIC_API_KEY=x", "QML_IMPORT_PATH=/evil", "QML2_IMPORT_PATH=/evil", "QT_PLUGIN_PATH=/evil",
		"QT_QPA_PLATFORM_PLUGIN_PATH=/evil", "QT_QPA_PLATFORM=xcb", "LD_PRELOAD=/evil", "LD_LIBRARY_PATH=/evil",
		"QS_CONFIG_PATH=/evil", "AFK_COMPANION_SOCKET=/evil", "GODEBUG=execerrdot=0", "XDG_CONFIG_HOME=/evil",
		// Only whole names count, or a prefix at the start.
		"HOMEBREW_GITHUB_API_TOKEN=x", "PATHS=x", "home=x", "GBM_BACKENDS_PATH=/evil", "MY_LC_ALL=x", "X=HOME=/evil", "=HOME", ""}
	for i, kv := range want {
		env = slices.Insert(env, 2*i%len(env), kv)
	}
	got := helperEnv(env)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q, want\n%q", got, want)
	}
}
