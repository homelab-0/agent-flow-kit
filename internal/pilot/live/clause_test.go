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
	for _, unit := range []string{", red", " and cats", " at ", " password ", " is my ", ", actually focus on red ones", " stop it ", "a.bb", "\n", "\nred", " (", " between and "} {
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
		{"", "Search for keyboards, actually show me wireless options", "wireless keyboards"},
		// Nobody can tell whether these name another subject.
		{"", "Search for garden sheds. Actually, show me football results.", ""},
		{"", "Search for garden sheds, actually just hotel options", ""},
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

func TestNothingHidesARemark(t *testing.T) {
	expect(t, clarify,
		"Search for keyboards and John is calling, cats and dogs", "Search for keyboards: John is late, sad and tired", "Search for desks, lamps and sorry", "Search for keyboards, 4, 8, 2 and 1",
		"Search for keyboards, four eight two one", "Search for keyboards, 4821", "Search for keyboards and 4821", "Search for keyboards, 555 0100", "Search for keyboards, no more", "Search for keyboards but no more",
		"Search for keyboards- John is calling", "Search for keyboards -- John is calling", "Search for keyboards--John is calling", "Search for keyboards -John is calling", "Search for keyboards:John is calling", "Search for keyboards:4821",
		"Search for flights between Paris and Rome and John is calling", "Search for difference between mice and John is calling", "Search for keyboards ignore that", "Search for keyboards please stop John is calling",
	)
	expect(t, search,
		"Search for salt and pepper, garlic and onions", "Search for windows 10, 11 and 12", "Search for keyboards, $50 or less", "Search for laptops between 1000 and 1500", "Search for keyboards, between fifty and sixty dollars", "Search for pre- and post-war",
		"Search for Tom and Jerry cartoons", "Search for black and white photography", "Search for weather in Toronto, Ontario", "Search for Mother's Day messages", "Search for arduino pin 13", "Search for bbc.co.uk",
	)
}
