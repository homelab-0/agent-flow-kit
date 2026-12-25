package browser

import (
	"net/url"
	"strings"
	"testing"
)

const fixture = "http://127.0.0.1:8080/"

func check(t *testing.T, name string, rule func(*url.URL) bool, cases map[string]bool) {
	t.Helper()
	for in, want := range cases {
		if got := rule(at(t, in)); got != want {
			t.Errorf("%s(%+q) = %v", name, in, got)
		}
	}
}

func TestPublicRefusesOtherForms(t *testing.T) {
	check(t, "public", public, map[string]bool{
		"https://EXAMPLE.com/": true, "https://a.b.example.com/x?y=1#z": true, "https://xn--bcher-kva.example/": true,
		"https:example.com": false, "https:///path": false, "//example.com/": false, "wss://example.com/": false,
		"https://u:p@example.com/": false, "https://example.com:80/": false, "https://example.com../": false,
		"https://10.0.0.1./": false, "https://[::ffff:10.0.0.1]/": false, "https://NAS.LOCAL/": false,
	})
	for _, name := range []string{"local", "localhost", "internal", "lan", "home", "corp", "test", "invalid", "onion", "arpa"} {
		if public(at(t, "https://a."+name+"/")) {
			t.Errorf("accepted .%s", name)
		}
	}
}

// Chromium folds these to 10.0.0.1, a.nas.local and nas.local.
func TestPublicRefusesNamesThatFold(t *testing.T) {
	check(t, "public", public, map[string]bool{
		"https://10.0.0.\uff11/": false, "https://10.0.0.%EF%BC%91/": false, "https://10.0.0.\u00ad1/": false,
		"https://a.nas\u3002local/": false, "https://nas.\uff4cocal/": false,
	})
}

// Lowercasing turns the Kelvin sign into k and a dotted capital I into i, so
// the ASCII check has to see the host first.
func TestHostsAreCheckedBeforeLowercasing(t *testing.T) {
	check(t, "public", public, map[string]bool{
		"https://keys.example/": true, "https://KEYS.example/": true, "https://\u212aeys.example/": false,
		"https://%E2%84%AAeys.example/": false, "https://\u0130nfo.example/": false, "https://\u212aeys.example./": false,
	})
	for host, odd := range map[string]string{
		"https://keys.example/": "https://\u212aeys.example/", "https://info.example/": "https://\u0130nfo.example/",
	} {
		a, b := at(t, host), at(t, odd)
		if sameHost(a, b) || sameHost(b, a) || samePage(a, b) || (scope{at(t, google)}).target(a, b) {
			t.Errorf("%s matched %+q", host, odd)
		}
	}
}

// Only public ignores a final dot. Every comparison treats it as another host.
func TestFinalDotIsAnotherHost(t *testing.T) {
	s := scope{at(t, google)}
	a, b := at(t, "https://a.example/x"), at(t, "https://a.example./x")
	if !public(a) || !public(b) || sameOrigin(a, b) || sameHost(a, b) || samePage(a, b) || s.target(a, b) {
		t.Error("a final dot was ignored in a comparison")
	}
	check(t, "home", s.home, map[string]bool{"https://www.google.com./": false, "https://consent.google.com./m": false})
}

func TestUserInfoNeverMatches(t *testing.T) {
	for _, user := range []string{"u:p@", "u@", ":@", "@"} {
		s := scope{at(t, google)}
		search := "https://" + user + "www.google.com/"
		check(t, "gate", s.gate, map[string]bool{search + "sorry/index": false, "https://" + user + "consent.google.com/m": false})
		check(t, "home", s.home, map[string]bool{search: false})
		check(t, "results", func(u *url.URL) bool { return s.results(u, "a") }, map[string]bool{search + "search?q=a": false})

		page, named := at(t, "https://shop.example/a"), at(t, "https://"+user+"shop.example/a")
		check(t, "target", func(u *url.URL) bool { return s.target(u, page) }, map[string]bool{
			search + "url?q=https%3A%2F%2Fshop.example%2Fa": false, named.String(): false,
		})
		check(t, "named target", func(u *url.URL) bool { return s.target(u, named) }, map[string]bool{
			page.String(): false, named.String(): false, google + "url?q=" + url.QueryEscape(named.String()): false,
		})
		for _, other := range []*url.URL{page, named} {
			if sameOrigin(named, other) || sameOrigin(other, named) || sameHost(named, other) || sameHost(other, named) {
				t.Errorf("%s matched %s", named, other)
			}
		}

		s = scope{at(t, fixture)}
		local := "http://" + user + "127.0.0.1:8080/"
		check(t, "fixture home", s.home, map[string]bool{local: false, local + "sorry/index": false})
		check(t, "fixture results", func(u *url.URL) bool { return s.results(u, "a") }, map[string]bool{local + "search?q=a": false})
	}
}

