package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Template starts a new config.toml.
const Template = `# AFK settings. Every key is described in docs/reference/configuration.md.
version = 1
`

// Change is one key a migration or set writes.
type Change struct {
	Key   string `json:"key"`
	Value string `json:"value"` // as TOML; a secret is only ever a reference
	From  string `json:"from"`  // where it came from
}

// Migration is what afk config migrate would write.
type Migration struct {
	Path    string   `json:"path"`
	Exists  bool     `json:"exists"` // config.toml was already there
	Changes []Change `json:"changes"`
	// Kept are keys config.toml already has, which the old settings would
	// also set; config.toml wins and they are not touched.
	Kept    []string `json:"kept"`
	Skipped []string `json:"skipped"` // settings that can't be migrated, and why
	Diff    string   `json:"diff"`
	before  []byte
	after   []byte
}

// Unchanged reports whether there is nothing to write.
func (m *Migration) Unchanged() bool { return len(m.Changes) == 0 }

// PlanMigration reads the settings AFK used before config.toml (the
// environment and ~/.config/afk/router.json) and works out the config.toml
// that holds them. It reads no secret: a gateway key becomes a reference
// to the variable that holds it. Nothing is written.
func PlanMigration(e Env) (*Migration, error) {
	paths := PathsFor(e.Home, e.Getenv)
	m := &Migration{Path: paths.Config}
	f, err := Load(paths.Config)
	if err != nil {
		return nil, err
	}
	doc := []byte(Template)
	if f.Exists {
		doc, m.Exists = f.Raw, true
	}
	m.before = doc
	have := map[string]bool{}
	if entries, err := scan(doc); err == nil {
		for _, en := range entries {
			have[en.path] = true
		}
	}
	u, _ := readLegacyUser(paths.Legacy)
	legacy := "router.json"

	var changes []Change
	addLit := func(key, lit, from string) {
		if have[key] {
			m.Kept = append(m.Kept, key)
			return
		}
		changes = append(changes, Change{Key: key, Value: lit, From: from})
	}
	add := func(key, raw, from string) {
		lit, err := EncodeValue(key, raw)
		if err != nil {
			m.Skipped = append(m.Skipped, fmt.Sprintf("%s (from %s): %v", key, from, err))
			return
		}
		addLit(key, lit, from)
	}
	// A list from router.json is written element by element: a path may
	// hold a comma.
	addList := func(key string, items []string, from string) {
		q := make([]string, len(items))
		for i, it := range items {
			q[i] = quote(it)
		}
		addLit(key, "["+strings.Join(q, ", ")+"]", from)
	}

	// What AFK uses today: the environment wins over router.json, so that
	// is what is written.
	gw, gwFrom := GatewayEnv(e.getenv), GatewayEnvName(e.getenv)
	if gw == "" {
		gw, gwFrom = u.GatewayURL, legacy+" litellm_base_url"
	} else if u.GatewayURL != "" && u.GatewayURL != gw {
		m.Skipped = append(m.Skipped, "router.json's litellm_base_url: "+gwFrom+" is set and is what AFK uses today, so config.toml gets that address instead")
	}
	if gw != "" {
		_, existing := have["gateway"]
		for k := range have {
			if strings.HasPrefix(k, "gateway.") {
				existing = true
			}
		}
		switch pu, err := url.Parse(gw); {
		case existing && !have["gateway.default.url"]:
			m.Skipped = append(m.Skipped, "the gateway from "+gwFrom+": config.toml already defines a gateway")
		case err != nil || pu.Host == "":
			m.Skipped = append(m.Skipped, "the gateway from "+gwFrom+": not a URL")
		case pu.User != nil:
			// A credential in the address: never written to a file.
			m.Skipped = append(m.Skipped, "the gateway from "+gwFrom+": its address carries user info (a credential), which AFK won't write to a file; add [gateway.default] with url and key = \"env:NAME\" yourself")
		default:
			keyVar := e.getenv("AFK_GATEWAY_KEY_ENV")
			keyFrom := "AFK_GATEWAY_KEY_ENV"
			if keyVar == "" {
				keyVar, keyFrom = "AFK_GATEWAY_KEY", "the default key variable"
			}
			add("gateway.default.kind", "litellm", gwFrom)
			add("gateway.default.url", gw, gwFrom)
			add("gateway.default.key", "env:"+keyVar, keyFrom+" (a reference; the key itself is not read)")
			add("gateway.default.default", "true", gwFrom)
		}
	}
	switch {
	case e.getenv("AFK_SECURITY_MODELS") != "":
		add("route.security_models", e.getenv("AFK_SECURITY_MODELS"), "AFK_SECURITY_MODELS")
	case len(u.Security) > 0:
		addList("route.security_models", u.Security, legacy+" security_models")
	}
	if len(u.TrustedRepos) > 0 {
		addList("trust.repos", u.TrustedRepos, legacy+" trusted_repos")
	}
	for _, b := range []struct{ env, key string }{
		{"AFK_ROUTER_ALLOW_METERED_API", "route.allow_metered"},
		{"AFK_ROUTER_PREFER_FREE", "route.prefer_free"},
		{"AFK_ROUTER_ALLOW_FREE_REVIEWERS", "route.allow_free_reviewers"},
	} {
		if v := e.getenv(b.env); v != "" {
			add(b.key, fmt.Sprint(truthy(v)), b.env)
		}
	}
	if e.getenv("AFK_SKIP_BENCHMARK_AUTOSYNC") == "1" {
		add("bench.autosync", "false", "AFK_SKIP_BENCHMARK_AUTOSYNC")
	}

	after := doc
	for _, c := range changes {
		next, err := SetValue(after, c.Key, c.Value)
		if err != nil {
			m.Skipped = append(m.Skipped, fmt.Sprintf("%s: %v", c.Key, err))
			continue
		}
		after = next
		m.Changes = append(m.Changes, c)
	}
	if _, err := Parse(paths.Config, after); err != nil {
		return nil, fmt.Errorf("the migrated config would not be valid: %w", err)
	}
	m.after = after
	old := string(m.before)
	if !m.Exists {
		old = ""
	}
	if len(m.Changes) > 0 || !m.Exists {
		m.Diff = udiff.Unified(paths.Config+" (now)", paths.Config+" (migrated)", old, string(after))
	}
	return m, nil
}

