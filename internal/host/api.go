package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Schema names the API's version; every answer is under /v1/afk/.
const Schema = "afk-host/1"

// Level is what a client may do through the API.
type Level int

const (
	// Look reads only.
	Look Level = iota + 1
	// Manage also changes things: settings, keys, stopping or applying a
	// run.
	Manage
	// StartRuns also starts runs.
	StartRuns
	// Socket is for the socket only: what a browser must never reach,
	// such as making a sign-in link.
	Socket
)

// LevelOf reads web.control's value: look, manage or manage+start-runs.
func LevelOf(s string) (Level, bool) {
	switch s {
	case "look":
		return Look, true
	case "manage":
		return Manage, true
	case "manage+start-runs":
		return StartRuns, true
	}
	return 0, false
}

// Error is an answer other than 200, with what to tell the client.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// Errorf is an Error with a status.
func Errorf(status int, format string, a ...any) error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, a...)}
}

// Request is what a handler is given.
type Request struct {
	*http.Request
	// Who made it: cli, tui or acp on the socket, web in a browser.
	Who string
}

// Decode reads the JSON body into v (at most 1 MB).
func (r *Request) Decode(v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Errorf(http.StatusBadRequest, "the request isn't the JSON this takes: %v", err)
	}
	return nil
}

// Handler answers one route with a value to send as JSON.
type Handler func(ctx context.Context, r *Request) (any, error)

type route struct {
	method, pattern string
	// action names a change, for the audit log; "" is a read.
	action string
	level  Level
	// target reads what the change was made to, for the audit log.
	target func(r *Request) string
	fn     Handler
}

// API is the set of routes every listener serves.
type API struct {
	Bus   *Bus
	Audit *Audit
	// Machine is this machine's name, sent with every answer so a later
	// hub can tell hosts apart.
	Machine string
	routes  []route
}

// Get adds a read.
func (a *API) Get(pattern string, fn Handler) {
	a.routes = append(a.routes, route{method: http.MethodGet, pattern: pattern, level: Look, fn: fn})
}

// GetAt adds a read that needs level, such as one that shows a sign-in
// link.
func (a *API) GetAt(pattern string, level Level, fn Handler) {
	a.routes = append(a.routes, route{method: http.MethodGet, pattern: pattern, level: level, fn: fn})
}

// Do adds a change: it needs level, and each call is written to the
// audit log as action, with target(r) (r.PathValue("id") when nil).
func (a *API) Do(method, pattern, action string, level Level, target func(r *Request) string, fn Handler) {
	a.routes = append(a.routes, route{method: method, pattern: pattern, action: action, level: level, target: target, fn: fn})
}

// Handler serves the API to clients that may do up to max. who is the
// client's kind for the audit log, unless whoFrom reads it from the
// request.
func (a *API) Handler(max Level, who string, whoFrom func(*http.Request) string) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range a.routes {
		rt := rt
		mux.HandleFunc(rt.method+" "+rt.pattern, func(w http.ResponseWriter, hr *http.Request) {
			r := &Request{Request: hr, Who: who}
			if whoFrom != nil {
				if w := whoFrom(hr); w != "" {
					r.Who = w
				}
			}
			if rt.level > max {
				if rt.level == Socket {
					a.fail(w, Errorf(http.StatusNotFound, "no such resource: %s %s", hr.Method, hr.URL.Path))
					return
				}
				a.fail(w, Errorf(http.StatusForbidden, "this needs web.control set to %s", levelName(rt.level)))
				return
			}
			v, err := rt.fn(hr.Context(), r)
			if rt.action != "" {
				t := hr.PathValue("id")
				if rt.target != nil {
					t = rt.target(r)
				}
				e := Entry{Who: r.Who, Action: rt.action, Target: t, OK: err == nil}
				if err != nil {
					e.Error = err.Error()
				}
				a.Audit.Add(e)
				if a.Bus != nil {
					a.Bus.Publish(AuditEvent, "", e)
				}
			}
			if err != nil {
				a.fail(w, err)
				return
			}
			a.send(w, http.StatusOK, v)
		})
	}
	mux.HandleFunc("GET /v1/afk/events", a.events)
	mux.HandleFunc("/v1/afk/", func(w http.ResponseWriter, hr *http.Request) {
		a.fail(w, Errorf(http.StatusNotFound, "no such resource: %s %s", hr.Method, hr.URL.Path))
	})
	return mux
}

func levelName(l Level) string {
	switch l {
	case Look:
		return "look"
	case Manage:
		return "manage"
	case StartRuns:
		return "manage+start-runs"
	}
	return "a client on afk host's socket"
}

func (a *API) send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if a.Machine != "" {
		w.Header().Set("AFK-Machine", a.Machine)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var e *Error
	if errors.As(err, &e) {
		status = e.Status
	}
	a.send(w, status, map[string]string{"error": err.Error()})
}

// events streams the bus as server-sent events. A client that
// reconnects sends Last-Event-ID (or ?after=) and gets what it missed
// that the bus still keeps.
func (a *API) events(w http.ResponseWriter, hr *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok || a.Bus == nil {
		a.fail(w, Errorf(http.StatusInternalServerError, "events can't be streamed here"))
		return
	}
	after := hr.Header.Get("Last-Event-ID")
	if after == "" {
		after = hr.URL.Query().Get("after")
	}
	from, _ := strconv.ParseUint(after, 10, 64)
	if after == "" {
		// A new client starts from now.
		from = a.Bus.Last()
	}
	var kinds map[string]bool
	if k := hr.URL.Query().Get("kinds"); k != "" {
		kinds = map[string]bool{}
		for _, s := range strings.Split(k, ",") {
			kinds[strings.TrimSpace(s)] = true
		}
	}
	run := hr.URL.Query().Get("run")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "retry: 2000\n\n")
	fl.Flush()
	past, live := a.Bus.Follow(hr.Context(), from)
	write := func(e Event) {
		if kinds != nil && !kinds[e.Kind] || run != "" && e.Run != run {
			return
		}
		b, _ := json.Marshal(e)
		fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, b)
	}
	// Events older than the bus keeps are gone, and a host that started
	// again numbers its events from 1: say so, so the client reads again
	// what it shows rather than trusting it is up to date.
	if after != "" && from > 0 && (from > a.Bus.Last() || len(past) == 0 && a.Bus.Last() > from || len(past) > 0 && past[0].ID > from+1) {
		fmt.Fprintf(w, "event: %s\ndata: {}\n\n", Gap)
	}
	for _, e := range past {
		write(e)
	}
	fl.Flush()
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case e, ok := <-live:
			if !ok {
				return
			}
			write(e)
			fl.Flush()
		case <-beat.C:
			fmt.Fprint(w, ": still here\n\n")
			fl.Flush()
		case <-hr.Context().Done():
			return
		}
	}
}
