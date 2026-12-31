package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/gguf"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/usagehist"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// webDeps are what the web UI's resources read through the TUI's own
// code (panelSource), with the slow views kept for a little while, so a
// page that reloads doesn't ask every CLI again.
type webDeps struct {
	h *hostDeps

	mu       sync.Mutex
	status   *tui.StatusView
	statusAt time.Time
	harn     *tui.HarnessesView
	harnAt   time.Time
	// gen counts forget calls: a view read before a change isn't kept
	// after it.
	gen int
}

// webKeep is how long a slow view is served again.
const webKeep = 30 * time.Second

func (d *webDeps) panel() panelSource {
	return newPanelSource(d.h.newCore(), "")
}

func (d *webDeps) statusView(ctx context.Context, fresh bool) (*tui.StatusView, error) {
	d.mu.Lock()
	if !fresh && d.status != nil && time.Since(d.statusAt) < webKeep {
		v := d.status
		d.mu.Unlock()
		return v, nil
	}
	gen := d.gen
	d.mu.Unlock()
	v, err := d.panel().Status(ctx)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.gen == gen {
		d.status, d.statusAt = v, time.Now()
	}
	d.mu.Unlock()
	return v, nil
}

func (d *webDeps) harnesses(ctx context.Context, fresh bool) (*tui.HarnessesView, error) {
	d.mu.Lock()
	if !fresh && d.harn != nil && time.Since(d.harnAt) < webKeep {
		v := d.harn
		d.mu.Unlock()
		return v, nil
	}
	gen := d.gen
	d.mu.Unlock()
	v, err := d.panel().Harnesses(ctx)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.gen == gen {
		d.harn, d.harnAt = v, time.Now()
	}
	d.mu.Unlock()
	return v, nil
}

// forget drops the kept views after a change.
func (d *webDeps) forget() {
	d.mu.Lock()
	d.status, d.harn = nil, nil
	d.gen++
	d.mu.Unlock()
}

