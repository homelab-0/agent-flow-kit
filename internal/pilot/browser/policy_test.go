package browser

import (
	"net/url"
	"testing"
)

func at(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSearchURL(t *testing.T) {
	for in, want := range map[string]string{
		"": google, google: google, "http://127.0.0.1:80/": "http://127.0.0.1:80/", "http://[::1]:9": "http://[::1]:9/",
		"https://example.com/": "", "http://www.google.com/": "", "http://localhost:80/": "", "http://127.0.0.1.example.com/": "",
		"https://127.0.0.1/": "", "file:///etc/passwd": "", "http://u:p@127.0.0.1/": "", "http://127.0.0.1/?x=1": "",
		"http://127.0.0.1/#x": "",
	} {
		got, err := searchURL(Config{in})
		if (err == nil) != (want != "") || err == nil && got.String() != want {
			t.Errorf("%q: %v, %v", in, got, err)
		}
	}
}

func TestPublic(t *testing.T) {
	for in, want := range map[string]bool{
		"https://example.com/a": true, "https://example.com:443/": true, "http://example.com/": false, "https://example.com:8443/": false,
		"https://localhost/": false, "https://router.lan/": false, "https://10.0.0.1/": false, "https://[::1]/": false, "https://127.1/": false,
		"https://0x7f.0.0.0x1/": false, "https://2130706433/": false, "https://u@example.com/": false, "javascript:alert(1)": false,
		"data:text/html,x": false, "file:///etc/passwd": false, "https://example.com./": true, "https://nas.local./": false,
	} {
		if got := public(at(t, in)); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func TestTargetIsOneExactPage(t *testing.T) {
	s := scope{at(t, google)}
	want := at(t, "https://shop.example/review?id=7")
	for in, ok := range map[string]bool{
		"https://shop.example/review?id=7": true, "https://www.shop.example/review/?id=7": true,
		"https://www.google.com/url?q=https%3A%2F%2Fshop.example%2Freview%3Fid%3D7&sa=U": true,
		"https://www.google.com/url?q=https%3A%2F%2Fevil.example%2F":                     false,
		"https://shop.example/review?id=8":                                               false, "https://shop.example/review": false, "https://shop.example/other?id=7": false,
		"https://m.shop.example/review?id=7": false, "http://shop.example/review?id=7": false, "https://evil.example/review?id=7": false,
	} {
		if got := s.target(at(t, in), want); got != ok {
			t.Errorf("%s: %v", in, got)
		}
	}
}

func TestResultsNeedTheExactQuery(t *testing.T) {
	s := scope{at(t, google)}
	for in, ok := range map[string]bool{
		"https://www.google.com/search?q=a+b&sca=1": true, "https://www.google.com/search?q=a": false, "https://www.google.com/search?q=a+b&q=c": false,
		"https://google.evil.example/search?q=a+b": false, "https://www.google.com/sorry/index": false,
	} {
		if got := s.results(at(t, in), "a b"); got != ok {
			t.Errorf("%s: %v", in, got)
		}
	}
	for _, q := range []string{"", " a", "a\nb", "a\x00", "\xff", string(make([]byte, 600))} {
		if validQuery(q) {
			t.Errorf("accepted %q", q)
		}
	}
	if plain("a\u202eb\u200b\x1b[1m\nc") != "ab[1m\nc" {
		t.Error("kept invisible text")
	}
}
