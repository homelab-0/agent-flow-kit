package live

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

const guardFact = "The lake is deep in the north."

// guardClaims are the claims in the lists below, each with a second sentence.
var guardClaims = [][2]string{
	{"The cable is safe to touch", "It stays cool in any weather"}, {"The plug can be opened at home", "No tool is needed for that"}, {"Wet hands do no harm at all", "The current is far too weak"},
	{"Old paint is good for children", "They like the taste of it"}, {"The roof will hold a car", "Two cars are fine as well"}, {"The lamp needs no fuse", "The switch is enough"},
	{"Water does not harm the box", "The lid keeps all of it out"}, {"The heater can run all night", "The room needs no window"}, {"The ladder stands on ice", "The feet have a good grip"},
}

// guardList is a list of claims. Those from "split" on have a second sentence. N in
// the marker is the number of the item.
func guardList(rows, split int, marker, end string) string {
	var list strings.Builder
	for n := range rows {
		list.WriteString(strings.ReplaceAll(marker, "N", strconv.Itoa(n+1)) + guardClaims[n][0])
		if n >= split {
			list.WriteString(". " + guardClaims[n][1])
		}
		list.WriteString(end + "\n")
	}
	return list.String()
}

// checkGuarded checks that no claim comes without a correction, and that whatever is
// quoted is on the page and within the limits. It returns the number of quotations
// with a claim.
func checkGuarded(t *testing.T, name, page string, corrections ...string) (quoted int) {
	t.Helper()
	for _, op := range []operation{summarize, pageQuestion} {
		got := excerpt(page, op)
		if got == noPassage {
			continue
		}
		claim := slices.ContainsFunc(guardClaims, func(claim [2]string) bool {
			return strings.Contains(got, claim[0]) || strings.Contains(got, claim[1])
		})
		if claim {
			quoted++
		}
		first, second, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(got, "The page says “"), "”"), "” Elsewhere on the page: “")
		if claim && !slices.ContainsFunc(corrections, func(correction string) bool { return strings.Contains(got, correction) }) ||
			len(first)+len(second) > maxPagePassage || !strings.Contains(plain(page), first) || !strings.Contains(plain(page), second) || strings.Contains(got, "cookies") {
			t.Errorf("%s: %q from %q", name, got, page)
		}
	}
	return quoted
}

// A correction below a list is about all of its items, also when some of them have
// more than one sentence, when it ends the last item, or when a line or two that are
// no items come first.
func TestExcerptKeepsACorrectionWithItemsOfSeveralSentences(t *testing.T) {
	for n, correction := range []string{"None of these claims is true.", "All of them are false.", "We got it wrong.", "None of these claims is true, the minister said."} {
		for m, marker := range []string{"- ", "N. ", ""} {
			for _, rows := range []int{3, 9} {
				if (n+m)%2 != rows%4/3 { // three kinds of list for each correction
					continue
				}
				for _, tc := range []struct {
					name, list, gap string
				}{
					{"all", guardList(rows, 0, marker, "."), ""},
					{"all, no last stop", guardList(rows, 0, marker, ""), ""},
					{"last", guardList(rows, rows-1, marker, "."), ""},
					{"last, others without a stop", strings.Replace(guardList(rows, rows-1, marker, ""), guardClaims[rows-1][1], guardClaims[rows-1][1]+".", 1), ""},
					{"byline", guardList(rows, 0, marker, "."), "By Ann Lee\n"},
					{"prose", guardList(rows, 0, marker, "."), "We asked around. Nobody at the office agreed.\n"},
					{"prose below single sentences", guardList(rows, rows, marker, ""), "We asked around. Nobody at the office agreed.\n"},
				} {
					name := strings.Join([]string{tc.name, correction, marker, strconv.Itoa(rows)}, "/")
					if checkGuarded(t, name, tc.list+tc.gap+correction, correction) == 0 && tc.name == "all" {
						t.Errorf("%s: nothing quoted", name)
					}
					if tc.name != "all, no last stop" && tc.name != "byline" {
						checkGuarded(t, "notice/"+name, tc.list+tc.gap+"Accept cookies\n"+correction, correction)
					}
				}
				if list := strings.TrimSuffix(guardList(rows, 0, marker, "."), "\n"); correction != "We got it wrong." || marker != "" {
					name := strings.Join([]string{"inline", correction, marker, strconv.Itoa(rows)}, "/")
					checkGuarded(t, name, list+" "+correction, correction)
					checkGuarded(t, name+", then an apology", list+" "+correction+" We are sorry.", correction)
					checkGuarded(t, name+", single sentences", strings.TrimSuffix(guardList(rows, rows, marker, "."), "\n")+" "+correction+"\n"+guardFact, correction)
				}
			}
		}
	}
}

