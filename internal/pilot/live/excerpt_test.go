package live

import (
	"math/rand"
	"regexp"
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
		{"two statements and a qualification", "The first full sentence here. But that is not really true. The third full sentence here.", summarize, "The page says “The first full sentence here. But that is not really true.”"},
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

func TestExcerptKeepsARetraction(t *testing.T) {
	tooLong := "However, " + strings.Repeat("this is a long story ", 15) + "and it is wrong."
	checkExcerpts(t, []excerptCase{
		{"denial at the end", "This cable is safe to touch. It is not.", summarize, "This cable is safe to touch. It is not."},
		{"denial on a new line", "This cable is safe to touch.\nIt is not.\nAlways wear gloves when handling it.", summarize, "This cable is safe to touch. It is not. Always wear gloves when handling it."},
		{"denial without a full stop", "This cable is safe to touch\nIt isn't\nGloves", summarize, "This cable is safe to touch It isn't"},
		{"denial of the second statement", "The cable is made of copper. It is safe to touch. Nobody should believe that. That is not true.", summarize, "The cable is made of copper. It is safe to touch. Nobody should believe that. That is not true."},
		{"denial after the second statement", "The cable is made of copper. It is safe to touch. That is not true at all.", summarize, "The cable is made of copper. It is safe to touch. That is not true at all."},
		{"battery", "The battery lasts 84 hours. That is false.", battery, "The battery lasts 84 hours. That is false."},
		{"battery in two steps", "The battery lasts 84 hours. Think again. Our unit didn't last a day.", battery, "The battery lasts 84 hours. Think again. Our unit didn't last a day."},
		{"price", "The price is $99. However, that offer has ended.", price, "The price is $99. However, that offer has ended."},
		{"question", "Does the battery last 84 hours?\nSadly it is closer to ten.", battery, "Does the battery last 84 hours? Sadly it is closer to ten."},
		{"myth above", "Common myths\nThe battery lasts 84 hours.", battery, "Common myths The battery lasts 84 hours."},
		{"claim before", "The box says the following:\nThe battery lasts 84 hours.", battery, "The box says the following: The battery lasts 84 hours."},
		{"denial too long to quote", "This cable is safe to touch. " + tooLong, summarize, noPassage},
		{"price with a denial too long to quote", "It costs $99 today. " + tooLong + " The case is still blue.\nThe new model costs $120.", price, "The new model costs $120."},
		{"unrelated sentence after", "The battery lasts 84 hours. The case is blue.", battery, "The battery lasts 84 hours."},
		{"short denial above", "Is it safe to touch the cable? We tried.\nNever.\nTouch it with gloves only.", summarize, "Is it safe to touch the cable? We tried. Never. Touch it with gloves only."},
		{"label after", "The battery lasts 84 hours.\nNot included\nCharger", battery, "The battery lasts 84 hours."},
		{"unrelated denial before", "The case is small. It is not waterproof. The battery lasts 84 hours.", battery, "The battery lasts 84 hours."},
	})
}

// A summary keeps a retraction with one sentence before it, after its first or
// its second statement and on any line.
func TestExcerptKeepsALaterRetraction(t *testing.T) {
	const end = "The box is made of paper."
	for _, claim := range []string{"This cable is safe to touch.", "The cable is made of copper. It is safe to touch.", "The cable is made of copper.\nIt is safe to touch."} {
		for _, bridge := range []string{"We checked the facts.", "Nobody should believe that.", "Experts tested one for a week.", "Le café était fermé.", "We checked."} {
			for _, denial := range []string{
				"That is not true.", "It is not.", "It isn’t!\n", "Not true at all.", "This claim is false.", "None of that was ever accurate.", "The advice is dangerously wrong for most people.", "That story is a common hoax.", "Do not believe this.",
				"Correction: it is live.", "We were wrong.", "However, that offer has ended.", "It does not protect anyone.", "They never did.", "The cable is not safe to touch.", "Completely false.", "The label isn’t correct.", "Nobody can trust it.",
			} {
				for _, space := range []string{" ", "\n"} {
					page := strings.Join([]string{claim, bridge, denial}, space)
					want := strings.Join(strings.Fields(page), " ")
					checkExcerpts(t, []excerptCase{{page, page + "\nMenu", summarize, want}})
				}
			}
		}
	}
	for _, denial := range []string{"Nobody should believe that.", "We were wrong.", "Correction: it is live."} {
		page := "The cable is made of copper. It is safe to touch. " + denial
		checkExcerpts(t, []excerptCase{{"right after: " + denial, page + " " + end, summarize, page}})
	}
	const claim, two, notice = "This cable is safe to touch. ", "The case is made of steel. The case is blue.", "We use cookies on this website. "
	bridge := "We" + strings.Repeat(" a", 148) + "a. "              // 300 bytes and a space
	denial := "That is not true" + strings.Repeat(" a", 126) + "aa" // 270 bytes
	checkExcerpts(t, []excerptCase{
		{"retracted twice", claim + "We asked them. That is false. We asked again. That is wrong too. " + end, summarize, claim + "We asked them. That is false. We asked again. That is wrong too."},
		{"new topic after a retraction", claim + "We checked the facts. That is false. The mouse is small. It does not need a battery.", summarize, claim + "We checked the facts. That is false."},
		{"subject of the first statement", "The cable is made of copper. It is safe to touch. We checked the facts. The cable is not meant for children. " + end, summarize, "The cable is made of copper. It is safe to touch. We checked the facts. The cable is not meant for children."},
		{"heading between", "This cable is safe to touch.\nOur own test\nIt is not.\nMenu", summarize, claim + "Our own test It is not."},
		{"no full stops", "This cable is safe to touch\nWe tested it for a week\nIt does not hold up\nMenu", summarize, "This cable is safe to touch We tested it for a week It does not hold up"},
		{"601 bytes", claim + bridge + denial + ".", summarize, claim + bridge + denial + "."},
		{"602 bytes", claim + bridge + denial + "a.", summarize, bridge + denial + "a."},
		{"retraction too long", "The cable is made of copper. It is safe to touch. We checked the facts. That is not true" + strings.Repeat(" today", 60) + ".", summarize, "The cable is made of copper."},
		{"notice between", claim + notice + "That is not true.", summarize, noPassage},
		{"sentence and notice between", claim + "We checked the facts. " + notice + "That is not true.", summarize, noPassage},
	})
	// What is about something else does not make a summary longer.
	for _, rest := range []string{
		"The mouse weighs 100 grams.", "The mouse weighs 100 grams. The river is long.", "The mouse weighs 100 grams. The battery is not included.", "The mouse weighs 100 grams. Shipping is not free.", "The war began in 1939. It ended in 1945.", "We went north for a day. The wrong turn leads south.",
		"The mouse is small. The river is long. That is not true.", "\nShipping\nIt is not free to all regions.", "\nMore stories from this site\nIt is not known why the river rose.", "The mouse comes with a cable. The river does not end with a lake.",
	} {
		checkExcerpts(t, []excerptCase{{rest, two + " " + rest, summarize, two}})
	}
}

// The expected text here does not depend on the package's own clean-up.
func TestExcerptCleansUpText(t *testing.T) {
	checkExcerpts(t, []excerptCase{
		{"lines and tabs", "The  battery \t lasts\r\n84\u2009hours\u00a0here.\r\n", battery, "The battery lasts 84 hours here."},
		{"hidden characters", "Kestrel\u200b\n$\u202e99\n.\x0099\x1b", price, "Kestrel $99 .99"},
		{"price and units", "Basic\n$9\n/month\r\n\r\n$90\n/year\nStart now", price, "Basic $9 /month $90 /year"},
		{"thousands", "$1\n299.00\nStart now", price, "$1 299.00"},
		{"accents and wide spaces", "Le cafe\u0301 “Été”\u3000est ouvert.\u2028Il est très\u00adgrand ici.", summarize, "Le cafe\u0301 “Été” est ouvert. Il est trèsgrand ici."},
		{"bytes that are not text", "The first full\xff sentence here.", summarize, "The first full\ufffd sentence here."},
	})
}

func TestExcerptKeepsTheWholeSentence(t *testing.T) {
	for _, tc := range []struct {
		op    operation
		pages []string
	}{
		{battery, []string{
			"The battery will not reach the advertised approx. 84 hours per charge.",
			"In our test the battery missed the claimed max. 84 hours per charge.",
			"The battery never got near the promised avg. Kestrel figure of 84 hours.",
			"Dr. Lee does not expect the battery to last 84 hours.",
			"The battery does not last the 84 hrs. Kestrel promises.",
			"Outside the U.S. Kestrel does not promise a battery life of 84 hours.",
			"The battery does not last 9.5 hours.",
			"The battery won't last (est. 84 hours) on one charge.",
		}},
		{price, []string{
			"It does not cost approx. $99 in stores.",
			"Do not expect a price of approx. USD 99 from J. Kestrel in stores.",
			"The price is not $99.99 at Kestrel Inc. Stores ask for more.",
		}},
		{summarize, []string{
			"This cable is not rated for more than 5 V. Kestrel sells others.",
			"Do not use this with e.g. Kestrel chargers at home.",
			"1. Do not touch the bare cable.",
		}},
	} {
		for _, page := range tc.pages {
			checkExcerpts(t, []excerptCase{{page, page, tc.op, page}})
			// A line break inside a sentence does not end it either.
			for _, at := range []string{"advertised ", "approx. ", "not ", "the ", "of "} {
				if before, after, ok := strings.Cut(page, at); ok && before != "" {
					broken := before + strings.TrimSpace(at) + "\n" + after
					checkExcerpts(t, []excerptCase{{broken, broken, tc.op, page}})
				}
			}
		}
	}
	checkExcerpts(t, []excerptCase{
		{"decimal and full stop", "It costs $99.99. The case is blue.", price, "It costs $99.99."},
		{"unit without a full stop", "The battery lasts 84h. The case is blue.", battery, "The battery lasts 84h."},
		{"broken before a condition", "This cable is safe to touch only when\nThe power is off.", summarize, "This cable is safe to touch only when The power is off."},
		{"broken before the number", "It is not\n84 volts of current at home.", summarize, "It is not 84 volts of current at home."},
		{"other scripts", "Первое полное предложение здесь. Второе полное предложение здесь. Третье полное предложение здесь.", summarize, "Первое полное предложение здесь. Второе полное предложение здесь."},
	})
}

func TestExcerptBattery(t *testing.T) {
	for _, page := range []string{
		"Enjoy 40-hour battery life.", "The battery lasts 30+ hours.", "The battery lasts ten hours.", "The battery lasts twenty-four hours.", "Battery life: 10 to 12 hours",
		"The battery lasts 84 hours and has a 12-month warranty.", "The battery charges in 2 hours and lasts 84 hours.", "It runs for 9 hours per charge.", "Runtime of 9 hrs", "A full charge gives you 3 days.",
	} {
		checkExcerpts(t, []excerptCase{{page, page, battery, page}})
	}
	for _, page := range []string{
		"Returns within 30 days, free of charge.", "Return the battery within 30 days.", "The battery has a 12-month warranty.", "The battery warranty lasts 12 months.", "Your battery ships in 3 days.",
		"The battery takes 3 hours to charge.", "The battery needs 2 hours to fully charge.", "The battery charges in 2 hours.", "Delivery in 3 days at no extra charge.", "Battery included. 30 day returns.", "Our sale lasts 3 days.", "You have 30 days to return the battery.", "30-day money-back guarantee on the battery.",
	} {
		checkExcerpts(t, []excerptCase{
			{page, page, battery, noBattery},
			{page + " then the fact", page + "\nThe battery lasts 84 hours.", battery, "The battery lasts 84 hours."},
		})
	}
	checkExcerpts(t, []excerptCase{
		{"label", "Weight\n900 g\nBattery life\n84 hours\nReturns\n30 days", battery, "Battery life 84 hours"},
		{"question", "How long does the battery last?\nUp to 84 hours.", battery, "How long does the battery last? Up to 84 hours."},
		{"return label", "Returns\n30 days", battery, noBattery},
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
		{"range of old prices", "Was $120 to $150.", price, noPrice},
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

// A label below a price may belong to that price or to the next one.
func TestExcerptKeepsLabelsBelowThePrice(t *testing.T) {
	for _, page := range []string{
		"Kestrel\n$5\nDelivery\nNow $99", "Kestrel\n$5\nShipping\n$99", "Kestrel\n$5\nShipping\nPrice\n$99", "Kestrel\n$5\nPER ORDER\nShipping\n$99", "Kestrel $5\nDelivery\nNow $99", "Kestrel\n$5\nshipping\n$99",
		"Kestrel\n$120\nOriginal price\n$99\nCurrent price", "Kestrel\n$120\nWas\n$99\nNow", "Kestrel\n$99\nSale price\n$120\nOriginal price", "Kestrel\n$5\nShipping\n$3\nReturns fee\n$99\nPrice", "Kestrel\n$120\n$99\nShipping", "Kestrel\n$5\nShipping to Canada",
	} {
		checkExcerpts(t, []excerptCase{{page, "Menu\n" + page + "\nStart now", price, plain(page)}})
	}
	for _, page := range []string{"$5\nShipping cost", "$5\n99\nDelivery", "$5\n99 shipping", "$120\nOriginal price", "Shipping costs $5. Plus $3 handling."} {
		checkExcerpts(t, []excerptCase{{page, "Menu\n" + page + "\nStart now", price, noPrice}})
	}
	checkExcerpts(t, []excerptCase{
		{"label of the next value", "$99\nShipping\nFree", price, "$99"},
		{"labels above", "Now\n$99\nShipping\n$5", price, "Now $99"},
		{"too many prices", strings.Repeat("$5\nShipping\n", 9), price, noPrice},
	})
}

func TestExcerptKeepsCentsAndTerms(t *testing.T) {
	for _, page := range []string{
		"$9\n99 each", "$9\n99 a month", "$9\n99 monthly", "$9\n99 plus tax", "$9\n99 with Prime", "$9\n99¢\n/month", "$9\n99.", "$1\n299.00", "£9\n99 inc. VAT",
		"The price is $99. Requires a two-year contract.", "It costs $9. Then $19 a month.", "It costs $9. Plus $5 shipping.", "$99\nSubject to a two-year contract",
	} {
		checkExcerpts(t, []excerptCase{{page, page + "\nStart now", price, plain(page)}})
	}
	for _, page := range []string{"$99.99\n25\nreviews", "$99.99\n25", "$99\n25\nReviews", "$99\n128", "$99\n24/7 support", "$99\n24\nhours of support"} {
		amount, _, _ := strings.Cut(page, "\n")
		checkExcerpts(t, []excerptCase{{page, page, price, amount}})
	}
}

// A page may have a price before a very long line. A pattern for what follows a
// value must not read all of it.
func TestExcerptReadsLittleAfterAValue(t *testing.T) {
	for _, pattern := range []*regexp.Regexp{pagePrice.after, pageBattery.after} {
		text := strings.NewReader(strings.Repeat("z", 8192))
		if pattern.FindReaderIndex(text) != nil || text.Len() < 8192-24 {
			t.Errorf("read %d characters for %v", 8192-text.Len(), pattern)
		}
	}
}

func TestExcerptBasics(t *testing.T) {
	long := strings.Repeat("a b ", 74) + "end" // 299 bytes
	checkExcerpts(t, []excerptCase{
		{"300 bytes", long + ".", summarize, long + "."},
		{"301 bytes", long + "s.", summarize, noPassage},
		{"notice", "We use cookies on this website. The price is $99.", price, "The price is $99."},
		{"retraction", "This cable is safe to touch.\nIt is not.\nGloves", summarize, "This cable is safe to touch. It is not."},
		{"abbreviation", "It does not cost approx. $99 in stores.", price, "It does not cost approx. $99 in stores."},
		{"battery", "The battery charges in 2 hours.\nThe battery lasts 84 hours.", battery, "The battery lasts 84 hours."},
		{"correction", "The keyboard costs $99. The case is blue. That is wrong. It costs $199.", price, "The keyboard costs $99. The case is blue. That is wrong. It costs $199."},
		{"labels", "Was\n$120\nNow\n$99\nShipping\n$5", price, "Now $99"},
		{"two bare prices", "Kestrel keyboard\n$120\n$99\nAdd to cart", price, "Kestrel keyboard $120 $99"},
		{"threshold", "Free shipping on orders over $35.\nThe price is $99.", price, "The price is $99."},
	})
}

// A count after a price is no part of the amount, so that price is quoted and
// not the one of the next product.
func TestExcerptTellsACountFromCents(t *testing.T) {
	for _, line := range []string{
		"Kestrel keyboard $99. 30 more in stock.", "Kestrel keyboard: $99.99, 25 more in stock.", "The keyboard costs $99.99. 50 gift cards were given away.", "The price is $99. 30 more are in stock.",
		"Kestrel $99.99 25 more in stock", "Kestrel $99.99 250 more in stock", "Kestrel $99 25 more in stock", "Kestrel $99, 100 more in stock", "Kestrel €99,99 25 more in stock", "Kestrel $99. 24 delivery slots left.",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, line},
			{line + " then another price", line + "\nMouse $20", price, line},
		})
	}
	for _, line := range []string{"$5.\n99 shipping", "$5 99 shipping", "$1 299.00 delivery", "$20 00 off", "$5 99 more for free shipping"} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, noPrice},
			{line + " then the price", line + "\nKestrel $99", price, "Kestrel $99"},
		})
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

