package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// surface is a page with one target, as page.js would report it. It keeps track of
// the button and of the guard. mu guards everything below it.
type surface struct {
	*peer
	mu                sync.Mutex
	target            point
	cursor            [2]float64
	down, armed, hit  bool
	presses, releases int      // on the target
	did               []string // every command, as a word and maybe a place
	wants             []string // the arguments of aim and arm
	odd               []string // whatever no click should send
}

const refused = `"error":{"message":"page text"}`

// clickable returns a browser whose page has a target at 10,20. answer comes before
// the page reacts, with mu held. It takes a command away from the page by returning
// an answer for it.
func clickable(t *testing.T, answer func(s *surface, did string) string) (*Browser, *surface) {
	t.Helper()
	b, end := piped(t)
	b.page = page{loader: "L", url: site, token: "T", world: 7}
	s := &surface{peer: end, target: point{true, true, 10, 20}}
	go func() {
		for {
			data, err := s.in.ReadBytes(0)
			if err != nil {
				return
			}
			var f frame
			_ = json.Unmarshal(data[:len(data)-1], &f)
			s.mu.Lock()
			body := s.react(f, answer)
			s.mu.Unlock()
			if body != silent {
				_, _ = fmt.Fprintf(s.out, "{\"id\":%d,%s}\x00", f.ID, body)
			}
		}
	}()
	return b, s
}

func (s *surface) react(f frame, answer func(*surface, string) string) string {
	var q struct {
		Expression, Type, Button string
		ContextID                int
		ClickCount               int
		X, Y                     float64
	}
	_ = json.Unmarshal(f.Params, &q)
	did, args := decision(f), ""
	switch f.Method {
	case "Runtime.evaluate":
		rest, ok := strings.CutPrefix(q.Expression, `(() => { if (globalThis.afk?.token !== "T") throw 0; return afk.`)
		did, rest, _ = strings.Cut(rest, "(...")
		args, _, _ = strings.Cut(rest, ") ?? null })()")
		if !ok || q.ContextID != 7 || !json.Valid([]byte(args)) {
			s.odd = append(s.odd, q.Expression)
		}
	case "Input.dispatchMouseEvent":
		did = fmt.Sprintf("%s %v,%v", q.Type, q.X, q.Y)
		if q.Type != "mouseMoved" && (q.Button != "left" || q.ClickCount != 1) {
			s.odd = append(s.odd, did)
		}
	}
	s.did = append(s.did, did)
	if answer != nil {
		if body := answer(s, did); body != "" {
			return body
		}
	}
	on := q.X == s.target.X && q.Y == s.target.Y && s.target.Clear && s.armed
	var v any
	switch did, _, _ := strings.Cut(did, " "); did {
	case "cursor":
		_ = json.Unmarshal([]byte(args), &s.cursor)
	case "at":
		v = map[string]any{"x": s.cursor[0], "y": s.cursor[1]}
	case "aim", "arm":
		s.wants = append(s.wants, args)
		s.armed = did == "arm" && s.target.Found && s.target.Clear
		v = map[string]any{"found": s.target.Found, "clear": s.target.Clear, "x": s.target.X, "y": s.target.Y}
	case "disarm":
		v = map[string]any{"hit": s.hit}
		s.armed, s.hit = false, false
	case "mousePressed":
		s.presses++
		s.down = true
		return accepted
	case "mouseReleased":
		if q.X >= 0 {
			s.releases++
		}
		s.hit = s.down && on
		s.down = false
		return accepted
	default:
		return accepted
	}
	data, _ := json.Marshal(v)
	return fmt.Sprintf(`"result":{"result":{"value":%s}}`, data)
}

var (
	result = want{"result", 1, "Quiet \") throw 1; \u2028 </script> keys", "http://127.0.0.1:1/b?'\"`"}
	search = want{Kind: "field"}
)

// try clicks as an action does. Whatever comes of it, there was at most one press,
// nothing stays pressed or armed, and no document can load any more.
func (s *surface) try(ctx context.Context, t *testing.T, b *Browser, w want) (after []string, err error) {
	t.Helper()
	err = b.do(ctx, true, func(ctx context.Context) error {
		if w.Kind == "result" {
			b.grant(ctx, anywhere)
		}
		return b.click(ctx, b.page, w)
	})
	if b.paused() || b.permit != nil {
		t.Errorf("paused %v, permit %v", b.paused(), b.permit)
	}
	if err != nil && (strings.Contains(err.Error(), "Quiet") || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "page text")) {
		t.Errorf("the error shows page data: %v", err)
	}
	if !b.ended() {
		s.request(t, "late", "S", "main", "GET", site)
		eventually(t, func() bool { return slices.Contains(s.log(), "failRequest late") })
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !b.ended() && (s.down || s.armed) || s.presses > 1 || s.releases > 1 || len(s.odd) != 0 {
		t.Errorf("down %v, armed %v, %d presses, %d releases, odd %q", s.down, s.armed, s.presses, s.releases, s.odd)
	}
	i := slices.IndexFunc(s.did, func(did string) bool { return strings.HasPrefix(did, "mousePressed") })
	if i < 0 {
		return nil, err
	}
	after = slices.DeleteFunc(slices.Clone(s.did[i+1:]), func(did string) bool { return did == "failRequest late" })
	return after, err
}

