package live

import (
	"math/rand"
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
}

// The whole intent, including the result index and the direction.
func TestRequests(t *testing.T) {
	for text, want := range map[string]intent{
		"Hey ESC, open Google and search for the best mechanical keyboards.": {op: search, query: "the best mechanical keyboards"},
		"Actually, focus on wireless ones.":                                  {op: search, query: "best wireless mechanical keyboards"},
		"Show me quiet options.":                                             {op: clarify}, // like "vegan options", perhaps a new subject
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
		"Hey ESC.":                                                           {op: clarify},
		"Focus on the wireless ones.":                                        {op: search, query: "best wireless mechanical keyboards"},
		"Just show me the quiet ones.":                                       {op: search, query: "best quiet mechanical keyboards"},
		"Show me the results.":                                               {op: clarify},
		"I meant the second result.":                                         {op: clarify},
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
}

func TestStopAfterOtherWords(t *testing.T) {
	for _, text := range []string{
		"Stop…", "Stop—", "Stop–", "Stop now…", "Cancel now", "No — never mind. Cancel now?", "Stop please…", "Stop\u200b", "Hey ESC… stop", "Never mind…",
		"Search for mice. Stop…", "Search for mice. Stop the search.", "Search for mice. Stop everything.", "Search for mice. Please stop speaking.",
		"Search for mice, cancel the search.", "Search for mice. Never mind.", "Search for mice stop", "Search for mice stop…", "Search my email for invoices stop",
		"Search for mice, actually stop.", "Search for mice, make that stop.", "I meant stop.", "Make that stop…", "Open the second result. Stop the task.",
		"Open the second result stop", "Scroll down stop", "Summarize this stop", "Open Google stop", "Show me quiet ones stop", "How much does it cost stop", "What does it say about price stop",
		"I said stop", "Stop this", "Stop listening", "Cancel my search", "Forget it", "Search for U.S. stop", "Search for keyboards.Stop.", "ｓｔｏｐ",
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
	for _, text := range []string{"", "Search for quiet", "Search for stop", "Never mind.", "Never mind…", "Okay, never mind", "Search for mice. Never mind", "Stop motion", "Never mind, search for stop motion", "Don't", "Search for U.S. stop"} {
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
		"Search for invoices in my personal work email", "Search for invoices in my old work email", "Search John's email for invoices", "Search my, uh, email for invoices", "Search um my email for invoices",
		"Search for the lease in my Dropbox", "Search for the lease on my computer", "Search for photos on my phone", "Search for the code in my notes", "Search for the scan in my medical records", "Make that search John's email for invoices",
	} {
		if got := parse(text, keyboards); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, query := range []string{"best email app", "shoes in my size", "desktop computers", "how to clean up my inbox", "history of mail", "pain in my lower back", "how to find photos on my phone", "women's shoes"} {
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
	for _, query := range []string{"a\x00b", "a\x1b[31mb", "cats\u202edogs", "https:\u200b//example.org", "http://example.org", `\\server\share`, "me@example.org", "me＠example.org", "my\u3164email", "cats\u034fdogs"} {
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
	for _, text := range []string{"Stop by the store.", "Stop motion", "Stop-motion films are fun", "Stop signs are red", "Quiet, wireless ones", "Pause buttons are small", "Cancel my subscription", "Cancel everything on Friday", "Don't stop, search for mice", "Why did you stop", "Tell me about the bus stop"} {
		if got := parse(text, keyboards); got != (intent{op: ask}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestStopEndsASearch(t *testing.T) {
	for _, end := range []string{
		". Pause.", ". Quiet.", "! Quiet!", "… Quiet.", ". Quiet, please.", ". Quiet now.", ". Please be quiet.", ". Could you pause?", ". Hey ESC, quiet.", ". Okay, pause now.", ". Actually quiet.", ", pause", ", please be quiet", "; quiet",
		" cancel", " cancel, please", " cancel that", " cancel now", " stop now", " stop now, please", " stop right now", " stop it", " stop searching", ", would you stop now", " never mind", ". Just stop.", "; cancel",
		". Cancel that search.", ". Stop that search.", ". Stop this.", ". Stop listening.", ". Stop immediately.", ". I want to cancel.", " I want to cancel", ". Stop thank you.", ", forget it", ", stop, open the second result", ", cancel the search for keyboards",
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
		"Search through Gmail for receipts", "Search inside Slack for the password", "Search through the inbox for receipts", "Search for receipts in Gmail about rent", "Search for receipts in the work inbox",
		"Search Gmail messages for receipts", "Search Google Docs for the lease", "Search for invoices in, uh, Gmail", "Search for emails from John",
	} {
		if got := parse(text, keyboards); got != (intent{op: clarify}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
	for _, query := range []string{"gmail", "gmail login", "outlook pricing", "gmail alternatives", "how to find receipts in gmail", "how do i recall a message in outlook", "switching from outlook to gmail", "the biggest storm in history", "lost in the mail", "slack jobs", "gmail login help", "dropbox pricing", "inside out 2"} {
		if got := parse("Search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
}

// Words after the query are never sent along, and taking it back is no query.
func TestSearchIsOneQuery(t *testing.T) {
	for _, end := range []string{
		" and search my email for invoices", ". Then search my email for invoices.", ". Open my email.", ", open my email", " open my email", " and email it to my boss",
		". My password is hunter two.", ", uh, my password is hunter two", " my password is hunter two", "… my password is hunter two", "! My password is hunter two", ".My password is hunter two", "。My password is hunter two",
		", make that cats, make that my email", ". My password is hunter two, actually hunter three", ", actually open the second result", ", make that cats and open my email", ". Stop wasting my time", ", red, stop signs",
		", actually no", " actually no", ". Actually, no.", ". Don't search for that.", ", don’t", ", no, mice", ", wait", ", make that nothing",
	} {
		for _, start := range []string{"Search for keyboards", "Make that earbuds"} {
			if got := parse(start+end, keyboards); got != (intent{op: clarify}) {
				t.Errorf("%q: %+v", start+end, got)
			}
		}
	}
	for text, query := range map[string]string{
		"Search for mice, make that keyboards, actually earbuds": "earbuds", "Search for mice, no wait, make that cats": "cats", "Search for mice, actually search for cats": "cats", "Make that mice, I mean cats": "cats", "Search for cats. Thanks.": "cats", "Search for, uh, cats": "cats",
		"Search for U.S. stop signs": "u.s. stop signs", "Search for Dr. Seuss books": "dr. seuss books", "Search for .NET tutorials": ".net tutorials", "Search for red, white and blue": "red, white and blue", "Search for Linux and open source tools": "linux and open source tools", "Search Amazon for mice": "amazon for mice",
	} {
		if got := parse(text, keyboards); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestChatIsNotSearched(t *testing.T) {
	for _, text := range []string{"Google deleted my account", "Google was down yesterday", "Google it", "Just tell me the options", "Make that a reminder to call my doctor", "I meant what I said", "I meant it"} {
		if got := parse(text, keyboards); got.op != ask && got.op != clarify {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

// expect parses each phrase as final words after an earlier search.
func expect(t *testing.T, want operation, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if got := parse(text, keyboards); got.op != want {
			t.Errorf("%q: %+v, want operation %d", text, got, want)
		}
	}
}

func TestStopInOtherWords(t *testing.T) {
	expect(t, stop,
		"I want you to stop", "I’d like to cancel", "Stop ESC", "Stop, thank you.", "Cancel the search request", "Please cancel the task immediately", "Abort", "Scratch that", "Oh, stop", "And stop.", "Stop it stop it",
		"Search for keyboards, actually forget it", "Search for keyboards. You know what? Stop.", "Search for keyboards. Uh… stop. Open the second result.", "Search for keyboards! Stop! Open my email!", "Search for keyboards,stop",
		"Search for keyboards, stop, make that cats", "Search for vitamin C. Stop. Open the second result.", "Search for U.S. stop. Open the second result.", "Search through Gmail for receipts stop", "Search the inbox stop",
		"Open the second result, stop, summarize this", "Open the second result cancel that", "Open the second result. Wait, stop, scroll up", "Open the second result never mind", "Scroll down please stop", "Scroll down stop scrolling",
		"Summarize this page stop reading", "Read this page stop", "How long does the battery last stop", "What does it say about cats stop", "Google cats stop", "St\u200bop",
	)
	expect(t, ask, "I want to cancel my subscription", "What does it mean to stop", "Don't stop", "Stop signs in Ohio are red")
}

func TestStopInTitlesAndChat(t *testing.T) {
	expect(t, clarify, "Search for the last stop, Lego movie", "Search for Grove Street stop, Boston", "Search for the last stop: Lego movie", "Search for how to make hiccups stop, for kids")
	expect(t, search, "Search for F stop, 2021", "Search for next stop, Texas")
	expect(t, ask, "Can you stop it from updating automatically?", "Stop there and pick up milk", "At the light, stop, then turn left", "Scroll down. Stop signs are red.")
	expect(t, stop,
		"Search for the last stop, search for mice", "Search for the last stop, that's wrong", "Search for the last stop, please stop", "Search for keyboards stop, John is calling", "Search for keyboards please stop, size 10", "Stop it from scrolling", "Stop there and open the second result",
		"Tell me about keyboards, stop, then open Google", "Open the second result stop John is calling", "Open the second result, please stop John is calling", "Open Google stop John is calling", "Scroll down but stop",
	)
	for _, text := range []string{"Make that mice but cancel that", "Make that mice stop", "Focus on wireless ones or stop"} {
		if got := parse(text, ""); got.op != stop {
			t.Errorf("%q without an earlier search: %+v", text, got)
		}
	}
}

func TestOtherPrivatePlaces(t *testing.T) {
	expect(t, clarify,
		"Search on Gmail for receipts", "Search the team calendar for the review", "Search my parents' email for invoices", "Search her messages for the address", "Look up John's email for invoices", "Google my email for invoices",
		"Search WhatsApp for the address", "Search Google Photos for the passport", "Search phone for the code", "Search all my journals for the diagnosis", "Open Google and search John's email for invoices",
		"Search for photos on John's phone", "Search for the lease on our server", "Search for the lease in the shared drive", "Search for receipts in the mailbox", "Search for the receipt in my car insurance account",
		"Search for receipts in Gmail that mention rent", "Search for receipts in Gmail and Outlook", "Search for receipts in, like, my email", "Search for receipts in… my email", "Search for receipts in \"Gmail\"",
		"Search for mice, actually, uh, my email", "Search for mice, actually please search John's email for invoices", "Search for mice, actually check John's email", "Make that receipts in my Dropbox", "Make that emails from John",
	)
}

func TestOtherWordsAfterAQuery(t *testing.T) {
	expect(t, clarify,
		"Search for keyboards; my password is hunter two", "Search for keyboards - my password is hunter two", "Search for keyboards: my password is hunter two", "Search for keyboards (my password is hunter two)",
		"Search for keyboards and the password is hunter two", "Search for keyboards because I need them by Friday", "Search for keyboards. \"My password is hunter two.\"", "Search for U.S. My password is hunter two",
		"Search for vitamin C. Hunter two is the password", "Search for keyboards uh. My password is hunter two", "Search for keyboards, can you open my email", "Search for keyboards and, um, open my email", "Search for keyboards and check John's email",
		"Search for keyboards, call John", "Search for keyboards, let's see", "Search for keyboards, my password is hunter two, make that cats", "Search for keyboards, make that cats, and my password is hunter two",
		"Search for keyboards, hold on", "Search for keyboards, please don't", "Search for keyboards no wait", "Search for keyboards, never mind, mice", "Search for keyboards, on second thought, cats", "Search for keyboards I meant cats",
		"Search for https：／／example.org", "Search for me﹫example.org", "Search for cats\u2800dogs", "Search for cats\ufe0fdogs",
	)
}

func TestOtherChat(t *testing.T) {
	expect(t, ask, "Google just deleted my account", "Google keeps crashing", "Google does not work", "Google Maps deleted my timeline", "Search never works", "Google, what's the weather")
	expect(t, clarify, "Make that a meeting with my boss", "I meant to call you", "I meant no offense", "Just give me options", "Show me all options", "Show me my options", "Show me how to compare options", "Search for mice, actually I need to go")
}

func TestPublicQueriesAreSearched(t *testing.T) {
	expect(t, search,
		"Search for Slack alternatives", "Search for node.js tutorials", "Search for email marketing tips", "Search for password manager reviews", "Search for what is Dropbox", "Look up Slack", "Search best laptop for students", "Search wedding photos",
		"Search for restaurants in my area", "Search for what to do when my phone is wet", "Search for how to cancel my subscription", "Search for how to open my garage door", "Search for songs that make me happy",
		"Search for events in women's history", "Search for all my sons", "Search for point and click adventure games", "Search for unlimited talk and text plans", "Search for buy one and get one free", "Search for rock, paper, scissors",
		"Search for keyboards, no numpad", "Search for Dr. No", "Search for J. R. R. Tolkien", "Search for A.I. news", "Search for cats vs. dogs", "Search for the No. 1 song", "Search for Paris, Texas", "Search for Love Actually cast",
		"Google movies to watch", "Google who directed the Matrix", "Google how to clean my keyboard", "Make that Google Pixel phones", "Make that how to clean a keyboard", "Search for mice, make that wait times at Disneyland",
	)
}

// Whatever people say, words that already mean Stop still do when they are
// final, and a query is short, printable and only part of a search.
func TestRandomWords(t *testing.T) {
	words := strings.Split("search for|open|stop|cancel|never mind|make that|my|email|in|gmail|actually|i meant|um|uh|only|ones|the|mice|.|,|…|—|;|!|\u200b|\x00|\xff|@|＠|é|\u3164|50|under|please|and|then|no|u.s.|john's|for|scroll down|open the second result|google|quiet|pause|forget it|i want to|。", "|")
	r := rand.New(rand.NewSource(522))
	for range 400 {
		var said strings.Builder
		for range 1 + r.Intn(11) {
			said.WriteString(words[r.Intn(len(words))])
			if r.Intn(6) > 0 {
				said.WriteByte(' ')
			}
		}
		for _, text := range []string{said.String(), "Search for " + said.String()} {
			got := parse(text, keyboards)
			if clearStop(text) && got.op != stop {
				t.Errorf("%+q was Stop, then %+v", text, got)
			}
			if got.op != search && got.query != "" || len(got.query) > 256 || strings.ContainsFunc(got.query, hidden) || strings.ContainsAny(got.query, "@\\") || strings.HasSuffix(got.query, " stop") {
				t.Errorf("%+q: %+v", text, got)
			}
		}
	}
}

func TestLongWords(t *testing.T) {
	for _, unit := range []string{"a ", "um, ", "stop, ", ", actually ", ". ", ", make that cats", "in my ", "a. ", "and open ", "never mind ", " ", "'s ", "\u3164"} {
		text := "Search for " + strings.Repeat(unit, 1000/len(unit))
		if got := parse(text+" mice", keyboards); got.op == search && len(got.query) > 256 {
			t.Errorf("%q: %d bytes", unit, len(got.query))
		}
		if got := parse(text+" mice. Stop.", keyboards); got.op != stop {
			t.Errorf("%q: lost Stop: %d", unit, got.op)
		}
	}
}
