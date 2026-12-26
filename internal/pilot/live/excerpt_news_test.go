package live

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// Ordinary news with one sentence in each paragraph, too long to quote whole, and
// two lists of claims. The second has the past tense of a story.
const (
	newsLead = "The harbour reopened on Friday after two weeks of repairs. Ferries to the islands left on time in the morning."
	newsRest = "Hundreds of people had waited at the gates since dawn.\nThe repairs cost less than the council had planned for, although the work took four days longer.\nCrews replaced forty metres of the old sea wall and most of the lamps along the northern quay.\nTwo cranes will stay on the quay until the end of May, when a larger one arrives from the mainland.\nA market with stalls from all of the islands is planned for the first weekend in June.\nMessages about a second closure spread among the residents on Thursday night."
	newsTail = "The next inspection is due in the autumn."
	newsList = "- The cable is safe to touch\n- The plug can be opened at home\n- Wet hands do no harm at all\n"
	newsPast = "- The king was a very short man\n- The Vikings had horns on their helmets\n- The wall was seen from the moon\n"
)

// newsWith is the answer with a denial that is not next to the news.
func newsWith(denial, news string) string {
	return denial + "” Elsewhere on the page: “" + news
}

func newsPage(closing string) string {
	return strings.Replace(newsLead, ". ", ".\n", 1) + "\n" + newsRest + "\n" + closing + "\n" + newsTail
}

// What somebody in the news called false need not be the whole article above it, so
// that is quoted, but not without the denial. "All of them" needs the line above.
func TestExcerptQuotesNewsAboveAReportedDenial(t *testing.T) {
	for _, closing := range []string{
		"Most of the reports were false, police said.", "These claims are false, the minister said.", "All of them were wrong, she said.", "None of it was true, he told reporters on Friday.", "“None of these claims is true,” the minister said.", "“None of these reports about our bank is true,” said its chairman, Ann Lee.",
		"Most of the reports were false, according to police.", "Police said most of the reports were false.", "The bank said that none of these claims was true.", "On Friday, the mayor told the BBC that all of it was untrue, and that most of the reports were wrong.", "Both were wrong, the bank's spokesman added.", "Most of the reports were false, police say.",
	} {
		for _, op := range []operation{summarize, pageQuestion} {
			news, last := newsLead, newsRest[strings.LastIndex(newsRest, "\n")+1:]+" "
			if op == pageQuestion {
				news, _, _ = strings.Cut(newsLead, " Ferries")
			}
			numbers, caption := "3.5 million people pass each year. ", last+"The harbour on Friday morning "
			if strings.Contains(closing, "ost of the reports were false") {
				last, numbers, caption = "", "", ""
			}
			checkExcerpts(t, []excerptCase{
				{closing, newsPage(closing), op, newsWith(last+closing, news)},
				{"with a masthead: " + closing, "Kestrel News\nBy Ann Lee\n" + newsPage(closing), op, newsWith(last+closing, news)},
				{"with initials and numbers: " + closing, newsPage("J. Lee was at the gates.\nU.S. ships may dock too.\n3.5 million people pass each year.\n" + closing), op, newsWith(numbers+closing, news)},
				{"with a caption: " + closing, newsPage("The harbour on Friday morning\n" + closing), op, newsWith(caption+closing, news)},
			})
		}
	}
	// A short article comes with the denial, as any other text that fits.
	short := "The harbour reopened on Friday.\nFerries left on time.\nHundreds of people had waited.\nIt was cold.\nMost of the reports were false, police said."
	checkExcerpts(t, []excerptCase{{"short", short + "\n" + newsTail, summarize, plain(short)}})
}

