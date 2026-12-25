package live

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"
)

const (
	noPassage = "I couldn't find a passage to quote on this page."
	noPrice   = "I couldn't find a price on this page."
	noBattery = "I couldn't find battery life on this page."
)

type excerptCase struct {
	name, page string
	op         operation
	want       string // the quotation, or one of the answers above
}

func checkExcerpts(t *testing.T, cases []excerptCase) {
	t.Helper()
	for _, tc := range cases {
		want := tc.want
		if want != noPassage && want != noPrice && want != noBattery {
			want = "The page says “" + want + "”"
		}
		if got := excerpt(tc.page, tc.op); got != want {
			t.Errorf("%s: %q, want %q", tc.name, got, want)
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

func TestExcerptControls(t *testing.T) {
	if got := excerpt("Headline\nA full sentence about something else.", battery); !strings.Contains(got, "couldn't find") {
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
	if got := excerpt("Add the chocolate to the cookie dough.", summarize); !strings.Contains(got, "dough") {
		t.Error(got)
	}
}

func TestExcerptIsContinuous(t *testing.T) {
	checkExcerpts(t, []excerptCase{
		{"short denial between", "This cable is safe to touch. It is not. Always wear gloves when handling it.", summarize, "This cable is safe to touch. It is not. Always wear gloves when handling it."},
		{"heading between", "The first full sentence here.\nShipping\nThe second full sentence here.", summarize, "The first full sentence here."},
		{"notice between", "The first full sentence here. We use cookies on this website. The second full sentence here.", summarize, "The first full sentence here."},
		{"long sentence between", "The first full sentence here. L" + strings.Repeat("ong ", 80) + "one. The second full sentence here.", summarize, "The first full sentence here."},
		{"button between", "The first full sentence here.\nBuy now.\nThe second full sentence here.", summarize, "The first full sentence here."},
		{"second line is a heading", "The first full sentence here.\nMore stories from this site", summarize, "The first full sentence here."},
	})
}

func TestExcerptPrice(t *testing.T) {
	for _, page := range []string{
		"The price is $99.", "Now $99, was $120.", "$99 (was $120)", "The price was cut to $99.", "The price was $120 and is now $99.", "Down from $120 to a sale price of $99.", "It costs over $99.",
		"It costs $99 with free shipping on orders over $35.", "Free shipping on orders over $35, and the price is $99.", "Save $20 on the $99 keyboard.",
		"99 €", "USD 99", "¥9,800", "$99.00 USD", "£1,299.99", "Only 99 dollars", "It costs ninety-nine dollars.", "It costs $99 plus $5 shipping.", "$5 shipping, $99 keyboard", "$120. Now $99.", "Sold for $120 until May. The price is now $99.",
	} {
		checkExcerpts(t, []excerptCase{{page, page, price, page}})
	}
	for _, page := range []string{
		"Free shipping on orders over $35.", "Free delivery over £20.", "Free shipping from $35.", "Add $20 more for free shipping.", "Spend $50 and get a free cable.", "Orders of $35 or more ship free.", "Shipping costs $5.", "Shipping costs $5 to $10.", "Flat rate: $5 shipping.", "Returns cost $5.", "A $5 restocking fee applies.",
		"Was $120.", "It was only $120.", "It cost $120 before.", "Previously $120.", "Original price: $120", "List price: $120", "MSRP $120", "It no longer costs approx. $99 in stores.", "Save $20.", "Get $20 off.", "Buy a $50 gift card.",
	} {
		checkExcerpts(t, []excerptCase{
			{page, page, price, noPrice},
			{page + " then the price", page + "\nThe price is $99.", price, "The price is $99."},
		})
	}
	checkExcerpts(t, []excerptCase{
		{"same line", "Was $120. Now $99.", price, "Now $99."},
		{"labels", "Was\n$120\nNow\n$99\nShipping\n$5", price, "Now $99"},
		{"name above", "Menu\nKestrel keyboard\n$99\nAdd to cart", price, "Kestrel keyboard $99"},
		{"two bare prices", "Kestrel keyboard\n$120\n$99\nAdd to cart", price, "Kestrel keyboard $120 $99"},
		{"bare price and a sale", "Kestrel keyboard\n$120\nSale price\n$99", price, "Kestrel keyboard $120 Sale price $99"},
		{"bare price and shipping", "$99\nFree shipping on orders over $35", price, "$99"},
		{"free shipping above", "Kestrel keyboard\nFree shipping\n$99\nAdd to cart", price, "$99"},
		{"threshold above", "Free shipping over\n$35\nKestrel keyboard\n$99", price, "Kestrel keyboard $99"},
		{"free returns before", "Free returns. $99 in stores.", price, "Free returns. $99 in stores."},
		{"regular price", "Regular price\n$120\nSale price\n$99", price, "Sale price $99"},
		{"only a regular price", "Regular price\n$99\nAdd to cart", price, "Regular price $99"},
	})
}

// A price is quoted with its cents, its unit and its conditions, on whatever
// lines they are.
func TestExcerptKeepsTheWholePrice(t *testing.T) {
	for _, page := range []string{
		"Pro\n$9\n/month", "Pro plan\n$9\n/mo", "Pro\n$9/\nMONTH", "Pro\n$9\n/\nMonth", "Pro\n$9\nper month", "Pro\n$9\nPER MONTH", "Pro\n$9\nPer user\nPer month", "Pro\n$9\nPer user\n/month", "Pro\n$9\n/user\n/month\nBilled annually", "Pro\n$9\nA MONTH", "Pro\n$9\nMonthly", "Pro\n$9\nUSD\nPER MONTH",
		"Kestrel keyboard\n$99\n.99", "Kestrel keyboard\n$99.\n99", "Kestrel keyboard\n$99\n.\n99\n/month", "Kestrel keyboard\n$99\n99", "Kestrel keyboard\n€99\n,99", "Kestrel keyboard\n99 €\n50", "Kestrel keyboard\n9,\n99 €", "Kestrel keyboard\n$1,\n299\n.00", "It costs $99\n.99\nPER MONTH.",
		"Basic\n$9\n/month\n$90\n/year", "Basic\n$9/month\n$90/year", "Basic\n$9\nPER MONTH\nOR\n$90\nPER YEAR", "Basic plan $9\nYearly\n$90", "Monthly\n$9\nYearly\n$90", "Pro\n$99–\n$120", "Pro plan $99\n–\n$120", "Pro\n$99\nTo $120",
		"Pro\n$99\nWith a two-year contract", "Pro\n$99\nOnly with trade-in", "The price is $99.\nOnly with a two-year contract.", "The price is $99. Only with a two-year contract.", "The price is $99.\nRequires a two-year contract.", "Kestrel $120\nWith Prime\n$99", "Pro\n$99\nMembers only", "Pro\n$99\n*", "Pro\n$9\nFirst month\nThen $19\nPER MONTH", "Pro\n$99\n+ tax", "Pro\n$25\n× 4 payments", "Pro\n$25\nX 4 payments", "Pro\n$99\nVAT not included", "Pro\n$99\n. 99",
	} {
		checkExcerpts(t, []excerptCase{{page, "Menu\n" + page + "\nStart now", price, plain(page)}})
	}
	long := strings.Repeat(" long", 58) + " contract"
	checkExcerpts(t, []excerptCase{
		{"condition too long to quote", "Pro\n$99\nWith a" + long, price, noPrice},
		{"unit after a long line", "Pro" + strings.Repeat(" plus", 58) + " $9\n/month", price, noPrice},
		{"later price without the first", "Pro" + strings.Repeat(" plus", 58) + " for just $1\nThen $19 a month", price, noPrice},
		{"discount", "$20\nOFF\nThe price is $99.", price, "The price is $99."},
		{"millions", "$5\nMillion sold\nThe price is $99.", price, "The price is $99."},
		{"March", "It was not until Mar. Kestrel cut the price to $99.", price, "It was not until Mar. Kestrel cut the price to $99."},
		{"June", "It was not until Jun. Kestrel cut the price to $99.", price, "It was not until Jun. Kestrel cut the price to $99."},
		{"July", "It was not until Jul. Kestrel cut the price to $99.", price, "It was not until Jul. Kestrel cut the price to $99."},
		{"summary", "The plan is only $9\nPER MONTH\nStart", summarize, "The plan is only $9 PER MONTH"},
		{"no unit", "Pro\n$99\nAdd to cart\n/r/keyboards", price, "Pro $99"},
		{"not cents", "The price is $99.\n24 hours of support", price, "The price is $99."},
	})
}

// What a sentence is about holds until its clause ends, whatever comes before
// the value.
func TestExcerptFeeOrOldPriceIsNotThePrice(t *testing.T) {
	for _, line := range []string{
		"Shipping to Canada costs $5.", "Shipping now costs $5.", "Shipping is now $5.", "Delivery within 3 days costs $5.", "Returns by mail cost $5.", "The shipping fee is now $5.", "The return fee is currently only $5.", "Shipping to Toronto, Canada costs $5.", "Shipping to Canada and the US costs $5.",
		"Shipping to St. Louis now costs $5.", "Shipping is not free and now costs $5.", "Shipping was $5 and is now $6.", "Shipping was $5. It is now $6.", "Shipping was cut to $5.", "Handling costs $5.", "How much is shipping?\nIt costs $5.", "Shipping is not free. It costs $5.", "Shipping\nNow $5", "Shipping\nNow\n$5", "It costs $5 for shipping.",
		"Original retail price: $120", "Original selling price: $120", "Previous lowest price: $120", "Former retail price: $120", "Original price today: $120", "The previous price is only $120.", "The previous Kestrel K2 price is now $120.", "Original retail price\nOnly $120", "Last year's price: $120", "Previously the keyboard cost $120.", "It was on sale for $120.",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, noPrice},
			{line + " then the price", line + "\nSale price: $99", price, "Sale price: $99"},
		})
	}
	checkExcerpts(t, []excerptCase{
		{"no fee named", "Returns within 30 days. It costs $99.", price, "It costs $99."},
		{"new sentence", "Shipping costs $5. Now $99.", price, "Now $99."},
	})
	for _, page := range []string{
		"The original price was cut to $99.", "The original price was higher and is now $99.", "The previously expensive keyboard is now $99.", "It used to cost more, but now costs $99.", "The original Kestrel keyboard costs $99.", "The original price of $120 is now $99.", "Originally from Japan, this keyboard costs $99.",
		"Shipping is free and the price is $99.", "Shipping is free and the keyboard now costs $99.", "Shipping is free, now $99.", "Shipping is free and it costs $99.", "Shipping is free. It costs $99.", "Returns within 30 days. Not true. Correction: it costs $99.", "It is not $120. Returns within 30 days. It costs $99.", "Mind the cable when handling it, now $99.", "Shipping takes a week, but the price is only $99.", "Fast delivery and a price of $99.", "The price including delivery is now $99.", "After shipping, the keyboard costs $99.", "Free 2-day shipping, now $99.", "Shipping costs $5 and the keyboard costs $99.", "It costs $99 in more colors.",
	} {
		checkExcerpts(t, []excerptCase{{page, page, price, page}})
	}
}

// Any quotation is a continuous part of the page, starts and ends where a
// sentence or line does, and stays within its limits.
func TestExcerptQuotesAreContinuousAndBounded(t *testing.T) {
	parts := []string{
		"This cable is safe to touch.", "It is not.", "Not true.", "However, that has changed.", "Always wear gloves when handling it.", "Menu", "Myths", "Was", "$120", "$99", "Now $99.", "The battery lasts approx.", "84 hours per charge.",
		"Dr. Lee disagrees with the box.", "Free shipping on orders over $35.", "We use cookies on this website.", "Does the battery last 9.5 hours?", "lower case words", "The price is", "“Quoted” text\u202e with\x00 marks.", "Long" + strings.Repeat(" words", 60) + ".", "Half" + strings.Repeat(" words", 40) + ".",
	}
	random := rand.New(rand.NewSource(1))
	quotes := 0
	for range 500 {
		var page strings.Builder
		for range 1 + random.Intn(9) {
			page.WriteString(parts[random.Intn(len(parts))])
			page.WriteString([]string{" ", "\n", "\n\n", "\r\n"}[random.Intn(4)])
		}
		for _, op := range []operation{summarize, battery, price} {
			got := excerpt(page.String(), op)
			if got == noPassage || got == noPrice || got == noBattery {
				continue
			}
			quotes++
			quote, start := strings.CutPrefix(got, "The page says “")
			quote, end := strings.CutSuffix(quote, "”")
			whole := " " + plain(page.String()) + " "
			if !start || !end || !strings.Contains(whole, " "+quote+" ") || len(quote) > 601 || strings.Contains(quote, "cookies") ||
				strings.ContainsFunc(quote, func(r rune) bool { return !unicode.IsPrint(r) }) {
				t.Fatalf("%q from %q", got, page.String())
			}
			starts, ends := false, false
			for _, part := range parts {
				starts = starts || strings.HasPrefix(quote, plain(part))
				ends = ends || strings.HasSuffix(quote, plain(part))
			}
			if !starts || !ends {
				t.Fatalf("%q is cut short in %q", got, page.String())
			}
			if strings.Index(whole, quote) != strings.LastIndex(whole, quote) {
				continue // either place may be the quoted one
			}
			if strings.Contains(whole, quote+" It is not.") || strings.Contains(whole, quote+" Not true.") || strings.Contains(whole, quote+" However,") || strings.Contains(whole, "approx. "+quote) {
				t.Fatalf("%q lost its context in %q", got, page.String())
			}
		}
	}
	if quotes < 500 {
		t.Errorf("only %d quotations", quotes)
	}
}

// Every sentence depends on the next, which must not make a large page slow or
// put more than a passage in the answer.
func TestExcerptOfALargePage(t *testing.T) {
	page := strings.Repeat("But that is not true of $99 today. ", 1000)
	if got := excerpt(page, price); got != noPrice {
		t.Errorf("%d bytes", len(got))
	}
}

func TestExcerptOfManyCorrections(t *testing.T) {
	for _, part := range []string{"It is not $9. It is $8. ", "Not \xff\xfeso.\n$9.\n", "It is $9. We saw. It is not. ", "It is not $9 " + strings.Repeat("today ", 1000) + ". "} {
		if got := excerpt(strings.Repeat(part, 1+3000/len(part)), price); len(got) > 601+len("The page says “”") {
			t.Errorf("%.30q: %d bytes", part, len(got))
		}
	}
}