// Every sentence depends on the next, so a large page has no passage that is
// short enough. This checks the answer and not how long it takes.
func TestExcerptOfALargePage(t *testing.T) {
	page := strings.Repeat("But that is not true of $99 today. ", 1000)
	if got := excerpt(page, price); got != noPrice {
		t.Errorf("%d bytes", len(got))
	}
	for _, part := range []string{"But that is not true of $99 today. ", "We checked the facts. That is not true. "} {
		if got := excerpt(strings.Repeat(part, 200), summarize); got != noPassage {
			t.Errorf("%q: %d bytes", part, len(got))
		}
	}
}

// A correction counts even after a sentence that says nothing about the value.
func TestExcerptKeepsALaterCorrection(t *testing.T) {
	battery84, price99 := "The battery lasts 84 hours.", "The keyboard costs $99."
	for _, tc := range []struct {
		op    operation
		claim string
		rest  []string // quoted to the end
	}{
		{battery, battery84, []string{
			"We tested it for a week. It never got there.", "We tested it for a week.\nIt never got there.\nIt lasted 14 hours.", "We tested the keyboard. Correction: the battery lasts just 14 hours.",
			"The test took a week. Our unit didn't last that long. Expect 14 hours.", "We tested it for a week. In reality it lasts 14 hours.", "The label says so. That is false. We ran it twice. The battery lasts 14 hours.",
			"Our own test\nIt never got there.",
		}},
		{price, price99, []string{
			"We checked again. That is wrong. It costs $199.", "The case is blue. The price is not $99.", "The case is blue. However, it now costs $120.", "Add to cart\nCorrection\nThe keyboard costs $120.",
			"The case is blue. That offer has ended. The new price is $120.", "It is not. We are sorry. The keyboard costs $120.", "That is wrong. It costs $120. We checked again. That is wrong too. It costs $130.",
			"The case is blue. The keyboard actually costs $120.", "The case is blue. This price is out of date.",
		}},
		{price, "It is not $99.", []string{"It is $120.", "It actually costs $120.", "The price is $120.", "The case is blue. It is $120."}},
		{battery, "The battery does not last 84 hours.", []string{"It lasts 14 hours.", "Just 14 hours."}},
	} {
		for _, rest := range tc.rest {
			page := tc.claim + " " + rest
			checkExcerpts(t, []excerptCase{{page, "Kestrel\n" + page + "\nThe box is made of paper.", tc.op, plain(page)}})
		}
	}
	// What does not take the value back, or replace it, is not quoted.
	for _, rest := range []string{
		"The mouse costs $20.", "It costs $79 in May.", "The case is blue. The mouse costs $20.", "The case is blue. It cost $120 before.", "The case is blue. However, the mouse costs $20.",
		"The case is blue. The battery is not removable.", "The case is blue. Batteries are not included.", "The case is blue. The box is small. It is not.", "The case is blue.\nCommon myths\nShipping", "Add to cart\nIt is not waterproof.",
		"The mouse battery lasts 20 hours.", "The case is blue. The mouse battery lasts 20 hours.", "The case is blue. It charges in 2 hours.",
	} {
		checkExcerpts(t, []excerptCase{
			{"price: " + rest, price99 + " " + rest, price, price99},
			{"battery: " + rest, battery84 + " " + rest, battery, battery84},
		})
	}
	const notice = " We use cookies on this website. "
	long := " The case is " + strings.Repeat("very ", 60) + "blue. "
	checkExcerpts(t, []excerptCase{
		{"another price after a denial", "It is not $99. The mouse costs $20.", price, "It is not $99."},
		{"earlier price after a denial", "It is not $99. It cost $120 before.", price, "It is not $99."},
		{"third price", "It is not $99. It is $120. It is $80 in May.", price, "It is not $99. It is $120."},
		{"shipping after a denial", price99 + " That is wrong. Shipping costs $5.", price, price99 + " That is wrong."},
		{"another battery after a denial", battery84 + " It never got there. The mouse battery lasts 20 hours.", battery, battery84 + " It never got there."},
		{"summary", "The case is made of steel. The case is blue. We looked at it. It is not.", summarize, "The case is made of steel. The case is blue. We looked at it. It is not."},
		{"notice and no correction", price99 + notice + "The mouse costs $20.", price, price99},
		{"price, notice between", price99 + notice + "That is wrong.", price, noPrice},
		{"battery, notice between", battery84 + " We tested it." + notice + "It never got there.", battery, noBattery},
		{"price, notice before the new value", price99 + " That is wrong." + notice + "It costs $120.", price, "It costs $120."},
		{"price, long sentence between", price99 + long + "That is wrong.", price, noPrice},
		{"battery, long sentence between", battery84 + long + "It never got there.", battery, noBattery},
		{"price, long correction", price99 + " We checked. Correction: it costs $120" + strings.Repeat(" today", 60) + ".", price, noPrice},
		{"battery, long correction", battery84 + " We tested it. It never" + strings.Repeat(" ever", 60) + " got there.", battery, noBattery},
		{"long new value", "It is not $99. It is $120" + strings.Repeat(" today", 60) + ".", price, noPrice},
	})
}

