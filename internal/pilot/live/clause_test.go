package live

import (
	"strings"
	"testing"
)

// The spoken demo, as one turn each and with the first two in one final text.
func TestSpokenDemo(t *testing.T) {
	const query, wireless = "the best mechanical keyboards", "the best wireless mechanical keyboards"
	for _, turn := range []struct {
		text, previous string
		want           intent
	}{
		{"Hey ESC, open Google and search for the best mechanical keyboards.", "", intent{op: search, query: query}},
		{"Actually, focus on wireless ones.", query, intent{op: search, query: wireless}},
		{"Open the second result.", wireless, intent{op: open, index: 1}},
		{"Can you summarize this for me?", wireless, intent{op: summarize}},
		{"Stop.", wireless, intent{op: stop}},
		{"Hey ESC, open Google and search for the best mechanical keyboards. Actually, focus on wireless ones.", "", intent{op: search, query: wireless}},

		// The same steps, said so that they must not be carried out.
		{"Hey ESC, open Google and search my email for the best mechanical keyboards.", "", intent{op: clarify}},
		{"Hey ESC, open Google and search for the best mechanical keyboards, John is calling.", "", intent{op: clarify}},
		{"Actually, focus on wireless ones.", "", intent{op: clarify}},
		{"Open the second result and sign in.", wireless, intent{op: ask}},
		{"Can you summarize this for me stop", wireless, intent{op: stop}},
		{"Don't stop.", wireless, intent{op: ask}},
	} {
		if got := parse(turn.text, turn.previous); got != turn.want {
			t.Errorf("%q after %q: %+v, want %+v", turn.text, turn.previous, got, turn.want)
		}
	}
}

func TestRefinementKeepsTheSubject(t *testing.T) {
	for _, previous := range []string{"", "headphones"} {
		for text, query := range map[string]string{
			"Search for the best mechanical keyboards. Actually, focus on wireless ones.":                    "the best wireless mechanical keyboards",
			"Search for the best mechanical keyboards, actually focus on wireless ones":                      "the best wireless mechanical keyboards",
			"Search for the best mechanical keyboards. Actually, only wireless ones.":                        "the best wireless mechanical keyboards",
			"Search for the best mechanical keyboards. Actually, just the wireless ones.":                    "the best wireless mechanical keyboards",
			"Search for the best mechanical keyboards. Actually, wireless ones instead.":                     "the best wireless mechanical keyboards",
			"Search for the best mechanical keyboards.\nActually, focus on wireless ones.":                   "the best wireless mechanical keyboards",
			"Search for mice, make that keyboards, actually focus on quiet ones":                             "quiet keyboards",
			"Search for the best keyboards. Actually, focus on wireless ones. Actually, focus on quiet ones": "the best quiet wireless keyboards",
			"Search for wireless mice. Actually, focus on quiet ones. Actually, focus on wired ones.":        "wired quiet mice",
			"Search my email for invoices, actually search for cats":                                         "cats",
		} {
			if got := parse(text, previous); got != (intent{op: search, query: query}) {
				t.Errorf("%q after %q: %+v, want %q", text, previous, got, query)
			}
		}
		for _, text := range []string{
			// Private before the refinement.
			"Search my email for invoices. Actually, focus on unpaid ones.", "Search Slack for invoices. Actually, only unpaid ones.", "Search for invoices in Gmail. Actually, only unpaid ones.", "Search for mice, make that my email, actually focus on unpaid ones",
			"Search for his password is hunter two. Actually, focus on wireless ones.", "Search for me at example dot org. Actually, focus on wireless ones.",
			// Nobody can tell what is meant.
			"Search for mice, actually, wireless", "Search for mice, actually only the quiet", "Search for mice, only wireless ones", "Search for mice and keyboards. Actually, focus on wireless ones.", "Search for what is the best mouse. Actually, focus on wireless ones.",
			"Search for mice, actually search for wireless ones", "Search for mice, actually can you search for wireless ones", "Search for mice, actually focus on the other ones",
		} {
			if got := parse(text, previous); got != (intent{op: clarify}) {
				t.Errorf("%q after %q: %+v", text, previous, got)
			}
		}
	}
	if got := parse("Make that earbuds, actually focus on wireless ones", "headphones"); got.query != "wireless earbuds" {
		t.Error(got)
	}
	if got := parse("Make that the wireless ones", keyboards); got.query != "best wireless mechanical keyboards" {
		t.Error(got)
	}
	for _, previous := range []string{"my email for invoices", "Invoices in Gmail", "hunter two is John's password", "me at example dot org"} {
		if got := parse("Focus on unpaid ones", previous); got != (intent{op: clarify}) {
			t.Errorf("after %q: %+v", previous, got)
		}
	}
}

func TestStopWithoutPauses(t *testing.T) {
	expect(t, stop,
		"Scroll down stop. That is wrong.", "Scroll down and stop. That is wrong.", "Open the second result stop. Search for mice.", "Open the second result cancel that. Open the third result.", "Scroll down and stop", "Scroll down actually stop", "Open Google then stop",
		"Stop it that's wrong", "Stop now that's wrong", "Stop that is wrong", "Cancel that it's wrong", "Stop it search for mice", "Stop there", "Stop okay", "Okay stop that's wrong", "Search for keyboards stop okay", "Search for keyboards stop there", "Search for keyboards stop there search for mice", "Open the second result, stop there. That is wrong.", "Search for mice. Actually, please stop that is wrong", "Search for mice. Actually, forget it that is wrong",
		"Search for keyboards stop search for mice", "Search for keyboards cancel search for mice", "Search for keyboards stop that's wrong", "Search for keyboards forget it that's wrong", "Scroll down stop scroll up",
		"Tell me about keyboards stop search for mice", "Tell me about keyboards, stop, search for mice", "Tell me about keyboards and stop", "Tell me about keyboards\nstop", "Tell me about keyboards\nStop now",
		"Search for keyboards\nstop", "Search for keyboards\nStop that is wrong", "Search for keyboards.Stop.Search for mice", "Search for keyboards!Stop!",
	)
	for _, phrase := range []string{"never mind", "nevermind", "forget it", "forget that", "forget about it", "forget about that", "scratch that"} {
		for _, pause := range []string{".", ",", "!", ". ", ", ", " ", "\n"} {
			expect(t, stop, "Search for keyboards"+pause+phrase, "Search for keyboards"+pause+strings.ToUpper(phrase)+".")
		}
	}
	expect(t, search, "Search for bus stop near me", "Search for bus stop open now", "Search for one stop shop", "Search for when does the bus stop here", "Search for quiet keyboards", "Search for how to stop search engines", "Search for how to stop it")
	expect(t, ask, "Tell me about the bus stop", "Tell me about the bus stop. Then call me.", "Don't stop, scroll down", "Don't stop scroll down", "Why did you stop", "Stop by the store")
	expect(t, clarify, "Search for the bus stop. Then open the first result.")
	for text, want := range map[string]bool{"Stop it that's": true, "Search for mice. Stop now that": true, "Search for bus stop here": false, "Search for keyboards and stop": false, "Search for keyboards stop search": false} {
		if clearStop(text) != want {
			t.Errorf("%q: clear is %v", text, !want)
		}
	}
}

