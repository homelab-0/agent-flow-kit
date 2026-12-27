// Package pilot serves one ephemeral desktop companion. It has no access to
// the host's web sessions, settings API or background queue.
package pilot

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed index.html pilot.css pilot.js
var assets embed.FS

// Review chooses a destination without starting a model. Run closes over
// the reviewed text and route. The client cannot supply either at launch.
type Review func(ctx context.Context, text string, local bool) (Offer, error)

type Offer struct {
	Harness     string                                `json:"harness"`
	Model       string                                `json:"model"`
	Destination string                                `json:"destination"`
	Cost        string                                `json:"cost"`
	Effort      string                                `json:"effort,omitempty"`
	Run         func(context.Context) (string, error) `json:"-"`
}

type session struct {
	addr            string
	review          Review
	quit            context.CancelFunc
	mu              sync.Mutex
	link, key       string
	deadline        time.Time
	active, stopped uint64
	cancel          context.CancelFunc
	ticket          string
	reviewID        uint64
	expires         time.Time
	offer           Offer
}

const (
	linkLife   = 2 * time.Minute
	idleLife   = 30 * time.Minute
	reviewLife = 5 * time.Minute
	runLimit   = 10 * time.Minute
)

// Serve opens an unpredictable loopback port for one browser. The launch
// secret travels in a URL fragment and is consumed once, on /open.
func Serve(parent context.Context, review Review, open func(string) error) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	link := rand.Text()
	s := &session{addr: ln.Addr().String(), review: review, quit: cancel, link: link, deadline: time.Now().Add(linkLife)}
	// A browser can preconnect without sending a request. Shutdown
	// waits for these sockets too, so keep the loopback header wait short.
	srv := http.Server{
		Handler:           s,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 2 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	defer func() {
		cancel()
		// Let execHeadless finish its interrupt and five-second kill fallback.
		drain, stop := context.WithTimeout(context.Background(), 12*time.Second)
		defer stop()
		if srv.Shutdown(drain) != nil {
			_ = srv.Close()
		}
	}()
	if err := open("http://" + s.addr + "/#" + link); err != nil {
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			return err
		case now := <-tick.C:
			s.mu.Lock()
			expired := now.After(s.deadline)
			if s.ticket != "" && !now.Before(s.expires) {
				s.ticket, s.offer = "", Offer{}
			}
			s.mu.Unlock()
			if expired {
				return nil
			}
		}
	}
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func problem(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func (s *session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Permissions-Policy", "camera=(), microphone=(), display-capture=(), geolocation=()")
	if r.Host != s.addr {
		http.Error(w, "Invalid host", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		file := r.URL.Path
		switch file {
		case "/":
			file = "/index.html"
			h.Set("Content-Type", "text/html; charset=utf-8")
		case "/pilot.css":
			h.Set("Content-Type", "text/css")
		case "/pilot.js":
			h.Set("Content-Type", "text/javascript")
		default:
			http.NotFound(w, r)
			return
		}
		data, _ := assets.ReadFile(file[1:])
		_, _ = w.Write(data)
		return
	}
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "http://"+s.addr || r.Header.Get("Content-Type") != "application/json" {
		problem(w, 403, "Use the local Pilot window.")
		return
	}
	var req struct {
		ID     uint64 `json:"id"`
		Text   string `json:"text"`
		Local  bool   `json:"local"`
		Ticket string `json:"ticket"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		problem(w, 400, "Invalid request. Try a shorter message.")
		return
	}
	s.mu.Lock()
	token := r.Header.Get("Authorization")
	now := time.Now()
	if now.Before(s.deadline) && r.URL.Path == "/open" && s.link != "" && token == "Bearer "+s.link {
		s.link, s.key = "", rand.Text()
		s.deadline = now.Add(idleLife)
		key := s.key
		s.mu.Unlock()
		reply(w, 200, map[string]any{"key": key, "poses": poses()})
		return
	}
	if s.key == "" || now.After(s.deadline) || token != "Bearer "+s.key {
		s.mu.Unlock()
		problem(w, 403, "Pilot has closed or this link was already used. Run afk pilot --text to open it again, or afk pilot --print for a new link.")
		return
	}
	s.deadline = now.Add(idleLife)
	switch r.URL.Path {
	case "/close":
		s.key = ""
		s.mu.Unlock()
		w.WriteHeader(204)
		s.quit()
		return
	case "/stop":
		// A second connection can deliver Stop before the run request.
		// IDs increase within this one browser session. A delayed Stop for
		// an older request cannot overwrite a newer cancellation.
		s.stopped = max(s.stopped, req.ID)
		// The review may have finished but its response can still be in
		// transit. Revoke that offer without touching a newer approval.
		if s.ticket != "" && s.reviewID == req.ID {
			s.ticket, s.offer = "", Offer{}
		}
		if s.cancel != nil && s.active == req.ID {
			s.cancel()
		}
		s.mu.Unlock()
		w.WriteHeader(204)
		return
	case "/review", "/run":
	default:
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if s.active != 0 || req.ID == 0 {
		s.mu.Unlock()
		problem(w, 409, "Wait for the current request to finish.")
		return
	}
	preview := r.URL.Path == "/review"
	if !preview && (req.Ticket == "" || req.Ticket != s.ticket || !now.Before(s.expires)) {
		s.mu.Unlock()
		problem(w, 409, "Review the route again before sending.")
		return
	}
	offer := s.offer
	s.offer, s.ticket = Offer{}, ""
	if req.ID <= s.stopped {
		s.mu.Unlock()
		problem(w, 409, "Stopped.")
		return
	}
	limit := runLimit
	if preview {
		limit = time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	s.cancel, s.active = cancel, req.ID
	s.mu.Unlock()

	var err error
	var answer string
	if preview {
		text := strings.TrimSpace(req.Text)
		if text == "" || len(text) > 16384 || strings.ContainsRune(text, 0) {
			err = errors.New("Enter up to 16 KiB of plain text.")
		} else {
			offer, err = s.review(ctx, text, req.Local)
		}
	} else {
		answer, err = offer.Run(ctx)
	}
	s.mu.Lock()
	s.cancel, s.active = nil, 0
	// If a run finished before Stop reached us, deliver its answer.
	// A cancelled preview, on the other hand, must never produce a ticket.
	if ctx.Err() != nil && (preview || err != nil) {
		err = ctx.Err()
	}
	cancel()
	var ticket string
	if err == nil && preview {
		ticket = rand.Text()
		s.reviewID = req.ID
		s.offer, s.ticket, s.expires = offer, ticket, time.Now().Add(reviewLife)
	}
	s.mu.Unlock()
	switch {
	case errors.Is(err, context.Canceled):
		problem(w, 409, "Stopped.")
	case errors.Is(err, context.DeadlineExceeded):
		problem(w, 408, "That took too long. Check your harness and try again.")
	case err != nil:
		problem(w, 422, err.Error())
	case preview:
		reply(w, 200, map[string]any{"ticket": ticket, "offer": offer})
	default:
		reply(w, 200, map[string]string{"answer": answer})
	}
}
