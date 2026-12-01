package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// gatewayKeyTTL is how long a key read from a file, a command, 1Password
// or the keychain is kept in memory for the gateway's model list, so a
// panel that refreshes every few seconds asks 1Password once, not each
// time.
const gatewayKeyTTL = 4 * time.Hour

type keyEntry struct {
	val string
	at  time.Time
}

var (
	gwKeyMu    sync.Mutex
	gwKeyCache = map[string]keyEntry{}
)

// probeGatewayKey reads the key the gateway's model list is asked with.
// No key configured and $AFK_GATEWAY_KEY empty asks without one (a
// gateway may need none); a key config.toml names that can't be read is
// an error, which shows as the gateway's note.
func (c *Core) probeGatewayKey(s config.Settings) func(ctx context.Context) (string, error) {
	if s.GatewayURL == "" {
		return nil
	}
	name, g, found := s.GatewayFor(s.GatewayURL)
	return func(ctx context.Context) (string, error) {
		ref, err := c.gatewayKeyRef(name, g, found)
		if err != nil {
			return "", err
		}
		if ref.Kind == "env" {
			v := c.getenv(ref.Arg)
			named := c.getenv("AFK_GATEWAY_KEY_ENV") != "" || (found && g.Key != "")
			if v == "" && named {
				return "", errors.New("$" + ref.Arg + " isn't set")
			}
			return v, nil
		}
		k := ref.String()
		gwKeyMu.Lock()
		e, ok := gwKeyCache[k]
		gwKeyMu.Unlock()
		if ok && c.now().Sub(e.at) < gatewayKeyTTL {
			return e.val, nil
		}
		v, err := config.ResolveSecret(ctx, ref, config.SecretEnv{Home: c.Home, Getenv: c.getenv})
		if err != nil {
			return "", err
		}
		gwKeyMu.Lock()
		gwKeyCache[k] = keyEntry{v, c.now()}
		gwKeyMu.Unlock()
		return v, nil
	}
}
