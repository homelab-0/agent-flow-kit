package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	patience = 3 * time.Second        // how long a results page has to show the query and its results
	calm     = 120 * time.Millisecond // how long the results must have stayed the same
)

// field is what page.js says about the search field. N counts the candidates. The rest
// is only about a single one, which is safe if it belongs to a plain search form.
type field struct {
	N             int
	Safe, Focused bool
	Value         string
}

// listing is what one Search found: the results exactly as page.js gave them, the loader
// of their document and the query. An empty one has none of these. Each Home or Search
// that begins puts a new one in its place, so nothing that an earlier action still has to
// write can get into the current one. mu guards all of it.
type listing struct {
	results []Result
	loader  string
	query   string
	opened  article // the result that Open showed last, once that Open has succeeded
}

// errHeld: a hold began after the page was looked at, so nothing was sent.
var errHeld = errors.New("speech began before the input")

// Home shows a page of the search site with one search field that is safe to use, and
// submits nothing. It takes over, and drops the list of the last Search. A page of the
// site that is already there stays, even if it still shows results.
func (b *Browser) Home(ctx context.Context) error {
	return b.do(ctx, true, func(ctx context.Context) error {
		b.forget()
		_, err := b.searchPage(ctx)
		return err
	})
}

// Search types query into the site's own search field, presses Enter once and returns
// the organic results in the order shown. It takes over. The person must have confirmed
// exactly this query, because Search does not ask. It never repeats an input.
//
// Nothing that is sent before turn.Submit succeeds contains any of the query. After that,
// the site's scripts can read it in the field even before Enter, and whatever comes
// later cannot take it back. No error contains it.
//
// A Search that began and failed leaves no list. One that never got that far, such as
// with a hidden window, changes neither the page nor the list.
func (b *Browser) Search(ctx context.Context, query string) ([]Result, error) {
	if !validQuery(query) {
		return nil, errors.New("enter one line of search text up to 512 bytes")
	}
	turn.WillSubmit(ctx)
	var list *listing
	var found listing
	err := b.do(ctx, true, func(ctx context.Context) (err error) {
		list = b.forget()
		found, err = b.search(ctx, query)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The action could still fail until now. If another Home or Search has begun
	// since, this list is no longer the current one, and filling it changes nothing.
	b.mu.Lock()
	*list = found
	b.mu.Unlock()
	shown := make([]Result, len(found.results))
	for i, r := range found.results {
		shown[i] = Result{plain(r.Title), r.URL}
	}
	return shown, nil
}

// forget makes an empty list the current one and returns it.
func (b *Browser) forget() *listing {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list = new(listing)
	return b.list
}

func (b *Browser) search(ctx context.Context, query string) (listing, error) {
	doc, err := b.searchPage(ctx)
	if err != nil {
		return listing{}, err
	}
	if err := b.click(ctx, doc, want{Kind: "field"}); err != nil {
		return listing{}, err
	}
	// The click is no proof of the focus, and a hold gives the person time to move it.
	// clear selects what is in the field, but only if that is still safe and has the focus.
	err = b.steady(ctx, doc, func() error {
		var ok bool
		if err := b.ask(ctx, doc, &ok, "clear"); err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: the search field does not have the focus", ErrUnverified)
		}
		return nil
	}, func(now context.Context) error {
		// Nothing above this line contains the query.
		if err := turn.Submit(now); err != nil {
			if err != now.Err() {
				err = denial{err}
			}
			return err
		}
		return swapped(b.call(turn.WithoutHold(now), "Input.insertText", map[string]any{"text": query}, nil))
	})
	if err != nil {
		return listing{}, err
	}
	var p *permit
	err = b.steady(ctx, doc, func() error {
		var f field
		if err := b.ask(ctx, doc, &f, "field"); err != nil {
			return err
		}
		if f.N != 1 || !f.Safe || !f.Focused || f.Value != query {
			return fmt.Errorf("%w: the search field does not hold the query. It was not submitted", ErrUnverified)
		}
		return nil
	}, func(now context.Context) error {
		p = b.grant(ctx, func(u *url.URL) bool { return b.scope.gate(u) || b.scope.results(u, query) })
		return b.enter(now)
	})
	if err != nil {
		return listing{}, err
	}
	return b.results(ctx, doc.loader, p, query)
}

// steady sends one input, or one request for a document, to doc. It waits until no hold
// is set, looks at the window and the page, and calls send at once. The context that
// send gets refuses every write after a hold has begun or another document was let
// through. So send must drop only the hold from it, or call turn.Submit. If a hold
// refused it, nothing has left. Then its permit ends, and everything is looked at again
// after the hold. Nothing else makes steady call send twice.
func (b *Browser) steady(ctx context.Context, doc page, look func() error, send func(now context.Context) error) error {
	for {
		if err := wait(ctx); err != nil {
			return err
		}
		held, next := turn.State(ctx)
		if held {
			continue
		}
		if err := b.visible(ctx); err != nil {
			return err
		}
		if err := look(); err != nil {
			return err
		}
		err := send(turn.WithCheck(ctx, func() error {
			if _, changed := turn.State(ctx); changed != next {
				return errHeld
			}
			if b.replaced(doc) {
				return ErrStale
			}
			return nil
		}))
		if !errors.Is(err, errHeld) {
			return err
		}
		b.replace(nil)
	}
}

// enter presses Enter once. The key never stays down until a hold ends or after a
// cancellation. An error can mean that it was pressed, except for a denial.
func (b *Browser) enter(now context.Context) error {
	if now.Err() != nil {
		return now.Err()
	}
	key := map[string]any{"type": "keyDown", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13, "text": "\r"}
	err := b.call(turn.WithoutHold(now), "Input.dispatchKeyEvent", key, nil)
	if errors.As(err, new(denial)) {
		return err
	}
	limited, cancel := context.WithTimeout(context.Background(), cleanupTime)
	defer cancel()
	_, _ = b.leave(limited, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13})
	if errors.Is(err, errProtocol) {
		return nil // the page may be on its way out, and only arrive can tell
	}
	return err
}

