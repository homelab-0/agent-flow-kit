package browser

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const google = "https://www.google.com/"

func searchURL(cfg Config) (*url.URL, error) {
	if cfg.SearchURL == "" || cfg.SearchURL == google {
		return url.Parse(google)
	}
	u, err := url.Parse(cfg.SearchURL)
	if err != nil || !loopback(u) || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the search page must be Google or a loopback http fixture")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

func loopback(u *url.URL) bool {
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && u.User == nil && err == nil && ip.IsLoopback()
}

// ascii must see a host before anything changes its case. Lowercasing turns the
// Kelvin sign into k. Chromium reports hosts in ASCII, and other spellings can
// fold to a private one.
func ascii(host string) bool {
	return !strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII })
}

// public accepts ordinary https sites. A name that resolves to a private
// address still needs a valid certificate, so names are not resolved here.
// One final dot is allowed here only. Comparisons treat it as another host.
func public(u *url.URL) bool {
	if !ascii(u.Host) {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	last := host[strings.LastIndex(host, ".")+1:]
	// Chromium also reads 127.1 and 0x7f.1 as addresses.
	if last == "" || unicode.IsDigit(rune(last[0])) {
		return false
	}
	switch last {
	case "local", "localhost", "internal", "lan", "home", "corp", "test", "invalid", "onion", "arpa":
		return false
	}
	return true
}

// sameOrigin never matches an address with user info, even an empty one.
func sameOrigin(a, b *url.URL) bool {
	return a.User == nil && b.User == nil && a.Scheme == b.Scheme && a.Host == b.Host
}

// sameHost ignores only letter case and a leading "www.". Like sameOrigin, it
// never matches an address with user info.
func sameHost(a, b *url.URL) bool {
	name := func(u *url.URL) string { return strings.TrimPrefix(strings.ToLower(u.Host), "www.") }
	return a.User == nil && b.User == nil && ascii(a.Host) && ascii(b.Host) && a.Scheme == b.Scheme && name(a) == name(b)
}

// faithful reports whether EscapedPath names the page the link named. If a path has
// a literal character that Go must escape, such as |, Go rebuilds all of it from the
// decoded path. That turns %2F into / and ( into %28, which can be another page.
func faithful(u *url.URL) bool {
	var kept strings.Builder
	for i := range len(u.RawPath) {
		c := u.RawPath[i : i+1]
		if c[0] >= utf8.RuneSelf || strings.Contains(" \"<>^`{|}", c) {
			c = url.PathEscape(c)
		}
		kept.WriteString(c)
	}
	return u.RawPath == "" || kept.String() == u.EscapedPath()
}

// samePage means the same document. Two results can share a host, so a
// redirect may only add or drop "www." and a trailing slash. A path that Go
// cannot escape faithfully matches only its own spelling.
func samePage(a, b *url.URL) bool {
	same := func(a, b string) bool { return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/") }
	return sameHost(a, b) && a.RawQuery == b.RawQuery && same(a.EscapedPath(), b.EscapedPath()) &&
		(faithful(a) && faithful(b) || same(a.RawPath, b.RawPath))
}

// scope is what a page may load in one session.
type scope struct{ search *url.URL }

func (s scope) site(u *url.URL) bool {
	if loopback(s.search) {
		return loopback(u)
	}
	return public(u)
}

// gate is where a search provider sends people it wants to check. It may
// load so that the person can see it. Pilot never answers it.
func (s scope) gate(u *url.URL) bool {
	return sameOrigin(u, s.search) && strings.HasPrefix(u.Path, "/sorry/") ||
		s.search.Host == "www.google.com" && u.User == nil && u.Scheme == "https" && u.Host == "consent.google.com"
}

func (s scope) home(u *url.URL) bool {
	return s.gate(u) || sameOrigin(u, s.search) && u.Path == s.search.Path
}

// results accepts one search for exactly this query. An unreadable pair refuses
// the whole address, because url.URL.Query would drop it and could hide a second q.
func (s scope) results(u *url.URL, query string) bool {
	v, err := url.ParseQuery(u.RawQuery)
	q := v["q"]
	return err == nil && sameOrigin(u, s.search) && u.Path == "/search" && len(q) == 1 && q[0] == query
}

var pathEscapes = strings.NewReplacer("|", "%7C", "^", "%5E")

// spelled is u.String() with any | and ^ in the path left as the link wrote them.
// If String changes anything else in the path or fragment, spelled is just u.String().
func spelled(u *url.URL) string {
	escaped := u.EscapedPath()
	if u.RawPath == "" || pathEscapes.Replace(u.RawPath) != escaped || u.RawFragment != "" && u.RawFragment != u.EscapedFragment() {
		return u.String()
	}
	return strings.Replace(u.String(), escaped, u.RawPath, 1)
}

// target accepts one result's own page and the search provider's redirect to
// exactly that page. The page itself must be in scope. A redirect may give q and
// url once each, and only one of them may have a value. That value is compared
// as text with the result's address, never parsed or decoded again. A result whose
// path Go cannot escape faithfully has no exact text to compare, so it is refused.
func (s scope) target(u, want *url.URL) bool {
	if !s.site(want) {
		return false
	}
	if sameOrigin(u, s.search) && u.Path == "/url" {
		v, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(v["q"]) > 1 || len(v["url"]) > 1 || !faithful(want) {
			return false
		}
		q, dest := v.Get("q"), v.Get("url")
		return (q == "" || dest == "") && (q+dest == want.String() || q+dest == spelled(want))
	}
	return s.site(u) && samePage(u, want)
}

func validQuery(q string) bool {
	if q == "" || len(q) > 512 || !utf8.ValidString(q) || strings.TrimSpace(q) != q {
		return false
	}
	return !strings.ContainsFunc(q, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' })
}

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n")

// plain removes controls and invisible formatting from page text. Whitespace
// controls still separate words: browsers put a tab between table cells. CR, CRLF
// and NEL each become one newline, and the others become a space.
func plain(s string) string {
	return newlines.Replace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\u0085':
			return r
		case r == '\t' || r == '\v' || r == '\f':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s))
}