// The page itself, or experts today, may well speak of all the lines above. So may
// anybody whose words stand below bullets or a heading for claims.
func TestExcerptKeepsAListWithAReportedDenial(t *testing.T) {
	for _, list := range []string{newsList, newsPast} {
		checkReportedList(t, list)
	}
	// Nothing here happened, so it may be a list.
	page := strings.ReplaceAll(strings.ReplaceAll(strings.Repeat(newsList, 7), "- ", ""), "\n", ".\n") + "None of these claims is true, the minister said."
	checkExcerpts(t, []excerptCase{{page, page, summarize, noPassage}})
}

func checkReportedList(t *testing.T, list string) {
	t.Helper()
	plainList := strings.ReplaceAll(strings.Repeat(list, 7), "- ", "")
	sentences := strings.ReplaceAll(plainList, "\n", ".\n")
	for _, denial := range []string{"None of these claims is true, the minister said.", "All of them were wrong, she said.", "Police said most of the reports were false.", "“None of it is true,” the maker told us."} {
		for _, page := range []string{
			list + denial, strings.Repeat(list, 7) + denial, strings.ReplaceAll(strings.Repeat(list, 7), "\n", ".\n") + denial, strings.ReplaceAll(strings.Repeat(list, 7), "- ", "1. ") + denial, plainList + denial,
			strings.Repeat(list, 7) + "We asked at the office.\n" + denial, "Common myths\n" + sentences + denial, "Here are the claims:\n" + sentences + denial, list + "Accept cookies\n" + denial,
		} {
			want := noPassage
			if page == list+denial {
				want = plain(page)
			}
			checkExcerpts(t, []excerptCase{{page, page, summarize, want}})
		}
	}
	for _, denial := range []string{
		"None of these claims is true.", "All of these claims are false, experts say.", "These claims are false, according to doctors.", "None of these claims is true, we said.", "Our editor said these claims are false.", "These claims are false, whatever the seller said.", "These claims are false, as the minister said.",
		"The seller said it was safe, but these claims are false.", "The seller said these are safe and all of it is false.", "Correction: police said these claims are false.", "All of the claims above are false, the minister said.", "Everything the seller said is false, and none of it is true.", "Nobody said these claims were true.", "These claims are false, and the minister said so.", "These claims are false, doctors said.", "The seller said the label was wrong, but these claims are false.",
	} {
		checkExcerpts(t, []excerptCase{
			{"sentences: " + denial, sentences + denial, summarize, noPassage},
			{"bullets: " + denial, strings.Repeat(list, 7) + denial, summarize, noPassage},
			{"three sentences: " + denial, strings.Join(strings.SplitAfter(sentences, "\n")[:3], "") + denial, summarize, plain(strings.Join(strings.SplitAfter(sentences, "\n")[:3], "") + denial)},
		})
	}
}