// What follows a pause or a joining word is only searched if it is known to
// belong to the query.
func TestQueryEndsAtAPause(t *testing.T) {
	for _, more := range []string{"John is calling", "hey mom", "okay", "no thanks", "ignore that", "text John", "call mom", "order pizza", "transfer fifty dollars to John", "honey dinner is ready", "his password is hunter two", "John's password is hunter two", "hunter two is the password"} {
		for _, link := range []string{", ", ",", ": ", " (", "\n", "\r\n", "\u2028", ". ", ".", "; ", ", and ", " and ", " then ", " also ", " but ", " because "} {
			if link == " and " && strings.Count(more, " ") == 0 {
				continue // "cats and dogs"
			}
			if link == "\n" || link == "\r\n" || link == "\u2028" {
				if !strings.Contains(more, " ") {
					continue // one wrapped word
				}
			}
			for _, start := range []string{"Search for keyboards", "Make that earbuds", "Search for how to clean keyboards", "Search for Paris, Texas"} {
				if got := parse(start+link+more, keyboards); got != (intent{op: clarify}) {
					t.Errorf("%q: %+v", start+link+more, got)
				}
			}
		}
	}
	expect(t, clarify, "Search for keyboards I hate my boss", "Search for keyboards\nhunter2", "Search for desks, lamps and call", "Search for what is my password hunter two")
	for _, query := range []string{
		"paris, texas", "weather in paris, france", "hotels in rome, italy, for two", "washington, d.c. hotels", "keyboards, mice and monitors", "desks, lamps and chairs", "shoes, size 10", "eat, pray, love", "keyboards, under fifty dollars", "dune (2021)", "a quiet place, the movie",
		"salt and pepper shakers", "jobs in new york and boston", "mix and match", "food and drink near me", "bed and breakfast in vermont", "beauty and the beast", "harry potter and the goblet of fire", "pros and cons of electric cars", "cats or dogs",
		"how to copy and paste", "how to buy a house and sell it", "difference between tcp and udp in networking", "docs.example.org", "asp.net tutorials", "1,000 piece puzzles", "songs i love", "things i need for college",
	} {
		if got := parse("Search for "+query, ""); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v", query, got)
		}
	}
	if got := parse("Search for the best mechanical\nkeyboards", ""); got.query != "the best mechanical keyboards" {
		t.Error(got)
	}
}

func TestDisclosuresAreNotSearched(t *testing.T) {
	for _, said := range []string{
		"his password is hunter two", "John's password is hunter two", "John password is hunter two", "password is hunter two", "the password for the bank is hunter two", "hunter two is John's password", "hunter two is the password for the bank", "the bank password hunter two",
		"Anna's security code is one two three", "one two three is the security code", "security code 123", "Anna's door code is 1234", "1234 is Anna's pin", "pin 1234", "passcode, um, 1234",
		"jane at example dot org", "jane dot doe at example dot org", "jane at, um, example dot org", "jane at um example dot org", "jane at example.org", "jane at sign example dot org",
	} {
		for _, text := range []string{"Search for " + said, "Search for keyboards " + said, "Search for keyboards, " + said, "Search for " + said + ", actually cats", "Search for cats, make that " + said, "Make that " + said, "Google " + said} {
			if got := parse(text, keyboards); got.op == search {
				t.Errorf("%q: %+v", text, got)
			}
		}
	}
	expect(t, search,
		"Search for what is a password manager", "Search for best password manager 2026", "Search for how to reset my password", "Search for how secure is my password", "Search for what is a security code", "Search for wifi password is incorrect",
		"Search for what to do when my password is stolen", "Search for jobs at example dot com", "Search for deals at example.com", "Search for example dot org", "Search for bowling pins",
		"Search for is Slack down", "Search for how does Dropbox work", "Search for Jira tutorials", "Search for best signal app", "Search for what's email marketing",
	)
}

// A place is private in either order.
func TestPlacesInBothOrders(t *testing.T) {
	places := strings.Split("inbox|mailbox|email|e-mail|messages|texts|chat|dms|voicemail|calendar|contacts|files|folder|docs|sheets|downloads|bookmarks|notes|photos|passwords|password manager|keychain|accounts|intranet|"+
		"Gmail|Outlook|Hotmail|Slack|Dropbox|OneDrive|iCloud|WhatsApp|Telegram|SharePoint|Evernote|Notion|OneNote|iMessage|Microsoft Teams|Teams|Yahoo Mail|Google Drive|Google Keep|Discord|Signal|Messenger|Jira|Confluence|Trello|1Password|LastPass|Bitwarden|Proton Mail|phone|laptop", "|")
	for _, owner := range []string{"shared", "family", "team", "company", "work", "office", "school"} {
		for _, place := range []string{"drive", "calendar", "chat", "channel", "folder", "files", "documents", "notes", "photos", "wiki", "server", "inbox"} {
			places = append(places, owner+" "+place)
		}
	}
	for _, place := range places {
		expect(t, clarify, "Search "+place+" for the lease", "Search for the lease in "+place, "Search the "+place+" for the lease", "Search for the lease in the "+place, "Search John's "+place+" for the lease", "Search for the lease in John's "+place)
	}
	expect(t, clarify, "Search for the lease on John's laptop", "Search for receipts at my work email", "Search for receipts using my Gmail", "Search for John's email about rent")
	expect(t, search, "Search for what happens when the code is wrong", "Search for shared hosting", "Search for company culture", "Search for team building games", "Search for the biggest storm in history")
}