// results waits for the results page that p let through. Its address and its search field
// must name the query, and its results count once they stay the same and the page has
// finished, or has had time to.
func (b *Browser) results(ctx context.Context, old string, p *permit, query string) (listing, error) {
	var found listing
	var since, settled time.Time
	next, err := b.arrive(ctx, old, p, func(d page, s state) (bool, error) {
		if d.loader != found.loader { // nothing about an earlier document counts
			found, since, settled = listing{loader: d.loader}, time.Now(), time.Now()
		}
		for _, raw := range []string{d.url, s.URL} {
			if u, err := url.Parse(raw); err != nil || !b.scope.results(u, query) {
				return false, fmt.Errorf("%w: these are not the results for that query", ErrUnverified)
			}
		}
		var f field
		if err := b.ask(ctx, d, &f, "field"); err != nil {
			return false, err
		}
		var now []Result
		if err := b.ask(ctx, d, &now, "results"); err != nil {
			return false, err
		}
		late := time.Since(since) > patience
		done := s.Ready == "complete"
		shows := f.N == 1 && f.Value == query
		switch {
		case !shows && late && (done || f.N == 1):
			return false, fmt.Errorf("%w: the results page does not show the query", ErrUnverified)
		case len(now) == 0 && late && done:
			return false, fmt.Errorf("%w: no results were found on the page", ErrUnverified)
		case !shows || len(now) == 0 || !slices.Equal(now, found.results):
			found.results, settled = now, time.Now()
			return false, nil
		}
		return time.Since(settled) > calm && (done || late), nil
	})
	if err != nil {
		return listing{}, err
	}
	if next.loader != found.loader {
		return listing{}, ErrStale
	}
	found.query = query
	return found, nil
}

// searchPage returns a page of the search site whose one search field is safe to use. It
// keeps the page that is there if its field can also be clicked. Otherwise it loads the
// site's start page, once.
func (b *Browser) searchPage(ctx context.Context) (page, error) {
	doc, err := b.reusable(ctx)
	switch {
	case err == nil:
		return doc, nil
	case !errors.Is(err, ErrStale) && !errors.Is(err, ErrUnverified) && !errors.Is(err, ErrHandoff):
		return page{}, err // the start page would not help
	}
	before, err := b.frame(ctx)
	if err != nil {
		return page{}, err
	}
	var p *permit
	var nav struct{ ErrorText string }
	err = b.steady(ctx, page{loader: before.Loader}, func() error { return nil }, func(now context.Context) error {
		p = b.grant(ctx, b.scope.home)
		return b.call(turn.WithoutHold(now), "Page.navigate", map[string]any{"url": b.scope.search.String()}, &nav)
	})
	if err != nil {
		return page{}, swapped(err)
	}
	// After a refusal there is an error text too, but arrive knows the reason.
	if refused, _ := b.outcome(p); nav.ErrorText != "" && !refused {
		return page{}, fmt.Errorf("%w: the search page did not load", ErrUnverified)
	}
	var f field
	doc, err = b.arrive(ctx, before.Loader, p, func(d page, s state) (bool, error) {
		if !b.searchSite(d.url) || !b.searchSite(s.URL) {
			return false, fmt.Errorf("%w: this is not the search page", ErrUnverified)
		}
		if err := b.ask(ctx, d, &f, "field"); err != nil {
			return false, err
		}
		return f.N > 0 || s.Ready == "complete", nil
	})
	if err == nil && (f.N != 1 || !f.Safe) {
		err = fmt.Errorf("%w: expected one plain search field", ErrAmbiguous)
	}
	return doc, err
}

// reusable returns the current page if a search can start there. ErrStale, ErrUnverified
// and ErrHandoff only mean that it cannot.
func (b *Browser) reusable(ctx context.Context) (page, error) {
	doc, err := b.current(ctx)
	if err != nil {
		return page{}, err
	}
	if !b.searchSite(doc.url) {
		return page{}, ErrStale
	}
	var f field
	var at point
	s, err := b.state(ctx, doc)
	if err == nil {
		err = b.ask(ctx, doc, &f, "field")
	}
	if err == nil {
		err = b.ask(ctx, doc, &at, "aim", want{Kind: "field"}, true)
	}
	if err == nil && (s.Ready == "loading" || f.N != 1 || !f.Safe || !at.Found || !at.Clear) {
		err = ErrStale
	}
	return doc, err
}

// searchSite accepts any page of the search site that does not check the person.
func (b *Browser) searchSite(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && sameOrigin(u, b.scope.search) && !b.scope.gate(u)
}