func TestOriginAndPageComparison(t *testing.T) {
	for _, c := range []struct {
		a, b               string
		origin, host, page bool
	}{
		{"https://a.example/x", "https://a.example/x", true, true, true},
		{"https://a.example/x", "https://a.example/x/#part", true, true, true},
		{"https://a.example/x", "https://www.a.example/x", false, true, true},
		{"https://a.example/x", "https://A.example/x", false, true, true},
		{"https://a.example/x", "https://a.example/X", true, true, false},
		{"https://a.example/x/y", "https://a.example/x%2Fy", true, true, false},
		{"https://a.example/x?a=1&b=2", "https://a.example/x?b=2&a=1", true, true, false},
		{"https://a.example/x", "http://a.example/x", false, false, false},
		{"https://a.example/x", "https://a.example:443/x", false, false, false},
		{"https://a.example/x", "https://www.www.a.example/x", false, false, false},
		{"https://a.example/x", "https://b.example/x", false, false, false},
	} {
		a, b := at(t, c.a), at(t, c.b)
		if sameOrigin(a, b) != c.origin || sameHost(a, b) != c.host || samePage(a, b) != c.page {
			t.Errorf("%s and %s: origin %v, host %v, page %v", c.a, c.b, sameOrigin(a, b), sameHost(a, b), samePage(a, b))
		}
	}
}

func TestSiteKeepsFixturesAndPublicPagesApart(t *testing.T) {
	check(t, "public site", scope{at(t, google)}.site, map[string]bool{
		"https://example.com/": true, "http://example.com/": false, fixture: false, "https://127.0.0.1/": false,
	})
	check(t, "fixture site", scope{at(t, fixture)}.site, map[string]bool{
		fixture + "a": true, "http://127.0.0.1:9/": true, "http://[::1]:9/": true, "http://127.9.9.9/": true,
		"https://127.0.0.1/": false, "http://localhost/": false, "http://10.0.0.1/": false, "http://0.0.0.0/": false,
		"http://u@127.0.0.1/": false, "https://example.com/": false,
	})
}

func TestGateAndHome(t *testing.T) {
	s := scope{at(t, google)}
	gates := map[string]bool{
		google + "sorry/index?continue=x": true, "https://consent.google.com/m?continue=x": true,
		google + "sorry": false, google + "search?q=/sorry/": false, "https://sorry.example/sorry/index": false,
		"http://www.google.com/sorry/index": false, "http://consent.google.com/m": false,
		"https://consent.google.com:8443/m": false, "https://consent.google.com.evil.example/m": false,
		"https://accounts.google.com/": false,
	}
	check(t, "gate", s.gate, gates)
	gates[google] = true
	gates[google+"?hl=en"] = true
	gates["https://google.com/"] = false
	check(t, "home", s.home, gates)

	s = scope{at(t, fixture+"start")}
	check(t, "fixture gate", s.gate, map[string]bool{
		fixture + "sorry/index": true, "http://127.0.0.1:9/sorry/index": false, "https://consent.google.com/m": false,
	})
	check(t, "fixture home", s.home, map[string]bool{fixture + "start": true, fixture: false, fixture + "start/": false})
}

func TestResultsAreOneSearch(t *testing.T) {
	s := scope{at(t, google)}
	check(t, "results", func(u *url.URL) bool { return s.results(u, "a b") }, map[string]bool{
		google + "search?q=a%20b": true, google + "search?q=a+b&q=a+b": false, google + "search?q=c&q=a+b": false,
		google + "search": false, google + "search?q=": false, google + "search?Q=a+b": false, google + "search?q=A+b": false,
		google + "search?q=a+b+": false, google + "search/?q=a+b": false, google + "?q=a+b": false,
		"http://www.google.com/search?q=a+b": false, "https://www.google.com:8443/search?q=a+b": false, fixture + "search?q=a+b": false,
	})
	s = scope{at(t, fixture)}
	check(t, "fixture results", func(u *url.URL) bool { return s.results(u, "a b") }, map[string]bool{
		fixture + "search?q=a+b": true, "http://127.0.0.1:9/search?q=a+b": false, google + "search?q=a+b": false,
	})
}

func TestTargetRedirect(t *testing.T) {
	want := at(t, "https://shop.example/a")
	s := scope{at(t, google)}
	check(t, "target", func(u *url.URL) bool { return s.target(u, want) }, map[string]bool{
		google + "url?url=https%3A%2F%2Fshop.example%2Fa":     true,
		google + "url?q=&url=https%3A%2F%2Fshop.example%2Fa":  true,
		google + "url?q=https%3A%2F%2Fwww.shop.example%2Fa":   false,
		google + "url?q=https%3A%2F%2Fshop.example%2Fa%2F":    false,
		google + "url?q=x&url=https%3A%2F%2Fshop.example%2Fa": false,
		google + "url": false,
		google + "url/?q=https%3A%2F%2Fshop.example%2Fa":            false,
		"https://evil.example/url?q=https%3A%2F%2Fshop.example%2Fa": false,
	})
	private := at(t, fixture+"a")
	if s.target(private, private) {
		t.Error("a public search reached a loopback page")
	}
	if !(scope{at(t, fixture)}).target(private, private) {
		t.Error("refused a fixture result")
	}
}

