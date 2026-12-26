package browser

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// carries tells whether a command contains any word of the query.
func carries(m sent, query string) bool {
	raw, _ := json.Marshal(m.Params)
	return slices.ContainsFunc(strings.Fields(query), func(word string) bool { return strings.Contains(string(raw), word) })
}

// The session relies on this: as long as the hold says that the request is unsent,
// nothing with a word of the query has left. The first command that has one does so
// right after turn.Submit.
func TestSearchSaysWhenItLeaves(t *testing.T) {
	const query = "quiet keyboards"
	for _, tc := range []struct {
		name         string
		hold, resume bool // speech starts while the cursor moves, and ends as noise
	}{{"undisturbed", false, true}, {"held", true, true}, {"held and revoked", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			turn.HandOver(ctx) // as the session does
			moving := make(chan struct{})
			var once sync.Once
			b, site := NewSite(t, func(command string) {
				switch command {
				case "cursor":
					if tc.hold {
						hold.Set(true)
					}
					once.Do(func() { close(moving) })
				case "Input.insertText":
					cancel() // the rest is not under test
				}
			})
			site.change(func() {
				site.spy = func(m sent) {
					if has := carries(m, query); has == hold.Unsent() && m.Method != "Page.stopLoading" {
						t.Errorf("%s carries the query: %v, unsent: %v", m.Method, has, hold.Unsent())
					}
				}
			})
			done := make(chan error, 1)
			go func() { _, err := b.Search(ctx, query); done <- err }()
			receive(t, moving)
			if tc.hold {
				select {
				case err := <-done:
					t.Fatal("did not wait: ", err)
				case <-time.After(2 * glide): // the cursor has arrived by now
				}
				if !hold.Unsent() {
					t.Fatal("sent during the hold")
				}
				if tc.resume {
					hold.Set(false)
				} else {
					cancel()
				}
			}
			if err := receive(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			typed := len(site.Seen().Typed) > 0
			if typed != tc.resume || hold.Unsent() == typed {
				t.Fatalf("typed: %v, unsent: %v", typed, hold.Unsent())
			}
		})
	}
}

// One search on the page that is already there: every command, in order, and the list.
// A second one starts from the results.
func TestSearch(t *testing.T) {
	b, site := NewSite(t, nil)
	for i, query := range []string{"mice", "wireless \"mice\" & keys"} {
		start := len(site.Seen().Commands)
		found, err := b.Search(t.Context(), query)
		if err != nil || !slices.Equal(found, []Result{{"One", "http://127.0.0.1:1/one"}, {"Two", "http://127.0.0.1:1/two"}}) {
			t.Fatal(found, err)
		}
		got := site.Seen()
		sent := slices.DeleteFunc(got.Commands[start:], func(c string) bool { return c == "Fetch.continueRequest" }) // it may overtake keyUp
		if i == 0 {
			same(t, sent[:4], "Page.getFrameTree", "Page.createIsolatedWorld", "script", "Page.getFrameTree")
			sent = sent[4:]
		} else {
			same(t, sent[:1], "Page.getFrameTree")
			sent = sent[1:]
		}
		same(t, sent[:18], "state", "field", "aim", "aim", "cursor", "at", "arm", "arm", "mouseMoved", "arm", "mousePressed", "mouseReleased", "disarm",
			"clear", "Input.insertText", "field", "keyDown", "keyUp")
		if len(got.Typed) != i+1 || len(got.Submitted) != i+1 || got.Submitted[i] != query || got.Presses != i+1 || len(got.Opened) != 0 {
			t.Errorf("%+v", got)
		}
		if b.permit != nil || b.list.loader != b.page.loader || !slices.Equal(b.list.results, found) {
			t.Errorf("permit %v, list %+v", b.permit, b.list)
		}
		found[0].Title = "changed"
		if b.list.results[0].Title != "One" {
			t.Error("the caller can change the list")
		}
	}
}
