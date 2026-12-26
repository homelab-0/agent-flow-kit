package live

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
)

// PageBrowser is a Browser that can also read and scroll. The session looks for these
// methods in New, so whatever wraps an adapter must have them too. Without them, it
// says that it can only search and open.
//
// It calls them only for a request of their own, and once. If the person asks while a
// result is still opening, the call follows a successful Open with the same ctx. An Open
// that fails or is replaced takes the request with it. Read is only for the result that
// was opened last. Stop, lost words, Home, an approved search or a request to open
// another result end that, even if the page is still there.
//
// What the session knows is not enough, because a page can change by itself. So the
// adapter must compare the document with its own record from Search or Open before it
// reads or scrolls, and Read must do so again after it. If anything differs, it returns
// browser.ErrStale. Everything about ctx in Browser applies.
type PageBrowser interface {
	Browser
	// Read returns the visible text of the article that the last Open verified, one
	// paragraph or heading on each line. It must return an error instead of a part of
	// another page. The text is untrusted. The session quotes one passage of it, which
	// is published and given to Speak. Nothing of it is ever a request, goes to Answer
	// or gets into the history. Nothing is quoted from more than 256 KiB.
	Read(context.Context) (string, error)
	// Scroll scrolls the verified results or article once, down or up, by up to one
	// window. It returns browser.ErrEnd if there is nothing more in that direction.
	Scroll(ctx context.Context, down bool) error
}

// mostPage is how many bytes of a page are read. Quoting can't be interrupted, so it
// needs a limit, and a page that is cut off could lose what takes back a quotation.
const mostPage = 256 << 10

// takenBack finds words that take an open back in a request about a page. They come
// before it, or after a question that can end in any words. The parser reads past them,
// because they mean nothing to the request itself. "Wait" and "actually" alone are not
// enough. "Uh uh" can mean no, as in filler.
var takenBack = regexp.MustCompile(`(?:^|[,.!?:] )` + softly + `(?:no|nope|nah|don't|do not|` + mind + `|uh+m*[ ,.!?]+uh+m*)\b`)

// follow keeps a request about a page until that page is open, and reports whether it
// did. The request belongs to the turn that opens the page, so whatever ends that ends
// both. Only the latest one is kept. If the same words take the open back, they replace
// that turn like any other request, so a click that is not sent yet never is. So does a
// question whose subject runs on like a query that would not be searched, because nobody
// can tell what the rest asks for. "Battery life" is one word there, as in a plain list.
func (s *Session) follow(text string) bool {
	if !s.opening || len(text) > longest {
		return false
	}
	plan := parse(text, s.query)
	said := address.ReplaceAllString(strings.ToLower(punctuated(text)), "")
	_, about, _ := strings.Cut(ending(text), " about ")
	if !plan.aboutPage() || takenBack.MatchString(said) || runsOn(strings.ReplaceAll(about, "battery life", "battery")) {
		return false
	}
	s.followup = &turn{plan: plan, text: shown(text)}
	s.before.Transcript = s.followup.text
	s.resume()
	return true
}

// page carries out a request about the page that is shown. Like any action, it is
// tried once.
func (s *Session) page(t turn) {
	var doing, reply string
	if !s.update(t, func() {
		// Whatever forgets the last search also forgets the page that it led to.
		article := s.article && s.query != ""
		switch {
		case t.plan.op == scroll && !article && len(s.titles) == 0:
			reply = "Search for something first."
		case t.plan.op == scroll:
			doing = "Scrolling"
		case !article:
			reply = "Open a result first so I can read it."
		case t.plan.op == pageQuestion:
			reply = "I can only quote a summary, the price or the battery life from this page."
		default:
			doing = "Reading this page"
		}
		if doing != "" {
			s.publish("Working", after(t.missed, doing))
		}
	}) {
		return
	}
	if doing == "" {
		s.finish(t, reply, nil)
		return
	}
	err := act(t.ctx, func(ctx context.Context) error {
		if t.plan.op == scroll {
			reply = "Scrolled."
			return s.pages.Scroll(ctx, t.plan.down)
		}
		text, err := s.pages.Read(ctx)
		switch {
		case err != nil || ctx.Err() != nil: // nobody needs it any more
		case len(text) > mostPage:
			reply = "This page is too long for me to read."
		default:
			reply = excerpt(text, t.plan.op)
		}
		return err
	})
	var keep func()
	switch {
	case err == nil:
	case errors.Is(err, browser.ErrEnd):
		reply = "The page doesn't go any further in that direction."
	case errors.Is(err, browser.ErrStale), errors.Is(err, browser.ErrClosed), errors.Is(err, browser.ErrHandoff):
		reply = explain(err, "")
		keep = func() { s.article, s.titles = false, nil } // it takes a new search
	default:
		// The page stays, but only a new request can use it, and the browser checks
		// it again then.
		reply = explain(err, "I couldn't verify this page. Please check the Pilot browser.")
	}
	s.finish(t, reply, keep)
}
