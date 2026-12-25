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
	"time"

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

func TestClickNeedsCursorOnTarget(t *testing.T) {
	b, s := clickable(t, func(_ *surface, did string) string {
		if did == "at" {
			return `"result":{"result":{"value":{"x":90,"y":20}}}`
		}
		return ""
	})
	if _, err := s.try(t.Context(), t, b, search); !errors.Is(err, ErrUnverified) {
		t.Error(err)
	}
	if got := strings.Join(s.log(), " "); strings.Contains(got, "mouse") {
		t.Errorf("sent %q", got)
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

// Everything is checked again after a hold, because the page had time to change.
func TestHoldBeforeThePress(t *testing.T) {
	ctx, hold := turn.New(t.Context())
	arms := 0
	b, s := clickable(t, func(s *surface, did string) string {
		if did == "arm" {
			if arms++; arms == 3 { // the last check before the press
				hold.Set(true)
				time.AfterFunc(20*time.Millisecond, func() {
					s.mu.Lock()
					s.target.Y = 50
					s.mu.Unlock()
					hold.Set(false)
				})
			}
		}
		return ""
	})
	if after, err := s.try(ctx, t, b, result); !errors.Is(err, ErrStale) || after != nil || arms != 4 {
		t.Errorf("%v after %d checks, then %q", err, arms, after)
	}
}

type hiding struct {
	fakeDesk
	seen *int
	from int
}

func (d hiding) find(context.Context, string) (window, bool, error) {
	*d.seen++
	return window{visible: *d.seen < d.from}, true, nil
}

// Nothing is pressed unless the target is there, in place, uncovered and in a
// visible window, at every look.
func TestClickNeedsItsTarget(t *testing.T) {
	const never = 99
	for _, c := range []struct {
		name   string
		want   error
		hidden int // the look at the window that finds it hidden
		change func(s *surface, did string, looks int) string
	}{
		{"moved once", nil, never, func(s *surface, did string, looks int) string {
			if did == "cursor" && looks == 1 {
				s.target.X = 10.5
			}
			return ""
		}},
		{"covered", ErrHandoff, never, func(s *surface, _ string, _ int) string { s.target.Clear = false; return "" }},
		{"covered on hover", ErrHandoff, never, func(s *surface, did string, _ int) string {
			s.target.Clear = s.target.Clear && !strings.HasPrefix(did, "mouseMoved")
			return ""
		}},
		{"moving", ErrStale, never, func(s *surface, did string, _ int) string {
			if did == "cursor" {
				s.target.X += 5
			}
			return ""
		}},
		{"moved on hover", ErrStale, never, func(s *surface, did string, _ int) string {
			if strings.HasPrefix(did, "mouseMoved") {
				s.target.Y++
			}
			return ""
		}},
		{"never there", ErrStale, never, func(s *surface, _ string, _ int) string { s.target = point{}; return "" }},
		{"vanished", ErrStale, never, func(s *surface, did string, _ int) string {
			if did == "cursor" {
				s.target = point{}
			}
			return ""
		}},
		{"vanished on hover", ErrStale, never, func(s *surface, did string, _ int) string {
			if strings.HasPrefix(did, "mouseMoved") {
				s.target = point{}
			}
			return ""
		}},
		{"another document", ErrStale, never, func(s *surface, did string, looks int) string {
			if did == "arm" && looks == 3 || did == "disarm" {
				s.armed = false // together with its document
				return mismatch
			}
			return ""
		}},
		{"swapping", ErrStale, never, func(_ *surface, did string, _ int) string {
			if strings.HasPrefix(did, "mouseMoved") {
				return refused
			}
			return ""
		}},
		{"unreadable", ErrUnverified, never, func(_ *surface, did string, looks int) string {
			if did == "arm" && looks == 3 {
				return `"result":{"result":{},"exceptionDetails":{"exception":{"type":"object","description":"page text"}}}`
			}
			return ""
		}},
		{"hidden", ErrHidden, 2, nil},
		{"hidden on hover", ErrHidden, 3, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			looks := 0
			b, s := clickable(t, func(s *surface, did string) string {
				if did == "aim" || did == "arm" {
					looks++
				}
				if c.change == nil {
					return ""
				}
				return c.change(s, did, looks)
			})
			b.desk = hiding{b.desk.(fakeDesk), new(int), c.hidden}
			_, err := s.try(t.Context(), t, b, result)
			if !errors.Is(err, c.want) || (s.presses == 1) != (c.want == nil) {
				t.Errorf("%v, %d presses", err, s.presses)
			}
			if c.want == ErrHandoff && c.name == "covered" && strings.Contains(strings.Join(s.log(), " "), "mouse") {
				t.Error("pointed at what covers the target")
			}
		})
	}
}

// Without an answer to the press and the release there is no click. Neither is sent
// again. Only the release off target may be, and only after a refusal.
func TestClickNeedsItsAnswers(t *testing.T) {
	for _, c := range []struct {
		w            want
		lost, answer string
		want         error
		after        []string
	}{
		{result, press, refused, ErrStale, []string{letGo, "disarm", stop}},
		{search, press, silent, ErrUnverified, []string{letGo, "disarm", stop}},
		{result, release, refused, ErrStale, []string{release, letGo, "disarm", stop}},
		{search, release, refused, ErrStale, []string{release, letGo, "disarm", stop}},
		{result, release, silent, ErrUnverified, []string{release, letGo, "disarm", stop}},
		{result, "disarm", refused, ErrStale, []string{release, "disarm", "disarm", stop}},
		{search, "disarm", silent, ErrUnverified, []string{release, "disarm", "disarm", stop}},
	} {
		t.Run(fmt.Sprintf("%s %.12s %.7s", c.w.Kind, c.lost, c.answer), func(t *testing.T) {
			first := true
			b, s := clickable(t, func(s *surface, did string) string {
				if did != c.lost || !first {
					return ""
				}
				first = false
				s.down = did != "disarm" // the worst case
				return c.answer
			})
			after, err := s.try(t.Context(), t, b, c.w)
			if !errors.Is(err, c.want) || b.ended() {
				t.Errorf("%v, closed %v", err, b.ended())
			}
			same(t, after, c.after...)
		})
	}
	t.Run("the caller's deadline", func(t *testing.T) {
		b, s := clickable(t, func(_ *surface, did string) string {
			if did == release {
				return silent
			}
			return ""
		})
		ctx, cancel := context.WithTimeout(t.Context(), clickTime/2)
		defer cancel()
		if _, err := s.try(ctx, t, b, result); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
	t.Run("covered during the press", func(t *testing.T) {
		b, s := clickable(t, func(s *surface, did string) string {
			s.target.Clear = s.target.Clear && did != press
			return ""
		})
		after, err := s.try(t.Context(), t, b, result)
		if !errors.Is(err, ErrStale) {
			t.Error(err)
		}
		same(t, after, release, "disarm", stop)
	})
}

// A click on a result can take the page away before it says where it landed. Only a
// document that was let through since the press explains that, and never for the field. An
// earlier one prevents the press.
func TestClickReplacesThePage(t *testing.T) {
	for _, c := range []struct {
		name, on, answer string // on is the command that the page answers with a request
		w                want
		landed           bool
	}{
		{"replaced", release, mismatch, result, true},
		{"busy", release, silent, result, true},
		{"earlier document", "aim", mismatch, result, false},
		{"no document", "none", mismatch, result, false},
		{"unreadable", release, accepted, result, false},
		{"field", release, mismatch, search, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, s := clickable(t, func(s *surface, did string) string {
				if did == c.on {
					s.request(t, "1", "S", "main", "GET", site)
				}
				if did == "disarm" {
					return c.answer
				}
				return ""
			})
			var clicked error
			err := b.do(t.Context(), true, func(ctx context.Context) error {
				b.grant(ctx, anywhere)
				clicked = b.click(ctx, b.page, c.w)
				return clicked
			})
			if (clicked == nil) != c.landed {
				t.Errorf("the click: %v", clicked)
			}
			presses := 1
			if c.name == "earlier document" {
				presses = 0
			}
			// Nobody waited for the document, so the action fails in any case.
			if got := s.log(); err == nil || s.presses != presses || !slices.Contains(got, stop) ||
				presses == 0 && !errors.Is(clicked, ErrStale) {
				t.Errorf("the action: %v, %q", err, got)
			}
		})
	}
}

// A refused release off target is repeated. If it never works, the browser closes.
func TestButtonIsLetGoOrTheBrowserCloses(t *testing.T) {
	for _, c := range []struct {
		name, answer string
		times        int
		closed       bool
	}{{"refused twice", refused, 2, false}, {"always refused", refused, 1 << 20, true}, {"busy", silent, 1, false}} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			sent := 0
			b, s := clickable(t, func(s *surface, did string) string {
				if did == press {
					cancel()
				}
				if did != letGo {
					return ""
				}
				if sent++; sent > c.times {
					return ""
				}
				s.down = c.answer == refused
				return c.answer
			})
			after, err := s.try(ctx, t, b, result)
			if !errors.Is(err, context.Canceled) || b.ended() != c.closed {
				t.Errorf("%v, closed %v", err, b.ended())
			}
			if !c.closed {
				same(t, after, append(slices.Repeat([]string{letGo}, sent), "disarm", stop)...)
			}
		})
	}
}