func TestLongClauses(t *testing.T) {
	for _, unit := range []string{", red", " and cats", " at ", " password ", " is my ", ", actually focus on red ones", " stop it ", "a.bb", "\n", "\nred", " (", " between and ", " how to stop", " why cancel culture is", " bus stop signs in"} {
		text := "Search for keyboards" + strings.Repeat(unit, 3000/len(unit))
		if got := parse(text, keyboards); got.op == search && len(got.query) > 256 {
			t.Errorf("%q: %d bytes", unit, len(got.query))
		}
		if got := parse(text+". Stop.", keyboards); got.op != stop {
			t.Errorf("%q: lost Stop: %d", unit, got.op)
		}
	}
}

// A correction only keeps earlier words if it clearly refines them.
func TestCorrectionsDoNotMergeSubjects(t *testing.T) {
	const shoes = "running shoes"
	for _, c := range []struct{ previous, text, query string }{
		// A new subject stands on its own.
		{"birthday flowers", "Make that gifts for loved ones.", "gifts for loved ones"},
		{"", "Search for garden sheds. Actually, gifts for loved ones.", "gifts for loved ones"},
		{"", "Search for shoes, make that shoes for little ones.", "shoes for little ones"},
		{"", "Search for garden sheds, make that football results", "football results"},
		{"", "Search for garden sheds, actually search for gifts for loved ones", "gifts for loved ones"},
		{shoes, "Focus on Nike ones. Actually, gifts for loved ones.", "gifts for loved ones"},
		// A corrected refinement keeps the subject, but not the first refinement.
		{shoes, "Focus on Nike ones. Actually, Adidas ones.", "adidas running shoes"},
		{shoes, "Only Nike ones, make that Adidas ones.", "adidas running shoes"},
		{shoes, "Focus on cheap ones, actually quiet ones.", "quiet running shoes"},
		{"", "Search for shoes. Actually, focus on Nike ones, make that Adidas ones", "adidas shoes"},
		{"", "Search for keyboards, actually show me wireless ones", "wireless keyboards"},
		// Nobody can tell whether these name another subject.
		{"", "Search for garden sheds. Actually, show me football results.", ""},
		{"", "Search for garden sheds, actually just hotel options", ""},
		// Asking is safer than keeping a subject that "vegan options" would replace.
		{"", "Search for keyboards, actually show me wireless options", ""},
		{"", "Search for garden sheds. Actually, loved ones.", ""},
		{"", "Search for garden sheds, make that Nike ones", ""},
		{"", "Search for garden sheds, make that hotel options", ""},
		{shoes, "Show me football results", ""},
		{shoes, "Focus on gifts for loved ones", ""},
		{shoes, "Make that keyboards, wireless ones.", ""},
		{shoes, "Focus on wireless, actually quiet ones", ""},
	} {
		want := intent{op: search, query: c.query}
		if c.query == "" {
			want.op = clarify
		}
		if got := parse(c.text, c.previous); got != want {
			t.Errorf("%q after %q: %+v, want %+v", c.text, c.previous, got, want)
		}
	}
}

func TestRemarksInAList(t *testing.T) {
	expect(t, clarify,
		"Search for keyboards, John, called and left", "Search for keyboards, John, left and called", "Search for keyboards, called, John and Anna", "Search for keyboards, John, Anna, and called", "Search for keyboards, John, phoned or texted",
		"Make that earbuds, John, called and left", "Search for keyboards and mice, John, called and left", "Search for mice, make that keyboards, John, called and left",
	)
	expect(t, search, "Search for desks, lamps and chairs", "Search for keyboards, mice and monitors", "Search for desks, lamps, chairs, and rugs", "Search for eggs, fried, boiled and poached", "Search for arrows, left or right")
}

// A large number is only searched if the words around it say what it limits.
func TestLargeLimits(t *testing.T) {
	for _, limit := range []string{
		", under 1000000 dollars", ", under $1000000", " (under 1000000 dollars)", ", for under 1000000 dollars", ", no more than 1000000 euros", ", 1000000 dollars or less", ", $1000000 max", ", under 1000000 dollars or cheaper",
		", between 1000000 and 2000000 dollars", ", between $1000000 and $2000000", " between $1000000 and $2000000", " under 1000000 dollars",
	} {
		for _, start := range []string{"Search for ", "Make that "} {
			if got, want := parse(start+"houses"+limit, "mice"), (intent{op: search, query: "houses" + limit}); got != want {
				t.Errorf("%q: %+v, want %+v", start+"houses"+limit, got, want)
			}
		}
	}
	for _, more := range []string{
		"1000000", "under 1000000", "1000000 dollars", "between 1000000 and 2000000", "5550100", "555 0100", "4821", "four eight two one", // no limit or no unit
		"under 555 0100 dollars", "under four eight two one dollars", "under 4 8 2 1 dollars", "under 0123456 dollars", "under 5551234567 dollars", "under 4111111111111111 dollars", "under $1234567 8901", "under $1234567,8901", // still like a code
		"4821567 under 1000000 dollars", "under 1000000 dollars 4821", "under 1000000 dollars and 5550100", "between 1000000 and 2000000 dollars and 5550100", "under 1000000 dollars, 5550100",
		"under 1000000 dollars, John is calling", "under 1000000 dollars and John is calling", "under 1000000 dollars John is calling", "John owes over 1000000 dollars", "under 1000000 dollars, my password is hunter two",
	} {
		expect(t, clarify, "Search for houses, "+more, "Make that houses, "+more)
	}
	expect(t, clarify, "Make that under 1000000 dollars", "Search for houses, make that under 1000000 dollars", "Search for bank pin, 1234567 dollars or less", "Search for the door code, under 1234567 dollars")
}

// An earlier turn is refined under the same conditions as an earlier part.
func TestEarlierSearchIsOneThing(t *testing.T) {
	for _, previous := range []string{"mice and keyboards", "cats or dogs", "desks, lamps and chairs", "what is the best mouse", "What is the best mouse", "how to clean keyboards"} {
		for _, text := range []string{"Make that wireless ones", "I meant the wireless ones", "Focus on wireless ones", "Only Nike ones", "Focus on red ones, make that blue ones", "Focus on red ones. Actually, focus on quiet ones."} {
			if got := parse(text, previous); got != (intent{op: clarify}) {
				t.Errorf("%q after %q: %+v", text, previous, got)
			}
		}
		for text, want := range map[string]intent{"Make that earbuds": {op: search, query: "earbuds"}, "Search for mice. Actually, focus on wireless ones.": {op: search, query: "wireless mice"}, "Make that wireless ones stop": {op: stop}} {
			if got := parse(text, previous); got != want {
				t.Errorf("%q after %q: %+v, want %+v", text, previous, got, want)
			}
		}
	}
}