func TestExcerptOfManyCorrections(t *testing.T) {
	for _, tc := range []struct{ part, want string }{
		{"It is not $9. It is $8. ", strings.Repeat("It is not $9. It is $8. ", 24) + "It is not $9. It is $8."}, // 599 bytes
		{"Not \xff\xfeso.\n$9.\n", noPrice},
		{"It is $9. We saw. It is not. ", noPrice},
		{"It is not $9 " + strings.Repeat("today ", 1000) + ". ", noPrice},
	} {
		got := excerpt(strings.Repeat(tc.part, 1+3000/len(tc.part)), price)
		if len(got) > 601+len("The page says “”") {
			t.Errorf("%.30q: %d bytes", tc.part, len(got))
		}
		want := tc.want
		if want != noPrice {
			want = "The page says “" + want + "”"
		}
		if got != want {
			t.Errorf("%.30q: %q, want %q", tc.part, got, want)
		}
	}
	// The last of four new values is taken back too.
	four := "It is not $9. It is $8. That is wrong. It is $7. That is wrong. It is $6. That is wrong. It is $5. That is wrong."
	checkExcerpts(t, []excerptCase{{"fourth value taken back", four, price, four}})
}

// More layouts for each rule about labels, cents and conditions.
func TestExcerptPriceLayouts(t *testing.T) {
	for _, tc := range []struct{ page, want string }{
		// The whole run of prices when a label may belong to either side.
		{"Kestrel\n$5\nExpress shipping\n$99\nAdd to cart", "Kestrel $5 Express shipping $99"},
		{"Kestrel\n$5\n99\nShipping\n$99\nAdd to cart", "Kestrel $5 99 Shipping $99"},
		{"Kestrel\n$120\nPreviously\n$99\nAdd to cart", "Kestrel $120 Previously $99"},
		{"Kestrel\n$120\nList price\n$99\nOur price\nAdd to cart", "Kestrel $120 List price $99 Our price"},
		{"Kestrel\n$104\nTotal\n$99\nSubtotal\n$5\nShipping\nAdd to cart", "Kestrel $104 Total $99 Subtotal $5 Shipping"},
		{"Kestrel\n$99\nShipping calculated at checkout\nAdd to cart", "Kestrel $99 Shipping calculated at checkout"},
		{"Kestrel keyboard $99\nShipping\nAdd to cart", "Kestrel keyboard $99 Shipping"},
		{"Kestrel\n$5\nReturns fee\nThe price is $99.", "Kestrel $5 Returns fee The price is $99."},
		// A price with a name of its own after a fee or an old price.
		{"$5\nDelivery\nKestrel\n$99", "Kestrel $99"},
		{"$5\nDelivery\nWas $120\nNow $99", "Now $99"},
		{"Shipping\n$5\nPrice\n$99", "Price $99"},
		{"Shipping costs $5. Or $3 for members. The price is $99.", "The price is $99."},
		// A fee or an old price alone.
		{"Kestrel\n$5\nShipping fee\nAdd to cart", noPrice},
		{"Kestrel\n$5\nDelivery charge\nAdd to cart", noPrice},
		{"Kestrel\n$5 per order\nShipping\nAdd to cart", noPrice},
		{"Kestrel\n$120\nRRP\nAdd to cart", noPrice},
		{"Handling\n$5\nAdd to cart", noPrice},
		{"$1\nShipping\n$2\nHandling\n$3\nA fee\n$4\nDeposit\n$5", noPrice},
		// Labels that say nothing about the price above them.
		{"Kestrel\n$99\nFree shipping\nAdd to cart", "Kestrel $99"},
		{"Kestrel\n$99\nShipping: $5\nAdd to cart", "Kestrel $99"},
		{"Kestrel\n$99\nAdd to cart\nShipping\n$5", "Kestrel $99"},
		{"Price\n$99\nShipping\n$5", "Price $99"},
		// Cents and thousands, and numbers that are neither.
		{"Kestrel\n$9\n99 for members\nAdd to cart", "Kestrel $9 99 for members"},
		{"Kestrel\n$9\n99, billed yearly\nAdd to cart", "Kestrel $9 99, billed yearly"},
		{"Kestrel\n$9\n99 x 4 payments\nAdd to cart", "Kestrel $9 99 x 4 payments"},
		{"Kestrel\n$9\n99 – $19\n99\nAdd to cart", "Kestrel $9 99 – $19 99"},
		{"Kestrel\n€1\n299,00\nAdd to cart", "Kestrel €1 299,00"},
		{"Kestrel\n$1\n299\n00\nAdd to cart", "Kestrel $1 299 00"},
		{"Kestrel\n$12\n500\n/month\nAdd to cart", "Kestrel $12 500 /month"},
		{"It costs $9\n99.\nAdd to cart", "It costs $9 99."},
		{"Kestrel\n$9\n99\n25\nReviews", "Kestrel $9 99"},
		{"Kestrel\n$99.99\n25 reviews", "Kestrel $99.99"},
		{"Kestrel\n$99.99\n24/7 support", "Kestrel $99.99"},
		{"Kestrel\n$99\n25 reviews", "Kestrel $99"},
		{"Kestrel\n$99\n12 months warranty", "Kestrel $99"},
		{"Kestrel\n$99\n10 x 20 cm", "Kestrel $99"},
		{"Kestrel\n$1,299.00\n45\nratings", "Kestrel $1,299.00"},
		{"The price is $99.\n25\nReviews", "The price is $99."},
		// Conditions and later prices, on the same line or the next one.
		{"The price is $99. Requires a two-year contract that renews every year until you cancel it.", "The price is $99. Requires a two-year contract that renews every year until you cancel it."},
		{"The price is $99. For members it is $79.", "The price is $99. For members it is $79."},
		{"Pro plan\n$9/mo for 3 months. Then $19/mo. Cancel anytime.", "Pro plan $9/mo for 3 months. Then $19/mo. Cancel anytime."},
		{"It costs $9. Then you pay $19 a month for as long as you stay with us.", "It costs $9. Then you pay $19 a month for as long as you stay with us."},
		{"The price is $99. If you have any questions, please call us at any time.", "The price is $99."},
		{"Pro\n$99\nContract required\nAdd to cart", "Pro $99 Contract required"},
		{"Pro\n$99\nDown payment\nAdd to cart", "Pro $99 Down payment"},
		{"It costs $9. Then" + strings.Repeat(" later", 60) + " $19 a month.", noPrice},
		{"Kestrel\n$120\nNow $99" + strings.Repeat(" today", 60), noPrice},
	} {
		checkExcerpts(t, []excerptCase{{tc.page, tc.page, price, tc.want}})
	}
}

