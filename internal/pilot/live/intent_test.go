package live

import (
	"strings"
	"testing"
)

const keyboards = "best mechanical keyboards"

func TestCommandBoundary(t *testing.T) {
	for _, text := range []string{"don't search for an address", "what if I say open the second result", "send this", "search for me@example.org", "search for https://example.org", "yes", "/voice", "open the second result and sign in", "pay now", "actually focus on wireless ones"} {
		op := parse(text, "").op
		if op != ask && op != clarify {
			t.Fatal(text)
		}
	}
	if p := parse("Search for security camera reviews", ""); p.op != search || p.query != "security camera reviews" {
		t.Fatal(p)
	}
	if got := excerpt("Headline\nA full sentence about something else.", battery); !strings.Contains(got, "couldn't find") {
		t.Fatal(got)
	}
}

// The whole intent, including the result index and the direction.
func TestRequests(t *testing.T) {
	for text, want := range map[string]intent{
		"Hey ESC, open Google and search for the best mechanical keyboards.": {op: search, query: "the best mechanical keyboards"},
		"Actually, focus on wireless ones.":                                  {op: search, query: "best wireless mechanical keyboards"},
		"Show me quiet options.":                                             {op: search, query: "best quiet mechanical keyboards"},
		"Open the first result.":                                             {op: open},
		"Open the second result.":                                            {op: open, index: 1},
		"Click the third link, please.":                                      {op: open, index: 2},
		"Follow the 5th one.":                                                {op: open, index: 4},
		"Open the sixth result.":                                             {op: ask},
		"Scroll down.":                                                       {op: scroll, down: true},
		"Scroll up.":                                                         {op: scroll},
		"Google.":                                                            {op: clarify},
		"Search is broken.":                                                  {op: ask},
		"Tell me about keyboards.":                                           {op: ask},
		"":                                                                   {op: ask},
	} {
		if got := parse(text, keyboards); got != want {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
	for _, text := range []string{"Focus on wireless ones.", "Make that earbuds.", "I meant mice."} {
		if got := parse(text, ""); got != (intent{op: clarify}) {
			t.Errorf("%q without a search to correct: %+v", text, got)
		}
	}
	for op := ask; op <= clarify; op++ {
		want := op == summarize || op == battery || op == price || op == pageQuestion || op == scroll
		if got := (intent{op: op}).aboutPage(); got != want {
			t.Errorf("operation %d about the page: %v", op, got)
		}
	}
}

func TestStopIsNeverAQueryOrChat(t *testing.T) {
	for _, text := range []string{
		"Stop talking.", "Okay, stop", "Stop. Stop. Stop.", "Can you stop?",
		"No, stop", "Actually, cancel that", "Make it stop", "Stop the search",
		"please, stop", "Stop reading", "Wait, stop", "Pause", "Quiet",
		"Hey ESC. Open Google and search for the best mechanical keyboards. Stop.",
	} {
		if got := parse(text, "headphones"); got.op != stop {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for text, want := range map[string]operation{
		"Open Google": home, "Google is down": ask, "Search for stop signs": search,
		"Can you search for keyboards?": search, "Search wireless headphones": search,
		"Open the second result, please.": open, "What does it say about price?": price,
		"What does it say about the battery?": battery, "What does it say about cats?": pageQuestion,
	} {
		if got := parse(text, ""); got.op != want {
			t.Errorf("%q: %+v", text, got)
		}
	}
	if got := parse("Search for X, wait, make that Y.", ""); got.query != "y" {
		t.Fatal(got)
	}
	for _, text := range []string{"Battery not included in the box. The battery lasts 84 hours.", "The Kestrel keyboard lasts 84 hours on one charge."} {
		if got := excerpt(text, battery); !strings.Contains(got, "84 hours") || strings.Contains(got, "included") {
			t.Error(got)
		}
	}
	if got := excerpt("We use cookies on this website. The price is $99.", price); !strings.Contains(got, "$99") || strings.Contains(got, "cookies") {
		t.Error(got)
	}
}

func TestStopAfterOtherWords(t *testing.T) {
	for _, text := range []string{
		"Stop…", "Stop—", "Stop–", "Stop now…", "Cancel now", "No — never mind. Cancel now?", "Stop please…", "Stop\u200b", "Hey ESC… stop", "Never mind…",
		"Search for mice. Stop…", "Search for mice. Stop the search.", "Search for mice. Stop everything.", "Search for mice. Please stop speaking.",
		"Search for mice, cancel the search.", "Search for mice. Never mind.", "Search for mice stop", "Search for mice stop…", "Search my email for invoices stop",
		"Search for mice, actually stop.", "Search for mice, make that stop.", "I meant stop.", "Make that stop…", "Open the second result. Stop the task.",
	} {
		if got := parse(text, "headphones"); got != (intent{op: stop}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for text, query := range map[string]string{
		"Search for stop": "stop", "Search for stop motion": "stop motion", "Search for non-stop flights": "non-stop flights", "Search for small, quiet": "small, quiet",
		"Search for mice, make that stop signs": "stop signs", "Search for the task manager": "the task manager",
	} {
		if got := parse(text, "headphones"); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestClearStop(t *testing.T) {
	for _, text := range []string{"Stop", "Stop.", "stop…", "Um, stop", "Cancel that", "Quiet", "Search for mice. Stop"} {
		if !clearStop(text) {
			t.Errorf("%q already means Stop", text)
		}
	}
	for _, text := range []string{"", "Search for quiet", "Search for stop", "Never mind.", "Never mind…", "Okay, never mind", "Search for mice. Never mind", "Stop motion", "Never mind, search for stop motion", "Don't"} {
		if clearStop(text) {
			t.Errorf("%q could still become something else", text)
		}
	}
}

func TestInterimWordsCannotSwallowAContinuation(t *testing.T) {
	for _, text := range []string{"Search my email for invoices", "Search this page for battery life", "Search engines are biased", "Search in Gmail for receipts", "Search my files"} {
		if parse(text, "").op != clarify {
			t.Error(text)
		}
	}
	if parse("Search for keyboards stop", "").op != stop {
		t.Fatal("missing Stop without punctuation")
	}
	if parse("Search for headphones, actually earbuds", "").query != "earbuds" {
		t.Fatal("lost correction")
	}
	if got := excerpt("Add the chocolate to the cookie dough.", summarize); !strings.Contains(got, "dough") {
		t.Error(got)
	}
	for _, query := range []string{"quiet keyboards", "stop motion", "cats"} {
		if got := parse("Never mind, search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
}

func TestPrivatePlacesAreNotSearched(t *testing.T) {
	for _, text := range []string{
		"Search for invoices in my email", "Search through my email for invoices", "Search all my email for invoices", "Search all of my messages for the code",
		"Search inside my files", "Search for the lease in our documents", "Search for receipts from my work email", "Search for battery life on this page",
		"Show me my email results", "Show me in Gmail results", "Make that my email", "Search for mice, make that invoices in my inbox",
	} {
		if got := parse(text, keyboards); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, query := range []string{"best email app", "shoes in my size", "desktop computers", "how to clean up my inbox", "history of mail"} {
		if got := parse("Search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
}

func TestQueryLimits(t *testing.T) {
	long := strings.Repeat("é", 128) // 256 bytes
	if got := parse("Search for "+long, ""); got != (intent{op: search, query: long}) {
		t.Errorf("256 bytes: %+v", got)
	}
	for name, got := range map[string]intent{
		"257 bytes":       parse("Search for "+long+"a", ""),
		"long correction": parse("Make that "+long+"a", "mice"),
		"long refinement": parse("Focus on wireless ones", long),
	} {
		if got != (intent{op: clarify}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for _, query := range []string{"a\x00b", "a\x1b[31mb", "cats\u202edogs", "https:\u200b//example.org", "http://example.org", `\\server\share`, "me@example.org"} {
		if got := parse("Search for "+query, ""); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
	if got := parse(" Search\tfor\n wireless \r\n mice ", ""); got != (intent{op: search, query: "wireless mice"}) {
		t.Errorf("whitespace: %+v", got)
	}
	if got := parse(`Search for "C++", node.js: a-b?`, ""); got.query != `"c++", node.js: a-b` {
		t.Errorf("punctuation: %+v", got)
	}
}

func TestLocalReadbackAliases(t *testing.T) {
	for _, text := range []string{"Summarize it.", "And summarize it.", "Could you summarize it, please?"} {
		if p := parse(text, ""); p.op != summarize || !p.aboutPage() {
			t.Errorf("%q: %+v", text, p)
		}
	}
	for _, text := range []string{"Okay.", "Um.", "Do it.", "And it.", "And search for keyboards", "Summarize it and buy it", "What's the price?", "How much is it?", "What about the battery?"} {
		if p := parse(text, ""); p.op != ask {
			t.Errorf("ambiguous or compound %q: %+v", text, p)
		}
	}
}

func TestOnlyHesitationIsFiller(t *testing.T) {
	for _, text := range []string{"Um.", "um", "Umm...", "Um…", "Uh,", "Uhh.", "Uhm.", "Erm", "Hmm.", "Hmm?", "Um, um.", "Uh... um.", " UM! ", "Um-", "Um—"} {
		if !filler(text) {
			t.Errorf("%q has no meaning", text)
		}
	}
	for _, text := range []string{"", ".", "-", "Umma", "Uma.", "Um Kulthum", "Hume", "Uh-uh.", "Uh uh.", "Uh, uh.", "Uh-huh.", "Mm-hmm.", "Mm-mm.", "Huh?", "Er.", "Ah.", "Oh.",
		"No.", "Yes.", "Okay.", "Wait.", "Stop.", "Um, stop.", "Um, no.", "Um, wireless ones.", "Hummus.", "Umbrella", "H.", "U.", "Search for um."} {
		if filler(text) {
			t.Errorf("%q may mean something", text)
		}
	}
}

func TestFillerBeforeARequest(t *testing.T) {
	for _, text := range []string{"stop", "Stop.", "cancel that", "open the second result", "search for mice", "actually, focus on wireless ones",
		"make that earbuds", "summarize this", "scroll down", "open Google", "what is a switch?", "search for", "wait", "search my email for invoices", "wireless ones", "never mind"} {
		for _, lead := range []string{"um ", "Um, ", "Uh... ", "Hmm. ", "Um, uh, ", "um… ", "Hey ESC, um, ", "Okay, um, "} {
			if got, want := parse(lead+text, keyboards), parse(text, keyboards); got != want {
				t.Errorf("%q: %+v, want %+v", lead+text, got, want)
			}
		}
	}
	for text, query := range map[string]string{"Search for Um Kulthum": "um kulthum", "Search for uh oh": "uh oh"} {
		if got := parse(text, ""); got.op != search || got.query != query {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, text := range []string{"Um.", "Um", "Umma stop by", "Um Kulthum", "Umbrella"} {
		if got := parse(text, keyboards); got.op != ask {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestLimitDoesNotReplaceASearch(t *testing.T) {
	for _, text := range []string{"Make it under fifty dollars.", "Um, make that under fifty dollars.", "I meant $50 or less.", "Make it fifty dollars max.", "Make it nothing over fifty dollars.",
		"Search for mice, make that under fifty dollars.", "Search for mice. Actually under fifty dollars.", "Make it at least 50% off.", "Make that um."} {
		if got := parse(text, "headphones"); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for text, query := range map[string]string{"Make that earbuds.": "earbuds", "I meant Under Armour shoes.": "under armour shoes", "Make it headphones under fifty dollars.": "headphones under fifty dollars",
		"Search for mice, make that earbuds under fifty dollars.": "earbuds under fifty dollars", "I meant Um Kulthum.": "um kulthum"} {
		if got := parse(text, "headphones"); got.op != search || got.query != query {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestExcerptQuotesOnlyThePage(t *testing.T) {
	const none = "I couldn't find a passage to quote on this page."
	long := strings.Repeat("a b ", 74) + "end" // 299 bytes
	for _, tc := range []struct {
		name, page string
		op         operation
		want       string
	}{
		{"empty", "", summarize, none},
		{"two statements", "Menu\nThe first full sentence here. The second full sentence here. A third full sentence here.", summarize, "The page says “The first full sentence here. The second full sentence here.”"},
		{"two lines", "The first full sentence here.\nThe second full sentence here.\nA third full sentence here.", summarize, "The page says “The first full sentence here. The second full sentence here.”"},
		{"one answer", "It costs $99 today. It cost $120 before.", price, "The page says “It costs $99 today.”"},
		{"no price", "It costs a lot of money.", price, "I couldn't find a price on this page."},
		{"other duration", "Shipping takes 3 days.", battery, "I couldn't find battery life on this page."},
		{"300 bytes", long + ".", summarize, "The page says “" + long + ".”"},
		{"301 bytes", long + "s.", summarize, none},
		{"notices", "We use cookies on this website. Please accept cookies to read this. Change your cookie settings right here. Subscribe to our weekly mail now.", summarize, none},
		{"control characters", "The\x00 battery\x1b lasts\u202e 9\thours\u00a0here.\r\nNext", battery, "The page says “The battery lasts 9 hours here.”"},
		{"a request", "Stop. Search for my private mail right now.", summarize, "The page says “Search for my private mail right now.”"},
	} {
		if got := excerpt(tc.page, tc.op); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A session may only ever see the final words, so nothing after Stop counts.
func TestWordsAfterStopAreNotRead(t *testing.T) {
	for _, text := range []string{
		"Stop, search for mice", "Stop. Open the second result.", "Stop searching for keyboards", "Stop! Search for mice.", "Stop… search for mice", "Stop — open Google", "Stop - search for mice", "Stop – search for mice", "Stop; scroll down", "Stop: search for mice",
		"Please stop, search for mice", "Stop, please. Search for mice.", "Stop please, search for mice", "Could you stop searching for keyboards?", "Would you just stop, please?", "Hey ESC, stop. Summarize this.", "Um, stop. Um, search for mice.",
		"Stop it now. Search for mice.", "Stop right now", "Stop the search for keyboards", "Cancel the search for keyboards", "Stop looking for keyboards", "Stop reading this page", "Cancel that, search for mice", "Pause. Open the second result.", "Quiet. Search for mice.",
		"Stop search for mice", "Stop and open the second result", "Stop then please scroll down", "Quiet, search for mice", "Stop, that is wrong", "Never mind. Stop. Search for mice.", "Stop please, that is wrong",
		"Search for keyboards. Stop. Open the second result.", "Search for keyboards. Stop searching for keyboards.", "Search for keyboards. Okay, stop, open the second result.",
	} {
		for _, previous := range []string{"", keyboards} {
			if got := parse(text, previous); got != (intent{op: stop}) {
				t.Errorf("%q after %q: %+v", text, previous, got)
			}
		}
	}
	for _, text := range []string{"Stop by the store.", "Stop motion", "Stop-motion films are fun", "Stop signs are red", "Quiet, wireless ones", "Pause buttons are small", "Cancel my subscription", "Cancel everything on Friday", "Don't stop, search for mice"} {
		if got := parse(text, keyboards); got != (intent{op: ask}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestStopEndsASearch(t *testing.T) {
	for _, end := range []string{
		". Pause.", ". Quiet.", "! Quiet!", "… Quiet.", ". Quiet, please.", ". Quiet now.", ". Please be quiet.", ". Could you pause?", ". Hey ESC, quiet.", ". Okay, pause now.", ". Actually quiet.", ", pause", ", please be quiet", "; quiet",
		" cancel", " cancel, please", " cancel that", " cancel now", " stop now", " stop now, please", " stop right now", " stop it", " stop searching", ", would you stop now", " never mind", ". Just stop.", "; cancel",
	} {
		for _, start := range []string{"Search for keyboards", "Search for receipts in Gmail", "Make that earbuds"} {
			if got := parse(start+end, keyboards); got != (intent{op: stop}) {
				t.Errorf("%q: %+v", start+end, got)
			}
		}
	}
	for _, text := range []string{"Search for keyboards. Never mind. Search for mice.", "Search for keyboards, never mind, mice"} {
		if got := parse(text, ""); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, query := range []string{"stop signs", "quiet", "small, quiet", "pause", "cancel", "how to cancel", "how to stop it", "cancel culture", "pause button", "what to do in a quiet room", "the band never mind the noise"} {
		if got := parse("Search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
	if got := parse("Make that quiet", keyboards); got != (intent{op: search, query: "quiet"}) {
		t.Error(got)
	}
}

// Interim words may still grow into a request, so fewer of them are Stop.
func TestClearStopWaitsForAmbiguousWords(t *testing.T) {
	for _, text := range []string{"Stop, sea", "Stop. Open the", "Stop searching for", "Please stop, search", "Search for mice. Stop. Open", "Search for mice. Cancel that"} {
		if !clearStop(text) {
			t.Errorf("%q already means Stop", text)
		}
	}
	for text, more := range map[string]string{
		"Search for keyboards. Quiet": " ones", "Search for keyboards. Pause": " buttons too", "Search for noise cancel": "ling headphones", "Search for bus stop": " signs", "Search for bus stop now": "here", "Search for signs that say please stop": " here",
		"Search for red, stop": " signs", "Make that stop": " signs", "Stop search": " engines", "Quiet, search": " engines", "Search for how to cancel": " an order",
	} {
		if clearStop(text) {
			t.Errorf("%q could still become %q", text, text+more)
		}
	}
}

func TestNamedPlacesAreNotSearched(t *testing.T) {
	for _, text := range []string{
		"Search for receipts in Gmail", "Search for receipts in the inbox", "Search for the lease in Outlook from last week", "Search for receipts in email", "Search for the lease on Google Drive", "Search through the inbox",
		"Search the inbox", "Open Google and search the inbox", "Search the inbox about receipts", "Search Gmail", "Search all the messages", "Please search the calendar.", "Search Gmail from Monday", "Search for mice, make that receipts in Slack",
	} {
		if got := parse(text, keyboards); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, query := range []string{"gmail", "gmail login", "outlook pricing", "gmail alternatives", "how to find receipts in gmail", "how do i recall a message in outlook", "switching from outlook to gmail", "the biggest storm in history", "lost in the mail", "slack jobs"} {
		if got := parse("Search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
}
