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

// errGone: afk host no longer has the sign-in (it restarted).
var errGone = errors.New("afk host no longer has this sign-in (did it restart?); start it again")

// loginRemote signs a CLI in through afk host, the way the web UI does:
// the host runs the CLI's own sign-in with no browser, and this shows the
// vendor's link and code to open on any computer. For a CLI that waits
// for the code the vendor's page shows, it asks for it here and the host
// types it in. Ctrl+C cancels the sign-in (exit 1).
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
	r := &remoteRun{c: c, name: name, stdout: stdout, stderr: stderr, stop: stop}

	// The start isn't cut short by ctrl+c: a sign-in the host began is
	// then cancelled, not left to block the next one.
	sctx, sdone := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	err := c.Call(sctx, http.MethodPost, "/v1/afk/signin/"+a.Name+"/start", nil, &r.f)
	sdone()
	if err != nil {
		fmt.Fprintf(stderr, "afk harness login: %v\n", hostErr(err))
		return 1
	}
	if ctx.Err() != nil {
		return r.cancel()
	}
	fmt.Fprintf(stdout, "afk host is running %s's own sign-in. Waiting for its link…\n", name)
	shown := false
	for !r.f.State.Done() {
		if r.f.State == signin.Waiting && !shown {
			shown = true
			fmt.Fprintf(stdout, "\nOpen this link on any computer and sign in:\n\n  %s\n\n", r.f.Link)
			if r.f.Code != "" {
				fmt.Fprintf(stdout, "The page asks for this code:\n\n  %s\n\n", r.f.Code)
			}
			if r.f.NeedsCode {
				if n, end := r.askCode(ctx, o); end {
					return n
				}
			} else {
				fmt.Fprintln(stdout, "Waiting for you to finish on that page (ctrl+c cancels)…")
			}
		}
		if r.f.State.Done() {
			break
		}
		select {
		case <-ctx.Done():
			return r.cancel()
		case <-time.After(remotePoll):
		}
		if err := r.poll(ctx); err != nil {
			if ctx.Err() != nil {
				return r.cancel()
			}
			fmt.Fprintf(stderr, "afk harness login: %v\n", hostErr(err))
			return 1
		}
	}
	return r.outcome()
}

type remoteRun struct {
	c              hostCaller
	f              signin.Flow
	name           string
	stdout, stderr io.Writer
	stop           func()
	lost           time.Time // when the host stopped answering
}

// remoteGrace is how long a host that doesn't answer (restarting, say)
// is waited for before the sign-in is given up on.
var remoteGrace = 30 * time.Second

// poll reads the sign-in again, riding out a host that doesn't answer
// for up to remoteGrace: it says so once and leaves the flow as it was.
func (r *remoteRun) poll(ctx context.Context) error {
	err := r.read(ctx)
	var he *host.Error
	if err == nil || errors.Is(err, errGone) || errors.As(err, &he) || ctx.Err() != nil {
		if err == nil && !r.lost.IsZero() {
			r.lost = time.Time{}
			fmt.Fprintln(r.stderr, "afk harness login: afk host answers again")
		}
		return err
	}
	if r.lost.IsZero() {
		r.lost = time.Now()
		fmt.Fprintf(r.stderr, "\nafk harness login: %s; trying again for %s\n", hostErr(err), remoteGrace)
		return nil
	}
	if time.Since(r.lost) > remoteGrace {
		return err
	}
	return nil
}

// read reads the sign-in again; errGone when the host has none by its id.
func (r *remoteRun) read(ctx context.Context) error {
	var f signin.Flow
	err := r.c.Call(ctx, http.MethodGet, "/v1/afk/signin/"+r.f.ID, nil, &f)
	var he *host.Error
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return errGone
	}
	if err == nil {
		r.f = f
	}
	return err
}

// outcome says how the sign-in ended, as an exit code.
func (r *remoteRun) outcome() int {
	switch r.f.State {
	case signin.SignedIn:
		if r.f.Unconfirmed {
			fmt.Fprintf(r.stdout, "Done. %s finished its sign-in; it has no check AFK can read, so AFK can't confirm it.\n", r.name)
		} else {
			fmt.Fprintf(r.stdout, "%s is signed in.\n", r.name)
		}
		return 0
	case signin.Canceled:
		fmt.Fprintln(r.stdout, "The sign-in was cancelled.")
		return 1
	}
	fmt.Fprintf(r.stderr, "afk harness login: %s\n", r.f.Error)
	return 1
}