// However prices and labels are mixed, a quotation is a run of whole lines, and
// a price without a name is not quoted without the label right below it.
func TestExcerptOfMixedPricesAndLabels(t *testing.T) {
	parts := []string{"Kestrel", "$5", "$99", "99", "Shipping", "Delivery charge", "Original price", "Price", "Now $99", "each", "25 reviews", "/month", "Requires a contract", "Add to cart"}
	random := rand.New(rand.NewSource(1))
	quotes := 0
	for range 500 {
		var lines []string
		for range 1 + random.Intn(8) {
			lines = append(lines, parts[random.Intn(len(parts))])
		}
		got := excerpt(strings.Join(lines, "\n"), price)
		if got == noPrice {
			continue
		}
		quotes++
		quote := strings.TrimSuffix(strings.TrimPrefix(got, "The page says “"), "”")
		found := false
		for from := range lines {
			for to := from + 1; to <= len(lines) && !found; to++ {
				found = strings.Join(lines[from:to], " ") == quote
			}
		}
		if !found || len(quote) > maxPagePassage {
			t.Fatalf("%q from %q", got, lines)
		}
		whole := " " + strings.Join(lines, " ") + " "
		if strings.Count(whole, " "+quote+" ") != 1 {
			continue // any of these places may be the quoted one
		}
		for _, label := range []string{"Shipping", "Delivery charge", "Original price"} {
			if (quote == "$5" || quote == "$99" || quote == "Kestrel $5" || quote == "Kestrel $99") && strings.Contains(whole, " "+quote+" "+label+" ") {
				t.Fatalf("%q lost its label in %q", got, lines)
			}
		}
	}
	if quotes < 200 {
		t.Errorf("only %d quotations", quotes)
	}
}

// More counts, and more amounts whose cents or thousands are apart.
func TestExcerptCountLayouts(t *testing.T) {
	for _, page := range []string{
		"Kestrel 99.99 USD, 25 more in stock", "Kestrel 99.99 € 25 more in stock", "Kestrel $1,299.00 25 more in stock", "Kestrel $1 299.00 25 more in stock", "Kestrel $99.5 25 more in stock", "Kestrel $99 99 25 more in stock", "Kestrel 99 dollars. 30 more in stock.", "Kestrel $99.99. 100 more in stock.", "Kestrel $99. 250 more in stock.",
		"Kestrel $99.99 25 million sold", "Kestrel $99. 25 million sold.", "Kestrel $99. 250 million sold.", "Kestrel $99 25 million sold", "Kestrel $99 50 gift cards left", "Kestrel $99. 50 gift cards left.", "Kestrel $99.99 24 delivery slots left", "Kestrel $99.99. 25 off the line today.", "Kestrel $99, 30 off the line today.", "Kestrel $99. 30 more to choose from.", "Kestrel $99. 50 discount codes left.",
		"Kestrel $99\n25\nmore in stock", "Kestrel $99.\n25\nmore in stock", "Kestrel $5 99 25 more in stock",
	} {
		checkExcerpts(t, []excerptCase{
			{page, page, price, plain(page)},
			{page + " then another price", page + "\nMouse $20", price, plain(page)},
		})
	}
	// The count has a line of its own.
	for _, page := range []string{"Kestrel $99.99\n25 more in stock", "Kestrel $99.\n30 more in stock", "Kestrel $99.99\n250 more in stock"} {
		amount, _, _ := strings.Cut(page, "\n")
		checkExcerpts(t, []excerptCase{{page, page + "\nMouse $20", price, amount}})
	}
	for _, page := range []string{
		"$5\n99 shipping", "$5,\n99 shipping", "$5\n.\n99 shipping", "$5\n. 99 shipping", "$5. 99 shipping", "$5, 99 express delivery.", "$5. 99 delivery to Canada", "$1. 299.00 shipping", "$5 .99 shipping", "$5.\n99 for shipping", "5 €\n99 shipping", "USD 5 99 shipping",
		"$1\n299\n00 shipping", "$1\n299.00 shipping", "$1 299 delivery", "$1,299 99 delivery", "$1 299.00 off", "$1 000 gift cards", "$50 00 gift cards", "$5 99 off", "$20.\n50 off", "$20 OFF", "$19.99 off", "$5.99 shipping", "$5.99 more for free shipping", "$5.\n99\nmore for free shipping", "$5 99 more than the mouse", "$12 500 million in sales", "$120 00 before.",
	} {
		checkExcerpts(t, []excerptCase{
			{page, page, price, noPrice},
			{page + " then the price", page + "\nKestrel $99", price, "Kestrel $99"},
		})
	}
}

// What follows an amount is read up to the number and the words that matter,
// however many numbers there are.
func TestExcerptReadsFewNumbersAfterAnAmount(t *testing.T) {
	for _, pattern := range []*regexp.Regexp{pagePrice.after, pageNumberNext, pageNewClause, pageNextNumber, pageCount, pageCountedThings, pageCentsOnly, pageCentsOrCount, pageMoreStock} {
		for _, part := range []string{" 25", ". 25", " 250.00", "z", " more at our z", " more for z", " off z", " shipping z"} {
			text := strings.NewReader(part + strings.Repeat(part[len(part)-1:], 64) + strings.Repeat(part, 4096))
			size := text.Len()
			pattern.FindReaderIndex(text)
			if read := size - text.Len(); read > 64 {
				t.Errorf("read %d characters of %q for %v", read, part, pattern)
			}
		}
	}
}