func (s *surface) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.did)
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

const (
	press   = "mousePressed 10,20"
	release = "mouseReleased 10,20"
	letGo   = "mouseReleased -1,-1"
	stop    = "Page.stopLoading"
)

func TestClickLandsOnce(t *testing.T) {
	for _, w := range []want{result, search} {
		t.Run(w.Kind, func(t *testing.T) {
			b, s := clickable(t, nil)
			after, err := s.try(t.Context(), t, b, w)
			if err != nil {
				t.Fatal(err)
			}
			same(t, after, release, "disarm")
			same(t, s.log()[:8], "aim", "cursor", "at", "arm", "arm", "mouseMoved 10,20", "arm", press)
			aim, _ := json.Marshal([]any{w, true})
			arm, _ := json.Marshal([]any{w})
			same(t, s.wants, string(aim), string(arm), string(arm), string(arm))
		})
	}
}

func TestCancelBetweenPressAndRelease(t *testing.T) {
	for _, w := range []want{result, search} {
		for _, answered := range []bool{false, true} {
			t.Run(fmt.Sprint(w.Kind, answered), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				b, s := clickable(t, func(s *surface, did string) string {
					if did != press {
						return ""
					}
					cancel()
					if answered {
						return ""
					}
					s.presses, s.down = 1, true
					return silent
				})
				after, err := s.try(ctx, t, b, w)
				if !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
				same(t, after, letGo, "disarm", stop)
			})
		}
	}
}

// waiting is how many commands still expect an answer, and the number of the newest.
func waiting(b *Browser) (n, newest int) {
	b.conn.mu.Lock()
	defer b.conn.mu.Unlock()
	return len(b.conn.pending), b.conn.next
}

// However the wait for a release off target ends, nothing expects its answer after
// that. A late one changes nothing, and the page is disarmed after the last release.
func TestLetGoForgetsTheAnswer(t *testing.T) {
	for _, c := range []struct {
		name    string
		answers []string // one for each release
		closed  bool
	}{
		{"answered", []string{accepted}, false},
		{"unanswered", []string{silent}, false},
		{"answered late", []string{silent}, false},
		{"refused twice", []string{refused, refused, accepted}, false},
		{"refused, then unanswered", []string{refused, silent}, true},
		{"disconnected", []string{silent}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var b *Browser
			var s *surface
			b, s = clickable(t, func(s *surface, did string) string {
				if did == "disarm" {
					n, newest := waiting(b)
					if n > 1 {
						t.Errorf("%d waiting during the disarm", n)
					}
					if c.name == "answered late" {
						_, _ = fmt.Fprintf(s.out, "{\"id\":%d,%s}\x00", newest-1, refused)
					}
					return ""
				}
				if c.name == "disconnected" {
					b.conn.shut()
				}
				return c.answers[len(s.did)-1]
			})
			for i := 0; i < 3 && !b.ended(); i++ {
				s.mu.Lock()
				s.did = nil
				s.mu.Unlock()
				b.letGo(b.page, true)
				want := slices.Repeat([]string{letGo}, len(c.answers))
				if !c.closed {
					want = append(want, "disarm")
				}
				same(t, s.log(), want...)
				if n, _ := waiting(b); n != 0 || b.ended() != c.closed {
					t.Errorf("%d waiting, closed %v", n, b.ended())
				}
			}
		})
	}
}

// Speech that starts while the button is down never leaves it there. A result is let
// go off target. The field gets its click, and that does not wait for the hold.
func TestHoldBetweenPressAndRelease(t *testing.T) {
	for _, w := range []want{result, search} {
		t.Run(w.Kind, func(t *testing.T) {
			ctx, hold := turn.New(t.Context())
			b, s := clickable(t, func(s *surface, did string) string {
				if did == press {
					hold.Set(true)
				}
				return ""
			})
			after, err := s.try(ctx, t, b, w)
			if w.Kind == "field" {
				same(t, after, release, "disarm")
				if err != nil {
					t.Error(err)
				}
				return
			}
			same(t, after, letGo, "disarm", stop)
			if !errors.Is(err, ErrUnverified) || s.releases != 0 {
				t.Errorf("%v, %d releases", err, s.releases)
			}
		})
	}
}