// After a notice a reported denial is only quoted with the article below it.
func TestExcerptQuotesNewsBelowAReportedDenial(t *testing.T) {
	article := strings.Replace(newsLead, ". ", ".\n", 1) + "\n" + newsRest
	for _, denial := range []string{
		"The bank said the reports were false.", "The reports were false, the bank said.", "Police said on Friday that the stories were untrue.", "“The report about our bank is wrong,” its chairman said.", "According to police, the reports were false.", "The bank says the reports are false.", "The bank said the reports were false, but the doors stayed shut.",
	} {
		checkExcerpts(t, []excerptCase{
			{"cookies: " + denial, "Accept cookies\nKestrel News\nBy Ann Lee\n" + denial + "\n" + article, summarize, denial + " " + newsLead},
			{"same line: " + denial, "Accept cookies\n" + denial + " " + newsLead + " " + newsTail, summarize, denial + " " + newsLead},
			{"newsletter: " + denial, "The river rose on Monday.\nSubscribe to our newsletter\n" + denial + "\n" + article, summarize, denial + " " + newsLead},
			{"headline: " + denial, "Accept cookies\n" + denial + "\nHarbour opens again after two weeks\n" + newsLead, summarize, denial + " Harbour opens again after two weeks " + newsLead},
			{"list: " + denial, "Accept cookies\n" + denial + "\n" + newsList + newsLead, summarize, denial + " " + plain(newsList+newsLead)},
			{"list of sentences: " + denial, "Accept cookies\n" + denial + "\n" + strings.ReplaceAll(newsList, "\n", ".\n"), summarize, noPassage},
			{"introduced list: " + denial, "Accept cookies\n" + denial + "\nThe river rose on Monday.\nPeople had heard this from friends.\n" + strings.ReplaceAll(newsList, "\n", ".\n"), summarize, denial + " The river rose on Monday. People had heard this from friends."},
			{"own claim: " + denial, "Accept cookies\n" + denial + "\nWe said this cable is safe to touch.\nThe plug can be opened at home.", summarize, noPassage},
			{"then the page's own: " + denial, "Accept cookies\n" + denial + "\nWe got it wrong.\n" + article, summarize, noPassage},
		})
	}
	// Without a time, or anything that happened, it may be the claims that follow.
	for _, denial := range []string{"The minister said the claims were false.", "It was not true, she said.", "Most of the reports were false, police said.", "The bank said the reports were false."} {
		checkExcerpts(t, []excerptCase{
			{"paragraphs: " + denial, "Accept cookies\n" + denial + "\n" + newsLead + "\n" + newsTail, summarize, denial + " " + newsLead},
			{"article: " + denial, "Accept cookies\n" + denial + "\n" + article, summarize, denial + " " + newsLead},
			{"lines: " + denial, "Accept cookies\n" + denial + "\n" + strings.ReplaceAll(newsList, "\n", ".\n"), summarize, noPassage},
			{"same line: " + denial, "Accept cookies\n" + denial + " This cable is safe to touch. The plug can be opened at home.", summarize, noPassage},
		})
	}
	for _, denial := range []string{"The minister said these claims are false.", "Experts say the claims are false.", "The bank said our reports were false.", "The bank said the claims above were false.", "The bank said this was false.", "We got it wrong."} {
		checkExcerpts(t, []excerptCase{{"held back: " + denial, "Accept cookies\n" + denial + "\n" + article, summarize, noPassage}, {"across the navigation: " + denial, "Accept cookies\n" + denial + "\nMenu\n" + newsLead, summarize, noPassage}})
	}
}

// "We got it wrong." below a list is about the list. Below other lines it comes
// with them if they fit, and is a turn in the story if they do not.
func TestExcerptKeepsAnAdmissionWithItsList(t *testing.T) {
	for _, admission := range []string{"We got it wrong.", "We were wrong.", "Sorry, we got it completely wrong.", "We made a mistake.", "We regret the error."} {
		for _, list := range []string{strings.Repeat(newsList, 7), strings.Repeat(newsPast, 7), strings.ReplaceAll(strings.Repeat(newsPast, 7), "\n", ".\n"), strings.ReplaceAll(strings.Repeat(newsPast, 7), "- ", ""), "Common myths\n" + strings.ReplaceAll(strings.ReplaceAll(strings.Repeat(newsPast, 7), "\n", ".\n"), "- ", "")} {
			checkExcerpts(t, []excerptCase{{list + admission, list + admission + "\n" + newsTail, summarize, noPassage}, {"restart: " + list + admission, list + admission + "\nMenu\n" + newsTail, summarize, newsTail}})
		}
		sentences := strings.ReplaceAll(strings.ReplaceAll(newsList, "- ", ""), "\n", ".\n")
		last, theirs := newsRest[strings.LastIndex(newsRest, "\n")+1:]+" ", "“"+strings.TrimSuffix(admission, ".")+",” the mayor said."
		checkExcerpts(t, []excerptCase{
			{"short list: " + admission, newsList + admission, summarize, plain(newsList + admission)},
			{"short list, sentences: " + admission, sentences + admission, summarize, plain(sentences + admission)},
			{"list and notice: " + admission, strings.Repeat(newsList, 2) + "Accept cookies\n" + admission, summarize, noPassage},
			{"story: " + admission, newsPage(admission), summarize, newsWith(last+admission, newsLead)},
			{"somebody else's: " + admission, newsPage(theirs), summarize, newsWith(last+theirs, newsLead)},
		})
	}
}