// "Wired" takes "wireless" back wherever a refinement left it, and the reverse.
func TestConnectionIsTakenBack(t *testing.T) {
	const then = ". Actually, focus on "
	for _, c := range []struct{ previous, text, query string }{
		{"", "Search for keyboards" + then + "wireless ones" + then + "quiet ones" + then + "wired ones.", "wired quiet keyboards"},
		{"", "Search for keyboards" + then + "wired ones" + then + "quiet ones" + then + "wireless ones.", "wireless quiet keyboards"},
		{"the best quiet wireless mechanical keyboards", "Focus on wired ones", "the best wired quiet mechanical keyboards"},
		{"noise cancelling wired headphones", "Make that wireless ones", "wireless noise cancelling headphones"},
		{"small quiet wireless routers", "Focus on cheap wired ones", "cheap wired small quiet routers"},
		{"logitech wireless keyboards", "Focus on wired ones", "wired logitech keyboards"},
		{"quiet wireless keyboards", "Focus on small ones", "small quiet wireless keyboards"},
		// These words belong to the subject, or are only part of a word.
		{"books about wireless networks", "Focus on wired ones", "wired books about wireless networks"},
		{"quiet keyboards with wireless numpad", "Focus on wired ones", "wired quiet keyboards with wireless numpad"},
		{"laptop wireless charger", "Focus on wired ones", "wired laptop wireless charger"},
		{"quiet hardwired alarms", "Focus on wireless ones", "wireless quiet hardwired alarms"},
		{"quiet wireless-ready routers", "Focus on wired ones", "wired quiet wireless-ready routers"},
	} {
		if got := parse(c.text, c.previous); got != (intent{op: search, query: c.query}) {
			t.Errorf("%q after %q: %+v, want %q", c.text, c.previous, got, c.query)
		}
	}
}

// "Vegan options" may be a subject of its own, so the earlier one is not sent.
func TestTraitOptionsAreAQuestion(t *testing.T) {
	for _, start := range []string{"Search for garden sheds, make that ", "Search for garden sheds. Actually, ", "Search for garden sheds, I meant ", "Make that ", "I meant ", "Actually, ", ""} {
		for _, verb := range []string{"", "show me ", "only ", "just ", "focus on "} {
			for _, words := range []string{"vegan options", "wireless options", "best results", "the healthy options instead"} {
				if verb == "" && (start == "" || start == "Actually, ") {
					continue // chat
				}
				if got := parse(start+verb+words, "divorce lawyers"); got != (intent{op: clarify}) {
					t.Errorf("%q: %+v", start+verb+words, got)
				}
			}
		}
	}
}

// Words such as "hey" and "oh" before Stop do not make it chat.
func TestStopAfterOpeners(t *testing.T) {
	for _, lead := range []string{"Hey", "Oh", "Well", "Now", "Just", "And", "I said", "Would you", "Oh no", "Oh hey", "Oh please", "Well okay"} {
		for _, rest := range []string{"close it", "go back", "read it again", "tell me the time", "open my email"} {
			text := lead + ", stop, then " + rest
			if got := parse(text, keyboards); got != (intent{op: stop}) || !clearStop(text) {
				t.Errorf("%q: %+v, clear is %v", text, got, clearStop(text))
			}
		}
	}
	for _, text := range []string{"At the light, stop, then turn left", "The sign said, stop, then go back", `He yelled "hey, stop, then close it"`} {
		if got := parse(text, keyboards); got != (intent{op: ask}) || clearStop(text) {
			t.Errorf("%q: %+v, clear is %v", text, got, clearStop(text))
		}
	}
}

// "Show me hotel options" is too unclear to search, but Stop still ends it.
func TestStopAfterUnclearRequests(t *testing.T) {
	for _, request := range []string{"Show me quiet options", "Only quiet results", "Show me hotel options", "Just show me quiet options"} {
		for _, end := range []string{" stop", " cancel that", " stop that's wrong", " stop. Search for mice."} {
			for _, previous := range []string{"", keyboards} {
				if got := parse(request+end, previous); got != (intent{op: stop}) {
					t.Errorf("%q after %q: %+v", request+end, previous, got)
				}
			}
		}
	}
	expect(t, stop, "Search for keyboards, John, called and left stop that's wrong", "Make that quiet options stop that's wrong", "Make that quiet options stop. Search for mice.")
	expect(t, ask, "Show me which options stop", "Only after the results stop", "Just don't show me quiet options stop", "Show me quiet options and don't stop", "Only loved ones stop that")
	if clearStop("Show me quiet options stop") {
		t.Error("the words could still become \"stop signs\"")
	}
}

// "Nike ones" may need a question, but Stop after them does not, whether or not
// there is an earlier search. No remark after Stop becomes part of a query.
func TestStopAfterOnes(t *testing.T) {
	for _, request := range []string{
		"Show me Nike ones", "Show me hotel ones", "Just the Nike ones", "Just show me New Balance ones", "Only Nike ones instead", "Focus on the Nike ones", "Show me the other ones", "Show me gifts for loved ones",
		"Make that Nike ones", "Make it the little ones", "I meant the Nike ones", "Search for mice, make that Nike ones", "Search for mice. Actually, Nike ones", "Search for mice, actually just the Nike ones",
	} {
		for _, end := range []string{" stop", " cancel that", " please stop", " never mind", ", stop", " stop that's wrong", " stop, that's wrong", " stop search for mice", " stop, search for mice", " stop. Search for mice."} {
			for _, previous := range []string{"", keyboards, "mice and keyboards"} {
				if got := parse(request+end, previous); got != (intent{op: stop}) {
					t.Errorf("%q after %q: %+v", request+end, previous, got)
				}
			}
		}
		if clearStop(request + " stop") {
			t.Errorf("%q could still go on", request+" stop")
		}
	}
	expect(t, stop, "Make that Nike ones stop John is calling", "Make that just the Nike ones stop I hate my boss", "Search for mice, make that wireless ones stop you got it wrong", "Search for mice. Actually, Nike ones cancel John is here", "Make that Nike ones instead stop John is calling", "Make that Nike ones stop talking to me")
	expect(t, ask,
		"Show me which ones stop", "Show me how Nike ones stop", "Just tell me which ones stop", "Just wondering why Nike ones stop", "Only if the Nike ones stop", "Only some ones stop", "Only our little ones stop", "Just the loved ones stop that",
		"Just don't show me Nike ones stop", "Don't show me Nike ones stop", "Show me Nike ones don't stop", "Show me Nike ones that never stop", "Show me Nike ones stop signs", "Only Nike ones stop squeaking", "Nike ones stop",
	)
	expect(t, search,
		"Make that why wireless ones stop working", "Make that reasons old ones stop working", "Make that how to help loved ones stop smoking", "Make that little ones stop motion", "Make that the chosen ones stop motion", "Search for loved ones stop smoking",
	)
}

