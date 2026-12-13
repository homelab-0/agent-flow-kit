package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// A key read from a file, a command, 1Password or the keychain for the
// gateway's model list is kept in memory for gatewayKeyTTL, so a panel
// that refreshes every few seconds asks 1Password once, not each time. A
// lookup that failed is not tried again for gatewayKeyRetry, so a locked
// 1Password isn't asked on every refresh. A key the gateway refused is
// forgotten at once.
const (
	gatewayKeyTTL     = 4 * time.Hour
	gatewayKeyRetry   = 2 * time.Minute
	gatewayKeyTimeout = 15 * time.Second
)

type keyEntry struct {
	val string
	err error
	at  time.Time
}

var (
	// gwKeyMu is held through a lookup, so probes running at once wait
	// for one lookup instead of each starting its own.
	gwKeyMu    sync.Mutex
	gwKeyCache = map[string]keyEntry{}
)

// probeGatewayKey reads the key the gateway's model list is asked with.
// No key configured and $AFK_GATEWAY_KEY empty asks without one (a
// gateway may need none); a key config.toml names that can't be read is
// an error, which shows as the gateway's note. A command, 1Password or
// the keychain is run without the terminal (config.RunSecretQuiet).
func (c *Core) probeGatewayKey(s config.Settings) (key func(ctx context.Context) (string, error), refused func()) {
	if s.GatewayURL == "" {
		return nil, nil
	}
	name, g, found := s.GatewayFor(s.GatewayURL)
	var cacheKey string
	key = func(ctx context.Context) (string, error) {
		ref, err := c.gatewayKeyRef(name, g, found)
		if err != nil {
			return "", err
		}
		switch ref.Kind {
		case "env":
			v := c.getenv(ref.Arg)
			named := c.getenv("AFK_GATEWAY_KEY_ENV") != "" || (found && g.Key != "")
			if v == "" && named {
				return "", errors.New("$" + ref.Arg + " isn't set")
			}
			return v, nil
		case "file":
			return config.ResolveSecret(ctx, ref, config.SecretEnv{Home: c.Home, Getenv: c.getenv})
		}
		cacheKey = c.Home + "\x00" + ref.String()
		gwKeyMu.Lock()
		defer gwKeyMu.Unlock()
		if e, ok := gwKeyCache[cacheKey]; ok {
			age := c.now().Sub(e.at)
			if e.err == nil && age < gatewayKeyTTL {
				return e.val, nil
			}
			if e.err != nil && age < gatewayKeyRetry {
				return "", e.err
			}
		}
		ctx, cancel := context.WithTimeout(ctx, gatewayKeyTimeout)
		defer cancel()
		v, err := config.ResolveSecret(ctx, ref, config.SecretEnv{Home: c.Home, Getenv: c.getenv, Run: config.RunSecretQuiet})
		// A lookup cut short by the caller (a reload, a cancelled
		// request) says nothing about the key, so it isn't kept.
		if err == nil || ctx.Err() == nil {
			gwKeyCache[cacheKey] = keyEntry{v, err, c.now()}
		}
		return v, err
	}
	// A key the gateway refused is read again, but not before
	// gatewayKeyRetry, so a wrong key in 1Password isn't looked up on
	// every refresh.
	refused = func() {
		if cacheKey == "" {
			return
		}
		gwKeyMu.Lock()
		gwKeyCache[cacheKey] = keyEntry{err: errors.New("the gateway refused this key; it is read again in two minutes"), at: c.now()}
		gwKeyMu.Unlock()
	}
	return key, refused
}

// DirectGatewayKey resolves only the selected gateway's own reference. A
// process-wide default for another gateway must never be sent to this one.
func (c *Core) DirectGatewayKey(ctx context.Context, g config.Gateway) (string, error) {
	if g.Key == "" {
		return "", nil
	}
	ref, err := config.ParseSecretRef(g.Key)
	if err != nil || (ref.Kind == "env" && !gatewayKeyVarOK(ref.Arg)) {
		return "", errors.New("invalid gateway credential reference")
	}
	return config.ResolveSecret(ctx, ref, config.SecretEnv{Home: c.Home, Getenv: c.getenv, Run: config.RunSecretQuiet})
}