// The first statement after a notice may deny something and still say what that
// is. One that leaves it to the text above the notice is not quoted.
func TestExcerptAfterANotice(t *testing.T) {
	const cookies, mail = "We use cookies on this website.\n", "Subscribe to our weekly mail.\n"
	const claim, end = "This cable is safe to touch.\n", "The box is made of paper."
	for _, page := range []string{
		"The idea that fish never sleep is a common myth. Fish do rest at night.", "Nobody knows who wrote this book.", "The store has never been this busy. Sales rose by half in May.",
		"The belief that the earth is flat is wrong. It is round.", "It is a common myth that fish never sleep. Fish do rest at night.", "It isn't true that the lake is deep. A child can stand in it.", "The story of Atlantis is a myth.", "This store has never been this busy. Sales rose by half in May.",
		"Many old maps are wrong. This one is from 1820.", "However, no one knows who built that bridge.", "The store says it has never been this busy.", "We have never seen a winter like this one.", "The line has never been this long.",
		"Historians say the story of Atlantis is a myth.", "Everything you know about sharks is wrong.", "The idea that these fish never sleep is a myth.", "Some old maps of the city are wrong.", "Both maps of the lake are wrong.",
	} {
		checkExcerpts(t, []excerptCase{
			{"cookies: " + page, cookies + page, summarize, page},
			{"mail: " + page, mail + page + "\nMenu", summarize, page},
			{"no notice: " + page, page, summarize, page},
		})
	}
	for _, denial := range []string{
		"That is not true.", "But that is not true at all.", "It is not.", "This is false.", "This isn't correct.", "Not true at all.", "Completely and utterly false.", "Not the case at all.", "None of it was ever true.", "Nothing about this is true.",
		"This claim is false.", "The advice is dangerously wrong for most cables.", "The label isn't correct.", "The claim that was made above is false.", "The claim that it is safe is wrong.", "The claim of the seller is false.", "Nobody should believe that claim.", "Nobody should believe this story.", "Nobody can trust it.",
		"We checked the facts, and it is wrong.", "Experts say that is not true.", "It is not true that it is safe.", "We were wrong about the cable.", "That offer has ended.", "Do not believe this.",
		"The above is not true.", "None of the above is true.", "The previous sentence is false.", "Claims like that are false.", "Every one of these claims is false.", "What we said about the cable is not true.", "Neither statement is correct.",
		"Experts say the claim is false.", "Doctors say the advice is wrong.", "All of that is false.", "Most of it is untrue.", "Both are completely false.", "Everything you just read is wrong.", "Sorry, the report was wrong.", "It is a myth that this works.", "The claim that these help is false.",
		"Kestrel now admits the label is wrong.", "An earlier version of the article was wrong.", "Everything we told you was wrong.", "Some of this is outdated.", "It turns out the whole story was a hoax.", "The news was wrong.",
	} {
		checkExcerpts(t, []excerptCase{
			{"alone: " + denial, cookies + denial, summarize, noPassage},
			{"after a claim: " + denial, claim + cookies + denial, summarize, noPassage},
			{"before a fact: " + denial, claim + mail + denial + "\nMenu\n" + end, summarize, end},
			{"too long: " + denial, claim + cookies + strings.TrimRight(denial, ".") + ", as we" + strings.Repeat(" really", 45) + " know, and that is not true.", summarize, noPassage},
			{"no notice: " + denial, claim + "We checked the facts. " + denial, summarize, strings.TrimSpace(claim) + " We checked the facts. " + denial},
		})
	}
	const opening = "The idea that fish never sleep is a common myth"
	long := opening + strings.Repeat(" today", 42) // 299 bytes
	checkExcerpts(t, []excerptCase{
		{"300 bytes", cookies + long + ".", summarize, long + "."},
		{"301 bytes", cookies + long + "s. Fish do rest at night.", summarize, noPassage},
		{"short", cookies + "Kestrel is wrong. However, the lake is deep in the north.", summarize, noPassage},
		{"taken back in turn", cookies + opening + ". We checked the facts. That is not true. " + end, summarize, opening + ". We checked the facts. That is not true."},
		{"taken back after another notice", cookies + opening + ".\n" + mail + "That is not true.", summarize, noPassage},
		{"about the claim above", claim + cookies + "The idea that this cable is safe is a common myth.", summarize, "The idea that this cable is safe is a common myth."},
	})
}

// A legal footer is neither what the page says nor takes that back, unless the
// page is about copying.
func TestExcerptLeavesOutALegalFooter(t *testing.T) {
	const museum, door, mail, cookies = "The museum opens at nine every day.", " Tickets are sold at the door.", "\nSubscribe to our weekly mail.\n", "\nAccept cookies\n"
	for _, footer := range []string{
		"Do not reproduce this content.", "No part of it may be used without permission. You cannot copy this.", "You may not copy or redistribute these photos without written consent.", "No part of this website may be reproduced in any form.", "Our articles can't be copied or republished.", "Please don't copy any part of this page.",
	} {
		for _, between := range []string{mail, cookies} {
			checkExcerpts(t, []excerptCase{
				{"one: " + footer, museum + between + footer, summarize, museum},
				{"two: " + footer, museum + door + between + footer, summarize, museum + door},
				{"above: " + footer, strings.TrimSpace(between) + "\n" + footer + "\n" + museum, summarize, museum},
				{"taken back later: " + footer, museum + between + footer + cookies + "That is not true.", summarize, noPassage},
			})
			if got := excerpt(museum+between+footer+" That is not true.", summarize); strings.Contains(got, "museum") {
				t.Errorf("%q lost its denial", got)
			}
		}
	}
	for _, page := range []string{ // the first sentence is not quoted without the last one
		"You may copy this article freely.\nAccept cookies\nDo not reproduce this content.", "Anyone can use these photos for free.\nAccept cookies\nDo not reproduce this content.", "These photos are free.\nAccept cookies\nDo not reproduce these photos.", "You can copy this key at home.\nAccept cookies\nYou cannot copy this.",
	} {
		checkExcerpts(t, []excerptCase{{page, page, summarize, noPassage}})
	}
	checkExcerpts(t, []excerptCase{
		{"no notice", museum + "\nDo not reproduce this content.", summarize, museum + " Do not reproduce this content."},
		{"taken back, no notice", museum + " Do not reproduce this content. That is not true.", summarize, museum + " Do not reproduce this content. That is not true."},
		{"contrast", museum + " Do not reproduce this content. However, that has changed.", summarize, museum + " Do not reproduce this content. However, that has changed."},
		{"about its subject", "Visitors may walk in the lab at night. No part of it may be used without permission.", summarize, "Visitors may walk in the lab at night. No part of it may be used without permission."},
		{"about copying", "Do not copy this article. You may copy the photos.", summarize, "Do not copy this article. You may copy the photos."},
		{"another denial", museum + mail + "Nobody may enter without permission. It is a rule.", summarize, museum},
		{"only a footer", "Do not reproduce this content.", summarize, noPassage},
	})
}