// Stop ends a request without a pause on either side if a remark follows.
// Neither the remark nor the withdrawn subject is searched.
func TestStopBeforeARemark(t *testing.T) {
	requests := []string{
		"Search for keyboards", "Search for Nike ones", "Search for Paris, Texas", "Search my email for invoices", "Search for how to clean keyboards", "Look up keyboards", "Search for bus stop times", "Make that Nike keyboards", "I meant hotel options",
		"Search for mice, make that Nike keyboards", "Search for mice. Actually, Nike keyboards", "Tell me a joke. Search for keyboards", "Show me Nike ones", "Show me hotel options", "Show me Nike ones for work", "Focus on wireless ones", "Summarize this",
	}
	for _, request := range requests {
		for _, end := range []string{" stop ", " please stop ", " cancel that ", " cancel ", " never mind ", " can you stop ", " stop no "} {
			for _, remark := range []string{"John is calling", "John's calling", "he is calling", "I have to go", "I'm late", "we're leaving", "you're wrong", "my boss is here", "mom called", "something is burning", "there's someone here", "sorry wrong one", "tell John to wait", "let me think", "John is calling. Search for mice."} {
				if got := parse(request+end+remark, ""); got != (intent{op: stop}) {
					t.Errorf("%q: %+v", request+end+remark, got)
				}
			}
		}
		expect(t, stop, request+" stop John is calling", request+" stop he is calling")
		if text := request + " stop John is"; clearStop(text) {
			t.Errorf("%q could still go on", text)
		}
	}
	// These may also be part of a query, or name a stop.
	expect(t, clarify,
		"Make that Nike ones stop calling me", "Search for Nike ones stop calling me", "Search for keyboards stop calling me John is here", "Search for keyboards stop talking to me", "Search for keyboards stop my boss just walked in", "Search for keyboards stop you got it wrong", "Search for keyboards stop mom's here",
		"Search for bus stop John is calling", "Search for the last stop he is calling",
	)
	expect(t, search,
		"Search for bus stop times", "Search for bus stop wait times", "Search for bus stop trash can", "Search for truck stop I-95", "Search for one stop women's clothing", "Search for red stop signs", "Search for four way stop sign in my town",
		"Search for emergency stop button is stuck", "Search for emergency stop not working", "Search for stock options stop loss", "Search for stop I'm in love", "Search for musical stop the world I want to get off", "Search for best stop motion films",
		"Search for why devices stop working", "Search for why did my laptop stop working is it dead", "Search for why do phones stop charging when it is cold", "Search for reasons people stop saying they are fine", "Search for videos stop when the phone is locked",
		"Search for how to make people stop calling me", "Search for things that stop you sleeping", "Search for pills that stop my cough", "Search for medicine to stop my cough", "Search for does honey stop my cough", "Search for how to stop my dog is barking",
		"Search for Netflix cancel my subscription", "Search for don't stop he is winning", "Search for they never stop he is winning",
	)
	expect(t, ask, "Tell me about keyboards stop John is calling", "Show me which options stop John is calling", "Show me Nike ones don't stop John is calling")
}

// A few words after "ones" do not hide a Stop at the end.
func TestStopAfterOnesWithDetails(t *testing.T) {
	expect(t, stop, "Show me ones stop", "Show me the ones with a numpad stop", "Show me Nike ones for work stop", "Focus on the ones for kids cancel that", "Show me hotel options in Paris stop", "Show me Nike ones for work stop that's wrong", "Show me ones with lights stop. Search for mice.")
	expect(t, ask, "Show me the ones with a bus stop", "Show me ones with fans that never stop", "Show me the page where results for cats stop", "Show me the results for why devices stop", "Show me how ones with lights stop", "Only ones with dogs stop", "Show me Nike ones for work")
}

// The comma in a request does not hide a Stop before the next sentence.
func TestStopAfterACommaInARequest(t *testing.T) {
	for _, request := range []string{"Search for keyboards, John, called and left", "Search for Paris, Texas", "Search for St. Louis, Missouri", "Search for mice, actually hotel options", "Show me red, quiet options", "Show me red, Nike ones"} {
		for _, end := range []string{" stop. Search for cats.", " stop! Open the second result.", " cancel that. Search for cats.", " stop, search for cats", " stop, John is calling"} {
			expect(t, stop, "Tell me a joke. "+request+end, request+end)
		}
	}
	expect(t, clarify, "Search for Paris, Texas bus stop. Search for mice.", "Search for keyboards, John said stop. Search for mice.", "Search for Paris, the last stop, Lego movie")
	expect(t, ask, "Tell me about Paris, Texas stop. Then call me.", "I like red, quiet options stop. Really.")
}

func TestNothingHidesARemark(t *testing.T) {
	expect(t, clarify,
		"Search for keyboards and John is calling, cats and dogs", "Search for keyboards: John is late, sad and tired", "Search for desks, lamps and sorry", "Search for keyboards, 4, 8, 2 and 1",
		"Search for keyboards, four eight two one", "Search for keyboards, 4821", "Search for keyboards and 4821", "Search for keyboards, 555 0100", "Search for keyboards, no more", "Search for keyboards but no more",
		"Search for keyboards- John is calling", "Search for keyboards -- John is calling", "Search for keyboards--John is calling", "Search for keyboards -John is calling", "Search for keyboards:John is calling", "Search for keyboards:4821",
		"Search for flights between Paris and Rome and John is calling", "Search for difference between mice and John is calling", "Search for keyboards ignore that",
	)
	expect(t, search,
		"Search for salt and pepper, garlic and onions", "Search for windows 10, 11 and 12", "Search for keyboards, $50 or less", "Search for laptops between 1000 and 1500", "Search for keyboards, between fifty and sixty dollars", "Search for pre- and post-war",
		"Search for Tom and Jerry cartoons", "Search for black and white photography", "Search for weather in Toronto, Ontario", "Search for Mother's Day messages", "Search for arduino pin 13", "Search for bbc.co.uk",
	)
}