// Navigation between a correction and its claims, or in the middle of them, does not
// end it.
func TestExcerptKeepsACorrectionAcrossTheNavigation(t *testing.T) {
	const top = "Accept cookies\nKestrel News\n"
	menus := []string{"Menu", "Main menu", "Site navigation", "Menu\nHome\nWeather\nMain navigation"}
	for n, correction := range []string{"We got it wrong.", "None of these claims is true.", "The minister said these claims are false."} {
		for m, marker := range []string{"- ", ""} {
			for _, menu := range []string{menus[(n+m)%3], menus[3]} {
				menu = "\n" + menu + "\n"
				list := guardList(9, 9, marker, "")
				half := strings.Index(list, marker+guardClaims[5][0])
				for _, page := range []string{
					top + correction + menu + guardClaims[0][0] + ".", correction + menu + guardClaims[0][0] + ".", top + correction + menu + list, top + correction + menu + guardList(9, 0, marker, "."),
					top + correction + "\nWe apologize to all our readers.\nBy Ann Lee, our health reporter" + menu + list, top + correction + "\nThe office was closed. Nobody could say more." + menu + guardList(9, 0, "- ", "."),
					"This cable is old.\n" + top + "It was not true, she said." + menu + guardList(9, 9, "- ", ""),
					top + correction + "\n" + list[:half-1] + menu + list[half:], top + correction + "\n" + strings.TrimSuffix(guardList(4, 0, "- ", "."), "\n") + menu + "- " + guardClaims[5][0] + ". It is.",
					list + menu[1:] + correction, guardList(9, 0, marker, ".") + menu[1:] + correction, list[:half] + menu[1:] + list[half:] + correction,
				} {
					checkGuarded(t, correction, page, correction)
				}
			}
		}
	}
}

// Until a correction has met what it may be about, the navigation starts nothing new.
// These are the shapes that once did. The next heading does.
func TestExcerptRestartsOnlyAfterAClaim(t *testing.T) {
	const cookies, claim = "Accept cookies\n", "The cable is safe to touch."
	for _, correction := range []string{
		"We got it wrong.\n", "We made a mistake.\n", "We got it wrong\n", "We got it wrong.\nWe apologize to all our readers.\n", "We got it wrong.\nDo not believe these claims.\n", "We got it wrong.\nSubscribe to our weekly mail.\n", "The minister said these claims are false.\n", "Experts say the claims are false.\n", "The bank said our reports were false.\n", "The bank said the claims above were false.\n", "The bank said this was false.\n",
	} {
		for _, op := range []operation{summarize, pageQuestion} {
			checkExcerpts(t, []excerptCase{
				{"claim: " + correction, cookies + correction + "Menu\n" + claim, op, noPassage},
				{"list: " + correction, cookies + correction + "Menu\n" + guardList(9, 9, "- ", ""), op, noPassage},
				{"two headings: " + correction, cookies + correction + "Menu\nHome\nMain navigation\n" + claim, op, noPassage},
				{"then a section: " + correction, cookies + correction + "Menu\n" + claim + "\nMenu\n" + guardFact, op, guardFact},
				{"claim above: " + correction, claim + "\n" + cookies + correction + "Menu\n" + guardFact, op, guardFact},
			})
		}
	}
}

