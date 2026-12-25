package browser

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
)

//go:embed page.js
var pageScript string

// page is one document with page.js in it. A new document has a new loader.
type page struct {
	loader, url, token string
	world              int
}

// document is what the browser says is in the main frame.
type document struct {
	ID          string
	Loader      string `json:"loaderId"`
	URL         string
	Unreachable string `json:"unreachableUrl"`
}

// state is what page.js says about its document.
type state struct {
	Ready, URL, Type, Gate string
	Status                 int // 0 if unknown
}

// challenge is the ErrHandoff for a page that was seen to ask for the person. No
// other error pauses Pilot.
type challenge struct {
	page  page
	shows string
}

func (c *challenge) Error() string { return ErrHandoff.Error() + ": it shows " + c.shows }
func (c *challenge) Unwrap() error { return ErrHandoff }

// swapped reads a rejected command as the page having been replaced.
func swapped(err error) error {
	if errors.Is(err, errProtocol) {
		return ErrStale
	}
	return err
}

// frame returns the document now in the main frame. The gate takes the target's ID
// for that of the main frame, so any other ID means that it guards the wrong one.
func (b *Browser) frame(ctx context.Context) (document, error) {
	var out struct {
		Tree struct{ Frame document } `json:"frameTree"`
	}
	if err := b.call(ctx, "Page.getFrameTree", nil, &out); err != nil {
		return document{}, swapped(err)
	}
	b.mu.Lock()
	target := b.target
	b.mu.Unlock()
	f := out.Tree.Frame
	if f.ID == "" || f.ID != target || f.Loader == "" || f.URL == "" {
		return document{}, fmt.Errorf("%w: the browser did not name the page's document", ErrUnverified)
	}
	return f, nil
}

// current returns the document now in the page, with our script in it. Like
// everything that uses b.page, it needs the action's turn.
func (b *Browser) current(ctx context.Context) (page, error) {
	f, err := b.frame(ctx)
	if err != nil {
		return page{}, err
	}
	if b.page.loader == f.Loader {
		b.page.url = f.URL
		return b.page, nil
	}
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := b.call(ctx, "Page.createIsolatedWorld", map[string]any{"frameId": f.ID, "worldName": "afk"}, &world); err != nil {
		return page{}, swapped(err)
	}
	if world.ID <= 0 { // without one, the script would run among the page's own
		return page{}, fmt.Errorf("%w: the browser did not name the script's world", ErrUnverified)
	}
	p := page{loader: f.Loader, url: f.URL, token: rand.Text(), world: world.ID}
	var ok bool
	if err := b.run(ctx, p, fmt.Sprintf("(%s)(%q)", pageScript, p.token), &ok); err != nil {
		return page{}, err
	}
	// The world must belong to the document we just identified.
	again, err := b.frame(ctx)
	if err != nil {
		return page{}, err
	}
	if again.Loader != p.loader || !ok {
		return page{}, ErrStale
	}
	b.page = p
	return p, nil
}

// run evaluates an expression in the page's isolated world. Its errors never
// contain page data.
func (b *Browser) run(ctx context.Context, p page, expression string, out any) error {
	var reply struct {
		Result    struct{ Value json.RawMessage }
		Exception *struct {
			Exception struct {
				Type  string
				Value json.RawMessage
			}
		} `json:"exceptionDetails"`
	}
	if err := b.call(ctx, "Runtime.evaluate", map[string]any{"contextId": p.world, "expression": expression, "returnByValue": true}, &reply); err != nil {
		return swapped(err)
	}
	if e := reply.Exception; e != nil && e.Exception.Type == "number" && string(e.Exception.Value) == "0" {
		return ErrStale // thrown by ask
	}
	// Any other exception means that our own script failed on this page.
	if reply.Exception != nil || json.Unmarshal(reply.Result.Value, out) != nil {
		return fmt.Errorf("%w: the page could not be read", ErrUnverified)
	}
	return nil
}