// A number after an amount and a stop is the cents of a fee, a saving or an old
// price when the words after it say so.
func TestExcerptTellsCentsFromACountOnTheSameLine(t *testing.T) {
	for _, line := range []string{
		"$5. 99 off", "$5, 99 off", "Get $5 . 99 off today", "$199. 99 off", "$5. 99 off the list price", "$5. 99 coupon", "$5. 99 discount code", "$5. 99 credit", "$5. 99 cashback", "$5 . 99 minimum", "$20. 95 gift card", "$1, 299 off", "$99 . 20 off", "$20. 25 off", "$99.\n20 off",
		"$5. 99 shipping on all orders", "$5. 99 shipping in the US", "$5. 99 shipping within Canada", "$25. 10 shipping on all orders", "$5. 99 shipping this week", "$5. 99 delivery with Prime", "$1, 299 shipping on all orders", "5 €. 99 shipping on all orders", "€5, 99 express shipping worldwide", "$5. 99 return fee",
		"$119. 99 list price", "$120. 50 MSRP", "$120. 99 previously.", "$120. 99 last week.", "$5. 99 million raised", "$5 99 million raised", "$99 25 million in sales",
		"Add $5. 99 more for free shipping", "Add $25. 10 more for free shipping", "$5. 99 more to get free delivery", "$5 99 more gets you free shipping", "Only $5 99 more unlocks free shipping", "$5. 99 more than the mouse", "$5. 99 more on orders under $35", "$5 99 more at our Boston store",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, noPrice},
			{line + " then the price", line + "\nKestrel keyboard $99", price, "Kestrel keyboard $99"},
			{line + " and a sentence", "Kestrel\n\n" + line + "\nThe price is $79 a month. Requires a two-year contract.", price, "The price is $79 a month. Requires a two-year contract."},
		})
	}
	for _, line := range []string{
		"$99. 30 more in stock.", "Kestrel $99. 30 more in stock with free shipping.", "Kestrel $5. 99 more in stock.", "Kestrel $20. 99 gift cards left.", "Kestrel $5. 99 delivery slots left.", "Kestrel $5. 99 discount codes left.", "Kestrel $5. 99 off the line today.", "Kestrel $99. 30 shipping today.", "Kestrel $99. 20 off with code.", "Kestrel ninety-nine dollars. 20 off with code.",
		"Kestrel keyboard $99 30 more on the way", "Kestrel keyboard $99 30 more at our Boston store", "Get the\n2-pack for $99. 24 delivery slots left.", "Get the\n2-pack for $99. 30 more in stock.", "Kestrel $99. 25 million sold.", "Kestrel $5. 99 off-white keyboards left.", "Kestrel $99. 24 delivery slots left for\n3 days.",
		// Cents, units, conditions and corrections stay with the price.
		"Kestrel $9. 99 per month", "Kestrel $9. 99 a month with a two-year contract", "Kestrel $5. 99", "Kestrel $99. 30 more in stock. Requires a two-year contract.", "Kestrel $99. 30 more in stock. That is wrong. It costs $199.", "It does not cost $99. 30 more in stock.",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, plain(line)},
			{line + " then another price", line + "\nMouse $20", price, plain(line)},
		})
	}
	// Only a line break next to the amount puts its cents on another line.
	checkExcerpts(t, []excerptCase{
		{"break next to the amount", "Get the\n2-pack with $5.\n99 shipping today\nMouse $20", price, "Mouse $20"},
		{"break next to the amount in a later sentence", "Is it in stock? Kestrel $99.\n20 off\nMouse $20", price, "Mouse $20"},
		{"break in the sentence before", "Is the\n2-pack in stock? Kestrel $99. 24 delivery slots left.", price, "Is the 2-pack in stock? Kestrel $99. 24 delivery slots left."},
	})
}

// A page that allows or asks for something is not quoted without the copying
// rule after it. With a notice between them neither is quoted.
func TestExcerptKeepsALimitWithAPermission(t *testing.T) {
	const cookies, end = "Accept cookies", "The box is made of paper."
	for _, tc := range []struct{ claim, rule string }{
		{"Everyone can share this page.", "Do not republish this article."},
		{"Feel free to share our stories.", "Do not republish our photos without permission."},
		{"Download any picture you like.", "Do not redistribute our images."},
		{"Students may print the worksheets.", "Do not distribute this material."},
		{"Embed our videos on your own site.", "Do not repost the articles."},
		{"Write the essay in your own words.", "Do not copy the text."},
		{"Open the file in an editor.", "Do not copy the text without its heading."},
		{"Hang the pictures in any classroom.", "Our images may not be reproduced."},
		{"These videos are there for all to enjoy and to borrow.", "No part of this website may be reproduced in any form."},
		{"This weekend, take a picture home.", "Do not distribute our images."},
		{"In May open the file in an editor.", "Do not copy the text."},
		{"Take what is left on the shelf.", "Do not copy the text."},
		{"The files are ready; open one in an editor.", "Do not copy the text."},
		{"We encourage teachers to hand out the stories.", "Please do not republish our articles."},
		{"Visitors may share our pictures.", "Do not copy this text. Do not repost our images."},
	} {
		page := tc.claim + " " + tc.rule
		checkExcerpts(t, []excerptCase{
			{"same line: " + page, page, summarize, page},
			{"own lines: " + page, tc.claim + "\n" + tc.rule + "\nMenu", summarize, page},
			{"notice: " + page, tc.claim + "\n" + cookies + "\n" + tc.rule, summarize, noPassage},
			{"notice and a fact: " + page, tc.claim + "\n" + cookies + "\n" + tc.rule + "\nMenu\n" + end, summarize, end},
		})
	}
	checkExcerpts(t, []excerptCase{
		{"after a fact", "The gallery opens at nine. Visitors may share our pictures. Do not repost our images without permission.", summarize, "The gallery opens at nine. Visitors may share our pictures. Do not repost our images without permission."},
		{"before a fact", "Visitors may share our pictures. The gallery opens at nine. Do not repost our images without permission.", summarize, "Visitors may share our pictures. The gallery opens at nine. Do not repost our images without permission."},
		{"before a fact, notice", "Visitors may share our pictures. The gallery opens at nine.\nAccept cookies\nDo not repost our images without permission.", summarize, "The gallery opens at nine."},
		{"after a fact, notice", "The gallery opens at nine. Visitors may share our pictures.\nAccept cookies\nDo not repost our images without permission.", summarize, "The gallery opens at nine."},
		{"after a fact, notice and denial", "The gallery opens at nine. Visitors may share our pictures.\nAccept cookies\nDo not repost our images. That is not true.", summarize, noPassage},
		{"rest of the instructions", "Open the file in an editor. Do not copy the text without its heading. Save it again.", summarize, "Open the file in an editor. Do not copy the text without its heading. Save it again."},
		{"rule first", "Do not repost our images without permission. Visitors may share our pictures.", summarize, "Do not repost our images without permission. Visitors may share our pictures."},
		{"no full stops", "Open the file in an editor\nDo not copy the text\nMenu", summarize, "Open the file in an editor Do not copy the text"},
		{"no full stops, notice", "Open the file in an editor\nAccept cookies\nDo not copy the text", summarize, noPassage},
	})
	// A plain statement has no such limit, but only a notice shows that the rule is
	// not about it.
	for _, fact := range []string{
		"The museum opens at nine every day.", "Tickets are sold at the door.", "Many old maps are wrong. This one is from 1820.", "Sales have doubled since the store moved. It was busy in May.", "It rained for a week; the river rose.", "In 1820 the river froze for a month.", "Kestrel makes keyboards in Oslo.",
	} {
		for _, rule := range []string{"Do not reproduce this content.", "Do not repost our images without permission.", "No part of this website may be reproduced in any form."} {
			for _, between := range []string{" ", "\n", "\nAccept cookies\n", "\nShare this page\nAccept cookies\n", "\nMore stories from this site\nAccept cookies\n", "\nAccept cookies\n© 2024 Kestrel Museum. All rights reserved.\n"} {
				want := fact
				if strings.TrimSpace(between) == "" {
					want += " " + rule
				}
				checkExcerpts(t, []excerptCase{{fact + between + rule, fact + between + rule, summarize, want}})
			}
		}
	}
}

// Whatever a statement sounds like, it keeps the copying rule right after it.
// With a notice between them, one that may let people have or use something is
// not quoted, and one that tells of something else is.
func TestExcerptKeepsARuleWithTheStatementAboveIt(t *testing.T) {
	const cookies, end = "\nAccept cookies\n", "The box is made of paper."
	rules := []string{"Do not distribute this material.", "No part of this website may be reproduced in any form.", "Do not republish our photos.", "Do not reproduce this content.", "Do not republish this article."}
	offers := []string{
		"The worksheets are available for classroom use.", "The worksheets are available for commercial use.", "It is legal to hand out the pictures.", "The recipe is there to be passed on.", "All of our stories are open to every school.",
		"It is available to schools.", "They are open to all schools.", "The archive gives open access to its stories.", "The right to pass on the recipe belongs to every reader.", "It belongs to the public.", "There is no charge for the worksheets.", "The pictures have no copyright.", "Schools legally hand out the pictures.",
		"These are meant for schools.", "All of the photos are public.", "We provide these for teachers.", "The commercial use of the pictures is common.", "The library lends its pictures to schools.", "The posters are ready to hang in a classroom.", "The pictures circulate freely.", "The photos are to be shared.", "It is for any teacher who asks.",
	}
	facts := []string{
		"The museum is open from nine to five.", "The museum opens to the public at nine.", "The legal case lasted a year.", "The law was passed on Monday.", "He passed away in 1820.", "The use of salt fell by half.", "The house belongs to the city.", "The story begins in a small town.", "The photo shows a lake at night.", "The picture was painted in 1820.",
		"The town has no school.", "The mill was used to grind corn.", "They moved to Oslo in 1920.", "It was the largest ship of its day.", "The idea that fish never sleep is a common myth.", "The street was named after a public servant.",
	}
	for n, claim := range append(offers, facts...) {
		apart := claim
		if n < len(offers) {
			apart = noPassage
		}
		for _, rule := range rules {
			page := claim + " " + rule
			checkExcerpts(t, []excerptCase{
				{"same line: " + page, page, summarize, page},
				{"own lines: " + page, claim + "\n" + rule + "\nMenu", summarize, page},
				{"heading: " + page, claim + "\nMore stories\n" + rule, summarize, claim + " More stories " + rule},
				{"notice: " + page, claim + cookies + rule, summarize, apart},
				{"heading and notice: " + page, claim + "\nMore stories" + cookies + "Menu\n" + rule, summarize, apart},
			})
		}
	}
	long := "The museum opens at nine" + strings.Repeat(" today", 50) + ". "
	checkExcerpts(t, []excerptCase{
		{"after a fact", facts[0] + " " + offers[0] + " " + rules[0], summarize, facts[0] + " " + offers[0] + " " + rules[0]},
		{"two facts later", offers[0] + " " + facts[0] + " " + end + " " + rules[0], summarize, offers[0] + " " + facts[0] + " " + end + " " + rules[0]},
		{"two facts later, notice", offers[0] + " " + facts[0] + " " + end + cookies + rules[0], summarize, facts[0] + " " + end},
		{"another rule after a notice", offers[0] + " " + rules[0] + cookies + rules[1], summarize, noPassage},
		{"copyright line", offers[0] + cookies + "© 2024 Kestrel Museum. All rights reserved.\n" + rules[0], summarize, "© 2024 Kestrel Museum. All rights reserved. " + rules[0]},
		{"rule without its statement", long + rules[0], summarize, noPassage},
		{"rule without its statement, then a fact", long + rules[0] + " " + end, summarize, end},
		{"about copying", "Copying\nDo not copy our text without quotation marks. Name the source.", summarize, "Do not copy our text without quotation marks. Name the source."},
		{"footer below a heading", "Menu\n" + rules[0] + " " + rules[1], summarize, noPassage},
	})
}

