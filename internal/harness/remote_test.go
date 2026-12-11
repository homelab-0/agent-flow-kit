package harness

import (
	"strings"
	"testing"
	"time"
)

func TestRemoteSignInFields(t *testing.T) {
	good := "name = \"x\"\n\n[auth.remote]\nlogin = [\"x\", \"login\"]\nkind = \"device\"\nlink_hosts = [\"auth.example.com\"]\ntimeout = \"15m\"\n"
	m, err := parseManifest("x.toml", []byte(good), true)
	if err != nil {
		t.Fatal(err)
	}
	if r := m.Auth.Remote; !r.Offered() || r.RemoteTimeout() != 15*time.Minute || !r.CodeRE().MatchString("ABCD-EFGH") {
		t.Fatalf("%+v", r)
	}
	for _, tc := range []struct{ body, want string }{
		{"kind = \"browser\"\nlink_hosts = [\"a.com\"]", "kind"},
		{"kind = \"device\"", "link_hosts"},
		{"kind = \"device\"\nlink_hosts = [\"A.com\"]", "link_hosts"},
		{"kind = \"device\"\nlink_hosts = [\"a.com/x\"]", "link_hosts"},
		{"kind = \"device\"\nlink_hosts = [\"a.com:443\"]", "link_hosts"},
		{"kind = \"paste\"\nlink_hosts = [\"a.com\"]\nlink_paths = [\"x\"]", "link_paths"},
		{"kind = \"device\"\nlink_hosts = [\"a.com\"]\ncode_pattern = \"(\"", "code_pattern"},
		{"kind = \"device\"\nlink_hosts = [\"a.com\"]\ntimeout = \"3h\"", "timeout"},
	} {
		body := "name = \"x\"\n\n[auth.remote]\nlogin = [\"x\", \"login\"]\n" + tc.body + "\n"
		if _, err := parseManifest("x.toml", []byte(body), true); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v", tc.body, err)
		}
	}
}

func TestEveryBuiltInRemoteSignInIsWhole(t *testing.T) {
	n := 0
	for _, a := range All() {
		r := a.Manifest.Auth.Remote
		if len(r.Login) == 0 {
			continue
		}
		n++
		if !r.Offered() || r.Checked == "" || (r.Kind != "device" && r.Kind != "paste") {
			t.Errorf("%s: %+v", a.Name, r)
		}
	}
	if n < 4 {
		t.Errorf("only %d CLIs offer a remote sign-in", n)
	}
}