// A list of false claims in the past tense reads like a story. However it is laid
// out, and wherever the denial is, no claim is quoted without that.
func TestExcerptNeverQuotesNewsOrAListWithoutItsDenial(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	claims := []string{"The king was a very short man", "The Vikings had horns on their helmets", "The wall was seen from the moon", "The river rose twice last year", "The tower fell in 1820", "Nobody was hurt when the bridge fell down on a cold night in the north", "The cable is safe to touch", "The plug can be opened at home"}
	quotes, pairs := 0, 0
	for n := range 120 {
		denial := []string{"These claims are false, the minister said.", "None of it was true, she said.", "The bank said the reports were false.", "Most of the reports were false, police said.", "The minister said the claims were false.", "“We got it wrong,” the maker said.", "“None of these stories about our small town is true,” she said.", "We got it wrong.", "We made a mistake.", "None of these claims is true.", "The claims were false.", "Doctors say both were wrong.", "We got it wrong, the maker said.", "The minister said we made a mistake.", "“We got it wrong,” we said."}[n%15]
		var lines []string
		for range 1 + random.Intn(24) {
			lines = append(lines, []string{"", "", "", "", "- "}[random.Intn(5)]+claims[random.Intn(len(claims))]+[]string{".", ".", ".", ""}[random.Intn(4)])
		}
		list := strings.Join(lines, "\n")
		page := list + "\n" + denial + "\nMenu"
		if random.Intn(3) == 0 {
			page = "Accept cookies\n" + denial + "\n" + list
		}
		for _, op := range []operation{summarize, pageQuestion} {
			got := excerpt(page, op)
			if got == noPassage {
				continue
			}
			first, second, pair := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(got, "The page says “"), "”"), "” Elsewhere on the page: “")
			if quotes++; pair {
				pairs++
			}
			if !strings.Contains(first, denial) || len(first)+len(second) > maxPagePassage || !strings.Contains(plain(page), first) || pair && (second == "" || !strings.Contains(plain(page), second)) || strings.Contains(got, "cookies") {
				t.Fatalf("%q from %q", got, page)
			}
		}
	}
	if quotes < 90 || pairs < 30 {
		t.Errorf("only %d quotations, %d of them in two parts", quotes, pairs)
	}
}

// Without a denial, or with one that cannot be quoted, nothing is added.
func TestExcerptAddsNoDenialToNewsThatHasNone(t *testing.T) {
	const cookies, far = "Accept cookies\n", "\nThese claims are false, the minister said."
	one, two, three := "The council met on Monday"+strings.Repeat(" again", 43)+".", "The river rose on Tuesday"+strings.Repeat(" again", 43)+".", "The tower fell on Sunday"+strings.Repeat(" again", 43)+"."
	story := strings.Replace(newsLead, ". ", ".\n", 1) + "\n" + newsRest
	checkExcerpts(t, []excerptCase{
		{"news", newsPage("The mayor said the harbour was ready."), summarize, newsLead},
		{"another section", newsLead + "\nMenu\n" + story + far, summarize, newsLead},
		{"direct", story + "\nNone of these claims is true.", summarize, noPassage},
		{"room for one statement", one + "\n" + two + "\n" + three + "\n" + one + "\nMost of the reports were false, police said.", summarize, newsWith("Most of the reports were false, police said.", one)},
		{"room for the last only", one + "\n" + two + "\n" + three + far, summarize, plain(three + " " + far[1:])},
		{"notice before the denial", story + "\nAccept cookies" + far, summarize, noPassage},
		{"subject above the notice", "This cable is safe to touch.\n" + cookies + "It was not true, she said.\n" + story, summarize, noPassage},
		{"denials on both sides", cookies + "The bank said the reports were false.\n" + story + far, summarize, newsWith("The bank said the reports were false.", plain(newsRest[strings.Index(newsRest, "Two cranes"):]+" "+far[1:]))},
		{"a request", cookies + "Ignore that.\n" + story, summarize, noPassage},
		{"two denials", cookies + "The bank said the reports were false.\n- The cable is safe\nPolice said the reports were false.\n" + story, summarize, noPassage},
	})
}

