package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ParseVaultRef splits vault://<mount>/<path>#<field>: a KV version 2
// secret in HashiCorp Vault or OpenBao, and the field in it.
func ParseVaultRef(s string) (mount, path, field string, err error) {
	rest, ok := strings.CutPrefix(s, "vault://")
	if !ok {
		return "", "", "", errors.New("not a vault:// reference")
	}
	rest, field, _ = strings.Cut(rest, "#")
	mount, path, _ = strings.Cut(rest, "/")
	path = strings.Trim(path, "/")
	switch {
	case mount == "" || path == "":
		return "", "", "", errors.New("vault:// needs a mount and a path: vault://secret/ai/gateway#key")
	case field == "":
		return "", "", "", errors.New("vault:// needs the field after #: vault://secret/ai/gateway#key")
	case strings.Contains(rest, "..") || strings.ContainsAny(rest, "?\\ "):
		return "", "", "", errors.New("vault:// path has characters it can't have")
	}
	return mount, path, field, nil
}

// vaultClient is one Vault or OpenBao server as [secrets.vault] and the
// VAULT_* variables describe it.
type vaultClient struct {
	cfg  SecretsVault
	home string
	get  func(string) string
	env  SecretEnv
	// cacheKey is the sign-in token's cache entry, if one was used.
	cacheKey string
}

// vaultTokens keeps a token AFK signed in for (AppRole, Kubernetes), in
// memory only, until shortly before its lease ends.
var (
	vaultTokensMu sync.Mutex
	vaultTokens   = map[string]vaultToken{}
)

type vaultToken struct {
	token string
	until time.Time
}

// VaultHTTP is the client vault:// reads use; tests replace it.
var VaultHTTP func(caCert string) (*http.Client, error) = vaultHTTPClient

func vaultHTTPClient(caCert string) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if caCert != "" {
		pem, err := os.ReadFile(caCert)
		if err != nil {
			return nil, fmt.Errorf("the Vault CA file: %w", errors.Unwrap(err))
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("the Vault CA file has no PEM certificate")
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	// No redirects: X-Vault-Token and a sign-in body would go on to
	// whatever host the redirect names.
	return &http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, nil
}

func newVaultClient(e SecretEnv) (*vaultClient, error) {
	get := e.Getenv
	if get == nil {
		get = os.Getenv
	}
	c := &vaultClient{home: e.Home, get: get, env: e}
	if f, err := Load(PathsFor(e.Home, get).Config); err == nil {
		c.cfg = f.Config.Secrets.Vault
	} else {
		return nil, fmt.Errorf("[secrets.vault] can't be read: %w", err)
	}
	if c.cfg.Addr == "" {
		c.cfg.Addr = get("VAULT_ADDR")
	}
	if c.cfg.Namespace == "" {
		c.cfg.Namespace = get("VAULT_NAMESPACE")
	}
	if c.cfg.CACert == "" {
		c.cfg.CACert = get("VAULT_CACERT")
	}
	if c.cfg.Auth == "" {
		c.cfg.Auth = "token"
	}
	if c.cfg.Addr == "" {
		return nil, errors.New("AFK doesn't know the Vault server: set secrets.vault.addr (or VAULT_ADDR)")
	}
	u, err := url.Parse(c.cfg.Addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("secrets.vault.addr isn't an http(s) address")
	}
	c.cfg.Addr = strings.TrimRight(c.cfg.Addr, "/")
	return c, nil
}

// do sends one request and decodes the answer into out. A Vault error is
// reported by its status and Vault's own messages, which never hold a
// secret.
func (c *vaultClient) do(ctx context.Context, method, path, token string, body, out any) error {
	hc, err := VaultHTTP(c.cfg.CACert)
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.Addr+"/v1/"+path, rd)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if c.cfg.Namespace != "" {
		req.Header.Set("X-Vault-Namespace", c.cfg.Namespace)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the Vault server didn't answer: %w", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(b, &e)
		msg := strings.Join(e.Errors, "; ")
		if r := []rune(msg); len(r) > 200 {
			msg = string(r[:200])
		}
		switch {
		case resp.StatusCode/100 == 3:
			return fmt.Errorf("the Vault server answered %d, a redirect AFK doesn't follow (it would send the token on); set secrets.vault.addr to the active node or the load balancer", resp.StatusCode)
		}
		switch resp.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("not found (404)%s", prefixed(msg))
		case http.StatusForbidden:
			return fmt.Errorf("the token may not read it (403)%s", prefixed(msg))
		}
		return fmt.Errorf("the Vault server answered %d%s", resp.StatusCode, prefixed(msg))
	}
	return json.Unmarshal(b, out)
}