// Apply writes the migrated config.toml, atomically and under its lock.
// The old files are left as they are.
func (m *Migration) Apply() error {
	if m.Exists && m.Unchanged() {
		return nil
	}
	return withLock(m.Path, func() error {
		// The plan was made from what config.toml held then. If it has
		// changed since (another afk config set), writing the plan would
		// undo that change.
		cur, err := os.ReadFile(m.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if m.Exists {
				return errChanged(m.Path)
			}
		case err != nil:
			return err
		case !m.Exists || string(cur) != string(m.before):
			return errChanged(m.Path)
		}
		return statefile.WriteFile(m.Path, m.after)
	})
}

func errChanged(path string) error {
	return fmt.Errorf("%s changed meanwhile, so nothing was written; look at it and try again", path)
}

// ErrLegacyFirst refuses to start a config.toml while router.json is the
// file in use: once config.toml exists router.json stops being read, so its
// settings would be dropped without a word.
func errLegacyFirst(p Paths) error {
	return fmt.Errorf("%s holds your current settings and stops being read once config.toml exists; run afk config migrate first", p.Legacy)
}

// SetKey sets one key in config.toml: the edited document is validated
// before anything is written, and comments and order are kept. The whole
// read, edit and write happens under the file's lock, so two afk config
// set calls never lose each other's change. It returns the diff; with
// dryRun nothing is written.
func SetKey(paths Paths, key, raw string, dryRun bool) (string, error) {
	return SetKeys(paths, [][2]string{{key, raw}}, dryRun)
}

