package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/signin"
)

// signinCLI is a CLI whose sign-in can be relayed.
type signinCLI struct {
	CLI       string `json:"cli"`
	Kind      string `json:"kind"`
	Installed bool   `json:"installed"`
}

// signinRoutes lets a client on another machine sign a CLI in on this
// one: the CLI runs its own sign-in here, AFK passes on the vendor's
// link (and device code), and for Claude types in the code the vendor's
// page shows. The CLI writes its own login; AFK never reads it. Every
// route needs the highest control level.
func signinRoutes(api *host.API, h *hostDeps, relay *signin.Relay) {
	env := harness.HostEnv()
	// seen drops the web UI's kept CLIs view before an ended sign-in is
	// shown, so a page that reloads its CLIs on seeing it gets the new
	// status, even when signinEnded hasn't run yet.
	seen := func(f signin.Flow) signin.Flow {
		if f.State.Done() && h.forgetWeb != nil {
			h.forgetWeb()
		}
		return f
	}
	api.GetAt("/v1/afk/signin", host.StartRuns, func(context.Context, *host.Request) (any, error) {
		clis := []signinCLI{}
		for _, a := range harness.All() {
			rem := a.Manifest.Auth.Remote
			if !rem.Offered() {
				continue
			}
			bin := harness.Locate(env, harness.Adapter{Bins: []string{rem.Login[0]}})
			clis = append(clis, signinCLI{CLI: a.Name, Kind: rem.Kind, Installed: bin != ""})
		}
		out := map[string]any{"schema": "afk-signin/1", "machine": h.machine, "clis": clis}
		if f, ok := relay.Current(); ok {
			out["current"] = f
		}
		return out, nil
	})
	api.GetAt("/v1/afk/signin/{id}", host.StartRuns, func(_ context.Context, r *host.Request) (any, error) {
		f, ok := relay.Get(r.PathValue("id"))
		if !ok {
			return nil, host.Errorf(http.StatusNotFound, "no sign-in %s (an ended one is kept 10 minutes)", r.PathValue("id"))
		}
		return seen(f), nil
	})
	cliOf := func(r *host.Request) string { return r.PathValue("cli") }
	api.Do(http.MethodPost, "/v1/afk/signin/{cli}/start", "signin.start", host.StartRuns, cliOf, func(_ context.Context, r *host.Request) (any, error) {
		name := r.PathValue("cli")
		a, ok := harness.Lookup(name)
		if !ok {
			return nil, host.Errorf(http.StatusNotFound, "%s isn't a CLI AFK knows", name)
		}
		rem := a.Manifest.Auth.Remote
		if !rem.Offered() {
			return nil, host.Errorf(http.StatusBadRequest, "%s has no sign-in AFK can relay; run afk harness login %s on this machine", a.Name, a.Name)
		}
		bin := harness.Locate(env, harness.Adapter{Bins: []string{rem.Login[0]}})
		if bin == "" {
			return nil, host.Errorf(http.StatusBadRequest, "%s isn't installed on this machine", a.Name)
		}
		who := r.Who
		f, err := relay.Start(signin.Start{
			CLI: a.Name, Bin: bin, Remote: rem,
			Env:   signinEnv(a, os.Environ()),
			Check: func(ctx context.Context) (bool, bool) { return signinCheck(ctx, env, a) },
			Ended: func(f signin.Flow) { signinEnded(api, h, who, f) },
		})
		if errors.Is(err, signin.ErrBusy) {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		return f, nil
	})
	api.Do(http.MethodPost, "/v1/afk/signin/{id}/code", "signin.code", host.StartRuns, nil, func(_ context.Context, r *host.Request) (any, error) {
		var body struct {
			Code string `json:"code"`
		}
		if err := r.Decode(&body); err != nil {
			return nil, err
		}
		err := relay.Code(r.PathValue("id"), body.Code)
		switch {
		case errors.Is(err, signin.ErrNotFound):
			return nil, host.Errorf(http.StatusNotFound, "%v", err)
		case errors.Is(err, signin.ErrBadCode), errors.Is(err, signin.ErrNoCode), errors.Is(err, signin.ErrPartCode):
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		case err != nil:
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		f, _ := relay.Get(r.PathValue("id"))
		return seen(f), nil
	})
	api.Do(http.MethodDelete, "/v1/afk/signin/{id}", "signin.cancel", host.StartRuns, nil, func(_ context.Context, r *host.Request) (any, error) {
		if err := relay.Cancel(r.PathValue("id")); errors.Is(err, signin.ErrEnded) || errors.Is(err, signin.ErrFinishing) {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		} else if err != nil {
			return nil, host.Errorf(http.StatusNotFound, "%v", err)
		}
		f, _ := relay.Get(r.PathValue("id"))
		return f, nil
	})
}

// signinEnv is the CLI's environment: no browser opens here (the link is
// for the other machine), and nothing of a parent session leaks in.
func signinEnv(a harness.Adapter, base []string) []string {
	env := a.Manifest.ScrubNested(base)
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "BROWSER", "DISPLAY", "WAYLAND_DISPLAY":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "BROWSER=true")
}

// signinCheck asks the CLI itself whether it is signed in now. A check
// that goes by another program's login (Copilot asks gh) can't tell, so
// it gives no answer.
func signinCheck(ctx context.Context, env harness.Env, a harness.Adapter) (signedIn, known bool) {
	if a.Manifest.Auth.StatusVia != "" {
		return false, false
	}
	ans := harness.StatusCheck(ctx, env, a, 15*time.Second)
	return ans.State == harness.AuthOK, ans.Known
}

// signinEnded writes how the sign-in ended to the audit log (never the
// link or a code) and drops the sign-in answers AFK had kept.
func signinEnded(api *host.API, h *hostDeps, who string, f signin.Flow) {
	if err := core.ForgetSignIns(h.home, os.Getenv); err != nil && h.logf != nil {
		h.logf("sign-in of %s: couldn't drop the kept sign-in answers: %v", f.CLI, err)
	}
	if h.forgetWeb != nil {
		h.forgetWeb()
	}
	e := host.Entry{Who: who, Action: "signin.end", Target: f.CLI + " " + f.ID + " " + string(f.State), OK: f.State == signin.SignedIn, Error: f.Error}
	api.Audit.Add(e)
	if api.Bus != nil {
		api.Bus.Publish(host.AuditEvent, "", e)
	}
}