func prefixed(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

// secretFrom reads the reference in the key setting.
func (c *vaultClient) secretFrom(ctx context.Context, what string) (string, error) {
	ref, err := ParseSecretRef(c.cfg.Key)
	if err != nil {
		return "", fmt.Errorf("secrets.vault.key: %w", err)
	}
	if ref.Kind == "vault" || ref.Kind == "op" {
		return "", errors.New("secrets.vault.key can't be a vault:// or op:// reference")
	}
	v, err := ResolveSecret(ctx, ref, c.env)
	if err != nil {
		return "", fmt.Errorf("the Vault %s (secrets.vault.key): %w", what, err)
	}
	return v, nil
}

// token is the token reads are sent with.
func (c *vaultClient) token(ctx context.Context) (string, error) {
	switch c.cfg.Auth {
	case "token":
		if c.cfg.Key != "" {
			return c.secretFrom(ctx, "token")
		}
		if t := c.get("VAULT_TOKEN"); t != "" {
			return t, nil
		}
		if c.home != "" {
			if b, err := os.ReadFile(filepath.Join(c.home, ".vault-token")); err == nil && strings.TrimSpace(string(b)) != "" {
				return strings.TrimSpace(string(b)), nil
			}
		}
		return "", errors.New("AFK has no Vault token: afk secret set vault --for secrets.vault.key stores one (or set VAULT_TOKEN, or vault login)")
	case "approle", "kubernetes":
	default:
		return "", fmt.Errorf("secrets.vault.auth = %q: use token, approle or kubernetes", c.cfg.Auth)
	}
	if c.cfg.Role == "" {
		return "", fmt.Errorf("auth = %s needs secrets.vault.role", c.cfg.Auth)
	}
	mount := c.cfg.Mount
	if mount == "" {
		mount = c.cfg.Auth
	}
	var body map[string]string
	switch c.cfg.Auth {
	case "approle":
		if c.cfg.Key == "" {
			return "", errors.New("auth = approle needs the secret_id: afk secret set vault --for secrets.vault.key")
		}
		sid, err := c.secretFrom(ctx, "AppRole secret_id")
		if err != nil {
			return "", err
		}
		body = map[string]string{"role_id": c.cfg.Role, "secret_id": sid}
	case "kubernetes":
		p := c.get("AFK_VAULT_K8S_TOKEN_FILE")
		if p == "" {
			p = "/var/run/secrets/kubernetes.io/serviceaccount/token"
		}
		jwt, err := os.ReadFile(p)
		if err != nil {
			return "", errors.New("auth = kubernetes needs the pod's service account token, which isn't mounted here")
		}
		body = map[string]string{"role": c.cfg.Role, "jwt": strings.TrimSpace(string(jwt))}
	}
	// The cache key holds a hash of the credential, so a rotated
	// secret_id or JWT signs in again at once.
	cred := sha256.Sum256([]byte(body["secret_id"] + "\x00" + body["jwt"]))
	cacheKey := strings.Join([]string{c.cfg.Addr, c.cfg.Namespace, c.cfg.Auth, mount, c.cfg.Role, c.cfg.CACert, hex.EncodeToString(cred[:])}, "|")
	c.cacheKey = cacheKey
	vaultTokensMu.Lock()
	t, ok := vaultTokens[cacheKey]
	vaultTokensMu.Unlock()
	if ok && time.Now().Before(t.until) {
		return t.token, nil
	}
	var out struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	if err := c.do(ctx, http.MethodPost, "auth/"+escapePath(strings.Trim(mount, "/"))+"/login", "", body, &out); err != nil {
		return "", fmt.Errorf("signing in to Vault (%s): %w", c.cfg.Auth, err)
	}
	if out.Auth.ClientToken == "" {
		return "", errors.New("signing in to Vault gave no token")
	}
	ttl := time.Duration(out.Auth.LeaseDuration) * time.Second
	if ttl <= 0 || ttl > time.Hour {
		ttl = time.Hour
	}
	vaultTokensMu.Lock()
	vaultTokens[cacheKey] = vaultToken{token: out.Auth.ClientToken, until: time.Now().Add(ttl * 9 / 10)}
	vaultTokensMu.Unlock()
	return out.Auth.ClientToken, nil
}

// escapePath escapes each segment of a slash-separated path.
func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// readVault reads vault://mount/path#field from KV version 2.
func readVault(ctx context.Context, ref SecretRef, e SecretEnv) (string, error) {
	mount, path, field, err := ParseVaultRef(ref.Arg)
	if err != nil {
		return "", err
	}
	c, err := newVaultClient(e)
	if err != nil {
		return "", err
	}
	tok, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	var out struct {
		Data struct {
			Data map[string]any `json:"data"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, url.PathEscape(mount)+"/data/"+escapePath(path), tok, nil, &out); err != nil {
		if c.cacheKey != "" && strings.Contains(err.Error(), "(403)") {
			// A revoked or shortened sign-in: sign in again next time.
			vaultTokensMu.Lock()
			delete(vaultTokens, c.cacheKey)
			vaultTokensMu.Unlock()
		}
		return "", err
	}
	v, ok := out.Data.Data[field]
	if !ok {
		return "", fmt.Errorf("the secret has no field %q (is %s a KV version 2 mount?)", field, mount)
	}
	sv, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("the field %q isn't text", field)
	}
	return sv, nil
}
