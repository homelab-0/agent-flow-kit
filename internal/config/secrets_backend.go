package config

import (
	"os"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

// Every afk reads secrets.backend from config.toml (secrets.Preference).
func init() {
	secrets.Preference = func() string {
		home, _ := os.UserHomeDir()
		f, err := Load(PathsFor(home, os.Getenv).Config)
		if err != nil || f.Config.Secrets.Backend == "" {
			return "auto"
		}
		return f.Config.Secrets.Backend
	}
}