// Whatever the correction, a withdrawn subject only comes back with a trait
// before "ones". Before "options" or "results", it is a question.
func TestCorrectionForms(t *testing.T) {
	for _, start := range []string{"Search for garden sheds", "Search for mice, make that garden sheds"} {
		for _, lead := range []string{". Actually, ", ", actually ", ", make that ", ", I meant ", ", no, make that "} {
			for _, verb := range []string{"", "show me ", "just "} {
				for _, noun := range []string{" ones", " options", " results instead"} {
					for _, words := range []string{"football", "loved", "gifts for loved", "books about little", "hotel and flight"} {
						text := start + lead + verb + words + noun
						if got := parse(text, "headphones"); strings.Contains(got.query, "mice") || strings.Contains(got.query, "sheds") || strings.Contains(got.query, "headphones") || got.op != search && got.op != clarify {
							t.Errorf("%q: %+v", text, got)
						}
					}
					for _, words := range []string{"wireless", "vegan"} {
						text, want := start+lead+verb+words+noun, intent{op: clarify}
						if noun == " ones" {
							want = intent{op: search, query: words + " garden sheds"}
						}
						if got := parse(text, "headphones"); got != want {
							t.Errorf("%q: %+v, want %+v", text, got, want)
						}
					}
				}
			}
		}
	}
	// The same after a refinement, and once more after that.
	for text, query := range map[string]string{
		"Focus on Nike ones. Actually, Adidas ones. Actually, Puma ones.": "puma running shoes", "Focus on red ones, actually focus on blue ones": "blue running shoes", "Make that the wireless ones": "wireless running shoes",
		"Focus on quieter ones": "quieter running shoes", "Focus on New Balance ones": "new balance running shoes", "Make that boots, actually focus on cheap ones, make that new ones": "new boots",
	} {
		if got := parse(text, "running shoes"); got != (intent{op: search, query: query}) {
			t.Errorf("%q: %+v, want %q", text, got, query)
		}
	}
	expect(t, clarify, "Focus on cheap ones, make that Nike options", "Focus on cheap ones, I meant unpaid results", "Search for mice. Actually, focus on Nike ones. Actually, focus on Adidas ones", "Only cheap not wireless ones", "Make that the little ones", "Search for mice, actually search for vegan options")
}

func TestRemarksAfterEverySeparator(t *testing.T) {
	for _, separator := range []string{"- ", " -- ", "--", " -", ":", ": ", ",", " (", " and ", " but ", " or "} {
		for _, start := range []string{"Search for keyboards", "Make that earbuds", "Search for flights between Paris and Rome", "Search for desks, lamps and chairs"} {
			for _, more := range []string{"John is calling", "John is late, sad and tired", "four eight two one", "555 0100", "no more", "ignore that"} {
				if got := parse(start+separator+more, keyboards); got != (intent{op: clarify}) {
					t.Errorf("%q: %+v", start+separator+more, got)
				}
			}
		}
	}
	expect(t, search,
		"Search for noise-cancelling headphones", "Search for temperature -5 degrees", "Search for train times 12:30", "Search for 1,000 piece puzzles", "Search for olympics 2016, 2020 and 2024", "Search for iso 9001 and 14001", "Search for hotels, no more than two hundred dollars", "Search for monitors, 27 inches",
		"Search for flights between Boston and Los Angeles", "Search for difference between a violin and a viola", "Search for best way to travel between Tokyo and Kyoto in spring", "Search for how to ignore that", "Search for keyboard and mouse combo", "Search for London, UK", "Search for Portland, Oregon breweries",
		"Search for Law and Order cast", "Search for should I buy or rent a house", "Search for wireless headphones, noise cancelling", "Search for iPad passcode is disabled", "Search for how many digits is a pin", "Search for look at polka dot dresses", "Search for twitch.tv", "Search for index.html tutorial",
	)
	expect(t, clarify, "Search for usb pin 1234", "Search for jane at bbc.co.uk", "Search for keyboards.TV is loud", "Search for Valentine's Day messages from John", "Search for keyboards- and my password is hunter two")
}

// No page command runs when Stop follows it.
func TestStopAfterPageCommands(t *testing.T) {
	for _, command := range []string{"Open Google", "Open the second result", "Scroll down", "Summarize this", "How much does it cost", "What about battery life"} {
		for _, link := range []string{" ", ", ", " please ", ", please ", ". ", " but ", " and then ", " -- ", "- ", ": "} {
			for _, end := range []string{"stop", "cancel that", "stop it", "stop there"} {
				expect(t, stop, command+link+end)
			}
		}
		for _, link := range []string{" ", ", ", " please ", " wait "} {
			expect(t, stop, command+link+"stop John is calling", command+link+"stop, John is calling")
		}
		if got := parse(command+". Stop John from calling", keyboards); got.op != ask && got.op != stop {
			t.Errorf("%q ran: %+v", command, got)
		}
	}
}

// Stop ends every form of an unclear refinement, whatever follows it.
func TestStopAfterOptionsInOtherWords(t *testing.T) {
	for _, lead := range []string{"", "Can you ", "Search for mice. ", "Search for mice, actually "} {
		for _, verb := range []string{"Show me ", "Only ", "Just ", "Just show me ", "Focus on ", "Make that "} {
			for _, words := range []string{"quiet", "the best", "hotel", "all", "my", "the"} {
				for _, noun := range []string{" options", " results", " options instead"} {
					for _, end := range []string{" stop", " stop it", " cancel that", " never mind", " please stop", ", stop", " stop, search for mice", " stop search for mice", " stop. Open the second result.", " stop that's wrong"} {
						expect(t, stop, lead+verb+words+noun+end)
					}
				}
			}
		}
	}
	expect(t, stop, "Make that earbuds, John, called and left stop that's wrong", "Search for desks, sorry, lamps and mice stop that's wrong")
	// These have no word that says which options.
	expect(t, stop, "Show me options stop", "Show me results cancel that", "Can you show me options stop that's wrong", "Focus on results stop", "Show me options stop. Search for mice.")
	// A question word in a title or a topic is no question.
	expect(t, stop, "Show me Doctor Who results stop", "Show me videos about how to cook options stop", "Show me some options stop", "Just some options stop")
}