// cancel asks the host to stop the sign-in and says what became of it:
// one the CLI had already finished is followed to its end.
func (r *remoteRun) cancel() int {
	// A second ctrl+c now ends afk itself.
	r.stop()
	ctx, done := context.WithTimeout(context.Background(), 30*time.Second)
	defer done()
	err := r.c.Call(ctx, http.MethodDelete, "/v1/afk/signin/"+r.f.ID, nil, nil)
	var he *host.Error
	switch {
	case err == nil:
		fmt.Fprintln(r.stdout, "\nSign-in cancelled.")
		return 1
	case errors.As(err, &he) && he.Status == http.StatusConflict:
		// Ended already, or the CLI finished and is being checked.
		fmt.Fprintln(r.stdout, "\nThe CLI had already finished; waiting for how it went…")
		for {
			if err := r.read(ctx); err != nil {
				fmt.Fprintf(r.stderr, "afk harness login: %v\n", hostErr(err))
				return 1
			}
			if r.f.State.Done() {
				return r.outcome()
			}
			select {
			case <-ctx.Done():
				fmt.Fprintln(r.stderr, "afk harness login: the host didn't say how the sign-in ended")
				return 1
			case <-time.After(remotePoll):
			}
		}
	case errors.As(err, &he) && he.Status == http.StatusNotFound:
		fmt.Fprintf(r.stderr, "\nafk harness login: %v\n", errGone)
		return 1
	}
	fmt.Fprintf(r.stderr, "\nafk harness login: couldn't cancel the sign-in: %v\n", hostErr(err))
	return 1
}

// askCode asks for the code the vendor's page shows until the host takes
// one, or the sign-in ends. end says loginRemote returns n.
func (r *remoteRun) askCode(ctx context.Context, o hops) (n int, end bool) {
	if o.line == nil {
		fmt.Fprintln(r.stderr, "afk harness login: this sign-in needs the code from the vendor's page typed in, and nothing here can read it")
		return r.cancel(), true
	}
	for {
		fmt.Fprint(r.stdout, "Paste the code the page shows, then Enter: ")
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
				return r.cancel(), true
			case <-failed:
				tick.Stop()
				fmt.Fprintln(r.stderr, "\nafk harness login: the input closed before a code was given")
				return r.cancel(), true
			case s = <-got:
				break wait
			case <-tick.C:
				// It may end without a code here: run out of time, or
				// be cancelled from the web UI.
				err := r.poll(ctx)
				if err != nil && ctx.Err() == nil {
					tick.Stop()
					fmt.Fprintf(r.stderr, "\nafk harness login: %v\n", hostErr(err))
					return 1, true
				}
				if err == nil && r.f.State.Done() {
					tick.Stop()
					fmt.Fprintln(r.stdout)
					return 0, false
				}
			}
		}
		tick.Stop()
		if s == "" {
			continue
		}
		err := r.c.Call(ctx, http.MethodPost, "/v1/afk/signin/"+r.f.ID+"/code", map[string]string{"code": s}, nil)
		if ctx.Err() != nil {
			return r.cancel(), true
		}
		var he *host.Error
		switch {
		case err == nil:
			fmt.Fprintln(r.stdout, "Given to the CLI. Checking…")
			return 0, false
		case errors.As(err, &he) && he.Status == http.StatusBadRequest:
			// Cut short or the wrong shape: the sign-in still waits.
			fmt.Fprintln(r.stderr, he.Msg)
		case errors.As(err, &he) && he.Status == http.StatusConflict:
			// A code came from elsewhere, or it ended: follow it.
			fmt.Fprintln(r.stderr, he.Msg)
			return 0, false
		case errors.As(err, &he) && he.Status == http.StatusNotFound:
			fmt.Fprintf(r.stderr, "afk harness login: %v\n", errGone)
			return 1, true
		default:
			fmt.Fprintf(r.stderr, "afk harness login: %v\n", hostErr(err))
			return r.cancel(), true
		}
	}
}

// hostErr is what afk host said, without the transport's words.
func hostErr(err error) string {
	var he *host.Error
	if errors.As(err, &he) {
		return he.Msg
	}
	if errors.Is(err, errGone) {
		return err.Error()
	}
	return "can't reach afk host: " + err.Error()
}