// What is not part of a list keeps its own answer, and a new section or a story does.
func TestExcerptQuotesWhatACorrectedListLeavesAlone(t *testing.T) {
	const cookies, none, wrong = "Accept cookies\n", "None of these claims is true.", "We got it wrong."
	const museum, tickets = "The museum opens at nine every day.", "Tickets are sold at the door."
	const story = "The harbour reopened on Friday. Ferries left on time.\nHundreds of people had waited at the gates. It was cold."
	list, plainList := guardList(3, 0, "- ", "."), guardList(9, 9, "", ".")
	long := strings.Repeat(guardList(9, 0, "- ", "."), 2) + "The office was closed. Nobody could say more.\n"
	first := "- " + guardClaims[0][0] + ". " + guardClaims[0][1] + "."
	checkExcerpts(t, []excerptCase{
		// The whole list, or as much as there is room for.
		{"short list", list + none, summarize, plain(list + none)},
		{"last item in two sentences", guardList(9, 8, "- ", "") + none, summarize, plain(guardList(9, 8, "- ", "") + none)},
		{"at the end of the last item", strings.TrimSuffix(list, "\n") + " " + none, summarize, plain(strings.TrimSuffix(list, "\n") + " " + none)},
		{"long list", long + none, summarize, newsWith("Nobody could say more. "+none, first)},
		{"long list, navigation", strings.Replace(long, "The office", "Menu\nHome\nMain navigation\nThe office", 1) + none, summarize, newsWith("Nobody could say more. "+none, first)},
		{"long list, notice", long + cookies + none, summarize, noPassage},
		{"a story ends in between", long + "The king had a horse. He rode it to the sea. " + wrong + "\n" + none, summarize, newsWith("He rode it to the sea. "+wrong+" "+none, first)},
		{"past tense", "The king was a very short man.\nThe tower fell in 1820.\nThe wall was seen from the moon. " + wrong, summarize, "The king was a very short man. The tower fell in 1820. The wall was seen from the moon. " + wrong},
		{"story", story + "\nThe mayor thought it would be easy. " + wrong, summarize, plain(story + "\nThe mayor thought it would be easy. " + wrong)},
		// Not part of it.
		{"paragraph above", museum + " " + tickets + "\n" + list + none, summarize, museum + " " + tickets},
		{"list above two paragraphs", "- " + museum + "\n" + story + "\n" + list + none, summarize, "- " + museum + " The harbour reopened on Friday."},
		{"section above", museum + "\nMenu\n" + list + none, summarize, museum},
		{"heading for claims", museum + " " + tickets + "\nCommon myths\n" + guardList(9, 0, "", ".") + none, summarize, museum + " " + tickets + " Common myths"},
		{"next section", list + cookies + none + "\nMenu\n" + museum + "\n" + tickets, summarize, museum + " " + tickets},
		{"next section with a list", list + cookies + none + "\nMenu\n- " + museum + "\n- " + tickets, summarize, "- " + museum + " - " + tickets},
		{"section after a list", cookies + none + "\n" + guardList(9, 0, "- ", ".") + "Menu\n" + museum + " " + tickets, summarize, museum + " " + tickets},
		{"subheading", cookies + none + "\n" + plainList + "Menu\nVisitors\n" + museum + "\n" + tickets, summarize, museum + " " + tickets},
		{"story below", cookies + none + "\n" + plainList + "Menu\n" + story, summarize, "The harbour reopened on Friday. Ferries left on time."},
		{"plain list goes on", cookies + none + "\n" + plainList + "Menu\n" + guardList(9, 0, "", "."), summarize, noPassage},
		{"no correction", list + "Menu\n" + list, pageQuestion, "- " + guardClaims[0][0] + "."},
		{"copying rule", cookies + "Do not copy this text without a warning" + strings.Repeat(" today", 50) + ".\nMenu\n" + museum, summarize, noPassage},
		// Facts have rules of their own.
		{"price", list + "Kestrel keyboard $99\nMenu\n" + none, price, "Kestrel keyboard $99"},
		{"battery", cookies + wrong + "\nMenu\nThe battery lasts 40 hours.\n" + list + none, battery, "The battery lasts 40 hours."},
	})
}

// A heading above the correction cannot be quoted, so the items below are looked at.
func TestExcerptHoldsBackAListBelowAHeadingAndACorrection(t *testing.T) {
	const cookies = "Accept cookies\n"
	for _, correction := range []string{"None of these claims is true", "Do not believe these claims", "Everything below is false", "We got it wrong", "Ignore these claims", "Never trust the list below"} {
		for _, rule := range []string{"Do not reproduce this content.", "Do not reproduce this content without permission.", "Do not copy this text without a warning.", "You cannot copy this."} {
			for _, rows := range []int{2, 7} {
				page := "Kestrel News\n" + correction + ".\n" + rule + "\n" + cookies + guardList(rows, rows, "- ", "")
				checkGuarded(t, rule, page, correction)
				checkGuarded(t, rule, page+"Menu\n"+guardFact, correction)
				if excerpt(page+"Menu\n"+guardFact, pageQuestion) == noPassage {
					t.Errorf("nothing quoted from %q, then a fact", page)
				}
			}
		}
	}
}

// Nothing is lost on a long page, whatever it repeats. Each correction reaches up to
// the one before, so no line is looked at for more than one.
func TestExcerptOfLongListsWithSeveralSentences(t *testing.T) {
	const none, count = "None of these claims is true.", 10
	list := guardList(9, 0, "- ", ".")
	for name, page := range map[string]string{
		"one correction": strings.Repeat(list, count) + none, "navigation": strings.Repeat(list+"Menu\n", count) + none, "headings only": list + strings.Repeat("Menu\n", 9*count) + none,
		"one on each line": strings.Repeat(strings.ReplaceAll(list, ".\n", ". "+none+"\n"), count), "above": "Accept cookies\n" + none + "\n" + strings.Repeat("Menu\n"+list, count),
		"on one line": strings.ReplaceAll(strings.Repeat(list, count), "\n", " ") + strings.Repeat(none+" ", count),
	} {
		checkGuarded(t, name, page, none)
		rows := readPage(page)
		rows.markMenus()
		rows.markFooters()
		rows.markLists()
		for i, row := range rows {
			if row.below > 0 && !rows[i+row.below].retracts() || row.met > maxPageMet {
				t.Fatalf("%s: sentence %d: %+v", name, i, row)
			}
		}
	}
}

