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