// url.URL.Query drops pairs it cannot read, which would hide a second value.
func TestResultsRefuseUnreadableQueries(t *testing.T) {
	for _, base := range []string{google, fixture} {
		s := scope{at(t, base)}
		check(t, "results", func(u *url.URL) bool { return s.results(u, "a b") }, map[string]bool{
			base + "search?q=a+b": true, base + "search?hl=en&q=a+b&sca=1&sca=2": true, base + "search?%71=a+b&x=%3B%25": true,
			base + "search?q=a+b&": true, base + "search?q=a+b&q=c;d": false, base + "search?q=c;d&q=a+b": false,
			base + "search?q=a+b&q=%zz": false, base + "search?q=a+b&%zz=c": false, base + "search?q=a+b&x=%": false,
			base + "search?q=a+b;q=c": false, base + "search?q=a+b&;": false, base + "search?q=a+b&q": false,
			base + "search?q=a+b&%71=c": false, base + "search?q=&q=a+b": false,
		})
	}
}

func TestTargetRedirectNamesOnePage(t *testing.T) {
	for base, page := range map[string]string{google: "https://shop.example/a", fixture: "http://127.0.0.1:9/a"} {
		s, want, good, bad := scope{at(t, base)}, at(t, page), url.QueryEscape(page), url.QueryEscape("https://evil.example/")
		check(t, "target", func(u *url.URL) bool { return s.target(u, want) }, map[string]bool{
			base + "url?q=" + good: true, base + "url?sa=U&q=" + good + "&ved=1&ved=2": true, base + "url?url=" + good: true,
			base + "url?q=&url=" + good: true, base + "url?url=" + good + "&q=": true, base + "url?q=" + good + "&url=": true,

			base + "url?q=" + good + "&q=" + bad: false, base + "url?q=" + good + "&q=" + good: false, base + "url?q=" + good + "&q=": false,
			base + "url?q=&q=" + good: false, base + "url?q=&q=&url=" + good: false, base + "url?q=" + good + "&url=" + bad: false,
			base + "url?q=" + good + "&url=" + good: false, base + "url?url=" + good + "&url=" + bad: false,
			base + "url?url=" + good + "&url=" + good: false, base + "url?q=&url=&url=" + good: false,
			base + "url?q=" + good + "&%71=" + bad: false,

			base + "url?q=" + good + "&q=c;d": false, base + "url?q=" + good + "&q=%zz": false, base + "url?q=" + good + "&url=%zz": false,
			base + "url?q=%zz&url=" + good: false, base + "url?q=" + good + "&x=%zz": false, base + "url?q=" + good + ";url=" + bad: false,
		})
	}
}

func TestTargetRedirectStaysInScope(t *testing.T) {
	for base, pages := range map[string][]string{
		google: {
			fixture + "a", "http://shop.example/a", "https://nas.local/a", "https://10.0.0.1/a", "https://shop.example:8443/a",
			"https://caf\u00e9.example/a", "javascript:alert(1)", "/a", "",
		},
		fixture: {"https://shop.example/a", "http://10.0.0.1/a", "http://localhost/a", "https://127.0.0.1/a", ""},
	} {
		s := scope{at(t, base)}
		for _, page := range pages {
			want := at(t, page)
			if s.target(at(t, base+"url?q="+url.QueryEscape(want.String())), want) || s.target(want, want) {
				t.Errorf("%s reached %+q", base, page)
			}
		}
	}
	// The wanted page is checked too, not only the address compared with it.
	if (scope{at(t, google)}).target(at(t, "https://www.intranet/"), at(t, "https://intranet/")) {
		t.Error("reached a name without a domain")
	}
}

func TestQueryAndPageText(t *testing.T) {
	for in, want := range map[string]bool{
		"best keyboards": true, "caf\u00e9 \U0001f3b9": true, strings.Repeat("a", 512): true, strings.Repeat("a", 513): false,
		strings.Repeat("\u00e9", 257): false, " ": false, "a ": false, "a\u00a0": false, "a\tb": false, "a\x7f": false,
		"a\u0085b": false, "a\u2028b": false, "a\u2029b": false,
	} {
		if validQuery(in) != want {
			t.Errorf("validQuery(%+q) = %v", in, !want)
		}
	}
	for in, want := range map[string]string{
		"": "", "caf\u00e9 \U0001f3b9\n5 < 6": "caf\u00e9 \U0001f3b9\n5 < 6", "a\r\n\tb": "a\nb",
		"\ufeffa\u00ad\u2066b\u2069\U000e0041": "ab", "a\x00\x7f\u009bb": "ab",
	} {
		if got := plain(in); got != want {
			t.Errorf("plain(%+q) = %+q", in, got)
		}
	}
}
