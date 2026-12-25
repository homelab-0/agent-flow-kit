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