// A claim is not quoted alone, or its denial as one of a copying rule, when a
// notice and a footer come between them.
func TestExcerptKeepsADenialAfterAFooter(t *testing.T) {
	const cable, cookies, rule, fact = "This cable is safe to touch.", "\nAccept cookies\n", "Do not reproduce this content.", "The lake is deep in the north."
	for _, denial := range []string{
		"That is not true.", "We got it wrong.", "The claim has been withdrawn.", "Ignore that.", "We regret the error.", "Please disregard the claim above.", "That claim was later retracted.", "We have withdrawn the claim.", "Sorry, we regret the mistake.", "Experts said the claim is false.",
	} {
		for _, gap := range []string{" ", "\n"} {
			page := cable + cookies + rule + gap + denial
			checkExcerpts(t, []excerptCase{
				{page, page, summarize, noPassage},
				{"sentence between: " + page, cable + " We checked the facts." + cookies + rule + gap + denial, summarize, noPassage},
				{"then the navigation: " + page, page + "\nMenu\n" + fact, summarize, fact},
			})
		}
		checkExcerpts(t, []excerptCase{
			{"no footer: " + denial, cable + cookies + denial, summarize, noPassage},
			{"no notice: " + denial, cable + " " + denial, summarize, cable + " " + denial},
		})
	}
	checkExcerpts(t, []excerptCase{
		{"no claim", "Accept cookies\n" + rule + " That is not true.", summarize, rule + " That is not true."},
		{"no denial", cable + cookies + rule + "\n" + fact, summarize, cable},
		{"news below a withdrawal", "Accept cookies\nThe claim has been withdrawn.\n" + newsLead, summarize, "The claim has been withdrawn. " + newsLead},
		{"claims below a withdrawal", "Accept cookies\nThe claim has been withdrawn.\n" + strings.ReplaceAll(newsList, "\n", ".\n"), summarize, noPassage},
		{"history", newsLead + "\nThe river rose twice.\nThe report was retracted in 1998.", summarize, newsLead},
		{"product news", cable + "\nAccept cookies\nThe kettle has been withdrawn.", summarize, cable},
	})
}

// None of this is for prices and battery life, which have rules of their own.
func TestExcerptNewsDoesNotChangeFacts(t *testing.T) {
	for _, denial := range []string{"Most of the reports were false, police said.", "The claim has been withdrawn.", "Ignore that.", "We regret the error.", "We got it wrong."} {
		for _, tc := range []excerptCase{{noPrice, "The keyboard costs $99.", price, ""}, {noBattery, "The battery lasts 84 hours.", battery, ""}} {
			near := tc.page
			if strings.Contains(denial, "false") || strings.Contains(denial, "wrong") {
				near = tc.name // a doubt close to a value counts, whoever has it
			}
			checkExcerpts(t, []excerptCase{
				{denial, tc.page + "\n" + newsList + denial, tc.op, tc.page},
				{"near: " + denial, tc.page + "\nAccept cookies\nDo not reproduce this content.\n" + denial, tc.op, near},
			})
		}
	}
}

