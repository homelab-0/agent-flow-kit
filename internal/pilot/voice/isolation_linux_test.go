package voice

import (
	"io/fs"
	"maps"
	"os"
	"strings"
	"testing"
)

// The mounts as the lab has them, without the ones that nothing here reads.
const labMounts = `20 1 0:30 /newroot / ro,nosuid,nodev,relatime - tmpfs tmpfs rw,uid=1000
21 20 8:2 /root/usr /usr ro,nosuid,nodev,relatime - ext4 /dev/sda2 rw
22 20 0:32 / /proc rw,nosuid,nodev,noexec,relatime - proc proc rw
23 20 0:33 / /dev rw,nosuid,nodev,relatime - tmpfs tmpfs rw
24 20 0:34 / /tmp rw,nosuid,nodev,relatime - tmpfs tmpfs rw
25 20 8:2 /repo/guard.py /guard.py ro,nosuid,nodev,relatime - ext4 /dev/sda2 rw
`

// TestIsolationClaims gives role made-up answers. It never sets the variables,
// because a mistake here must not reach this computer's sound.
func TestIsolationClaims(t *testing.T) {
	type world struct{ env, files, links map[string]string }
	inside := world{
		env:   map[string]string{"AFK_VOICE_ISOLATED": "1", "PATH": "/usr/bin", "HOME": "/tmp/home", "XDG_RUNTIME_DIR": "/tmp/rt"},
		files: map[string]string{"/proc/1/comm": "bwrap\n", "/proc/self/mountinfo": labMounts},
	}
	helper := world{
		env:   map[string]string{"AFK_TEST_VOICE_PARENT": "/tmp/test"},
		links: map[string]string{"/proc/self/exe": "/tmp/voice.test", "/proc/7/exe": "/tmp/voice.test"},
	}
	role := func(w world, sound error) (bool, string, error) {
		get := func(from map[string]string) func(string) (string, error) {
			return func(name string) (string, error) {
				if value, ok := from[name]; ok {
					return value, nil
				}
				return "", fs.ErrNotExist
			}
		}
		return process{
			parent: 7,
			env:    func(name string) (string, bool) { value, ok := w.env[name]; return value, ok },
			read:   func(name string) ([]byte, error) { value, err := get(w.files)(name); return []byte(value), err },
			link:   get(w.links),
			lstat: func(name string) (fs.FileInfo, error) {
				if name != "/dev/snd" {
					t.Error("looked at", name)
				}
				return nil, sound
			},
		}.role()
	}
	if lab, parent, err := role(world{}, nil); lab || parent != "" || err != nil {
		t.Error("an ordinary run:", lab, parent, err)
	}
	if lab, parent, err := role(inside, fs.ErrNotExist); !lab || parent != "" || err != nil {
		t.Error("the lab:", lab, parent, err)
	}
	// A helper is never a lab, so it always gets the refusing programs.
	if lab, parent, err := role(helper, nil); lab || parent != "/tmp/test" || err != nil {
		t.Error("a helper:", lab, parent, err)
	}

	refused := func(name, want string, w world, sound error) {
		t.Helper()
		if lab, parent, err := role(w, sound); lab || parent != "" || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %q %v", name, lab, parent, err)
		}
	}
	// with changes one answer. The value "-" removes it.
	with := func(from map[string]string, name, value string) map[string]string {
		m := maps.Clone(from)
		if m[name] = value; value == "-" {
			delete(m, name)
		}
		return m
	}
	refused("only the variable", "not started by", world{env: map[string]string{"AFK_VOICE_ISOLATED": "1"}}, fs.ErrNotExist)
	refused("sound devices", "sound devices", inside, nil)
	refused("a sound folder that cannot be checked", "sound devices", inside, os.ErrPermission)
	for _, tc := range [][3]string{
		{"AFK_VOICE_ISOLATED", "", "AFK_VOICE_ISOLATED is"},
		{"AFK_VOICE_ISOLATED", "0", "AFK_VOICE_ISOLATED is"},
		{"AFK_VOICE_ISOLATED", "1 ", "AFK_VOICE_ISOLATED is"},
		{"AFK_VOICE_ISOLATED", "true", "AFK_VOICE_ISOLATED is"},
		{"AFK_TEST_VOICE_PARENT", "/tmp/test", "both"},
		{"AFK_TEST_VOICE_PARENT", "", "both"},
		{"PATH", "/usr/local/bin:/usr/bin", "PATH is"},
		{"HOME", "/home/me", "HOME is"},
		{"XDG_RUNTIME_DIR", "/run/user/1000", "XDG_RUNTIME_DIR is"},
		{"XDG_RUNTIME_DIR", "-", "XDG_RUNTIME_DIR is"},
		{"PIPEWIRE_REMOTE", "", "PIPEWIRE_REMOTE is set"},
		{"PIPEWIRE_RUNTIME_DIR", "/run/user/1000", "PIPEWIRE_RUNTIME_DIR is set"},
		{"PULSE_SERVER", "tcp:host", "PULSE_SERVER is set"},
		{"PULSE_RUNTIME_PATH", "/run/user/1000/pulse", "PULSE_RUNTIME_PATH is set"},
	} {
		refused(tc[0]+"="+tc[1], tc[2], world{env: with(inside.env, tc[0], tc[1]), files: inside.files}, fs.ErrNotExist)
	}
	for _, tc := range [][3]string{
		{"/proc/1/comm", "systemd\n", "not started by"},
		{"/proc/1/comm", "-", "not started by"},
		{"/proc/self/mountinfo", "-", "not exist"},
		{"/proc/self/mountinfo", "", " is "},
		{"/proc/self/mountinfo", labMounts + "26 20 0:35\n", "unreadable mount"},
		{"/proc/self/mountinfo", labMounts + "26 24 0:35 / /tmp/rt rw - tmpfs tmpfs rw\n", "unexpected mount /tmp/rt"},
		{"/proc/self/mountinfo", labMounts + "26 20 0:35 / /tmp rw - tmpfs tmpfs rw\n", "unexpected mount /tmp"},
	} {
		refused(tc[0]+" "+tc[1], tc[2], world{env: inside.env, files: with(inside.files, tc[0], tc[1])}, fs.ErrNotExist)
	}
	for _, tc := range [][3]string{
		{"/newroot / ro", "/ / rw", "/ is"},
		{"/newroot / ro", "/newroot / rw", "/ is"},
		{"- proc proc", "- tmpfs tmpfs", "/proc is"},
		{"/ /dev rw", "/ /devices rw", "/dev is"},
		{"0:34 / /tmp", "8:2 /tmp /tmp", "/tmp is"},
		{"/guard.py ro", "/guard.py rw", "guard.py"},
		{" /guard.py ro", " /decoy.py ro", "guard.py"},
	} {
		files := with(inside.files, "/proc/self/mountinfo", strings.Replace(labMounts, tc[0], tc[1], 1))
		refused(tc[1], tc[2], world{env: inside.env, files: files}, fs.ErrNotExist)
	}

	for _, folder := range []string{"", "test", "./test"} {
		refused("helper folder "+folder, "AFK_TEST_VOICE_PARENT is", world{env: with(helper.env, "AFK_TEST_VOICE_PARENT", folder), links: helper.links}, nil)
	}
	for _, tc := range [][3]string{
		{"/proc/7/exe", "/usr/bin/bash", "did not start"},
		{"/proc/7/exe", "-", "not exist"},
		{"/proc/self/exe", "-", "not exist"},
	} {
		refused("helper with "+tc[0]+" "+tc[1], tc[2], world{env: helper.env, links: with(helper.links, tc[0], tc[1])}, nil)
	}
}
