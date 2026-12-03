package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A gateway model's settings go in its own table, its name quoted when it
// has a dot, and come out again (the table too, once empty), with the
// rest of the file as it was.
func TestSetGatewayModel(t *testing.T) {
	dir := t.TempDir()
	paths := Paths{Config: filepath.Join(dir, "config.toml"), Legacy: filepath.Join(dir, "legacy.json")}
	start := "# mine\n[gateway.homelab]\nurl = \"https://gw.example:4000\"\nkind = \"litellm\"\n"
	if err := os.WriteFile(paths.Config, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetGatewayModel(paths, "homelab", "deepseek-v4.1-flash", "is", "deepseek-v4.1-flash"); err != nil {
		t.Fatal(err)
	}
	if err := SetGatewayModel(paths, "homelab", "deepseek-v4.1-flash", "cost", "free"); err != nil {
		t.Fatal(err)
	}
	if err := SetGatewayModel(paths, "homelab", "qwen3:4b", "cost", "subscription"); err != nil {
		t.Fatal(err)
	}
	f, err := Load(paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(f.Raw), start) || !strings.Contains(string(f.Raw), `[gateway.homelab.models."deepseek-v4.1-flash"]`) {
		t.Errorf("file:\n%s", f.Raw)
	}
	g := f.Config.Gateway["homelab"]
	if g.Models["deepseek-v4.1-flash"] != (GatewayModel{Is: "deepseek-v4.1-flash", Cost: "free"}) || g.Models["qwen3:4b"].Cost != "subscription" {
		t.Errorf("models: %+v", g.Models)
	}
	if err := SetGatewayModel(paths, "homelab", "deepseek-v4.1-flash", "cost", "cheap"); err == nil {
		t.Error("a cost that isn't one was saved")
	}
	if err := SetGatewayModel(paths, "nope", "x", "cost", "free"); err == nil {
		t.Error("a gateway that isn't there was written")
	}
	for _, field := range []string{"is", "cost"} {
		if err := SetGatewayModel(paths, "homelab", "deepseek-v4.1-flash", field, ""); err != nil {
			t.Fatal(err)
		}
	}
	f, _ = Load(paths.Config)
	if strings.Contains(string(f.Raw), "deepseek") || f.Config.Gateway["homelab"].Models["qwen3:4b"].Cost != "subscription" {
		t.Errorf("after unset:\n%s", f.Raw)
	}
}
