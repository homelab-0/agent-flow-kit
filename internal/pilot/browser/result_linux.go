package browser

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	articleLimit = 60000           // characters that Read returns at most
	rolling      = 2 * time.Second // how long a page has to scroll and come to rest
)

// article is a result that Open has verified: the loader of its document and the address
// that the results gave for it.
type article struct {
	loader string
	url    *url.URL
}

// expected is a document that an action may use, and the addresses it may have. A script
// can change the address without a new document, and then it shows something else.
type expected struct {
	loader string
	at     func(*url.URL) bool
}

func (b *Browser) resultsOf(l listing) expected {
	return expected{l.loader, func(u *url.URL) bool { return b.scope.results(u, l.query) }}
}

func articleOf(l listing) expected {
	return expected{l.opened.loader, func(u *url.URL) bool { return samePage(u, l.opened.url) }}
}

// listed returns the current list and what it holds now. Open, Read and Scroll take it
// when they are called, before they wait for their turn. What the caller asked for is
// about this list. If another action changes the page first, they fail with ErrStale.
func (b *Browser) listed() (*listing, listing) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.list == nil {
		return nil, listing{}
	}
	return b.list, *b.list
}

// known returns the page if it is one of these documents, still has its address and does
// not ask for the person. from must still be the current list.
func (b *Browser) known(ctx context.Context, from *listing, documents ...expected) (page, error) {
	if now, _ := b.listed(); from == nil || now != from {
		return page{}, ErrStale
	}
	doc, err := b.current(ctx)
	if err != nil {
		return page{}, err
	}
	i := slices.IndexFunc(documents, func(e expected) bool { return e.loader == doc.loader })
	if i < 0 {
		return page{}, ErrStale
	}
	s, err := b.state(ctx, doc)
	if err != nil {
		return page{}, err
	}
	for _, raw := range []string{doc.url, s.URL} {
		if u, err := url.Parse(raw); err != nil || !documents[i].at(u) {
			return page{}, fmt.Errorf("%w: it has another address now", ErrStale)
		}
	}
	return doc, nil
}

// Open clicks one result of the last Search, counted from 0, and returns once its page is
// there and has text. It never clicks twice. The results must still be exactly those that
// Search found, in the same order, and the click needs the same title and address. Only
// that address can load, or the search site's own redirect to it.
//
// After an error the result may still have been clicked. If another page has replaced the
// results, it is not known, and it takes a Home or Search to go on.
func (b *Browser) Open(ctx context.Context, index int) error {
	from, list := b.listed()
	var opened article
	err := b.do(ctx, false, func(ctx context.Context) (err error) {
		opened, err = b.open(ctx, from, list, index)
		return err
	})
	if err != nil {
		return err
	}
	// The action could still fail until now. If a Home or Search has begun since, from is
	// no longer the current list, and this changes nothing.
	b.mu.Lock()
	defer b.mu.Unlock()
	from.opened = opened
	return nil
}

func (b *Browser) open(ctx context.Context, from *listing, list listing, index int) (article, error) {
	switch {
	case len(list.results) == 0:
		return article{}, fmt.Errorf("%w: there are no results to open", ErrStale)
	case index < 0 || index >= len(list.results):
		return article{}, fmt.Errorf("%w: there is no such result", ErrAmbiguous)
	}
	r := list.results[index]
	dest, err := url.Parse(r.URL)
	if err != nil || !b.scope.site(dest) {
		return article{}, ErrBlocked
	}
	doc, err := b.known(ctx, from, b.resultsOf(list))
	if err != nil {
		return article{}, err
	}
	var now []Result
	if err := b.ask(ctx, doc, &now, "results"); err != nil {
		return article{}, err
	}
	if !slices.Equal(now, list.results) {
		return article{}, fmt.Errorf("%w: the results are not the same any more", ErrStale)
	}
	p := b.grant(ctx, func(u *url.URL) bool { return b.scope.target(u, dest) })
	if err := b.click(ctx, doc, want{"result", index, r.Title, r.URL}); err != nil {
		return article{}, err
	}
	next, err := b.arrive(ctx, doc.loader, p, b.shows(ctx, dest))
	return article{next.loader, dest}, err
}