// SetKeys sets several keys in one write, as SetKey sets one: the
// document is validated only once all of them are in, so a table that
// needs two keys together (a source's url and its tasks) is written
// whole or not at all.
func SetKeys(paths Paths, kv [][2]string, dryRun bool) (string, error) {
	lits := make([]string, len(kv))
	for i, p := range kv {
		key, raw := p[0], p[1]
		if strings.Contains(key, " ") || key == "" {
			return "", fmt.Errorf("%q is not a key", key)
		}
		if key == "version" {
			return "", fmt.Errorf("version is set by afk")
		}
		lit, err := EncodeValue(key, raw)
		if err != nil {
			return "", err
		}
		if key == "alerts.unused_within" {
			if err := WholeMinutes(raw); err != nil {
				return "", err
			}
		}
		if strings.HasSuffix(key, ".key") && KeyType(key) == "string" {
			if _, err := ParseSecretRef(raw); err != nil {
				if errors.Is(err, ErrNotReference) {
					// The value may be a key: never repeat it, and say how
					// to store one without it reaching shell history.
					name := strings.TrimSuffix(key, ".key")
					return "", fmt.Errorf("%s: %w; to keep a key there without it reaching your shell history, run: afk secret set %s --for %s", key, ErrNotReference, name, key)
				}
				return "", fmt.Errorf("%s %v", key, err)
			}
		}
		lits[i] = lit
	}
	var diff string
	edit := func(write bool) error {
		f, err := Load(paths.Config)
		if err != nil {
			return err
		}
		doc := []byte(Template)
		old := ""
		if f.Exists {
			doc, old = f.Raw, string(f.Raw)
		} else if _, err := os.Stat(paths.Legacy); err == nil {
			return errLegacyFirst(paths)
		}
		after := doc
		for i, p := range kv {
			if after, err = SetValue(after, p[0], lits[i]); err != nil {
				return err
			}
		}
		// Only one gateway can be the default: making one the default
		// takes it from the others, instead of failing validation.
		for i, p := range kv {
			name, ok := strings.CutSuffix(strings.TrimPrefix(p[0], "gateway."), ".default")
			if !ok || !strings.HasPrefix(p[0], "gateway.") || lits[i] != "true" {
				continue
			}
			for other, g := range f.Config.Gateway {
				if other == name || !g.Default {
					continue
				}
				if after, err = SetValue(after, "gateway."+other+".default", "false"); err != nil {
					return err
				}
			}
		}
		if _, err := Parse(paths.Config, after); err != nil {
			return err
		}
		diff = udiff.Unified(paths.Config+" (now)", paths.Config+" (new)", old, string(after))
		if !write || string(after) == old {
			return nil
		}
		return statefile.WriteFile(paths.Config, after)
	}
	if dryRun {
		return diff, edit(false)
	}
	err := withLock(paths.Config, func() error { return edit(true) })
	return diff, err
}

// WriteConfig replaces config.toml with a document that has been
// validated, atomically and under its lock, provided the file still holds
// base (what the caller edited), so a change made meanwhile is not lost.
// A nil base means the file must not exist yet.
func WriteConfig(path string, base, doc []byte) error {
	if _, err := Parse(path, doc); err != nil {
		return err
	}
	return withLock(path, func() error {
		cur, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if base != nil {
				return errChanged(path)
			}
		case err != nil:
			return err
		case base == nil || string(cur) != string(base):
			return errChanged(path)
		}
		return statefile.WriteFile(path, doc)
	})
}

func unified(path, old, new string) string {
	return udiff.Unified(path+" (now)", path+" (new)", old, new)
}

func writeFile(path string, b []byte) error { return statefile.WriteFile(path, b) }

// RemoveSection takes one table (such as gateway.work) out of config.toml,
// under its lock and only when the result is still a valid config. It
// reports whether the table was there.
func RemoveSection(paths Paths, table string) (bool, error) {
	removed := false
	err := withLock(paths.Config, func() error {
		f, err := Load(paths.Config)
		if err != nil {
			return err
		}
		if !f.Exists {
			return nil
		}
		after, ok, err := RemoveTable(f.Raw, table)
		if err != nil || !ok {
			return err
		}
		if _, err := Parse(paths.Config, after); err != nil {
			return err
		}
		removed = true
		return statefile.WriteFile(paths.Config, after)
	})
	return removed, err
}