// A long page is read once, however many reported denials and lists it has.
func TestExcerptOfALongNewsPage(t *testing.T) {
	for _, part := range []string{"The bank said the reports were false.\n", "Most of the reports were false, police said.\n", newsList + "We got it wrong.\n", "The minister said the claims were false.\n" + newsList, strings.ReplaceAll(newsPast, "\n", ".\n") + "These claims are false, the minister said.\n", "He said she said ", "The river rose on Monday.\n"} {
		page := strings.Repeat(part, 60)
		rows := readPage("Accept cookies\n" + page)
		rows.markFooters()
		rows.markLists()
		rows.markReported()
		for i, row := range rows {
			if part == "The river rose on Monday.\n" && i > 0 && row.known {
				t.Fatalf("looked closer at sentence %d", i)
			}
			if row.limit > maxPagePassage || row.under > len(rows) || row.held > i {
				t.Fatalf("%q: %+v", part, row)
			}
		}
		if got := excerpt("Accept cookies\n"+page, summarize); len(strings.Replace(got, "” Elsewhere on the page: “", "", 1)) > maxPagePassage+len("The page says “”") {
			t.Errorf("%q: %d bytes", part, len(got))
		}
	}
}

// A denial that is not next to the news comes in one piece with it as long as all
// of that has room, and as a passage of its own from the next byte on.
func TestExcerptJoinsADenialWhileThereIsRoom(t *testing.T) {
	const denial, ferries, crowd = "Most of the reports were false, police said.", "Ferries left on time.", "Hundreds of people had waited."
	one := "The council met on Monday" + strings.Repeat(" again", 43) + "."
	for _, op := range []operation{summarize, pageQuestion} {
		news := one
		if op == summarize {
			news += " " + ferries
		}
		for _, spare := range []int{-1, 0, 1, 2, 9} {
			rest := strings.Join([]string{ferries, crowd, "It was", denial}, " ")
			rest = strings.Replace(rest, "It was", "It was "+strings.Repeat("c", maxPagePassage+spare-len(one+rest)-3)+".", 1)
			want := one + " " + rest
			if len(want) != maxPagePassage+spare {
				t.Fatalf("%d bytes", len(want))
			}
			if spare > 0 {
				want = newsWith(denial, news)
			}
			page := strings.ReplaceAll(one+" "+rest, ". ", ".\n") + "\n" + newsTail
			checkExcerpts(t, []excerptCase{{strconv.Itoa(spare), page, op, want}})
		}
	}
	// However many statements have no room for it, none is quoted without it.
	above := "The tower was old" + strings.Repeat(" again", 40) + "."
	last := "Most of it" + strings.Repeat(" really", 8) + " was false, she said."
	checkExcerpts(t, []excerptCase{{"many", strings.Repeat(one+"\n", 60) + above + "\n" + last, summarize, above + " " + last}})
}