// A denial after a notice may put words before, after or inside what it says.
func TestExcerptHoldsBackADanglingDenial(t *testing.T) {
	const claim, cookies = "This cable is safe to touch.", "\nAccept cookies\n"
	for _, denial := range []string{
		"This, however, is false.", "This statement, however, is false.", "This one is false.", "Readers have told us it's not true.", "As it turns out, not true.",
		"This, we now know, is false.", "This – it turns out – is false.", "This (it turns out) is false.", "The claim is, sadly, false.", "Experts say the claim, however, is false.", "This one, however, isn't true.", "The first one is wrong.", "The latter is not true.", "As it turns out, false.", "In our tests, completely false.", "Sorry, but not true.",
		"Two engineers told the paper that it is false.", "Our testers report it's false.", "We have learned this is not true.", "Turns out it's false.",
	} {
		checkExcerpts(t, []excerptCase{
			{"notice: " + denial, claim + cookies + denial, summarize, noPassage},
			{"no notice: " + denial, claim + " " + denial, summarize, claim + " " + denial},
		})
	}
	for _, opening := range []string{
		"This one is from 1820.", "This one-room school has never been this busy.", "The northern part of the old map is wrong.", "The first part of the trail has never been this busy.", "The idea, however, that fish sleep is wrong.", "The story of Atlantis, however, is a myth.", "This store, however, has never been this busy.",
		"As it turns out, the lake is not deep.", "According to the museum, the old map is wrong.", "The guide told us the story of Atlantis is a myth.", "Readers told us sharks never sleep.", "The old map was torn, not wrong.", "The museum's false ceiling fell in May.",
	} {
		checkExcerpts(t, []excerptCase{{opening, cookies + opening, summarize, opening}})
	}
}

// "You cannot copy this." after a notice may be about the text above it. It is a
// footer only next to a rule that says so.
func TestExcerptHoldsBackAClaimBeforeAnUnclearRule(t *testing.T) {
	const cookies, end = "\nAccept cookies\n", "The box is made of paper."
	claims := []string{"The experiment shows that cold fusion works.", "Any locksmith can make this key.", "Everyone may download this song.", "Feel free to share our photos.", "You can print this recipe at home.", "The museum opens at nine every day."}
	for _, claim := range claims {
		for _, rule := range []string{
			"You cannot reproduce it.", "You cannot duplicate it.", "You may not redistribute it.", "Do not repost this.", "No part of it may be used without permission.", "You cannot reproduce it. Do not copy this.", "You cannot reproduce it. Do not copy this article.",
		} {
			checkExcerpts(t, []excerptCase{
				{claim + " " + rule, claim + cookies + rule, summarize, noPassage},
				{claim + " " + rule + " Then a fact", claim + cookies + rule + "\nMenu\n" + end, summarize, end},
				{claim + " " + rule + " No notice", claim + " " + rule, summarize, claim + " " + rule},
			})
		}
	}
	for _, footer := range []string{"No part of it may be used without permission. You cannot copy this.", "Do not reproduce this content. You may not redistribute it.", "Our articles can't be copied. Do not repost this. You cannot duplicate it."} {
		checkExcerpts(t, []excerptCase{{footer, claims[5] + cookies + footer, summarize, claims[5]}})
	}
}

// Shipping supplies that are left are a count. A fee is still not the price.
func TestExcerptTellsShippingSuppliesFromAFee(t *testing.T) {
	for _, line := range []string{
		"Kestrel $20. 25 shipping crates left.", "Kestrel $20. 25 shipping containers left.", "Kestrel $20. 25 shipping boxes left.", "Kestrel $5. 99 delivery pallets remaining", "Kestrel €20. 25 shipping cartons are in stock.", "Kestrel $99. 25 shipping crates left.",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, line},
			{line + " then another price", line + "\nMouse $20", price, line},
		})
	}
	for _, line := range []string{
		"$20. 25 shipping", "$20. 25 shipping crate fee", "$20. 25 shipping container deposit", "$20. 25 shipping charges left to pay", "$20. 25 shipping credit left", "$20. 25 shipping for crates", "$20. 25 shipping crates", "$20.\n25 shipping crates left", "$5. 99 shipping kits available", "$20. 25 shipping on containers left at the door",
	} {
		checkExcerpts(t, []excerptCase{
			{line, line, price, noPrice},
			{line + " then the price", line + "\nKestrel $99", price, "Kestrel $99"},
		})
	}
}

// "The claim that we made is wrong." after a notice does not say what the claim
// is. "The claim that we use half of our brain is wrong." does.
func TestExcerptHoldsBackAClaimSomebodyMade(t *testing.T) {
	const claim, cookies = "This cable is safe to touch.", "\nAccept cookies\n"
	for _, denial := range []string{
		"The claim that we made is wrong.", "The claim that I made is wrong.", "The claim that you read is wrong.", "The claim we made is wrong.", "The claims that we've made here are false.", "The claim that I once made in a talk about cables is wrong.", "The story that you were told is a myth.",
		"The advice that we gave you last week is wrong.", "The claim that we made two years ago about the cable is false.", "The report that you just saw, however, is misleading.", "Sadly, the statement that we published was not true.", "Experts say the claim that we made is wrong.", "The idea that you had is wrong.",
		"The claim that we are making is false.", "The claim that we made this week is wrong.", "The story that you were told about the cable is a myth.", "The statement that we made to the press is false.", "The story that you read in the paper is wrong.", "The claims that you see here are false.",
		"The claim that we made isn't true.", "The claims that you read aren’t true.", "The claim that I made simply isn't correct.", "The claim we made just wasn’t true.", "The claim that we made cannot be true.", "The claim that we made turns out to be false.", "The claim that you may have read is wrong.", "The claim that you might have seen online isn't true.",
	} {
		checkExcerpts(t, []excerptCase{
			{"alone: " + denial, "Accept cookies\n" + denial, summarize, noPassage},
			{"after a claim: " + denial, claim + cookies + denial, summarize, noPassage},
			{"no notice: " + denial, claim + " " + denial, summarize, claim + " " + denial},
		})
	}
	for _, opening := range []string{
		"The claim that fish never sleep is wrong.", "The claim that we never sleep is wrong.", "The idea that we use only ten percent of our brain is a myth.", "The claim that you lose most heat through your head is false.", "The claim that I never sleep is wrong.",
		"The claim that we made our own cables is false.", "The story that you saw a ghost is a myth.", "The idea that we had four legs is wrong.", "The idea that we used to live in caves is a myth.", "The claim that we had to close is false.", "The claim that we made at least one million is false.",
		"The claim that we made about $5 million is false.", "The idea that we were made for each other is a myth.", "The claim that we made and sold cables is false.", "The claim that we made this film is wrong.", "The claim that we were told to leave is false.", "The idea that we see in black and white is a myth.",
		"The claim that we made our own cables isn't true.", "The idea that we had four legs simply isn’t true.", "The claim that we made nearly five million cannot be true.", "The idea that you may have two hearts is wrong.", "The claim that we may have made a profit is false.", "The claim that we made online sales is false.",
	} {
		checkExcerpts(t, []excerptCase{{opening, "Accept cookies\n" + opening, summarize, opening}, {"no notice: " + opening, opening, summarize, opening}})
	}
}