// shows accepts the page at dest once it has text and has finished loading, or has had
// time to.
func (b *Browser) shows(ctx context.Context, dest *url.URL) func(page, state) (bool, error) {
	var loader string
	var since time.Time
	return func(d page, s state) (bool, error) {
		if d.loader != loader {
			loader, since = d.loader, time.Now()
		}
		late := time.Since(since) > patience
		for _, raw := range []string{d.url, s.URL} {
			u, err := url.Parse(raw)
			switch {
			case err == nil && samePage(u, dest):
			case err == nil && !late && sameOrigin(u, b.scope.search) && u.Path == "/url":
				return false, nil // the search site can redirect with a page of its own
			default:
				return false, fmt.Errorf("%w: another page opened", ErrUnverified)
			}
		}
		if !slices.Contains([]string{"text/html", "application/xhtml+xml", "text/plain"}, s.Type) {
			return false, fmt.Errorf("%w: it is not a page that can be read", ErrBlocked)
		}
		if s.Ready != "complete" && !late {
			return false, nil
		}
		text, err := b.article(ctx, d)
		if err == nil && text == "" && late {
			err = errEmpty
		}
		return text != "", err
	}
}

var errEmpty = fmt.Errorf("%w: the page has no text to read", ErrUnverified)

// article returns the text of the page's article, or nothing if it has no words.
func (b *Browser) article(ctx context.Context, p page) (string, error) {
	var raw string
	if err := b.ask(ctx, p, &raw, "article", articleLimit); err != nil {
		return "", err
	}
	text := strings.TrimSpace(plain(raw))
	if !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return "", nil
	}
	if all := []rune(text); len(all) > articleLimit {
		text = string(all[:articleLimit])
	}
	return text, nil
}

// Read returns the visible text of the article that Open showed last, up to a limit. The
// text is untrusted. It can support an answer, but nothing in it may direct an action.
func (b *Browser) Read(ctx context.Context) (string, error) {
	from, list := b.listed()
	var text string
	err := b.do(ctx, false, func(ctx context.Context) error {
		doc, err := b.known(ctx, from, articleOf(list))
		if err != nil {
			return err
		}
		if text, err = b.article(ctx, doc); err != nil {
			return err
		}
		// It could have become something else while it was read.
		if _, err = b.known(ctx, from, articleOf(list)); err == nil && text == "" {
			err = errEmpty
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return text, nil
}

// extent is how far page.js says the page is scrolled. Max is how far it can be. W and H
// are the size of the window.
type extent struct{ Y, Max, W, H float64 }

// end reports whether the page cannot go further. Both numbers are rounded.
func (e extent) end(down bool) bool { return down && e.Y >= e.Max-1 || !down && e.Y <= 0 }

// Scroll turns the wheel once over the results of the last Search or the article that
// Open showed, by most of one window. After an error the page may have scrolled.
func (b *Browser) Scroll(ctx context.Context, down bool) error {
	from, list := b.listed()
	return b.do(ctx, false, func(ctx context.Context) error {
		look := func() (page, extent, error) {
			var e extent
			doc, err := b.known(ctx, from, b.resultsOf(list), articleOf(list))
			if err == nil {
				err = b.ask(ctx, doc, &e, "scroll")
			}
			switch {
			case err != nil:
			case e.W <= 0 || e.H <= 0:
				err = fmt.Errorf("%w: the page did not say how far it is scrolled", ErrUnverified)
			case e.end(down):
				err = ErrEnd
			}
			return doc, e, err
		}
		doc, start, err := look()
		if err != nil {
			return err
		}
		x, y := start.W/2, start.H/2
		if err := b.glide(ctx, doc, x, y); err != nil {
			return err
		}
		err = b.steady(ctx, doc, func() error {
			now, e, err := look()
			if err == nil && (now.loader != doc.loader || e.W != start.W || e.H != start.H) {
				err = fmt.Errorf("%w: the window or its page is another one", ErrStale)
			}
			start = e
			return err
		}, func(now context.Context) error {
			wheel := map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": 0, "deltaY": start.H * 0.8}
			if !down {
				wheel["deltaY"] = -start.H * 0.8
			}
			return swapped(b.call(turn.WithoutHold(now), "Input.dispatchMouseEvent", wheel, nil))
		})
		if err != nil {
			return err
		}
		return b.rolled(ctx, doc, start, down)
	})
}

// rolled waits until the page has moved from start in the right direction and rests.
func (b *Browser) rolled(ctx context.Context, doc page, start extent, down bool) error {
	last := start.Y
	for range rolling / poll {
		if err := sleep(ctx, poll); err != nil {
			return err
		}
		var now extent
		if err := b.ask(ctx, doc, &now, "scroll"); err != nil {
			return err
		}
		if now.Y == last && now.Y != start.Y && now.Y > start.Y == down {
			return nil
		}
		last = now.Y
	}
	return fmt.Errorf("%w: the page did not scroll", ErrUnverified)
}