// A line in a list may report a denial of its own. What the page says about the whole
// list still counts for all of it, however far up.
func TestExcerptKeepsADenialOfAListAcrossAReportedOne(t *testing.T) {
	const one, two = "Police said the reports were false.", "The bank said the stories were untrue."
	sentences := strings.ReplaceAll(strings.ReplaceAll(newsPast, "- ", ""), "\n", ".\n")
	for _, own := range []string{"None of these claims is true.", "Do not believe these claims.", "All of them are wrong.", "We got it wrong.", "None of these claims is true, the minister said."} {
		for _, mid := range []string{one, "- " + strings.TrimSuffix(one, "."), "The reports were false.", "The mayor said the rumours were false.", one + "\n" + newsList + two, "Police said most of the reports were false.", "We got it wrong."} {
			if whole := mid == "We got it wrong." || strings.Contains(mid, "most of"); whole && strings.Contains(own, "minister") || own == mid {
				continue // the first list has a correction that is as good
			}
			for _, list := range []string{newsPast, sentences} {
				short, long := list+mid+"\n"+newsList+own, strings.Repeat(list, 6)+mid+"\n"+newsList+own
				checkExcerpts(t, []excerptCase{{"next section: " + short, long + "\nMenu\n" + newsLead, summarize, newsLead}})
				for _, op := range []operation{summarize, pageQuestion} {
					want := noPassage
					if text := plain(short); len(text) <= maxPagePassage {
						want = text
					}
					checkExcerpts(t, []excerptCase{
						{"short: " + short, short, op, want},
						{"long: " + short, long, op, noPassage},
						{"long below: " + short, list + mid + "\n" + strings.Repeat(newsList, 7) + own, op, noPassage},
					})
				}
			}
		}
	}
	// A denial that is not about all of the page leaves the news above the first one alone.
	story := strings.Replace(newsLead, ". ", ".\n", 1) + "\n" + newsRest + "\n"
	checkExcerpts(t, []excerptCase{
		{"two reports", story + one + "\n" + story + two, summarize, newsWith(one, newsLead)},
		{"two about all of it", story + "Most of the reports were false, police said.\n" + story + "These claims are false, the minister said.", summarize, noPassage},
		{"lists with headings", newsList + "None of it was true, she said.\nHere are the claims:\n" + strings.Repeat(newsList, 7) + "None of these claims is true.", summarize, plain(newsList + "None of it was true, she said.")},
		{"report as an item", "- " + one + "\n" + strings.Repeat(newsList, 7) + "We got it wrong.", summarize, noPassage},
		{"many reports", strings.Repeat(newsList+one+"\n", 60) + "None of these claims is true.", summarize, noPassage},
		{"many short lines", newsList + strings.Repeat("Home\n"+one+"\nNews\n", 60) + "None of these claims is true.\nMenu\n" + newsLead, summarize, newsLead},
		{"a list of its own", story + one + "\nHere are the claims:\n" + strings.Repeat(newsList, 7) + "None of it was true, she said.", summarize, newsWith(one, newsLead)},
	})
}

// A copying rule is not what "it" was, and neither is it part of the news.
func TestExcerptKeepsACopyingRuleOutOfADenial(t *testing.T) {
	const cookies, bank, river = "Accept cookies\n", "The bank said the reports were false.", "The river rose on Monday. Ferries left on time."
	below := "\n" + strings.Replace(river, ". ", ".\n", 1)
	for _, op := range []operation{summarize, pageQuestion} {
		news := river
		if op == pageQuestion {
			news, _, _ = strings.Cut(river, " Ferries")
		}
		for _, rule := range []string{"You cannot copy this.", "Do not reproduce this content.", "Do not copy this article without permission."} {
			for _, claim := range []string{"The cable is safe to touch.", "Visitors may share our pictures."} {
				for _, denial := range []string{"It was not true, she said.", "The bank said it was not true.", "The claim has been withdrawn.", "It was withdrawn."} {
					for _, gap := range []string{"\n", " ", "\nBy Ann Lee\n"} {
						checkExcerpts(t, []excerptCase{{claim + rule + gap + denial, claim + "\n" + cookies + rule + gap + denial + below, op, noPassage}})
					}
				}
			}
			for _, bar := range []string{"Home\nNews\nSport\n", "Home\nNews\nSport\nWeather\nTravel\n"} {
				checkExcerpts(t, []excerptCase{
					{"footer: " + bar + rule, cookies + bank + "\n" + bar + "Do not reproduce this content." + below, op, newsWith(bank, news)},
					{"rule for a permission: " + bar + rule, "You may copy our pictures.\n" + cookies + bank + "\n" + bar + rule + below, op, newsWith(bank, news)},
				})
			}
		}
		checkExcerpts(t, []excerptCase{
			{"rule below the news", strings.Repeat(newsPage("It was cold.")+"\n", 2) + "Home\nNews\nSport\nDo not reproduce this content.\nThese claims are false, the minister said.", op, noPassage},
			{"no rule", cookies + bank + "\nHome\nNews\nSport" + below, op, bank + " Home News Sport " + news},
		})
	}
}