// A copying rule limits all that is about copying within the sentences it looks
// at, not only the last three.
func TestExcerptKeepsALimitWithAnEarlierPermission(t *testing.T) {
	const rule = "Do not reproduce this content."
	facts := []string{"The museum opens at nine.", "Tickets are sold at the door.", "The river is long.", "The case is blue.", "Kestrel makes keyboards in Oslo.", "The lake is deep.", "The mill is old."}
	for _, claim := range []string{"You may copy this article freely.", "This article is in the public domain.", "The content is free.", "You may share this article freely.", "Feel free to print these pages.", "Our photos can be downloaded."} {
		for n := range 7 {
			between := strings.Join(facts[:n], " ")
			page := strings.TrimSpace(claim+" "+between) + " " + rule
			want := noPassage
			if n > 0 {
				want = strings.Join(facts[:min(n, 2)], " ")
			}
			first := want
			if n < 3 { // the last fact comes with the rule right after it
				first += " " + rule
			}
			checkExcerpts(t, []excerptCase{
				{"no notice: " + page, page, summarize, page},
				{"notice: " + page, claim + "\n" + between + "\nAccept cookies\n" + rule, summarize, want},
				{"notice first: " + page, claim + "\nAccept cookies\n" + between + "\n" + rule, summarize, first},
			}[:2+min(n, 1)])
		}
	}
	const claim, form = "You may copy this article freely.", "No part of this website may be reproduced in any form without permission."
	all := strings.Join(facts, " ")
	checkExcerpts(t, []excerptCase{
		{"eight sentences above", claim + " " + all + " " + rule, summarize, claim + " " + all + " " + rule},
		{"nine sentences above", claim + " " + all + "\nAccept cookies\n" + rule, summarize, claim + " " + facts[0]},
		{"related sentence in between", claim + " " + strings.Join(facts[:3], " ") + " The content is new.\nAccept cookies\n" + rule, summarize, facts[0] + " " + facts[1]},
		{"too long to quote", claim + " " + strings.Join(facts[:3], " ") + " The river" + strings.Repeat(" today", 45) + ". The lake" + strings.Repeat(" today", 45) + ". " + rule, summarize, facts[0] + " " + facts[1]},
		{"nothing about copying", all + "\nAccept cookies\n" + rule, summarize, facts[0] + " " + facts[1]},
		{"a request far above", "Take one of them home. " + strings.Join(facts[:3], " ") + "\nAccept cookies\n" + rule, summarize, "Take one of them home. " + facts[0]},
		{"a request far above with a word in common", "Keep the photos you like best. " + strings.Join(facts[:4], " ") + "\nAccept cookies\nDo not repost our photos.", summarize, facts[0] + " " + facts[1]},
		{"a statement far above with a word in common", "The mill is part of the old town. " + strings.Join(facts[:4], " ") + "\nAccept cookies\n" + form, summarize, "The mill is part of the old town. " + facts[0]},
		{"the same without a notice", "The mill is part of the old town. " + strings.Join(facts[:4], " ") + " " + form, summarize, "The mill is part of the old town. " + facts[0]},
		{"sharing something else far above", "Visitors can share a table at noon. " + strings.Join(facts[:3], " ") + "\nAccept cookies\n" + rule, summarize, "Visitors can share a table at noon. " + facts[0]},
	})
}

// A copying rule after a notice may also take back what is above the notice. An
// ordinary one does not, and neither does one that names another claim.
func TestExcerptFindsACorrectionInACopyingRule(t *testing.T) {
	const museum, door, cookies = "The museum opens at nine every day.", "Tickets are sold at the door.", "\nAccept cookies\n"
	for _, rule := range []string{
		"Do not reproduce this content without noting that the claim is false.", "Do not reproduce this content without noting that it is false.", "Do not reproduce this content without saying that it isn't true.", "Do not copy this article in any form without noting that the claim that we made is wrong.",
		"No part of this website may be reproduced in any form without the warning that this is outdated.", "Our articles can't be copied without a note: the claim is false.", "Do not repost this page elsewhere, since the claim is false.", "Do not copy this text without the correction that it is inaccurate.", "Do not repost this article without noting that the offer is no longer true.",
		"Do not reproduce this content without noting it is false.", "Do not reproduce this content without a clear and visible note saying it's wrong.", "Do not reproduce this content in any form without the note “This is false.”", "Do not repost this page without the label ‘Not true’.", "Do not copy this text without a note: not true.",
		"Do not reproduce this content without stating that the claim that we made isn't true.", "Do not reproduce this content without stating the claim we made simply isn’t true.", "Do not copy this text without saying that’s false.", "Do not copy this text without noting the claim about the cable is false.", "Do not copy this text without adding everything we said was wrong.",
	} {
		checkExcerpts(t, []excerptCase{
			{"notice: " + rule, museum + cookies + rule, summarize, noPassage},
			{"notice and a sentence: " + rule, museum + cookies + door + " " + rule, summarize, door + " " + rule},
			{"notice and a line: " + rule, museum + cookies + door + "\n" + rule, summarize, door + " " + rule},
			{"another rule: " + rule, museum + cookies + "Do not reproduce this content.\n" + rule, summarize, noPassage},
			{"then a fact: " + rule, museum + cookies + rule + "\nMenu\n" + door, summarize, door},
			{"no notice: " + rule, museum + " " + rule, summarize, museum + " " + rule},
		})
	}
	for _, rule := range []string{
		"Do not reproduce this content.", "Do not reproduce this content without permission.", "Do not reproduce this content in any way that is misleading.", "Do not copy this article in any false or misleading context.", "Do not reproduce this content in any form, nor sell this content.", "Do not reproduce this content in any form, nor any part of this article.", "Do not repost this page without permission, and never remove this notice.",
		"Do not reproduce this content without noting that the story of Atlantis is a myth.", "Do not copy this text without checking that it is correct.", "No part of this website may be reproduced in any form without written consent.",
		"Do not reproduce this content without noting the story of Atlantis is a myth.", "Do not copy this text without the note “The story of Atlantis is a myth.”", "Do not copy this text without the note that the story of Atlantis is a myth.", "Do not copy this text without noting the claim that we made our own cables isn't true.",
		"Do not copy this text without permission in any way that makes it misleading.", "Do not copy this text in any advertising that is misleading.", "Do not copy this text without checking whether it is outdated.", "Do not copy this text without checking for anything that is misleading.",
	} {
		checkExcerpts(t, []excerptCase{
			{"neutral: " + rule, museum + cookies + rule, summarize, museum},
			{"neutral, sentence: " + rule, museum + cookies + door + " " + rule, summarize, museum},
			{"neutral, opening: " + rule, "Accept cookies\nThe claim that fish never sleep is wrong." + cookies + rule, summarize, "The claim that fish never sleep is wrong."},
		})
	}
}

// What takes back a sentence that is left out, because its rule is out of reach
// or it is a rule itself, is left out too. What says it all is quoted.
func TestExcerptHoldsBackADenialOfWhatItLeftOut(t *testing.T) {
	const permission, rule, door, cookies = "You may copy this article freely.", "Do not reproduce this content.", "Tickets are sold at the door.", "\nAccept cookies\n"
	const end = "\nMenu\n" + door + cookies + rule
	check := func(text, want string) {
		checkExcerpts(t, []excerptCase{
			{"permission: " + text, permission + "\n" + text + end, summarize, want},
			{"permission and heading: " + text, permission + "\nMore stories\n" + text + end, summarize, want},
			{"rule: " + text, permission + cookies + rule + " " + text + end, summarize, want},
			{"footer and price: " + text, rule + "\nKestrel keyboard $99\n" + text + end, summarize, want},
			{"intact: " + text, permission + " " + text + " " + rule, summarize, permission + " " + text + " " + rule},
		})
	}
	for _, denial := range []string{"The claim that we made isn't true.", "This claim is false.", "It does not cover the photos.", "We made a mistake.", "The claim that we made isn't true. It does not cover the photos."} {
		check(denial, door)
	}
	for _, opening := range []string{"The claim that fish never sleep isn't true.", "The museum does not open on Mondays.", "This museum does not open on Mondays.", "Many old maps are wrong.", "It is a common myth that fish never sleep."} {
		check(opening, opening)
	}
	checkExcerpts(t, []excerptCase{{"rule first", "Accept cookies\nWas $120\nYou cannot copy this. " + permission, summarize, "You cannot copy this. " + permission}})
}
