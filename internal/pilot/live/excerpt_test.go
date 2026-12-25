package live

import (
	"regexp"
	"strings"
	"testing"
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
