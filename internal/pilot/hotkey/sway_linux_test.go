package hotkey

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSwayReadsConfiguration(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"more": "bindsym $mod+F5 exec five\ninclude deep/*", "deep/one": "bindsym Mod4+F6 exec six\ninclude ../more", "odd dir/x": ""} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		_ = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)
	}
	t.Setenv("CONF", dir)
	for _, c := range []struct{ config, key, by, unread string }{
		{"bindsym Mod4+Shift+Escape exec lock", "super+shift+escape", "exec lock", ""},
		{"  bindsym --locked --to-code shift+MOD4+escape  exec lock\n", "super+shift+escape", "exec lock", ""},
		{"bindcode --release Mod4+Shift+9 kill", "super+shift+escape", "kill", ""},
		{"set $mod Mod4\nset $modx Ctrl\nset $m $mod+Shift\nbindsym $m+Escape kill\nbindsym $modx+F5 nop", "super+shift+escape", "kill", ""},
		{"set $mod Mod4\nset $modx Ctrl\nbindsym $modx+F5 nop", "ctrl+f5", "nop", ""},
		{"set $mod Mod1\nset $mod Mod4\nbindsym {\n  $mod+a kill\n}\n", "super+a", "kill", ""},
		{"mode \"a b\" {\n bindsym {\n  Mod4+a kill\n }\n}", "super+a", "kill", ""},
		{"mode resize bindsym Mod4+a kill", "super+a", "kill", ""},
		{"bindsym Mod4+\\\nShift+a kill", "super+shift+a", "kill", ""},
		{"bindsym Mod4+exclam kill", "super+shift+1", "kill", ""},
		{"bindsym Mod4+Shift+exclam kill", "super+shift+1", "kill", ""},
		{"bindsym Mod4+Shift+1 kill", "super+shift+1", "kill", ""},
		{"bindsym Mod4+1 kill", "super+shift+1", "", ""},
		{"bindsym Mod4+exclam kill", "super+1", "", ""},
		{"bindsym \"Mod4+Page_Up\" kill", "super+pageup", "kill", ""},
		{"bindsym Mod4+Shift+x+Escape kill", "super+shift+escape", "kill", ""},
		{"bindsym Mod4+quoteleft kill", "super+grave", "kill", ""},
		{"bindsym Mod4+ampersand kill", "super+1", "kill", ""},
		{"bindsym Mod4+XF86Tools kill", "super+f13", "kill", ""},
		{"bindsym Mod4+button1 kill\nbindswitch lid:on exec x\nbindgesture swipe:3 exec y", "super+1", "", ""},
		{"#bindsym Mod4+a kill\nexec sh -c 'bindsym Mod4+a'", "super+a", "", ""},
		{"set $mod Mod4\ninclude more", "super+f5", "exec five", ""},
		{"set $mod Mod4\ninclude \"$CONF/m*\"", "super+f6", "exec six", ""},
		{"include nothing/*", "super+f6", "", ""},
		{"include `echo more`", "super+f6", "", "`echo more`"},
		{"include ~/$(hostname)", "super+f6", "", "$HOME/$(hostname)"},
	} {
		r := swayReader{k: key(t, c.key), seen: map[string]bool{}}
		r.read(c.config, dir)
		if r.by != c.by || r.unread != c.unread {
			t.Errorf("%q: %s is used by %q, unread %q", c.config, c.key, r.by, r.unread)
		}
	}
}

func TestWhichSway(t *testing.T) {
	run := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")
	socket := func(process int) string {
		path := filepath.Join(run, fmt.Sprintf("sway-ipc.%d.%d.sock", os.Getuid(), process))
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		return path
	}
	mine, gone := socket(os.Getpid()), socket(1<<30)
	for _, own := range []string{"", mine, gone} {
		t.Setenv("SWAYSOCK", own)
		if d, err := running(); d != sway(mine) {
			t.Errorf("with %q it is %v, %v", own, d, err)
		}
	}
	socket(os.Getppid())
	if d, err := running(); err == nil {
		t.Error("of two it took", d)
	}
	t.Setenv("SWAYSOCK", mine)
	if d, err := running(); d != sway(mine) {
		t.Error("the one it was told of isn't taken:", d, err)
	}
}
