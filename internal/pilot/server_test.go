package pilot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newSession(review Review) *session {
	return &session{addr: "127.0.0.1:51734", deadline: time.Now().Add(linkLife), link: "once", review: review, quit: func() {}}
}

func request(s *session, path, key, body string) *http.Request {
	r := httptest.NewRequest("POST", "http://"+s.addr+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Origin", "http://"+s.addr)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func send(s *session, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func call(t *testing.T, s *session, path, key, body string, want int) map[string]any {
	t.Helper()
	w := send(s, request(s, path, key, body))
	if w.Code != want {
		t.Fatalf("%s: got %d, want %d", path, w.Code, want)
	}
	var data map[string]any
	if want != 204 {
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
	}
	return data
}

func TestLocalSession(t *testing.T) {
	var ran int
	s := newSession(func(_ context.Context, text string, local bool) (Offer, error) {
		if !local || text != "reviewed" {
			t.Fatal("review changed")
		}
		return Offer{Harness: "test", Run: func(context.Context) (string, error) { ran++; return text, nil }}, nil
	})
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.Host = "example.org" },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:51735") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Header.Del("Authorization") },
	} {
		r := request(s, "/open", "once", "{}")
		edit(r)
		if w := send(s, r); w.Code != 403 {
			t.Errorf("got %d", w.Code)
		}
	}
	welcome := call(t, s, "/open", "once", "{}", 200)
	key := welcome["key"].(string)
	if key == "" || key == "once" || len(welcome["poses"].(map[string]any)) < 30 {
		t.Fatal("incomplete welcome")
	}
	call(t, s, "/open", "once", "{}", 403)
	call(t, s, "/review", "once", "{}", 403)
	call(t, s, "/run", key, `{"id":1}`, 409)
	for _, bad := range []string{`{"id":4,"pass":"--yolo"}`, `{}{}`, `{"text":"` + strings.Repeat("x", 65536) + `"}`} {
		call(t, s, "/review", key, bad, 400)
	}
	call(t, s, "/review", key, `{"id":1,"text":" "}`, 422)
	approve := func() string {
		v := call(t, s, "/review", key, `{"id":2,"local":true,"text":"reviewed"}`, 200)
		return `{"id":3,"ticket":"` + v["ticket"].(string) + `","text":"changed"}`
	}
	old, newer := approve(), approve()
	if ran != 0 {
		t.Fatal("preview sent text")
	}
	call(t, s, "/run", key, old, 409)
	if got := call(t, s, "/run", key, newer, 200)["answer"]; got != "reviewed" {
		t.Fatal("unreviewed text sent")
	}
	call(t, s, "/run", key, newer, 409)
	stale := approve()
	s.expires = time.Now().Add(-time.Second)
	call(t, s, "/run", key, stale, 409)
	early := approve()
	call(t, s, "/stop", key, `{"id":3}`, 204)
	call(t, s, "/stop", key, `{"id":1}`, 204) // delayed stop for an earlier request
	if got := call(t, s, "/run", key, early, 409)["error"]; got != "Stopped." {
		t.Fatal("lost early cancellation", got)
	}
	if ran != 1 {
		t.Fatal("approval reused")
	}
	call(t, s, "/close", key, "{}", 204)
	call(t, s, "/review", key, "{}", 403)
}

func TestStopAndConcurrency(t *testing.T) {
	started := make(chan struct{})
	s := newSession(func(ctx context.Context, text string, local bool) (Offer, error) {
		close(started)
		<-ctx.Done()
		return Offer{}, ctx.Err()
	})
	key := call(t, s, "/open", "once", "{}", 200)["key"].(string)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- send(s, request(s, "/review", key, `{"id":1,"text":"test"}`)) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("review did not start")
	}
	call(t, s, "/review", key, `{"id":2,"text":"test"}`, 409)
	call(t, s, "/stop", key, `{"id":1}`, 204)
	select {
	case w := <-done:
		if w.Code != 409 || !strings.Contains(w.Body.String(), "Stopped.") {
			t.Fatal(w.Code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not cancel request")
	}
}

func TestServeLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	err := Serve(ctx, nil, func(link string) error {
		base, secret, ok := strings.Cut(link, "/#")
		if !ok || !strings.HasPrefix(base, "http://127.0.0.1:") {
			t.Fatal("not a local fragment")
		}
		for _, asset := range []string{"/", "/pilot.js", "/pilot.css"} {
			res, err := client.Get(base + asset)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || len(b) < 100 || strings.Contains(string(b), secret) || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Fatal(asset)
			}
		}
		post := func(path, token string) string {
			req, err := http.NewRequest("POST", base+path, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Origin", base)
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode == 204 {
				return ""
			}
			// Read through EOF before /close. Otherwise the transport can
			// speculatively dial a second connection while draining /open.
			body, err := io.ReadAll(res.Body)
			var data struct{ Key string }
			if err != nil || json.Unmarshal(body, &data) != nil || data.Key == "" {
				t.Fatal(res.StatusCode)
			}
			return data.Key
		}
		post("/close", post("/open", secret))
		return nil
	})
	if err != nil || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
}

func TestLateStopPreservesAnswer(t *testing.T) {
	s := newSession(nil)
	key := call(t, s, "/open", "once", "{}", 200)["key"].(string)
	s.ticket, s.expires = "approved", time.Now().Add(time.Minute)
	s.offer.Run = func(ctx context.Context) (string, error) {
		// The answer has arrived. Stop reaches the server while the runner
		// finishes writing its receipt, before its result reaches the UI.
		call(t, s, "/stop", key, `{"id":2}`, 204)
		if ctx.Err() == nil {
			t.Fatal("stop never reached the run")
		}
		return "completed", nil
	}
	got := call(t, s, "/run", key, `{"id":2,"ticket":"approved"}`, 200)
	if got["answer"] != "completed" {
		t.Fatal("completed result lost")
	}
}

func TestStopRevokesOnlyMatchingReview(t *testing.T) {
	starts := 0
	s := newSession(func(context.Context, string, bool) (Offer, error) {
		return Offer{Run: func(context.Context) (string, error) {
			starts++
			return "ok", nil
		}}, nil
	})
	key := call(t, s, "/open", "once", "{}", 200)["key"].(string)
	first := call(t, s, "/review", key, `{"id":1,"text":"hi"}`, 200)
	// The response may still be in transit while Stop reaches the server.
	call(t, s, "/stop", key, `{"id":1}`, 204)
	call(t, s, "/run", key, `{"id":2,"ticket":"`+first["ticket"].(string)+`"}`, 409)
	second := call(t, s, "/review", key, `{"id":3,"text":"hi"}`, 200)
	call(t, s, "/stop", key, `{"id":1}`, 204)
	call(t, s, "/run", key, `{"id":4,"ticket":"`+second["ticket"].(string)+`"}`, 200)
	if starts != 1 {
		t.Fatal("expected just one launch", starts)
	}
}
