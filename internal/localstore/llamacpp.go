package localstore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LlamaRouter talks to `llama serve` in router mode: one server that
// downloads models into the hub cache and runs each loaded one as a
// child process of its own.
type LlamaRouter struct {
	Base   string // http://127.0.0.1:9931
	Client *http.Client
}

// RouterModel is one model the router knows.
type RouterModel struct {
	ID string `json:"id"`
	// Status is unloaded, downloading, loading, loaded, sleeping or
	// failed.
	Status    string `json:"status"`
	Source    string `json:"source"` // cache, models_dir, preset
	CanRemove bool   `json:"can_remove"`
	// TrainCtx is the context the model was trained for, not what a
	// load gives it.
	TrainCtx int `json:"context_length,omitempty"`
	// HasPreset says the router showed the preset section it holds for
	// the model (newer builds), and PresetCtx is that section's
	// ctx-size (0: none set). This is what the running router read,
	// not what the file says now.
	HasPreset bool `json:"has_preset,omitempty"`
	PresetCtx int  `json:"preset_ctx,omitempty"`
}

func (l LlamaRouter) client() *http.Client {
	if l.Client != nil {
		return l.Client
	}
	return http.DefaultClient
}

func (l LlamaRouter) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(l.Base, "/")+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return l.client().Do(req)
}