// webConfigRow is one setting as the web UI's settings show it.
type webConfigRow struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Group string `json:"group"`
	Label string `json:"label"`
	Desc  string `json:"desc,omitempty"`
	// Choices are the values it takes (none when it's typed); Input is
	// what a typed value starts with, Hint what is said beside it.
	Choices []string `json:"choices,omitempty"`
	Input   string   `json:"input,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	// Editable is whether it can be changed here at all; Locked, when
	// set, is why the web UI leaves it to the TUI.
	Editable bool   `json:"editable"`
	Locked   string `json:"locked,omitempty"`
	// Removable is the section x takes out (a route rule).
	Removable string `json:"removable,omitempty"`
}

// webGroups are the settings the web UI may change: the everyday ones.
// The rest (keys, secrets, gateways, hooks, packs, permissions, the
// CLIs' own files) are changed in the TUI, where you are at the computer.
var webGroups = []string{"Routing", "Route rules", "Conversations", "Context", "Alerts", "Background runs", "Benchmarks"}

// webNever are settings the web UI never changes, whatever their group:
// they cost money, widen what can reach AFK, or run things.
var webNever = []string{
	"route.allow_metered", "route.zero_spend", "assist.allow_metered", "host.service", "host.serve", webOpenKey,
	tui.PilotStopHotkey, tui.PilotTalkHotkey, tui.PilotVoiceSetupKey, tui.PilotStartKey,
	pilotOpenKey, tui.PilotInspectKey, tui.PilotStopTestKey, tui.PilotTalkKey, tui.PilotVoiceKey, tui.PilotWriterKey, tui.PilotComposeKey,
}

// webLock says why the web UI leaves a row to the TUI ("" when it may
// change it).
func webLock(key, group string, e tui.ConfigEdit) string {
	const tuiOnly = "change it in the TUI (afk, Config tab)"
	switch {
	case strings.HasPrefix(key, "web."):
		return "the web UI's own settings are changed only in the TUI or with afk config"
	case slices.Contains(webNever, key):
		return "it can cost money or widen access: " + tuiOnly
	case !slices.Contains(webGroups, group):
		return tuiOnly
	case strings.HasPrefix(key, ruleProject), strings.HasPrefix(key, rulePack):
		return "it isn't yours to change here"
	case e.Secret || e.MaskAfterAddress || e.Action != "":
		return tuiOnly
	case e.Confirm != "":
		return "it asks before it turns on: " + tuiOnly
	}
	return ""
}

// capWriter keeps the first max bytes written to it, then refuses the
// rest, which stops the writer feeding it.
type capWriter struct {
	max int
	b   bytes.Buffer
	cut bool
}

var errCut = errors.New("cut")

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - w.b.Len(); len(p) > room {
		w.b.Write(p[:max(room, 0)])
		w.cut = true
		return max(room, 0), errCut
	}
	return w.b.Write(p)
}

// webHidden reports whether a setting's value is a command: a hook's,
// or the command that fetches a secret (cmd:...). The web UI names it
// but leaves what it runs to the TUI.
func webHidden(key, val string) bool {
	return strings.HasPrefix(key, "hook.") || strings.HasPrefix(strings.TrimSpace(val), "cmd:")
}

// pendingOn names what the next sync would switch on: a server or skill
// waiting to be written into a CLI, as "name (cli)".
func (d *webDeps) pendingOn(ctx context.Context, kind string) ([]string, error) {
	var out []string
	add := func(name string, cells map[string]string) {
		for cli, c := range cells {
			if c == "pending" {
				out = append(out, name+" ("+cli+")")
			}
		}
	}
	if kind == "skills" {
		v, err := d.panel().Skills(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range v.Rows {
			add(r.Name, r.Cells)
		}
	} else {
		v, err := d.panel().MCP(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range v.Rows {
			add(r.Name, r.Cells)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (d *webDeps) configRows(ctx context.Context) (map[string]any, map[string]webConfigRow, error) {
	v, err := d.panel().Config(ctx)
	if err != nil {
		return nil, nil, err
	}
	tui.SortConfig(v)
	rows := []webConfigRow{}
	byKey := map[string]webConfigRow{}
	for _, kv := range v.Rows {
		key, val := kv[0], kv[1]
		group, label, desc := tui.ConfigInfo(key)
		row := webConfigRow{Key: key, Value: val, Group: group, Label: strings.TrimSpace(label), Desc: desc}
		if webHidden(key, val) {
			// What runs on this computer stays in the TUI, shown too.
			row.Value = "set (shown in the TUI)"
		}
		if e, ok := v.Edit[key]; ok {
			row.Editable = true
			row.Choices, row.Input, row.Hint = e.Choices, e.Value, e.Hint
			if lock := webLock(key, group, e); lock != "" {
				row.Locked = lock
			} else if strings.HasPrefix(e.Remove, ruleKey) {
				row.Removable = e.Remove
			}
			if e.Secret || e.MaskAfterAddress {
				row.Input = ""
			}
			if webHidden(key, val) {
				row.Input, row.Removable = "", ""
				if row.Locked == "" {
					row.Locked = "it runs a command on this computer: change it in the TUI"
				}
			}
		}
		rows = append(rows, row)
		byKey[key] = row
	}
	return map[string]any{"schema": "afk-config/1", "path": v.Path, "groups": tui.ConfigGroups(), "rows": rows, "warnings": emptyIfNil(v.Warnings)}, byKey, nil
}

// webRacePatch binds both review and apply to the recorded candidate.
// A blind pair can only be applied via the race decision handler.
func webRacePatch(ctx context.Context, t worktree.Tree, rec runrec.Record, apply bool) (*worktree.Candidate, error) {
	if t.Running || t.Where != "race" || rec.Where != "race" || t.Run != rec.ID ||
		t.Dir() != rec.Dir || t.Branch != rec.Worktree || t.Base != rec.Base ||
		(!rec.AdaptiveSolo() && (apply || rec.Race == nil || !rec.Race.Blind)) {
		return nil, errors.New("cannot verify this candidate against its race record")
	}
	c, err := worktree.Capture(ctx, t)
	if err != nil {
		return nil, errors.New("cannot capture this candidate for review")
	}
	if c.Digest() != rec.Patch {
		c.Close()
		return nil, errors.New("patch changed after review, inspect afk worktrees")
	}
	return c, nil
}

// A missing or incomplete record cannot establish that this is a
// standard race. Never show a mutable diff beside a cached verdict.
func webRunDiff(ctx context.Context, runs string, t worktree.Tree, w *capWriter) error {
	if t.Where == "race" {
		rec, err := runrec.Get(runs, t.Run)
		if err != nil || rec.Where != "race" {
			return host.Errorf(http.StatusConflict, "cannot read the race record for review")
		}
		if rec.Race == nil || rec.Race.Blind || rec.Adaptive != nil {
			c, err := webRacePatch(ctx, t, rec, false)
			if err != nil {
				return host.Errorf(http.StatusConflict, "%v", err)
			}
			defer c.Close()
			return c.Show(w)
		}
		if rec.Race.ID == "" || rec.Race.Other == "" || (rec.Race.Side != "a" && rec.Race.Side != "b") {
			return host.Errorf(http.StatusConflict, "incomplete race record")
		}
	}
	return worktree.Patch(ctx, t, w)
}

func applyWebRun(ctx context.Context, runs string, t worktree.Tree) ([]string, error) {
	if t.Where != "race" {
		return worktree.Apply(ctx, t)
	}
	rec, err := runrec.Get(runs, t.Run)
	if err != nil {
		return nil, err
	}
	c, err := webRacePatch(ctx, t, rec, true)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	files, err := worktree.Changes(ctx, t)
	if err != nil {
		return nil, err
	}
	return files, c.Apply(ctx)
}

func emptyIfNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// webRoutes adds what the web UI reads and does beyond the host's own
// resources. Each calls the code the TUI and the commands call.
func webRoutes(api *host.API, h *hostDeps) {
	d := &webDeps{h: h}
	h.forgetWeb = d.forget
	fresh := func(r *host.Request) bool { return r.URL.Query().Get("fresh") == "1" }

	api.Get("/v1/afk/status", func(ctx context.Context, r *host.Request) (any, error) {
		v, err := d.statusView(ctx, fresh(r))
		if err != nil {
			return nil, err
		}
		// pools names each CLI's plan pool, the name usage readings carry.
		return map[string]any{"schema": "afk-status-view/1", "machine": h.machine, "view": v, "pools": planPool}, nil
	})
	// The month's report, as afk report --json gives it, with the usage
	// readings it was built from so the page can draw each day.
	api.Get("/v1/afk/report", func(_ context.Context, r *host.Request) (any, error) {
		now := time.Now()
		from, to, err := monthBounds(r.URL.Query().Get("month"), now, time.Local)
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%s", err.Error())
		}
		readings, err := usagehist.Load(h.newCore().UsageHistoryPath(), from.Add(-8*24*time.Hour), to)
		if err != nil {
			return nil, err
		}
		if readings == nil {
			readings = []usagehist.Reading{}
		}
		rep := buildReport(runrec.LoadAll(runrec.DirFor(h.home, os.Getenv), from), readings, from, to, now)
		return map[string]any{"schema": "afk-web-report/1", "machine": h.machine, "report": rep, "readings": readings, "now": runrec.Stamp(now)}, nil
	})
	api.Get("/v1/afk/harnesses", func(ctx context.Context, r *host.Request) (any, error) {
		v, err := d.harnesses(ctx, fresh(r))
		if err != nil {
			return nil, err
		}
		return map[string]any{"schema": "afk-harnesses-view/1", "machine": h.machine, "view": v}, nil
	})
	// This machine's hardware, read afresh: what the Local tab shows.
	api.Get("/v1/afk/machine", func(ctx context.Context, _ *host.Request) (any, error) {
		m := probeMachine(ctx)
		return map[string]any{"schema": "afk-machine-view/1", "machine": h.machine, "view": m}, nil
	})
	// What each GPU is doing now and whose programs hold it (afk local
	// gpu --json --once, kept five seconds).
	api.Get("/v1/afk/local/gpu", func(ctx context.Context, _ *host.Request) (any, error) {
		return map[string]any{"schema": "afk-gpu-now-view/1", "machine": h.machine, "view": gpuNowCached(ctx)}, nil
	})
	// Which models can run here: what the sources that are on list,
	// checked against the machine, read afresh. It downloads nothing.
	api.Get("/v1/afk/local/models", func(ctx context.Context, _ *host.Request) (any, error) {
		view := map[string]any{}
		v, err := modelsView(ctx, modelsOpts{})
		if err != nil {
			view["error"] = err.Error()
		} else {
			view["sources"] = v
			view["huggingface_token"] = hfTokenState()
		}
		return map[string]any{"schema": "afk-local-models-view/2", "machine": h.machine, "view": view}, nil
	})
	// A Hugging Face search for GGUF models (q: words), or one repo's
	// quantizations checked against this machine (q: owner/name). It
	// reads Hugging Face only (a repo's file list and one header) and
	// changes nothing here, but it downloads up to a few hundred MB with
	// the host's Hugging Face token, so it takes the manage level.
	api.Do(http.MethodGet, "/v1/afk/local/search", "local.search", host.Manage, func(r *host.Request) string { return gguf.Clean(r.URL.Query().Get("q"), 200) }, func(ctx context.Context, r *host.Request) (any, error) {
		qv := r.URL.Query()
		q := strings.TrimSpace(qv.Get("q"))
		if q == "" {
			return nil, host.Errorf(http.StatusBadRequest, "q names words to search for, or a repo (owner/name)")
		}
		ctxN := localmodels.TargetCtx
		if c := qv.Get("ctx"); c != "" {
			n, err := parseCtx(c)
			if err != nil {
				return nil, host.Errorf(http.StatusBadRequest, "%v", err)
			}
			ctxN = n
		}
		rev := qv.Get("rev")
		if rev != "" && !localsearch.LooksLikeRepo(q) {
			return nil, host.Errorf(http.StatusBadRequest, "rev goes with a repo (owner/name)")
		}
		// Input errors are the caller's (400); 502 is for Hugging Face.
		if rev != "" && !localstore.ValidRevision(rev) {
			return nil, host.Errorf(http.StatusBadRequest, "rev %q isn't a branch, tag or commit name", gguf.Clean(rev, 80))
		}
		if !localsearch.LooksLikeRepo(q) && len(q) > 200 {
			return nil, host.Errorf(http.StatusBadRequest, "search for one to 200 characters")
		}
		rep, err := runLocalSearch(ctx, q, rev, ctxN, 20)
		if errors.Is(err, errHFOff) {
			// Nothing was asked of Hugging Face, so it isn't a 502.
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		// A gated, private or missing repo is an answer about the repo
		// asked for, not Hugging Face failing.
		if errors.Is(err, localstore.ErrRefused) {
			return nil, host.Errorf(http.StatusForbidden, "%v", err)
		}
		if errors.Is(err, localstore.ErrNotFound) || errors.Is(err, localsearch.ErrNoGGUF) {
			return nil, host.Errorf(http.StatusNotFound, "%v", err)
		}
		if err != nil {
			return nil, host.Errorf(http.StatusBadGateway, "%v", err)
		}
		return map[string]any{"schema": "afk-local-search-view/1", "machine": h.machine, "view": rep}, nil
	})
	// Reading the sources again writes only AFK's own cache, from the
	// addresses of the sources that are on.
	api.Do(http.MethodPost, "/v1/afk/local/catalog/update", "local.catalog.update", host.Manage, func(*host.Request) string { return "sources" }, func(ctx context.Context, _ *host.Request) (any, error) {
		said, err := refreshSources(ctx)
		if err != nil {
			return nil, host.Errorf(http.StatusBadGateway, "%v", err)
		}
		return map[string]string{"said": said}, nil
	})
	// Turning a model source on or off is a setting ([local.sources]).
	for _, verb := range []string{"on", "off"} {
		api.Do(http.MethodPost, "/v1/afk/local/sources/{id}/"+verb, "local.sources."+verb, host.Manage, func(r *host.Request) string { return gguf.Clean(r.PathValue("id"), 40) }, func(ctx context.Context, r *host.Request) (any, error) {
			home, _ := os.UserHomeDir()
			said, err := setSource(config.PathsFor(home, os.Getenv), r.PathValue("id"), verb == "on")
			if err != nil {
				return nil, host.Errorf(http.StatusBadRequest, "%v", err)
			}
			api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": "local.sources"})
			return map[string]string{"said": said}, nil
		})
	}
	// The engines here, read afresh. Installing, updating and removing
	// one can need root or a script to be read first, so the web UI
	// shows the command to run in a terminal; starting and stopping a
	// server AFK runs on 127.0.0.1 is done here.
	api.Get("/v1/afk/local/engines", func(ctx context.Context, _ *host.Request) (any, error) {
		_, e := engineOps()
		m := probeMachine(ctx)
		var view []engineText
		for _, in := range probeEngines(ctx, e, &m) {
			d := describeEngine(in)
			d.Checks = engineChecks(e, in)
			d.Speeds = engineSpeeds(e, in)
			view = append(view, d)
		}
		runs := localrun.Records(e.State)
		localrun.Statuses(ctx, runRunner, runs)
		if runs == nil {
			runs = []localrun.Record{}
		}
		// The addresses of engines of the user's own ([local] urls).
		urls := []string{}
		home, _ := os.UserHomeDir()
		f, err := config.Load(config.PathsFor(home, os.Getenv).Config)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("AFK's config can't be read: %w", err)
		}
		if f != nil && f.Local.URLs != nil {
			urls = f.Local.URLs
		}
		return map[string]any{"schema": "afk-local-engines-view/1", "machine": h.machine, "view": map[string]any{"engines": view, "runs": runs, "run_speeds": recipeSpeeds(e), "urls": urls}}, nil
	})
	// Stopping a container AFK started (afk local run) only takes it
	// away; starting one pulls an image and is done in a terminal.
	api.Do(http.MethodPost, "/v1/afk/local/runs/{name}/stop", "local.run.stop", host.Manage, func(r *host.Request) string { return r.PathValue("name") }, func(ctx context.Context, r *host.Request) (any, error) {
		_, e := engineOps()
		for _, rec := range localrun.Records(e.State) {
			if rec.Name != r.PathValue("name") {
				continue
			}
			release, err := localrun.Claim(e.State, rec.Name)
			if err != nil {
				return nil, host.Errorf(http.StatusConflict, "%s: %v", rec.Name, err)
			}
			defer release()
			// Read again under the claim: a run that finished meanwhile
			// left a newer record.
			rec, ok := localrun.Find(e.State, rec.Name)
			if !ok {
				return nil, host.Errorf(http.StatusNotFound, "AFK started no container %q", r.PathValue("name"))
			}
			if _, err := localrun.StopRecord(ctx, runRunner, rec); err != nil {
				return nil, host.Errorf(http.StatusConflict, "%v", err)
			}
			_ = localrun.Forget(e.State, rec.Name)
			_ = os.RemoveAll(filepath.Join(localrun.Dir(e.State), "files", rec.Name))
			if rec.Runtime.Name == localrun.Native {
				return map[string]string{"said": "Stopped " + rec.Name + "."}, nil
			}
			return map[string]string{"said": "Stopped and removed " + rec.Name + "."}, nil
		}
		return nil, host.Errorf(http.StatusNotFound, "AFK started no container %q", r.PathValue("name"))
	})
	for _, verb := range []string{"start", "stop"} {
		// Starting a server runs a program, as starting a run does.
		level := host.Manage
		if verb == "start" {
			level = host.StartRuns
		}
		api.Do(http.MethodPost, "/v1/afk/local/engines/{name}/"+verb, "local.engine."+verb, level, func(r *host.Request) string { return r.PathValue("name") }, func(ctx context.Context, r *host.Request) (any, error) {
			man, ok := localengine.Lookup(r.PathValue("name"))
			if !ok {
				return nil, host.Errorf(http.StatusNotFound, "AFK doesn't know an engine %q", r.PathValue("name"))
			}
			_, e := engineOps()
			in := localengine.DetectOne(ctx, e, man, nil)
			var msg string
			var err error
			if verb == "start" {
				msg, err = localengine.Start(ctx, e, man, in)
			} else {
				msg, err = localengine.Stop(ctx, e, man, in)
			}
			if err != nil {
				return nil, host.Errorf(http.StatusConflict, "%v", err)
			}
			return map[string]string{"said": msg}, nil
		})
	}
	api.Get("/v1/afk/keys", func(ctx context.Context, _ *host.Request) (any, error) {
		v, err := d.panel().API(ctx)
		if err != nil {
			return nil, err
		}
		v.PlanWarning = ""
		return map[string]any{"schema": "afk-keys-view/1", "machine": h.machine, "view": v}, nil
	})
	// Revoking only takes access away, so the web UI may do it. Making or
	// rotating a key shows its secret once: that stays in the TUI.
	api.Do(http.MethodPost, "/v1/afk/keys/{name}/revoke", "key.revoke", host.Manage, func(r *host.Request) string { return r.PathValue("name") }, func(ctx context.Context, r *host.Request) (any, error) {
		res, err := d.panel().APIDo(ctx, "revoke", r.PathValue("name"))
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": "keys"})
		return map[string]string{"said": res.Text}, nil
	})
	api.Get("/v1/afk/config", func(ctx context.Context, _ *host.Request) (any, error) {
		out, _, err := d.configRows(ctx)
		return out, err
	})
	api.Do(http.MethodPost, "/v1/afk/config/{key...}", "config.set", host.Manage, func(r *host.Request) string { return r.PathValue("key") }, func(ctx context.Context, r *host.Request) (any, error) {
		key := r.PathValue("key")
		var in struct {
			Value string `json:"value"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		_, byKey, err := d.configRows(ctx)
		if err != nil {
			return nil, err
		}
		row, ok := byKey[key]
		if !ok || !row.Editable {
			return nil, host.Errorf(http.StatusNotFound, "%s is not a setting that can be changed", key)
		}
		if row.Locked != "" {
			return nil, host.Errorf(http.StatusForbidden, "%s: %s", key, row.Locked)
		}
		if row.Choices != nil && !slices.Contains(row.Choices, in.Value) {
			return nil, host.Errorf(http.StatusBadRequest, "%s is one of %s", key, strings.Join(row.Choices, ", "))
		}
		msg, err := d.panel().ConfigSet(ctx, key, in.Value)
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		d.forget()
		api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": key})
		return map[string]string{"key": key, "said": msg}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/rules", "rule.add", host.Manage, func(*host.Request) string { return "" }, func(ctx context.Context, r *host.Request) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		msg, err := d.panel().ConfigSet(ctx, ruleNew, in.Name)
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": ruleKey + strings.TrimSpace(in.Name)})
		return map[string]string{"said": msg}, nil
	})
	api.Do(http.MethodDelete, "/v1/afk/rules/{name}", "rule.remove", host.Manage, func(r *host.Request) string { return r.PathValue("name") }, func(ctx context.Context, r *host.Request) (any, error) {
		name := r.PathValue("name")
		msg, err := d.panel().ConfigRemove(ctx, ruleKey+name)
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": ruleKey + name})
		return map[string]string{"said": msg}, nil
	})
	api.Get("/v1/afk/rules", func(ctx context.Context, _ *host.Request) (any, error) {
		st, err := h.newCore().LoadSettings("")
		if err != nil {
			return nil, err
		}
		return map[string]any{"schema": "afk-rules/1", "rules": emptyIfNil(st.Rules), "tasks": config.RuleTasks, "classes": config.RuleClasses}, nil
	})
	// Test a task: what the rules do to it and the route left. Nothing
	// is sent to a CLI.
	api.Do(http.MethodPost, "/v1/afk/rules/test", "rules.test", host.Look, func(*host.Request) string { return "" }, func(ctx context.Context, r *host.Request) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
			Task   string `json:"task"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Prompt) == "" && in.Task == "" {
			return nil, host.Errorf(http.StatusBadRequest, "needs a task to test")
		}
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		ex, err := h.newCore().Explain(ctx, engine.RouteFlags{Task: in.Task}, in.Prompt)
		if err != nil {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		return map[string]any{"task": ex.Task, "task_guessed": ex.TaskGuessed, "rules": ex.Rules, "choice": ex.Choice, "by_harness": ex.ByHarness, "mcp_note": ex.MCPNote}, nil
	})
	// The CLIs' skills and MCP servers, as the TUI's tabs show them. What
	// an entry runs or where it points stays out: the web UI shows names
	// and states, and leaves commands and addresses to the TUI.
	api.Get("/v1/afk/skills", func(ctx context.Context, _ *host.Request) (any, error) {
		v, err := d.panel().Skills(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"schema": "afk-skills-view/1", "view": v}, nil
	})
	api.Get("/v1/afk/mcp", func(ctx context.Context, _ *host.Request) (any, error) {
		v, err := d.panel().MCP(ctx)
		if err != nil {
			return nil, err
		}
		for i := range v.Rows {
			v.Rows[i].Where, v.Rows[i].Token, v.Rows[i].Env, v.Rows[i].Files = "", "", nil, nil
		}
		for i := range v.Found {
			v.Found[i].Where = ""
		}
		return map[string]any{"schema": "afk-mcp-view/1", "view": v}, nil
	})
	// Syncing writes what AFK already keeps into each CLI's own files;
	// keeping a CLI's edit or restoring AFK's copy settles a drift, and
	// switching an entry off for one CLI stops it. Switching one on runs
	// its code again, so that stays in the TUI.
	for _, kind := range []string{"skills", "mcp"} {
		do := func(ctx context.Context, op string, args ...string) (string, error) {
			if kind == "skills" {
				return d.panel().SkillsDo(ctx, op, args...)
			}
			return d.panel().MCPDo(ctx, op, args...)
		}
		api.Do(http.MethodPost, "/v1/afk/"+kind+"/{op}", kind+".do", host.Manage, func(r *host.Request) string { return r.PathValue("op") }, func(ctx context.Context, r *host.Request) (any, error) {
			op := r.PathValue("op")
			var in struct {
				Name string `json:"name"`
				CLI  string `json:"cli"`
			}
			if err := r.Decode(&in); err != nil {
				return nil, err
			}
			var msg string
			var err error
			if op == "sync" || op == "disable" {
				// A sync writes every change waiting, and one that
				// switches a server or skill on runs its code: those
				// wait for the TUI.
				on, perr := d.pendingOn(ctx, kind)
				if perr != nil {
					return nil, perr
				}
				if len(on) > 0 {
					return nil, host.Errorf(http.StatusConflict, "a sync now would also switch on %s, which runs code: sync in the TUI (afk, %s tab, s)", strings.Join(on, ", "), map[string]string{"skills": "Skills", "mcp": "MCP"}[kind])
				}
			}
			switch op {
			case "sync":
				msg, err = do(ctx, "sync")
			case "keep", "restore", "disable":
				if in.Name == "" || in.CLI == "" {
					return nil, host.Errorf(http.StatusBadRequest, "%s needs a name and a CLI", op)
				}
				msg, err = do(ctx, op, in.Name, in.CLI)
				if err == nil && op == "disable" {
					// The TUI waits for s; here the change is written at once.
					if _, serr := do(ctx, "sync"); serr != nil {
						// The setting is saved; only the CLI's file lags.
						api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": kind})
						return nil, host.Errorf(http.StatusConflict, "%s is off for %s in AFK, but writing that into %s failed: %v. Sync again once that's fixed", in.Name, in.CLI, in.CLI, serr)
					}
					msg = fmt.Sprintf("%s is off for %s now.", in.Name, in.CLI)
				}
			default:
				return nil, host.Errorf(http.StatusNotFound, "%s %s is done in the TUI (afk, %s tab)", kind, op, map[string]string{"skills": "Skills", "mcp": "MCP"}[kind])
			}
			if err != nil {
				return nil, host.Errorf(http.StatusBadRequest, "%v", err)
			}
			api.Bus.Publish(host.ConfigChanged, "", map[string]string{"key": kind})
			return map[string]string{"said": msg}, nil
		})
	}
	api.Do(http.MethodPost, "/v1/afk/plans/clear-marks", "plans.clear_marks", host.Manage, func(*host.Request) string { return "" }, func(ctx context.Context, _ *host.Request) (any, error) {
		msg, err := d.panel().ClearMarks(ctx)
		if err != nil {
			return nil, err
		}
		d.forget()
		api.Bus.Publish(host.PlansChanged, "", nil)
		return map[string]string{"said": msg}, nil
	})

	// A run's changes: the diff, and bringing them in or throwing them
	// away, as afk runs diff, apply and discard do.
	// One change at a time to a run's worktree: an apply that reads it
	// while a discard removes it could bring deletions in.
	var runMu sync.Mutex
	busyRuns := map[string]*sync.Mutex{}
	lockRun := func(id string) func() {
		runMu.Lock()
		m := busyRuns[id]
		if m == nil {
			m = &sync.Mutex{}
			busyRuns[id] = m
		}
		runMu.Unlock()
		m.Lock()
		return m.Unlock
	}
	tree := func(id string) (worktree.Tree, error) {
		if st, busy := bgBusy(id); busy {
			return worktree.Tree{}, host.Errorf(http.StatusConflict, "%s is still %s in the background; stop it first", id, st)
		}
		t, err := worktree.Load(worktreeRoot(), id)
		if errors.Is(err, worktree.ErrNoWorktree) {
			return t, host.Errorf(http.StatusNotFound, "%s has no changes waiting: they were applied or discarded, or it changed nothing", id)
		}
		if err != nil {
			return t, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		if t.Running {
			return t, host.Errorf(http.StatusConflict, "%s is still running", id)
		}
		if t.Where == "race" {
			rec, err := runrec.Get(runrec.DirFor(h.home, os.Getenv), id)
			if err != nil || !rec.AdaptiveSolo() || rec.Worktree != t.Branch || rec.Dir != t.Dir() {
				return t, host.Errorf(http.StatusConflict, "%s is a side of a race: pick a side instead", id)
			}
		}
		return t, nil
	}
	api.Get("/v1/afk/runs/{id}/diff", func(ctx context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		t, err := worktree.Load(worktreeRoot(), id)
		if errors.Is(err, worktree.ErrNoWorktree) {
			return map[string]any{"run": id, "waiting": false, "patch": ""}, nil
		}
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		// Cap the response at 2 MiB. Reviewed candidates are separately
		// bounded by worktree.MaxComparePatch before verifying the digest.
		w := &capWriter{max: 2 << 20}
		if err := webRunDiff(ctx, runrec.DirFor(h.home, os.Getenv), t, w); err != nil && !w.cut {
			return nil, err
		}
		cut, patch := w.cut, w.b.String()
		return map[string]any{"run": id, "waiting": !t.Running, "repo": t.Repo, "branch": t.Branch, "where": t.Where, "patch": patch, "cut": cut}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/runs/{id}/apply", "run.apply", host.Manage, nil, func(ctx context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		var in struct {
			Keep bool `json:"keep"`
		}
		if r.ContentLength != 0 {
			if err := r.Decode(&in); err != nil {
				return nil, err
			}
		}
		defer lockRun(id)()
		t, err := tree(id)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		files, err := applyWebRun(ctx, runrec.DirFor(h.home, os.Getenv), t)
		if err != nil {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		out := map[string]any{"run": id, "applied": emptyIfNil(files), "repo": t.Repo}
		if t.Where == "race" {
			out["retained"] = true
		} else if !in.Keep {
			if err := worktree.Discard(ctx, worktreeRoot(), t); err != nil {
				out["warning"] = "applied, but the worktree couldn't be removed: " + err.Error()
			}
		}
		api.Bus.Publish(host.RunsChanged, id, nil)
		return out, nil
	})
	api.Do(http.MethodPost, "/v1/afk/runs/{id}/discard", "run.discard", host.Manage, nil, func(ctx context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		defer lockRun(id)()
		t, err := tree(id)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err := worktree.Discard(ctx, worktreeRoot(), t); err != nil {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		api.Bus.Publish(host.RunsChanged, id, nil)
		return map[string]any{"run": id, "discarded": true}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/runs/{id}/rate", "run.rate", host.Manage, nil, func(_ context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		var in struct {
			Outcome string `json:"outcome"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		switch in.Outcome {
		case "", runrec.Solved, runrec.Partly, runrec.WrongPick:
		default:
			return nil, host.Errorf(http.StatusBadRequest, "outcome is solved, partly, wrong-pick or empty")
		}
		dir := runrec.DirFor(h.home, os.Getenv)
		if _, err := runrec.Rate(dir, id, in.Outcome); err != nil {
			if _, readErr := runrec.Get(dir, id); readErr != nil {
				return nil, host.Errorf(http.StatusNotFound, "no run record %s", id)
			}
			return nil, err
		}
		api.Bus.Publish(host.RunsChanged, id, nil)
		return map[string]string{"run": id, "outcome": in.Outcome}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/races/{id}/keep", "race.keep", host.Manage, nil, func(ctx context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		var in struct {
			Side string `json:"side"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		if in.Side != "a" && in.Side != "b" && in.Side != "none" {
			return nil, host.Errorf(http.StatusBadRequest, "side is a, b or none")
		}
		runs := runrec.DirFor(h.home, os.Getenv)
		sides, err := raceSides(runs, id)
		if err != nil {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		applied, warn, err := keep(ctx, worktreeRoot(), runs, sides, in.Side)
		if err != nil {
			return nil, host.Errorf(http.StatusConflict, "side %s not kept: %v", in.Side, err)
		}
		api.Bus.Publish(host.RunsChanged, id, nil)
		return map[string]any{"race": id, "kept": in.Side, "applied": emptyIfNil(applied), "warnings": emptyIfNil(warn)}, nil
	})

	// Start a background run, as afk bg does, in a checkout the runs
	// have used. Only with web.control manage+start-runs, and never in a
	// mode beyond edits.
	api.Get("/v1/afk/repos", func(context.Context, *host.Request) (any, error) {
		return map[string]any{"repos": recentRepos(h.home, 12)}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/runs", "run.start", host.StartRuns, func(*host.Request) string { return "" }, func(_ context.Context, r *host.Request) (any, error) {
		var in struct {
			Prompt string `json:"prompt"`
			Repo   string `json:"repo"`
			Mode   string `json:"mode"`
		}
		if err := r.Decode(&in); err != nil {
			return nil, err
		}
		in.Prompt = strings.TrimSpace(in.Prompt)
		if in.Prompt == "" {
			return nil, host.Errorf(http.StatusBadRequest, "needs a task")
		}
		// No mode picked is afk bg without --mode: edits, narrowed by
		// the checkout's own permissions.default.
		given := in.Mode != ""
		if !given {
			in.Mode = "edits"
		}
		if in.Mode != "read-only" && in.Mode != "edits" {
			return nil, host.Errorf(http.StatusBadRequest, "a run started from the web UI is read-only or edits; auto and yolo are started from the terminal")
		}
		if !slices.Contains(recentRepos(h.home, 50), in.Repo) {
			return nil, host.Errorf(http.StatusBadRequest, "%s isn't a checkout your runs have used; start the first run there from the terminal", in.Repo)
		}
		j, err := queueBG(in.Repo, bg.Job{Prompt: in.Prompt, Mode: in.Mode, ModeGiven: given})
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		api.Bus.Publish(host.RunsChanged, j.ID, nil)
		return map[string]string{"run": j.ID, "status": string(j.Status)}, nil
	})
}

// recentRepos are the checkouts the last month's runs started from,
// most recent first.
func recentRepos(home string, n int) []string {
	type seenAt struct {
		dir string
		at  time.Time
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	var cands []seenAt
	trees, _ := worktree.List(worktreeRoot())
	for _, t := range trees {
		if at, err := time.Parse(time.RFC3339, t.Created); err == nil && t.Repo != "" {
			cands = append(cands, seenAt{t.Repo, at})
		}
	}
	// A background run names its checkout in its job, which outlives a
	// worktree removed because the run changed nothing.
	inTree := func(dir string) bool {
		return strings.Contains(dir, string(filepath.Separator)+"worktrees"+string(filepath.Separator))
	}
	jobs, _ := bg.List(bgDir())
	for _, j := range jobs {
		if at, err := time.Parse(time.RFC3339, j.Created); err == nil && j.Repo != "" && filepath.IsAbs(j.Repo) && !inTree(j.Repo) {
			cands = append(cands, seenAt{j.Repo, at})
		}
	}
	for _, rec := range runrec.Load(runrec.DirFor(home, os.Getenv), cutoff) {
		dir := rec.Dir
		if dir == "" || !filepath.IsAbs(dir) || inTree(dir) {
			continue
		}
		at, err := time.Parse(time.RFC3339, rec.StartedAt)
		if err != nil {
			continue
		}
		cands = append(cands, seenAt{dir, at})
	}
	// Newest first, each checkout once, the last month only.
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].at.After(cands[j].at) })
	out := []string{}
	seen := map[string]bool{}
	for _, c := range cands {
		if len(out) >= n || c.at.Before(cutoff) {
			break
		}
		// A run started in a subfolder names the subfolder: the
		// checkout is the nearest folder above it with a .git.
		top, ok := checkoutTop(c.dir)
		if !ok || seen[top] {
			continue
		}
		seen[top] = true
		out = append(out, top)
	}
	return out
}

// checkoutTop is the nearest folder at or above dir that holds a .git.
func checkoutTop(dir string) (string, bool) {
	for d := filepath.Clean(dir); ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, true
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
}