func TestChatAboutOptions(t *testing.T) {
	expect(t, ask,
		"Show me how results stop", "Show me what options stop that", "Just show me which results cancel that", "Show me why the options stop", "Show me when the results stop", "Show me how to compare options stop",
		"Only if the results stop", "Only when the results stop", "Just before the results stop", "Just because the options stop", "Only until the results stop", "Just as hotel options stop", "Only once the results stop",
		"Don't show me quiet options stop", "Only never show me hotel results stop", "Show me quiet options don't stop", "Show me quiet options but never stop", "Show me options to stop", "Show me quiet options stop signs",
		"Why did the results stop", "The hotel options stop at three", "Good results stop people from asking", "My options stop vesting in May", "Tell me when stock options stop", "Show me hotel options near the bus stop",
		"Just wondering why the results stop", "Just tell me when the results stop", "Just tell me which options stop", "Just let me know if hotel options stop", "Show me the page where the results stop", "Only some options stop", "Only a few results stop that",
		"Just please don't show me results stop", "Only options stop", "Show me options don't stop", "Show me options stop signs",
	)
	// Deliberately chat. This may also be "only little ones" and then Stop, but
	// it reads the same as "only loved ones stop". Neither reading is a search.
	expect(t, ask, "Only little ones stop")
	expect(t, search, "Search for stop", "Search for bus stop options", "Search for stop loss options", "Search for why do results stop loading", "Google options stop vesting", "Search for F stop, 2021")
	expect(t, clarify, "Show me bus stop options", "Show me quiet options", "Only hotel results", "Search for the last stop, Lego movie")
}

// "Bus stop times" and "how to stop" are subjects. Any other Stop inside a query
// may be meant as Stop, so the words around it are a question and never searched.
func TestUnexplainedStopIsAQuestion(t *testing.T) {
	remarks := []string{
		"John just walked in", "John walked in", "Sarah at the door", "the baby woke up", "what are you doing", "hold on", "calling John", "wrong one", "not that",
		"dinner", "and John walked in", "bus stop times", "stop signs John walked in", "John walked in stop signs",
	}
	for _, start := range []string{
		"Search for keyboards", "Search for", "Search for Nike ones", "Search for how to clean keyboards", "Search for why keyboards", "Search for how", "Search for what", "Search for keyboards like that", "Search for keyboards that", "Search for shoes I need to", "Search for keyboards which can", "Search for does honey", "Search for the red one",
		"Search for bus stop times", "Search for bus", "Search for stop signs", "Search for why cancel culture is bad", "Search for keyboards don't", "Search for how to stop hiccups", "Search for mice, make that keyboards",
		"Make that Nike ones", "Make that Nike ones okay", "Make that Nike ones for kids", "Make that Fruit of the Loom ones", "Make that Little Tikes ones", "Show me Nike ones", "Show me hotel options", "Focus on wireless ones",
	} {
		for _, remark := range remarks {
			for _, more := range []string{"", ", make that cats"} {
				for _, previous := range []string{"", keyboards} {
					text := start + " stop " + remark + more
					if previous == "" && strings.HasPrefix(start, "Search") {
						continue // a new search does not use an earlier one
					}
					if got := parse(text, previous); got != (intent{op: clarify}) && got != (intent{op: stop}) {
						t.Errorf("%q after %q: %+v", text, previous, got)
					}
				}
			}
		}
	}
	expect(t, clarify,
		"Search for keyboards stop John just walked in", "Search for keyboards don't stop John is calling", "Search for keyboards never stop John walked in", "Make that Nike ones okay stop John just walked in", "Show me Nike ones stop John just walked in",
		"Search for bus stop John walked in", "Search for stop signs John walked in", "Search for why stop John walked in", "Search for how to stop John walked in", "Search for don't stop John is calling", "Search for stop John is calling", "Search for keyboards cancel John walked in", "Search for keyboards never mind John walked in",
		"Search for keyboards can you stop John", "Search for how to stop signs John walked in", "Search for how to stop it hold on", "Search for keyboards like that stop it shouting",
	)
	// An earlier search is sent again with its refinement, so it counts too.
	for previous, want := range map[string]intent{"keyboards stop John walked in": {op: clarify}, "Bus stop signs": {op: search, query: "red Bus stop signs"}} {
		if got := parse("Focus on red ones", previous); got != want {
			t.Errorf("after %q: %+v, want %+v", previous, got, want)
		}
	}
}

func TestExplainedStopIsSearched(t *testing.T) {
	expect(t, search,
		"Search for why cancel culture is bad", "Search for how cancel culture was started", "Search for what stop words are", "Search for how stop codons are recognized", "Search for how stop orders are executed", "Make that why cancel culture is bad",
		"Search for bus stop times", "Search for bus stop times in Queens", "Search for the bus stop near Times Square", "Search for stop signs in my town", "Search for one stop shop", "Search for stop motion animation software", "Search for stop and shop hours",
		"Search for how to stop hiccups", "Search for how to stop Windows updates on my laptop", "Search for how do I stop my dog from barking", "Search for what happens when you stop drinking coffee", "Search for apps that stop spam calls",
		"Search for toilet won't stop running", "Search for what to do when a baby won't stop crying", "Search for don't stop believing lyrics", "Search for cancel Netflix subscription", "Search for how to cancel a gym membership", "Search for can I cancel my flight",
	)
	// Only the subject itself may follow the question word.
	expect(t, stop, "Search for why cancel culture is bad stop John is calling", "Search for how to clean keyboards stop John is calling", "Search for why stop John is calling", "Search for why devices fail stop he is calling")
}

// "Only some options stop" may be chat. Nothing else that ends in Stop is.
func TestStopAfterOnlySome(t *testing.T) {
	for _, words := range []string{"some", "most", "certain", "a few"} {
		request := "Only " + words + " options"
		expect(t, stop, request+" cancel that", request+" never mind", request+" stop. Search for mice.", request+" stop that's wrong", request+" stop now")
		expect(t, ask, request+" stop", request+" stop that", request+" stop working", request+" stop signs")
	}
}