// ask calls one function of page.js. The token proves that a reused context
// number still means the same document. The arguments go in as JSON, which is also
// JavaScript, so text from the page cannot become code.
func (b *Browser) ask(ctx context.Context, p page, out any, fn string, args ...any) error {
	list, err := json.Marshal(append([]any{}, args...)) // never null
	if err != nil {
		return fmt.Errorf("%w: the page could not be asked", ErrUnverified)
	}
	return b.run(ctx, p, fmt.Sprintf("(() => { if (globalThis.afk?.token !== %q) throw 0; return afk.%s(...%s) ?? null })()", p.token, fn, list), out)
}

// state reads the page and returns a challenge if it asks for the person. One that
// is still loading may yet turn into something else, so it counts as changing.
func (b *Browser) state(ctx context.Context, p page) (state, error) {
	var s state
	if err := b.ask(ctx, p, &s, "state"); err != nil {
		return state{}, err
	}
	in, err := url.Parse(p.url)
	at, atErr := url.Parse(s.URL)
	known := s.Ready == "loading" || s.Ready == "interactive" || s.Ready == "complete"
	if err != nil || atErr != nil || !sameOrigin(at, in) || !known || s.Type == "" || s.Status < 0 {
		return state{}, fmt.Errorf("%w: the page's state does not fit its document", ErrUnverified)
	}
	if s.Gate == "" {
		return s, nil
	}
	if s.Ready == "loading" {
		return state{}, ErrStale
	}
	return state{}, &challenge{p, s.Gate}
}

// arrive waits until the page holds the last document that p let through, and check
// accepts it. That p allowed one does not mean that it loaded, and neither does the
// lack of a refusal. Pages are often replaced while they load, so ErrStale only means
// another look. Every other error is final.
//
// If permission ended before a document could be released, a failure is that denial,
// whatever else went wrong since. Any other refusal of a document is ErrBlocked.
//
// It ends p as it accepts the document, so nothing can load after it. To go on to
// another one, the action needs a new grant and has to call arrive for that too.
func (b *Browser) arrive(ctx context.Context, old string, p *permit, check func(page, state) (bool, error)) (page, error) {
	fail := func(err error) (page, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		return page{}, cmp.Or(p.denied, err)
	}
	for {
		doc, ok, err := b.arrived(ctx, old, p, check)
		if ok && err == nil {
			return doc, nil
		}
		if err != nil && !errors.Is(err, ErrStale) {
			return fail(err)
		}
		if err := sleep(ctx, poll); err != nil {
			return fail(err)
		}
	}
}

func (b *Browser) arrived(ctx context.Context, old string, p *permit, check func(page, state) (bool, error)) (page, bool, error) {
	f, err := b.frame(ctx)
	if err != nil {
		return page{}, false, err
	}
	refused, loader := b.outcome(p)
	if f.Loader == old || f.Loader != loader {
		if refused {
			return page{}, false, ErrBlocked
		}
		return page{}, false, nil
	}
	// Once the document is in place, a refused attempt to leave it changes nothing.
	if f.Unreachable != "" {
		return page{}, false, fmt.Errorf("%w: the page did not load", ErrUnverified)
	}
	doc, err := b.current(ctx)
	if err != nil {
		return page{}, false, err
	}
	if doc.loader != loader {
		return page{}, false, ErrStale
	}
	s, err := b.state(ctx, doc)
	if err != nil || s.Ready == "loading" {
		return page{}, false, err
	}
	if s.Status != 0 && (s.Status < 200 || s.Status > 299) {
		return page{}, false, fmt.Errorf("%w: the site answered %d", ErrUnverified, s.Status)
	}
	if ok, err := check(doc, s); !ok || err != nil {
		return page{}, false, err
	}
	// Nothing may have replaced it since, or have been let through to do so.
	if f, err = b.frame(ctx); err != nil || f.Loader != doc.loader {
		return page{}, false, err
	}
	ok := b.replaceIf(nil, func(now *permit) bool {
		if now != p {
			err = fmt.Errorf("%w: the permit is already over", ErrUnverified)
		} else if p.loader == doc.loader {
			b.accepted = p.loader
			return true
		}
		return false
	})
	return doc, ok, err
}