// The browser stops reading during the press. The release off target keeps its place
// in line, however long that takes. If reading never resumes, the browser is closed,
// and nothing is left that could still be sent.
func TestLetGoKeepsItsPlace(t *testing.T) {
	for _, resumes := range []bool{true, false} {
		t.Run(fmt.Sprint("resumes ", resumes), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			reading, pressing := make(chan struct{}), make(chan struct{})
			b, s := clickable(t, func(s *surface, did string) string {
				if did != press {
					return ""
				}
				s.presses, s.down = 1, true
				close(pressing)
				<-reading
				return silent
			})
			stalled := make(chan error, 1)
			go func() {
				<-pressing
				joined(t, b.conn, func() {
					go func() {
						stalled <- b.conn.call(context.Background(), "", "Test.stalled", strings.Repeat("a", 1<<20), nil)
					}()
				})
				joined(t, b.conn, cancel) // the release
				if resumes {
					joined(t, b.conn, func() {}) // the wait for its answer is over
					// Only the stalled command and the disarm still expect one.
					if n, _ := waiting(b); n > 2 {
						t.Errorf("%d waiting behind the full pipe", n)
					}
				} else {
					<-b.conn.done
				}
				close(reading)
			}()
			after, err := s.try(ctx, t, b, result)
			if !errors.Is(err, context.Canceled) || b.ended() == resumes {
				t.Errorf("%v, closed %v", err, b.ended())
			}
			if err := receive(t, stalled); (err == nil) != resumes {
				t.Errorf("the stalled command: %v", err)
			}
			if resumes {
				same(t, after, "Test.stalled", letGo, "disarm", stop)
			} else {
				same(t, after)
			}
		})
	}
}