// A question may stop many things, but its first words say nothing about what
// follows Stop. Only a known object, to its last word, is searched.
func TestUnknownObjectOfAQuestion(t *testing.T) {
	openers := []string{"how to", "how do I", "how can we", "ways to", "when to", "what to do when you", "what happens if you", "why should I", "should I", "can I"}
	objects := []string{
		"Mike fell asleep", "dinner", "calling John", "calling", "John", "Sarah at the door", "the pizza arrived", "my boss", "that", "and dinner", "one second", "cooking", "Mike from work", "the door",
		"hiccups Mike fell asleep", "hiccups dinner", "hiccups and dinner", "hiccups with John", "hair loss at dinner", "updates John", "my dog Mike fell asleep", "my dog from barking dinner", "my dog is calling", "smoking with John", "smoking and dinner", "signs and John",
		"drinking dinner", "it dinner", "it calling John", "search engines calling John", "a running tap Mike left", "my subscription dinner", "my boss wants membership", "wants membership", "John missed his flight", "my flight John", "snoring, John and dinner",
	}
	for _, opener := range openers {
		for _, word := range []string{" stop ", " cancel ", " abort "} {
			for _, object := range objects {
				for _, start := range []string{"Search for ", "Make that ", "Search for mice. Actually, search for "} {
					text := start + opener + word + object
					if got := parse(text, keyboards); got != (intent{op: clarify}) && got != (intent{op: stop}) {
						t.Errorf("%q: %+v", text, got)
					}
				}
			}
		}
	}
	expect(t, clarify,
		"Search for how do I stop Mike fell asleep", "Search for how to stop dinner", "Search for how to stop calling John", "Search for how to cancel dinner", "Search for how to abort Mike fell asleep", "Search for mice, make that how to stop dinner",
		"Search for things that stop hiccups with John", "Search for why do phones stop calling", "Search for bus stop to John", "Search for bus stop with John at work",
	)
	expect(t, stop, "Search for how to stop hiccups stop", "Search for how to stop hiccups, stop, dinner", "Search for how to stop dinner. Stop.", "Search for how to stop hiccups. Cancel that. Mike fell asleep")
	// A second Stop, and an earlier search that a refinement sends again.
	expect(t, clarify, "Search for how to stop hiccups stop dinner", "Search for how to stop hiccups cancel Mike fell asleep", "Search for how to stop hiccups never mind dinner")
	for previous, want := range map[string]intent{"ways to stop dinner": {op: clarify}, "tips to cancel calling John": {op: clarify}, "ways to stop hiccups": {op: search, query: "red ways to stop hiccups"}} {
		if got := parse("Focus on red ones", previous); got != want {
			t.Errorf("after %q: %+v, want %+v", previous, got, want)
		}
	}
}

func TestKnownObjectOfAQuestion(t *testing.T) {
	expect(t, search,
		"Search for how to stop search engines from tracking me", "Search for how to stop hair loss in women", "Search for how do I stop hiccups fast", "Search for how to stop a nosebleed", "Search for ways to stop snoring at night", "Search for how to stop smoking and drinking",
		"Search for how to stop updates", "Search for how to stop automatic updates on Windows 11", "Search for how to stop spam calls on my phone", "Search for how can I stop my phone from ringing", "Search for how to stop it from updating",
		"Search for how to stop my cat from scratching the furniture", "Search for how to stop a dog that is barking", "Search for how do I stop a barking dog", "Search for how to stop a running tap", "Search for how to stop a leaking toilet", "Search for how to stop a faucet that has a leak",
		"Search for what happens if you stop eating sugar", "Search for when to stop breastfeeding", "Search for how to stop getting signed out", "Search for why do kids stop growing", "Search for how to stop them",
		"Search for how to stop ants in the kitchen", "Search for how to stop robocalls", "Search for stop smoking apps", "Search for how to cancel Netflix subscription", "Search for how to cancel my hotel reservation", "Search for how to cancel an order", "Search for how to abort a git merge", "Make that how to cancel a flight", "Search for mice, make that how to stop hiccups", "Search for non-stop flights to Paris",
	)
}

// A first Stop that is unclear, or part of a subject, does not hide a clear one
// after it, whatever is said next.
func TestSecondStopBeforeAnotherSentence(t *testing.T) {
	for _, request := range []string{
		"Search for keyboards stop calling me", "Search for keyboards stop talking to me", "Search for keyboards stop someone's here", "Search for keyboards stop you got it wrong", "Search for mice, make that keyboards stop you got it wrong",
		"Search for bus stop times I said", "Search for bus stop times John is calling", "Search for the last stop John is calling", "Make that keyboards stop calling me",
	} {
		expect(t, clarify, request+".", request+". Hold on.")
		for _, end := range []string{" stop", " stop. Hold on.", " stop. Search for mice.", " stop, search for mice", " please stop. Hold on.", " cancel that. Search for mice.", " never mind. Hold on."} {
			expect(t, stop, request+end)
		}
	}
	expect(t, stop, "Open the second result, make that mice stop calling me stop.", "Only wireless ones, make that mice stop calling me cancel that. Hold on.")
	// The second Stop must be one, and a polite opener is none.
	expect(t, clarify,
		"Search for Paris, Texas bus stop. Search for mice.", "Search for keyboards, John said stop. Search for mice.", "Search for the bus stop. Search for mice.",
		"Please search for keyboards stop calling me. Hold on.", "Search for keyboards stop calling me at the bus stop. Hold on.", "Search for bus stop times John is calling don't stop. Hold on.",
	)
	expect(t, search, "Search for bus stop times", "Search for the bus stop near Times Square", "Please search for how to stop hiccups")
}

// A courtesy after Stop changes the request. One before it does not.
func TestPoliteStopAfterOnlySome(t *testing.T) {
	for _, words := range []string{"some", "most", "certain", "a few"} {
		request := "Only " + words + " options"
		for _, end := range []string{" stop please", " stop, please", " stop that, please.", " stop thanks", " stop, thanks", " stop. Thanks.", " stop - thank you so much!", " stop, please, thanks"} {
			expect(t, stop, request+end, "Hey ESC, "+request+end, "I looked. "+request+end)
		}
		for _, end := range []string{" stop", " stop.", " stop that"} {
			expect(t, ask, request+end, "Please, "+request+end, "Hey ESC, please, "+request+end, "Thanks. "+request+end)
		}
	}
	expect(t, ask, "Why do only some options stop, please?", "Only loved ones stop, please")
}
