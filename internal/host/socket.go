package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// SocketPath is where the host's socket goes: afk/host.sock in
// XDG_RUNTIME_DIR, or in the state folder when that isn't set.
func SocketPath(getenv func(string) string, state string) string {
	if d := getenv("XDG_RUNTIME_DIR"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "afk", "host.sock")
	}
	return filepath.Join(state, "host.sock")
}

// ErrRunning is returned by Listen when a host already answers on the
// socket.
var ErrRunning = errors.New("afk host is already running")

// Listen opens the socket at path, readable and writable by this user
// only. A socket left by a host that is gone is replaced.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// The folder is AFK's own: only this user may reach the socket, even
	// in the moment before its own mode is set.
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, ErrRunning
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Client calls a running host through its socket.
type Client struct {
	Path string
	// Who is sent as the client's kind for the audit log (cli when
	// empty).
	Who  string
	http *http.Client
}

// NewClient is a client for the socket at path.
func NewClient(path, who string) *Client {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}}
	return &Client{Path: path, Who: who, http: &http.Client{Transport: tr}}
}

// Up reports whether a host answers on the socket.
func (c *Client) Up(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var v map[string]any
	return c.Call(ctx, http.MethodGet, "/v1/afk/host", nil, &v) == nil
}

// Call sends a request and decodes the answer into out (when not nil).
func (c *Client) Call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://afk-host"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Who != "" {
		req.Header.Set(WhoHeader, c.Who)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return &Error{Status: res.StatusCode, Msg: e.Error}
		}
		return &Error{Status: res.StatusCode, Msg: fmt.Sprintf("afk host answered %s", res.Status)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// WhoHeader names the kind of client on the socket (cli, tui, acp).
const WhoHeader = "AFK-Client"

// SocketWho reads a socket client's kind: one of the known ones, else
// cli.
func SocketWho(r *http.Request) string {
	switch w := r.Header.Get(WhoHeader); w {
	case "tui", "acp", "mcp", "cli":
		return w
	}
	return "cli"
}

// HTTP is the client's HTTP client, for a request Call doesn't make (a
// stream of events).
func (c *Client) HTTP() *http.Client { return c.http }