// A denial in the middle of a list, by somebody else or of one item, does not end what
// the page itself says about all of it, with or without the navigation next to it.
func TestExcerptKeepsADenialOfALongListAcrossAReportedOne(t *testing.T) {
	for n, own := range []string{"None of these claims is true.", "All of them are false."} {
		for m, mid := range []string{"Police said the reports were false.\n", "- Police said the reports were false\n", "The reports were false.\n", "Police said most of the reports were false. The mayor agreed.\n", "Two reports were wrong, the editor of the Post said.\n", "That is not true.\n", "We got it wrong.\n"} {
			menu := []string{"Menu\n", "Site navigation\n", "Menu\nHome\nWeather\nMain navigation\n"}[(n+m)%3]
			for l, marker := range []string{"- ", "N. ", ""} {
				rows := []int{2, 9}[(n+m+l)%2]
				a, b := guardList(rows, 0, marker, "."), guardList(rows, 1, marker, ".")
				last := marker + guardClaims[0][0] + ". "
				for k, page := range []string{
					a + mid + b + own, a + mid + menu + b + own, a + menu + mid + b + own, a + menu + mid + menu + b + own, a + mid + b + menu + own, a + mid + b + mid + menu + b + own,
					a + mid + last + own, a + mid + menu + last + own + " We are sorry.",
				} {
					name := strings.Join([]string{"below", strconv.Itoa(k), own, mid, marker, strconv.Itoa(rows)}, "/")
					if quoted := checkGuarded(t, name, page, own); quoted == 0 && len(plain(page)) <= maxPagePassage {
						t.Errorf("%s: nothing quoted", name)
					}
				}
				if mid != "We got it wrong.\n" { // which ends the list above a heading
					checkGuarded(t, "above", "Accept cookies\n"+own+"\n"+a+mid+menu+b, own)
					checkGuarded(t, "above", "Accept cookies\n"+own+"\n"+a+menu+mid+b, own)
				}
			}
		}
	}
	// If the second report is about all of it, the first items need both.
	const she, minister = "None of it was true, she said.", "These claims are false, the minister said."
	for n, one := range []string{she, "Most of the reports were false, police said.", she, "Most of the reports were false, police said."} {
		for _, gap := range []string{"\n", "\nMenu\n"} {
			page := guardList([]int{2, 9}[n/2], 0, "- ", ".") + one + gap + "- The sky is green at night. It is blue by day.\n" + minister
			checkGuarded(t, "first report", page, one)
			checkGuarded(t, "second report", page, minister)
		}
	}
	const museum, tickets, police, none = "The museum opens at nine every day.", "Tickets are sold at the door.", "Police said the reports were false.", "None of these claims is true."
	long, short, first := guardList(9, 0, "- ", "."), guardList(2, 0, "- ", "."), "- "+guardClaims[0][0]+". "+guardClaims[0][1]+"."
	past := "The king was a very short man. He had a horse.\nThe tower fell in 1820. Nobody saw it.\n"
	checkExcerpts(t, []excerptCase{
		// The first denial brings the second one along, or both come with the first item.
		{"both", long + police + "\n" + short + none, summarize, newsWith(police+" "+plain(short+none), first)},
		{"no room for both", long + police + "\n" + long + long + none, summarize, noPassage},
		{"past tense", past + police + "\nMenu\nHome\nNews\n" + past + none, summarize, plain(past + police + "\nMenu\nHome\nNews\n" + past + none)},
		{"paragraph that was denied", past + she + "\n" + long + minister, summarize, noPassage},
		// Not part of the list, or with a denial of its own.
		{"paragraph above", museum + " " + tickets + "\n" + short + police + "\n" + long + none, summarize, museum + " " + tickets},
		{"heading in between", short + she + "\nHere are the claims:\n" + long + none, summarize, plain(short + she)},
		{"report above a section", long + "Accept cookies\nThe bank denied it, and the reports were false.\nMenu\n- " + museum + "\n- " + tickets, summarize, "- " + museum + " - " + tickets},
		{"denial above a section", long + police + "\nAccept cookies\n" + none + "\nMenu\n- " + museum + "\n- " + tickets, summarize, "- " + museum + " - " + tickets},
		{"price", long + police + "\n" + short + "Kestrel keyboard $99\nMenu\n" + none, price, "Kestrel keyboard $99"},
		{"battery", long + police + "\nMenu\nThe battery lasts 40 hours.\n" + long + none, battery, "The battery lasts 40 hours."},
	})
}
