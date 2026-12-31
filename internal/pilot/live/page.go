package live

import (
	"context"
	"errors"
	regexp "github.com/homelab-0/agent-flow-kit/internal/pilot/later"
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
	// another page. The text is untrusted. What the session quotes of it, in one passage
	// or two, is published and given to Speak. Nothing of it is ever a request, goes to
	// Answer or gets into the history. Nothing is quoted from more than 256 KiB.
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

// The words of a change of mind.
const (
	newPick = nth + `|last|next|previous|other|another|different|wrong|number (?:\d|` + counted + `)`
	which   = `(?:right|correct|` + newPick + `)`
	chosen  = `(?:(?:the|an?|that|this) )?(?:` + which + ` )?(?:one|result|link|page|site|tab)\b`
	chooses = `(?:(?:it|that|this|google|(?:the )?` + which + `)\b|` + chosen + `)`
	picks   = `(?:try|pick|choose|select|use|take|load|visit|see|get|go to|switch to)`
	relates = `(?:^| )(?:what|when|if|how|whether|why|where|who|which|because|once|until|after|before|while|as|than|unless`
	leads   = `^$|(?:^| )(?:the|an?|its|of|with|for|on|in|at|by|from|over|to|than|since|between|using|via|and|or|want|need|like|get|buy)$`
	// A question about one of several things, up to that thing: "how to use the first one".
	picking = `(?:^| )(?:(?:how|what|when|where|whether) to|how (?:i|you|we)) (?:` + picks + `|(?:open|click|follow)(?: on| up)?)`
)

// changes are the ways to turn to something else without a pause. A subject can hold most
// of these words too. So within finds what comes right before them if they belong to it:
// "how to open it", "keys that don't click", "the first one". It is nil if they never do.
// This knows common wording only. When in doubt, the person has to ask again.
var changes = []struct{ said, within *regexp.Regexp }{
	{regexp.MustCompile(`(?:^| )(?:not ` + chosen + `|not (?:that|this|it|now|yet|really)$|not what i\b|nope\b|nah\b|oops\b|no$|no (?:no|wait|not|don't|do not|thanks|thank you|actually|sorry|please|the|that|that's|this|it|i|go|let's)\b|` +
		`(?:the )?wrong ` + chosen + `|that(?:'s| is| was) (?:wrong|the (?:` + newPick + `))\b|that(?:'s not| is not| was not| isn't| wasn't) (?:it|that|right|what|the)\b|changed my mind\b|on second thought)`), nil},
	{regexp.MustCompile(`(?:^| )that(?:'s| is| was) the (?:right|correct)\b`), regexp.MustCompile(`(?:^| )whether$`)},
	{regexp.MustCompile(`(?:^| )(?:(?:don't|do not)(?:$| (?:open|click|follow|go|do|bother|load|want|scroll|search)\b)|(?:open|click|follow)(?: on| up)? ` + chooses +
		`|` + picks + ` ` + chosen + `|(?:show|tell|give|find|get|take) me\b|go (?:back|home)\b|(?:go|back|return) to (?:the )?(?:google|results|list|search)\b|(?:start over|(?:try|search) again)\b|make (?:it|that)\b|` +
		`(?:can|could|would|will) you (?:please )?` + action + `\b|(?:let's|let me) ` + action + `\b|(?:summarize|read|skip|leave|undo|drop|close|ignore|forget|never ?mind(?: about)?) ` + chooses + `|scroll (?:up|down)$|` +
		`(?:wait|sorry|actually|hold on|hang on)(?:$| (?:no|not|don't|do not|the|that|that's|this|another|a (?:sec|second|minute|moment)|i|it's|go|open|click|search|let's|please)\b))`),
		regexp.MustCompile(relates + `|to|you|they|we|i|can|could|will|would|should|may|might|must|cannot|[a-z]+n't|not|never|the|an?)$|[^ ] that$`)},
	{regexp.MustCompile(`(?:^| )(?:(?:the )?` + which + ` one\b|the ` + nth + `$)`), regexp.MustCompile(leads + `|` + picking + `$`)},
	{regexp.MustCompile(`(?:^| )(?:google [^ ]|search (?:google )?for\b|look (?:up|for)\b|(?:focus on|only|just) (?:[^ ]+ ){1,4}(?:ones|options|results)\b)`),
		regexp.MustCompile(leads)},
	{regexp.MustCompile(`(?:^| )(?:the )?` + which + ` (?:result|link)s?\b| (?:result|link) (?:number )?(?:\d|` + counted + `)\b`), regexp.MustCompile(`^$|(?:^| )to (?:open|click|follow)(?: on)?$|` + picking + `$`)},
	{regexp.MustCompile(`(?:^| )(?:i (?:said|asked|meant?|changed)|i(?:'d| would| don't| do not| didn't)? (?:want|need|like|mean|prefer|rather have) (?:to (?:go|open|click|see|search)|` + chooses + `)|you (?:opened|clicked|picked|chose|misheard)|(?:what|how) about)\b`),
		regexp.MustCompile(relates + `)$|[^ ] that$`)},
	{regexp.MustCompile(` instead(?:$| of (?:that|this|it)\b)`), regexp.MustCompile(`(?:^| )to [^ ]+$`)}, // "what to use instead"
}

// twoWords finds names such as "build quality", which are as plain in a list as one word.
// The first word must not end a sentence, but it can be "U.S.".
var twoWords = regexp.MustCompile(`(?:[^ ,]*[^ ,.!?"”']["”']*|(?:[a-z]\.){2,}) (?:life|quality|times?|limits?|range|size|speed|level|policy|support)\b`)

// partOf finds words that blurted knows, right after one that makes them a part of a
// "whether" question: "whether my phone is supported", "whether it can open my files".
// Few questions end in that word. Two spaces hide them from blurted. "Could" also begins a
// request, so it needs a subject right after the first "whether". Nothing hides what
// comes after any other "you can", as in "whether it works you can open my email".
var partOf = regexp.MustCompile(`\b(?:(to|can|will|they|lets me|(?:whether|if|when|while|where|how|why|what|that) (?:you|we) (?:can|will)|^whether (?:it|i|they|he|she|this|that|(?:the|my|our) [^ ]+|(?:this|that) [^ ]*[^ s]) could) ` +
	`(open|search|read|check|send|e-?mail|text|call|make)|(whether|if|when|while|where|how|why|to) (my|our|the|i [^ ]+ (?:my|our|his|her))|((?:you|we) (?:can|will)))\b`)

// picked finds a picking question with the thing that it is about.
var picked = regexp.MustCompile(picking + ` (?:(?:the )?` + which + `(?: one| results?| links?)?|(?:result|link) (?:number )?(?:\d|` + counted + `))\b`)

// appended reports whether s goes on with a remark, a request or an unclear Stop.
func appended(s string) bool {
	others := partOf.ReplaceAllString(strings.TrimLeft(strings.Join(strings.Fields(s), " "), " ,"), "$1$3  $2$4$5")
	_, meant := remarked(s)
	return meant == clarify || blurted.MatchString(others)
}

// drifts reports whether the subject of a question seems to go on into a refusal, another
// request or a remark. The parser's check for a query does most of that, but needs a
// pause or a joining word. Nothing here is carried out, because it is only a guess.
func drifts(about string) bool {
	said := thinking.ReplaceAllString(about, "")
	about = strings.TrimLeft(strings.Join(strings.Fields(said), " "), " ,")
	for _, change := range changes {
		for _, at := range change.said.FindAllStringIndex(about, -1) {
			// A few words are enough, and keep this linear.
			if change.within == nil || !change.within.MatchString(about[max(0, at[0]-32):at[0]]) {
				return true
			}
		}
	}
	if at := picked.FindStringIndex(about); at != nil && appended("it is"+about[at[1]:]) { // any words before the rest
		return true
	}
	if rest, ok := strings.CutPrefix(about, "whether "); ok {
		// A question too, but unlike others nothing may be appended to it. Where "um" was,
		// said has a gap, and that sets off a Stop.
		if appended(strings.ReplaceAll(said, "battery life", "battery")) {
			return true
		}
		about = "if " + rest
	}
	// A name must not hide where something else begins: "weight because life is hard",
	// "weight my life is hard".
	return !question.MatchString(about) && blurted.MatchString(about) || runsOn(twoWords.ReplaceAllStringFunc(about, func(name string) string {
		if command.MatchString(name) || clause.MatchString(name) || link.MatchString(" "+name) {
			return name
		}
		return strings.ReplaceAll(name, " ", "-")
	}))
}

// follow keeps a request about a page until that page is open, and reports whether it
// did. The request belongs to the turn that opens the page, so whatever ends that ends
// both. Only the latest one is kept. If the same words take the open back, they replace
// that turn like any other request, and a click that is not sent yet stays unsent. So does
// a question whose subject seems to go on into something else. See drifts.
func (s *Session) follow(text string) bool {
	if !s.opening || len(text) > longest {
		return false
	}
	plan := parse(text, s.query)
	said := address.ReplaceAllString(strings.ToLower(punctuated(text)), "")
	_, about, _ := strings.Cut(ending(text), " about ")
	if !plan.aboutPage() || takenBack.MatchString(said) || drifts(about) {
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
