package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/signin"
)

// hostCaller is the part of afk host's client a remote sign-in uses.
type hostCaller interface {
	Call(ctx context.Context, method, path string, body, out any) error
}

// remotePoll is how often a remote sign-in is read again.
var remotePoll = time.Second

// loginRemote signs a CLI in through afk host, the way the web UI does:
// the host runs the CLI's own sign-in with no browser, and this shows the
// vendor's link and code to open on any computer. For a CLI that waits
// for the code the vendor's page shows, it asks for it here and the host
// types it in. Ctrl+C cancels the sign-in.
func loginRemote(ctx context.Context, o hops, a harness.Adapter, stdout, stderr io.Writer) int {
	if !a.Manifest.Auth.Remote.Offered() {
		fmt.Fprintf(stderr, "afk harness login: %s has no sign-in AFK can relay; run afk harness login %s without --remote\n", a.Name, a.Name)
		return 2
	}
	var c hostCaller
	if o.host != nil {
		c = o.host(ctx)
	}
	if c == nil {
		fmt.Fprintln(stderr, "afk harness login: --remote goes through afk host, which isn't running here; start it with afk host start")
		return 1
	}
	name := a.Display
	if name == "" {
		name = a.Name
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	var f signin.Flow
	if err := c.Call(ctx, http.MethodPost, "/v1/afk/signin/"+a.Name+"/start", nil, &f); err != nil {
		fmt.Fprintf(stderr, "afk harness login: %v\n", hostErr(err))
		return 1
	}
	cancel := func() int {
		// The terminal's ctrl+c ended ctx; the cancel needs its own.
		cctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = c.Call(cctx, http.MethodDelete, "/v1/afk/signin/"+f.ID, nil, nil)
		fmt.Fprintln(stdout, "\nSign-in cancelled.")
		return 0
	}
	fmt.Fprintf(stdout, "afk host is running %s's own sign-in. Waiting for its link…\n", name)
	shown := false
	for {
		if f.State == signin.Waiting && !shown {
			shown = true
			fmt.Fprintf(stdout, "\nOpen this link on any computer and sign in:\n\n  %s\n\n", f.Link)
			if f.Code != "" {
				fmt.Fprintf(stdout, "The page asks for this code:\n\n  %s\n\n", f.Code)
			}
			if f.NeedsCode {
				ok, n := askCode(ctx, o, c, f.ID, stdout, stderr)
				if n != 0 {
					return n
				}
				if !ok {
					return cancel()
				}
			} else {
				fmt.Fprintln(stdout, "Waiting for you to finish on that page (ctrl+c cancels)…")
			}
		}
		if f.State.Done() {
			break
		}
		select {
		case <-ctx.Done():
			return cancel()
		case <-time.After(remotePoll):
		}
		if err := c.Call(ctx, http.MethodGet, "/v1/afk/signin/"+f.ID, nil, &f); err != nil {
			if ctx.Err() != nil {
				return cancel()
			}
			fmt.Fprintf(stderr, "afk harness login: %v\n", hostErr(err))
			return 1
		}
	}
	switch f.State {
	case signin.SignedIn:
		if f.Unconfirmed {
			fmt.Fprintf(stdout, "Done. %s finished its sign-in; it has no check AFK can read, so AFK can't confirm it.\n", name)
		} else {
			fmt.Fprintf(stdout, "%s is signed in.\n", name)
		}
		return 0
	case signin.Canceled:
		fmt.Fprintln(stdout, "The sign-in was cancelled.")
		return 1
	}
	fmt.Fprintf(stderr, "afk harness login: %s\n", f.Error)
	return 1
}

// askCode asks for the code the vendor's page shows until the host takes
// one. ok is false when the person cancelled; n is an exit code when the
// sign-in can't go on.
func askCode(ctx context.Context, o hops, c hostCaller, id string, stdout, stderr io.Writer) (ok bool, n int) {
	if o.line == nil {
		fmt.Fprintln(stderr, "afk harness login: this sign-in needs the code from the vendor's page typed in, and nothing here can read it")
		return false, 1
	}
	for {
		fmt.Fprint(stdout, "Paste the code the page shows, then Enter: ")
		got := make(chan string, 1)
		failed := make(chan error, 1)
		go func() {
			s, err := o.line()
			if err != nil {
				failed <- err
				return
			}
			got <- s
		}()
		var s string
		tick := time.NewTicker(remotePoll)
	wait:
		for {
			select {
			case <-ctx.Done():
				tick.Stop()
				return false, 0
			case <-failed:
				tick.Stop()
				return false, 0
			case s = <-got:
				break wait
			case <-tick.C:
				// It may end without a code: run out of time, or be
				// cancelled from the web UI.
				var f signin.Flow
				if c.Call(ctx, http.MethodGet, "/v1/afk/signin/"+id, nil, &f) == nil && f.State.Done() {
					tick.Stop()
					fmt.Fprintln(stdout)
					return true, 0
				}
			}
		}
		tick.Stop()
		if s == "" {
			continue
		}
		err := c.Call(ctx, http.MethodPost, "/v1/afk/signin/"+id+"/code", map[string]string{"code": s}, nil)
		var he *host.Error
		switch {
		case err == nil:
			fmt.Fprintln(stdout, "Given to the CLI. Checking…")
			return true, 0
		case errors.As(err, &he) && he.Status == http.StatusBadRequest:
			// Cut short or the wrong shape: the sign-in still waits.
			fmt.Fprintln(stderr, he.Msg)
		default:
			fmt.Fprintf(stderr, "afk harness login: %v\n", hostErr(err))
			return false, 1
		}
	}
}

// hostErr is what afk host said, without the transport's words.
func hostErr(err error) string {
	var he *host.Error
	if errors.As(err, &he) {
		return he.Msg
	}
	return err.Error()
}