func routerErr(resp *http.Response, what string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil && len(e.Error) > 0 {
		var s string
		var o struct {
			Message string `json:"message"`
		}
		switch {
		case json.Unmarshal(e.Error, &s) == nil:
			msg = s
		case json.Unmarshal(e.Error, &o) == nil && o.Message != "":
			msg = o.Message
		}
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return fmt.Errorf("%s: llama.cpp answered %s: %s", what, resp.Status, msg)
}

// Models lists what the router knows, loaded or not.
func (l LlamaRouter) Models(ctx context.Context) ([]RouterModel, error) {
	resp, err := l.do(ctx, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, routerErr(resp, "list models")
	}
	var v struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value  string `json:"value"`
				Preset string `json:"preset"`
			} `json:"status"`
			Source    string `json:"source"`
			CanRemove bool   `json:"can_remove"`
			Ctx       int    `json:"context_length"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&v); err != nil {
		return nil, err
	}
	out := make([]RouterModel, 0, len(v.Data))
	for _, d := range v.Data {
		rm := RouterModel{ID: d.ID, Status: d.Status.Value, Source: d.Source, CanRemove: d.CanRemove, TrainCtx: d.Ctx}
		if d.Status.Preset != "" {
			rm.HasPreset, rm.PresetCtx = true, iniCtx(d.Status.Preset)
		}
		out = append(out, rm)
	}
	return out, nil
}

// iniCtx reads ctx-size from the preset section a router shows.
func iniCtx(ini string) int {
	for _, line := range strings.Split(ini, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if k = strings.TrimSpace(k); k == "ctx-size" || k == "c" || k == "LLAMA_ARG_CTX_SIZE" {
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			return n
		}
	}
	return 0
}

// ReloadPresets has the router read its model sources again
// (GET /models?reload=1) without a restart. A model whose preset
// changed is unloaded. Builds without it ignore the parameter.
func (l LlamaRouter) ReloadPresets(ctx context.Context) error {
	resp, err := l.do(ctx, http.MethodGet, "/models?reload=1", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return routerErr(resp, "reload models")
	}
	return nil
}

// Find is the model id among the router's ("" not found).
func (l LlamaRouter) Find(ctx context.Context, id string) (RouterModel, bool, error) {
	ms, err := l.Models(ctx)
	if err != nil {
		return RouterModel{}, false, err
	}
	for _, m := range ms {
		if m.ID == id {
			return m, true, nil
		}
	}
	return RouterModel{}, false, nil
}

// Device is one device's share of a loaded model, in bytes.
type Device struct {
	Kind    string `json:"kind"` // device or host
	Name    string `json:"name"`
	Model   int64  `json:"model"`
	Context int64  `json:"context"`
	Compute int64  `json:"compute"`
	Total   int64  `json:"total"`
	Free    int64  `json:"free"`
}

// LoadInfo is how a load went.
type LoadInfo struct {
	Ctx     int      `json:"n_ctx"`
	Devices []Device `json:"devices,omitempty"`
}

// sseEvent is one /models/sse message.
type sseEvent struct {
	Model string `json:"model"`
	Event string `json:"event"`
	Data  struct {
		Status   string `json:"status"`
		ExitCode *int   `json:"exit_code"`
		Progress json.RawMessage
		Memory   *struct {
			NCtx    int      `json:"n_ctx"`
			Devices []Device `json:"devices"`
		} `json:"memory"`
	} `json:"data"`
}

func (e *sseEvent) UnmarshalJSON(b []byte) error {
	type plain sseEvent
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var raw struct {
		Data struct {
			Progress json.RawMessage `json:"progress"`
		} `json:"data"`
	}
	_ = json.Unmarshal(b, &raw)
	p.Data.Progress = raw.Data.Progress
	*e = sseEvent(p)
	return nil
}

// watch opens the router's event stream, before the request whose
// events it waits for, so none are missed.
func (l LlamaRouter) watch(ctx context.Context) (*bufio.Scanner, io.Closer, error) {
	resp, err := l.do(ctx, http.MethodGet, "/models/sse", nil)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, nil, routerErr(resp, "watch models")
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	return sc, resp.Body, nil
}

func nextEvent(sc *bufio.Scanner) (sseEvent, bool) {
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var ev sseEvent
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) == nil {
			return ev, true
		}
	}
	return sseEvent{}, false
}

// mine reports whether an event is about id. A download event that
// names no model is taken as about the one being downloaded; any other
// must name it.
func (e sseEvent) mine(id string) bool {
	return e.Model == id || (e.Model == "" && strings.HasPrefix(e.Event, "download"))
}

// RouterIdle is how long a router pull waits without any event.
var RouterIdle = 5 * time.Minute

// Pull has the router download id ("owner/repo[:quant]") into the hub
// cache, telling progress as it goes.
func (l LlamaRouter) Pull(ctx context.Context, id string, progress Progress) error {
	// A stream that stays open but goes quiet would hold the pull for
	// ever: any event about id keeps it going, and RouterIdle without one
	// ends it.
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(RouterIdle, cancel)
	defer idle.Stop()
	quiet := func(err error) error {
		if parent.Err() == nil && ctx.Err() != nil {
			return fmt.Errorf("download %s: llama.cpp sent no word for %s; it may still be downloading (afk local pulled shows it)", id, RouterIdle)
		}
		return err
	}
	sc, closer, err := l.watch(ctx)
	if err != nil {
		return err
	}
	defer closer.Close()
	resp, err := l.do(ctx, http.MethodPost, "/models", map[string]string{"model": id})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return routerErr(resp, "download "+id)
	}
	resp.Body.Close()
	for {
		ev, ok := nextEvent(sc)
		if !ok {
			if ctx.Err() != nil {
				return quiet(ctx.Err())
			}
			return quiet(l.settled(ctx, id, "downloaded"))
		}
		if !ev.mine(id) {
			// Another model's progress says nothing about this one.
			continue
		}
		idle.Reset(RouterIdle)
		switch ev.Event {
		case "download_progress":
			var files map[string]struct {
				Done  int64 `json:"done"`
				Total int64 `json:"total"`
			}
			if progress != nil && json.Unmarshal(ev.Data.Progress, &files) == nil {
				for u, f := range files {
					name := u
					if i := strings.LastIndexByte(u, '/'); i >= 0 {
						name = u[i+1:]
					}
					progress(name, f.Done, f.Total)
				}
			}
		case "download_finished":
			return l.settled(ctx, id, "downloaded")
		case "download_failed":
			return fmt.Errorf("download %s failed; the router's log says why", id)
		case "model_status", "status_change":
			if ev.Data.Status == "failed" {
				return fmt.Errorf("download %s failed; the router's log says why", id)
			}
		}
	}
}

// Downloaded says a router model's status means its files are all
// there.
func Downloaded(status string) bool {
	switch status {
	case "unloaded", "sleeping", "loaded", "loading":
		return true
	}
	return false
}

// settled waits briefly for id to show with the wanted status
// ("downloaded" is any status that says its files are there).
func (l LlamaRouter) settled(ctx context.Context, id, want string) error {
	for i := 0; i < 20; i++ {
		m, ok, err := l.Find(ctx, id)
		if err != nil {
			return err
		}
		if ok && (m.Status == "failed" || m.Status == "incomplete") {
			return fmt.Errorf("%s shows as %s on the router; its log says why", id, m.Status)
		}
		if ok && (m.Status == want || (want == "downloaded" && Downloaded(m.Status))) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s doesn't show as %s on the router", id, want)
}

// Load has the router load id once (it generates nothing) and says the
// context it got and the memory it took on each device.
func (l LlamaRouter) Load(ctx context.Context, id string) (LoadInfo, error) {
	sc, closer, err := l.watch(ctx)
	if err != nil {
		return LoadInfo{}, err
	}
	defer closer.Close()
	resp, err := l.do(ctx, http.MethodPost, "/models/load", map[string]string{"model": id})
	if err != nil {
		return LoadInfo{}, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return LoadInfo{}, routerErr(resp, "load "+id)
	}
	resp.Body.Close()
	for {
		ev, ok := nextEvent(sc)
		if !ok {
			if ctx.Err() != nil {
				return LoadInfo{}, fmt.Errorf("load %s: %v", id, ctx.Err())
			}
			if err := sc.Err(); err != nil && !streamCut(err) {
				return LoadInfo{}, fmt.Errorf("load %s: reading llama.cpp's events: %v", id, err)
			}
			// The router closed its event stream before the model loaded,
			// cleanly or by dying mid-chunk (a killed llama-server leaves
			// its chunked stream cut short): it stopped or restarted, most
			// often because another afk command restarted llama.cpp to
			// apply its own settings.
			return LoadInfo{}, fmt.Errorf("load %s: llama.cpp stopped or restarted before the model finished loading (another afk command may have restarted it); run the command again", id)
		}
		if !ev.mine(id) || ev.Event != "status_change" {
			continue
		}
		switch ev.Data.Status {
		case "loaded":
			info := LoadInfo{}
			if m := ev.Data.Memory; m != nil {
				info.Ctx, info.Devices = m.NCtx, m.Devices
			}
			return info, nil
		case "failed", "unloaded":
			code := ""
			if ev.Data.ExitCode != nil {
				code = fmt.Sprintf(" (exit %d)", *ev.Data.ExitCode)
			}
			return LoadInfo{}, fmt.Errorf("%s didn't load%s; it may not fit, and the router's log says why", id, code)
		}
	}
}

// UnloadWait unloads id and waits until the router shows it unloaded,
// so a load after it doesn't see the unload's own events.
func (l LlamaRouter) UnloadWait(ctx context.Context, id string) error {
	if err := l.Unload(ctx, id); err != nil {
		return err
	}
	return l.settled(ctx, id, "unloaded")
}

// Unload stops id's child process.
func (l LlamaRouter) Unload(ctx context.Context, id string) error {
	resp, err := l.do(ctx, http.MethodPost, "/models/unload", map[string]string{"model": id})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return routerErr(resp, "unload "+id)
	}
	return nil
}

// Delete removes id's files from the cache (a loaded model is unloaded
// first by the router).
func (l LlamaRouter) Delete(ctx context.Context, id string) error {
	resp, err := l.do(ctx, http.MethodDelete, "/models?model="+url.QueryEscape(id), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return routerErr(resp, "delete "+id)
	}
	return nil
}

// streamCut reports whether err means the server went away mid-stream:
// a chunked body cut short or the connection reset or closed under us.
func streamCut(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed) {
		return true
	}
	return false
}
