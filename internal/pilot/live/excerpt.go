package live

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The longest sentence and the longest passage to quote, in bytes.
const (
	maxPageSentence = 300
	maxPagePassage  = 2*maxPageSentence + 1
	// How many sentences to look at for a correction, notices included, and how
	// many new values are too many to follow.
	maxPageLook = 4
	// A correction with this many lines next to it, or a list, needs no other list.
	maxPageMet = 3
)

// pageSentence is a sentence, or a line without one, such as a heading.
type pageSentence struct {
	text     string
	words    int
	newLine  bool  // starts a line
	complete bool  // ends like a sentence
	wraps    []int // where a number starts a line
	terms    bool  // goes on with the price above it
	footer   bool  // only forbids copying the page
	limits   bool  // forbids copying, and may limit what is above it
	unclear  bool  // does not say what it limits
	apart    bool  // is not quoted without what it limits
	limit    int   // how many sentences below is the rule or correction that limits it, if any
	under    int   // how many sentences above is a rule that may take it back, if any, or too many to quote
	held     int   // how many sentences above is somebody's denial that may be about it, if any
	above    int   // how many sentences above is a denial to quote with it, if any
	below    int   // how many sentences below is one, if any
	ties     int   // how many sentences above, all in a row, are not quoted without this one
	rule     bool  // forbids copying the page, whether that limits something or not
	denies   bool  // is somebody's denial that may be news
	cut      bool  // is a denial with a statement somewhere above it
	admitted bool  // is below an omitted correction that may be about it
	met      int   // how many lines above may be what that correction is about, up to maxPageMet
	whole    bool  // and that correction, or another below it, may be about the whole page
	menu     bool  // is the heading of the site's navigation
	listed   bool  // is one right below a list, but for any denials
	known    bool  // clues are set
	clues    pageClue

	inside [reachesAll + 1]bool // is one in the middle of a list, but for denials that reach so far
	lists  [reachesAll + 1]bool // is one right above a list, but for those

	said  *pageReport // set once it is needed
	taken *bool       // so is what retracts returns
}

// pageClue says what a sentence may do to the ones next to it.
type pageClue uint16

const (
	clueNotice pageClue = 1 << iota // about the site and not its subject
	clueDenial
	clueDoubt
	clueIsNot
	clueContrast
	clueCorrection
	clueBack // refers to something said before
	clueShort
	clueActual
	clueReplaces
	cluePrice // has a value, of whatever kind
	clueBattery
	clueLabel     // names a fee, an old price or the current one, without a value
	clueOther     // names a fee or an old price
	clueFee       // is no more than the name of a fee or an old price
	clueTakesBack // says that something else is not so
)

type pageText []pageSentence

// pageFact finds prices or times and tells them from others by the words around
// them.
type pageFact struct {
	value *regexp.Regexp
	// The last of these words before a value says what it is. The first group is
	// something else, such as a previous price. The second group is only a likely
	// answer. Without a group it is an answer.
	before *regexp.Regexp
	// Words after a value that make it something else.
	after *regexp.Regexp
}

type pageAnswer uint8

const (
	noAnswer pageAnswer = iota
	likelyAnswer
	clearAnswer
)

const (
	pageNumber = `(?:\d(?:[\d.,]*\d)?|\b(?:one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|(?:thir|four|fif|six|seven|eigh|nine)teen|(?:twen|thir|for|fif|six|seven|eigh|nine)ty(?:[- ](?:one|two|three|four|five|six|seven|eight|nine))?))`
	pageCode   = `(?:usd|eur|gbp|cad|aud|jpy)`
	pageUnit   = `(?:months?|mo|mth|years?|yr|annum|weeks?|wk|days?|hours?|hr|nights?|quarters?|users?|seats?|persons?|people|members?|devices?|items?|pairs?|pieces?|units?)`
	pageFees   = `(?:shipping|delivery|postage|handling costs?|returns?|refunds?|fees?|deposits?|surcharges?)`
	pageKinds  = `(?: (?:extra|flat[- ]rate|standard|express|return|restocking|handling|gift))*`
	// First words of a condition or a unit.
	pageCondition = `(?:(?:only )?(?:with|if|when|for|until|after|before|while)|per|plus|requires?|subject to|then|first|min(?:imum)?|excl(?:uding)?|inc(?:l(?:uding)?)?|ex|or|and|each|every|billed|paid|payable|down payment|renews?|monthly|yearly|annual(?:ly)?|weekly|daily|hourly|nightly|quarterly|ends|expires|valid|limited|vat|tax(?:es)?|an? ` + pageUnit + `|p/?m|pp|` + pageCode + `)`
	pageGroups    = `\d+(?:(?:[.,] ?| )\d{3})*`
	pageFree      = `free (?:[\w-]+ ){0,2}(?:shipping|delivery|returns?)`
	// "Original retail price", "previous Kestrel K2 price".
	pageOldPrice = `(?:original|previous|former|old|prior|earlier|(?:last (?:week|month|year|season)|yesterday)['’]s)(?: [\w-]+)?(?-i: [A-Z\d][\w-]*)*(?: (?:retail|selling|sale|lowest|list|regular|full|store|online|asking|starting|base))* prices?`
)

var (
	pagePrice = pageFact{
		value: regexp.MustCompile(`(?i)[$£€¥₹] *` + pageNumber + `(?: *` + pageCode + `\b)?|\b` + pageCode + ` *` + pageNumber + `|` + pageNumber + ` *(?:[£€¥₹]|(?:` + pageCode + `|dollars?|euros?|pounds sterling|yen)\b)`),
		before: regexp.MustCompile(`(?i)(\b(?:` + pageOldPrice + `|(?:was|were|used to|previous(?:ly)?|former(?:ly)?|original(?:ly)?|old price|list price|rrp|msrp|no longer|shipping|delivery|postage|returns?|refunds?)(?: (?:and handling|costs?|priced?|prices|sold|is|the price|only|just|for|at))*` +
			`|(?:` + pageFree + `|ships? free) (?:from|over|above|on|with|when|if|for)|instead of|(?:down|cut|reduced) from|compared? (?:at|to|with)|sav(?:es?|ings?)|discount|fees?|deposit|orders|order (?:over|above|of|from)|purchases?|spend(?:ing)?|minimum|gift cards?|coupon|voucher|credit)\b` +
			`|\b(?:over|under|above|below)\W*$)|(\bregular(?:ly)?(?: price)?\b)|\b(?:` + pageFree + `|ships? free|now|today|currently|sale|(?:cut|reduced|lowered|dropped|down|discounted) to|(?:prices?|costs?)(?: (?:is|just|only|over|under|above|below))*)\b`),
		// Cents may come first: "$5 99 shipping".
		after: regexp.MustCompile(`(?i)^(?: ?[.,]? ?\d{2,3}(?:[.,]\d{2})?\b){0,3}(?: (?:for|in)(?: (?:standard|express|return))* ` + pageFees + `\b|` + pageKinds + ` (?:shipping|delivery|postage|off|more|cashback|discount|rebate|savings?|coupon|voucher|cards?|credit|fees?|deposit|minimum|list price|rrp|msrp|million|billion)\b| (?:before|previously|originally|last (?:week|month|year))(?:[.,;!)]|$))`),
	}
	pageBattery = pageFact{
		value: regexp.MustCompile(`(?i)` + pageNumber + `\+?(?: *(?:-|–|to|or) *` + pageNumber + `\+?)?[ -]*(?:h|hours?|hrs?|days?|weeks?|months?)\b`),
		before: regexp.MustCompile(`(?i)(\b(?:(?:returns?|refunds?|warranty|guarantee|trial|shipping|delivery)(?: (?:period|lasts?|runs?|is))*|returned|ships?|shipped|delivered|arrives?|within|takes?|(?:re)?charg(?:es|ing)|charged in)\b)` +
			`|\b(?:batter(?:y|ies)|lasts?|lasting|runs?|run-?time|life|reach(?:es)?)\b`),
		after: regexp.MustCompile(`(?i)^(?:[ -](?:(?:to|for|battery|limited|free|money[- ]back) )*(?:warranty|exchange|guarantee|returns?|refunds?|trial|shipping|delivery)\b|[ -](?:(?:of|to|for|a|full|fully|fast|quick) )*(?:re)?charg(?:e|ing)\b)`),
	}
	pageBatteryTopic = regexp.MustCompile(`(?i)\bbatter(?:y|ies)\b|\brun-?time\b|\b(?:per|one|single|full|each|every|between) (?:(?:full|single) )?charges?\b`)
	pageNow          = regexp.MustCompile(`(?i)\bnow\b`)
	pageFreeLabel    = regexp.MustCompile(`(?i)\b(?:` + pageFree + `|ships? free)$`)
	// A line with only the name of a fee or an old price, or with that of a price.
	pageFeeLabel   = regexp.MustCompile(`(?i)^(?:(?:extra|flat[- ]rate|standard|express|return|restocking|gift) )*(?:shipping|delivery|postage|handling|(?:returns?|refunds?) (?:costs?|fees?|charges?)|fees?|deposits?|surcharges?|discounts?|savings?|you saved?|` + pageOldPrice + `|was|old|previously|formerly|originally|(?:list|old) price|rrp|msrp)(?: (?:(?:and|&) handling|costs?|fees?|charges?|prices?))*[^\w:?]*$`)
	pagePriceLabel = regexp.MustCompile(`(?i)^(?:now|new|today|(?:[\w'’-]+ ){0,2}(?:price|(?:sub)?total))[^\w:?]*$`)
	pageNoCharge   = regexp.MustCompile(`(?i)^(?:free|included)\b`)
	// Both ends of a range mean the same thing.
	pageRange = regexp.MustCompile(`(?i)^ *(?:-|–|to|or|and|/) *$`)
)

// A number after an amount is either its cents or thousands, or a count.
var (
	pageNumberNext = regexp.MustCompile(`^ ?[.,]? ?\d`)
	pageHasCents   = regexp.MustCompile(`[.,]\d{1,2}\D*$`)
	// "$99. 30 more", but not "$5. 99 shipping". No count starts with a zero.
	pageNewClause  = regexp.MustCompile(`^ ?[.,] [1-9]\d{1,2} `)
	pageNextNumber = regexp.MustCompile(`^(?:( [.,])|[.,])? ?([1-9]\d{1,2})\b`)
	// "$99 25 more in stock". With a group it is money: "$5 99 more for shipping".
	pageCount = regexp.MustCompile(`(?i)^(?: ?[.,]? ?\d{2,3}(?:[.,]\d{2})?\b){0,2}? ?[.,]? ?[1-9](?:\d{1,2}(?:` + pageKinds + ` cards\b| more (?:((?:for|to|than|per|an?|each|every|monthly|if|when|with|and|or|on|at|before|until|in ` + pageFees + `)\b)|\w))|\d [mb]illion\b( ` + pageRaised + `\b)?)`)
)

const pageRaised = `(?:raised|in (?:sales|revenue|funding|funds|profits?|damages|debt)|budget|deal|lawsuit|settlement|valuation)`

// What the words after a number make of it, when an amount and perhaps a stop
// come before it.
var (
	// Things that are counted, whatever their first word.
	pageCountedThings = regexp.MustCompile(`(?i)^` + pageKinds + ` (?:` + pageFees + `|discount|coupon|voucher|credit|cashback|gift|off the) (?:time )?(?:slots|windows|labels|codes|cards|options|boxes|bags|vans|trucks|drivers|partners|points|spots|locations|notes|tokens|line|shelf|press)\b`)
	// "25 shipping crates left" signals stock even when the count wraps to a new line.
	pageStock = regexp.MustCompile(`(?i)^` + pageKinds + ` ` + pageFees + ` (?:crates|containers|cartons|pallets|parcels|envelopes|tubes|drums|sacks) (?:are )?(?:still )?(?:left|remaining|in stock)\b`)
	// A fee or an old price, which nobody counts.
	pageCentsOnly = regexp.MustCompile(`(?i)^(?:(?: (?:for|in))?` + pageKinds + ` ` + pageFees + `(?: (?:to|for|per|and|or|is|applies|costs?|fees?|charges?|on|in|within|with|at|across|via|by|anywhere|worldwide|nationwide|only|extra|when|if|over|under|included)\b|[^\w -]|$)` +
		`| (?:list price|rrp|msrp)\b| (?:before|previously|originally)(?:[.,;!)]|$))`)
	// A fee, a saving or a sum of money, or else a count next to the price:
	// "$5. 99 off", "$99. 20 off with code".
	pageCentsOrCount = regexp.MustCompile(`(?i)^(?:(?: (?:for|in))?` + pageKinds + ` (?:` + pageFees + `|off|cashback|discount|rebate|savings?|coupon|voucher|cards?|credit|minimum)(?:[^\w-]|$)| last (?:week|month|year)\b| \w?illion ` + pageRaised + `\b` +
		`| more (?:than|per|each|on orders)\b| more (?:(?:to|and|will|that) )?(?:for|gets?|unlocks?|earns?|qualif(?:y|ies) for|until|towards?|reach(?:es)?)(?: (?:you|your|this|us))?(?: [\w-]{1,20})? free (?:shipping|delivery|returns?)\b)`)
	// "$99 30 more on the way", "$99 30 more at our Boston store".
	pageMoreStock = regexp.MustCompile(`(?i)^ more (?:on (?:the way|order|hand|display|(?:the |our )?shelves)|at (?:the|our) (?:[\w-]{1,20} ){0,2}(?:stores?|shops?|warehouses?|branch(?:es)?))\b`)
	pageAdd       = regexp.MustCompile(`(?i)\badd(?: (?:only|just|another))? $`)
)

// pageCounts reports whether rest, the text after an amount, starts with a count.
// lead is what comes before the amount. Only a line break right after an amount
// and its stop puts cents there.
func pageCounts(lead, amount, rest string, wrapped bool) bool {
	if !pageNumberNext.MatchString(rest) {
		return false
	}
	if pageHasCents.MatchString(amount) {
		return true
	}
	if next := pageNextNumber.FindStringSubmatch(rest); next != nil {
		tail, clause := rest[len(next[0]):], !wrapped && pageNewClause.MatchString(rest)
		cents := next[1] != "" || pageAdd.MatchString(lead) || pageLikeCents(amount, next[2])
		switch {
		case pageStock.MatchString(tail):
			return true
		case pageCountedThings.MatchString(tail):
			if clause {
				return true
			}
		case clause && pageCentsOnly.MatchString(tail) || cents && pageCentsOrCount.MatchString(tail):
			return false
		case clause || !cents && pageMoreStock.MatchString(tail):
			return true
		}
	}
	count := pageCount.FindStringSubmatchIndex(rest)
	return count != nil && count[2] < 0 && count[4] < 0
}

// pageLikeCents reports whether number looks like the cents or the thousands of
// amount: it is a usual ending, or too much to be taken off that price.
func pageLikeCents(amount, number string) bool {
	digits := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, amount)
	if digits == "" {
		return false // "ninety-nine dollars"
	}
	digits = strings.TrimLeft(digits, "0")
	return number == "99" || number == "95" || len(number) > len(digits) || len(number) == len(digits) && number >= digits
}

// Prices that are broken over several lines.
var (
	// The start of a line that is part of the price above it.
	pagePriceRest = regexp.MustCompile(`(?i)^(?:/|[.,] ?(?:\d|$)|` + pageCode + `\b|(?:off|thousand|million|billion)(?: |$))`)
	// Cents or thousands at the start of a line, alone or before the rest of the
	// price. "24 hours of support" and "24/7" are neither.
	pageMoreDigits = regexp.MustCompile(`(?i)^(\d{2}|\d{3}([.,]\d{2})?)(?:[.,!;)]?$|([.,;]? ?(?:[¢£€¥₹*†‡]|/ ?(?:[^\d ]|$)|\+ |[x×] ?\d+(?: (?:pay|month|inst)\w*)?$|(?:[-–—]|to) *[$£€¥₹]|(?:` + pageCondition + `|(?:flat[- ]rate |standard |express )*` + pageFees + `|off|only)\b)))`)
	// An amount that can go on with them, and one that is likely to have thousands.
	pageOpenAmount = regexp.MustCompile(`(?i)(?:(?:[$£€¥₹]|\b` + pageCode + `) *` + pageGroups + ` ?[.,]?|(?:^|[^\d.,\s]\s?)` + pageGroups + `(?: ?[£€¥₹][.,]?|[.,]))$`)
	pageThousands  = regexp.MustCompile(`(?:^|\D)\d(?: ?[£€¥₹])?$|[.,]$`)
	// What a number on the line above counts.
	pageCounted = regexp.MustCompile(`(?i)^(?:(?:customer|verified|global|user) )?(?:reviews?|ratings?|votes?|stars?|comments?|questions?|answers?|sold|left|in stock|hours|hour [a-z]+|days|weeks|months|years|people|users|seats|items|pieces|colou?rs|sizes)\b`)
	// The start of a line with the unit or the conditions of the price above it.
	// It may also be the label of the price below it.
	pageTerms = regexp.MustCompile(`(?i)^(?:[/(+*†‡×]|[.,] ?\d|(?:[-–—]|to\b) *(?:$|[$£€¥₹\d])|(?:` + pageCondition + `|x ?\d+|` + pageUnit + `)\b)|\b(?:only|required)\W*$`)
	// A condition without a subject, which "If you have any questions" is not.
	pageFragment = regexp.MustCompile(`(?i)^(?:only|requires?|subject to|plus|excl|incl|billed|paid|payable|renews?|ends|expires|valid)`)
	// What is left of a price and its unit without the value.
	pageOnlyUnit = regexp.MustCompile(`(?i)^(?:[ .,*/¢\d-]|\b(?:per|an?|each|every|or|order|` + pageUnit + `)\b)*$`)
)

// pageSubject finds what a clause is about when that is not the current price.
type pageSubject struct {
	// The first group, if any, is a mention that is not the subject, "with shipping".
	words *regexp.Regexp
	// The start of something else: "Shipping is free and the price is $99."
	ends *regexp.Regexp
}

var (
	pageFee = pageSubject{
		words: regexp.MustCompile(`(?i)(\b(?:incl(?:\.|uding|udes)|excl(?:\.|uding)|with|without|after|before|plus|no|free)(?: [\w-]+){0,2} ` + pageFees + `\b)|\b` + pageFees + `\b|\bhandling\W*$`),
		ends: regexp.MustCompile(`(?i)(?:[,;.?!(]|\b(?:and|but|while)) (?:(?:and|but|so|now|yes),? )*(?:price|(?:the|this|our|your|an?|each|every) (?:[\w-]+ ){0,3}price)\b` +
			`|(?:[;.?!]|\b(?:is|are|was|were|takes?|comes?|costs?|free|included)\b.*(?:,|\b(?:and|but|while))) (?:(?:and|but|so) )*(?:the|this|our|your|an?|each|every) (?:[\w-]+ ){1,3}(?:costs?|now|sells?)\b` +
			`|^ (?:(?:is|are|comes?|now|also|always) )*(?:free|included)\b.*(?:[,;.!(] (?:(?:and|but|so) )*(?:it|this|now|today|only|just)|\b(?:and|but) (?:it|this))\b` +
			// Another sentence, but not "St. Louis" or "It costs $5." A time to return
			// something in has no price.
			`|^ (?:within|in|after|for) (?:[\w-]+ ){0,2}(?:days|weeks|months|hours)[.!] It\b|[a-z\d]{3}[.!] (?-i:[$£€¥₹A-HJ-Z]|I[^t])`),
	}
	pageOld = pageSubject{
		words: regexp.MustCompile(`(?i)\b` + pageOldPrice + `\b`),
		ends:  regexp.MustCompile(`(?i)[,;.?!(]|\b(?:and|but|while)\b|\b(?:cut|reduced|lowered|dropped|down|discounted) to\b`),
	}
	pageOnce = pageSubject{
		words: regexp.MustCompile(`(?i)\b(?:(?:previous|former|original)ly|used to (?:be|cost|sell)|(?:was|were) (?:on sale|sold|selling|offered))\b,?`),
		ends:  regexp.MustCompile(`(?i)[,;.?!(]|\b(?:and|but|while|now|today|currently)\b|\b(?:cut|reduced|lowered|dropped|down|discounted) to\b`),
	}
	// Words that say no more about a value than that it is one.
	pageOnlyCues = regexp.MustCompile(`(?i)^(?:now|today|currently|only|just|from|(?:sale )?price|costs?)\b`)
	pageIt       = regexp.MustCompile(`(?i)^it\b`)
	pageFeeIs    = regexp.MustCompile(`(?i)^(?:[\w-]+ ){0,3}` + pageFees + ` (?:[\w-]+ ){0,3}(?:is|are|was|were|costs?)\b`)
	// Between two values for the same subject: "was $5 and is now $6".
	pageSameSubject = regexp.MustCompile(`(?i)^(?:[,(]|\. it\b)?(?: ?\b(?:and|but|or|then|it|is|are|was|were|now|today|currently|only|just|costs?|for|from|up|raised|increased|cut|reduced|to|express)\b)+ *$|^\. (?:or|plus) *$`)
)

// holds reports whether the subject is what the value after lead is for.
func (s pageSubject) holds(lead string) bool {
	all := s.words.FindAllStringSubmatchIndex(lead, -1)
	if all == nil {
		return false
	}
	last := all[len(all)-1]
	return (len(last) == 2 || last[2] < 0) && !s.ends.MatchString(lead[last[1]:])
}

// Parts of the pattern for a sentence that takes back another one.
const (
	pageNot     = `(?:\b(?:not|never|cannot|none|neither|nor|hardly|no longer|nobody|no one|nothing)\b|n['’]t\b)`
	pageLead    = `^\W*(?:(?:but|no|and|yet|well|so|actually|sadly|however|unfortunately|in (?:fact|reality|practice))\W+)*`
	pageAside   = `(?:(?:,| ?[–—(]| -) ?(?:[\w'’]+ ){0,4}[\w'’]+(?:,| ?[–—)]| -) ?)` // ", however, "
	pageEnds    = `(?: (?:at all|either|really|now|yet|so|any ?more))?\W*$`
	pageWrong   = `(?:false|untrue|incorrect|wrong|misleading|mistaken|debunked|outdated|not (?:true|so))`
	pageAux     = `(?:is|are|was|were|has|have|had|does|do|did|can|could|will|would|should|may|might|must|proved|turned)`
	pageAdverbs = `(?:(?:just|still|also|now|never|[\w-]+ly) )*`
	pageVerdict = `(?:` + pageWrong + `|(?:true|correct|right|accurate|the case|myth|hoax|rumou?r|lie)\b)`
	// "In our tests, not true.", "As it turns out, completely false."
	pageAlone = `^\W*(?:[\w'’-]+ ){0,5}[\w'’-]+, (?:(?:but|quite|just|still|[\w-]+ly) )*(?:` + pageWrong + `|(?:not|no longer) (?:[\w-]+ly )?(?:true|correct|right|accurate|the case))` + pageEnds
	pageNext  = `[,;] (?:and|but|yet|so|while|whereas|though|although)\b`
	// A denial without a subject: "In our tests, simply", then "no longer true".
	pageNoSubject = `(?:(?:as|in|on|from|by|after|according|sorry|turns)\b(?: [\w'’-]+){0,6}, (?:but )?)?(?:(?:[\w-]+ly|not|all|just|quite|still|even|also|too|very|and)[ ,]+)*`
	pageUntrue    = `(?:not|never|hardly|no longer) (?:(?:[\w-]+ly|even|quite|always|at all) )?(?:true|correct|right|accurate|the case)`
	// "Sorry, that", then "we got it completely wrong", then "about the cable".
	pageSorry = `(?:(?:sorry|apologies|oops|(?:corrections?|update|edit)(?: \([^)]*\))?|(?:it )?turns out|(?:we|i)(?: are| am|['’]re|['’]m)? (?:(?:very|so|[\w-]+ly) )?(?:sorry|regret|admit))(?:,? (?:that|but))?\W+)*`
	pageErred = `(?:we|i|you|they)(?:['’]ve| have| had)? (?:erred|(?:(?:got|had) (?:it|this|that|them|these|those)(?: one)?|was|were) (?:(?:all|both|so|very|quite|just|dead|[\w-]+ly) )*wrong)`
	pageAfter = `(?:,? (?:(?:and )?(?:we are )?sorry|here|above|earlier|before|today|yesterday|(?:in|on|with|about|of|at|for)(?: [\w'’-]+){1,3}))*`
	// What somebody said, or where it is written.
	pageSaid = `(?:claims?|advice|statements?|stor(?:y|ies)|reports?|rumou?rs?|myths?|ideas?|beliefs?|notions?|theor(?:y|ies)|assumptions?|answers?|labels?|box|headlines?|sentences?|paragraphs?|texts?|lines?|articles?|numbers?|figures?|estimates?|information|instructions?|warnings?|quotes?|descriptions?|sellers?|makers?|manufacturers?|authors?|offers?|deals?)`
)

// Parts of the pattern for a legal footer.
const (
	pageCopy       = `(?:cop(?:y|ied)|reproduced?|republish(?:ed)?|(?:re)?distributed?|repost(?:ed)?|duplicated?)`
	pageContent    = `(?:contents?|web ?(?:sites?|pages?)|site|pages?|articles?|texts?|materials?|publications?|images?|photos?|photographs?)`
	pageRightsMore = ` (?:in any|in whole|in part|without|elsewhere|for commercial|on other)\b`
	pageRightsEnd  = `(?:` + pageRightsMore + `.*)?\W*$`
	pagePermit     = `(?:permission|consent|approval|authori[sz]ation|licen[cs]e|agreement|credit|attribution|acknowledge?ment|payment|copyright notice|(?:citing|crediting|naming|asking|contacting|paying|(?:a )?link(?:ing)?(?: back)? to) (?:us|me|(?:(?:the|its|our|original|copyright) )*(?:sources?|authors?|owners?|publishers?|photographers?|artists?)))`
)

var (
	// Words that take something back or limit it.
	pageDenial = regexp.MustCompile(`(?i)\b(?:not|never|cannot|none|neither|nor|hardly|no longer)\b|n['’]t\b`)
	// Words that cast doubt on what is next to them, even in a heading.
	pageDoubt = regexp.MustCompile(`(?i)\b(?:myths?|false|untrue|not (?:true|so)|incorrect|wrong|misleading|rumou?rs?|mistaken|hoax|debunked|outdated|expired|ended)\b`)
	// "It is not", as opposed to "Not included".
	pageItIsNot = regexp.MustCompile(`(?i)^(?:it|this|that|they|these|those)\b.*(?:\b(?:not|never|no)\b|n['’]t\b)`)
	// First words of a sentence that depends on the one before it.
	pageContrast = regexp.MustCompile(`(?i)^(?:but|however|yet|except|unless|although|though|actually|instead|unfortunately|sadly|in (?:fact|reality|practice)|otherwise|only (?:if|when|with)|that|those|no|nor|neither|none)\b`)
	// Words that announce a correction.
	pageCorrection = regexp.MustCompile(`(?i)^(?:corrections?|corrected|errat(?:um|a)|clarification|retraction)\b|^(?:update|edit)(?: \([^)]*\))?:|\bwe (?:were wrong|made an? (?:mistake|error))\b|\b(?:typo|misprint|inaccurate|exaggerated|out of date)\b`)
	// A correction that does not say what is wrong, or what is so instead: "We made a
	// mistake.", but not "We made a mistake: the museum opens at ten."
	pageBareCorrection = regexp.MustCompile(`(?i)` + pageLead + pageSorry +
		`(?:` + pageErred + `|we made an? (?:mistake|error)|(?:it|this|that|they|these|those|there|(?:the|this|these|our) (?:[\w-]+ )?` + pageSaid + `(?: above)?) ` + pageAux + ` (?:[\w-]+ly |an? )*(?:typo|misprint|inaccurate|exaggerated|out of date))` + pageAfter + `\W*$`)
	// "The claim has been withdrawn.", "Ignore that.", "We regret the error."
	pageWithdrawn = regexp.MustCompile(`(?i)` + pageLead + pageSorry + `(?:(?:please )?(?:ignore|disregard) (?:that|it|(?:that|the) (?:claim|statement|story|report|article|sentence|paragraph|line))` +
		`|(?:it|that|(?:the|this|that|our) (?:[\w-]+ )?(?:claim|statement|story|report|article|sentence|paragraph)) (?:has|had|was|is)(?: (?:been|since|now|later|[\w-]+ly))* (?:withdrawn|retracted)` +
		`|we (?:(?:have|had|now|hereby) )*(?:withdr[ae]wn?|retract(?:ed)?) (?:it|that|(?:the|this|that|our) (?:claim|statement|story|report|article))|` + pageRegret + `)(?:,? (?:sorry|here|above|earlier|now|today))*\W*$`)
	pageRegret = `we (?:(?:deeply|sincerely|very much) )?(?:regret|apologi[sz]e for) (?:the|this|that|our) (?:errors?|mistakes?)`
	// "We got it wrong." may be about everything above it, "It was a typo." is not.
	pageAdmits = regexp.MustCompile(`(?i)` + pageLead + pageSorry + `(?:(?:we|i)\b['’\w ]*? wrong|(?:we|i) made an? (?:[\w-]+ )?(?:mistake|error)|` + pageRegret + `)` + pageAfter + `\W*$`)
	// A line that can only be the heading of the site's navigation.
	pageNavigation = regexp.MustCompile(`(?i)^(?:(?:main|site) )?(?:menu|navigation)$`)
	// The start of a sentence that is no claim: it is about the page or its writers, or
	// leaves open what it is about. "This cable" does not.
	pageFiller = regexp.MustCompile(`(?i)^\W*(?:(?:we|i|sorry|apologies|please|thanks?|welcome|here|it|they|he|she)\b|(?:this|that|these|those) ` + pageAux + `\b|by (?-i:\p{Lu}[\pL.'’-]*) (?-i:\p{Lu})` +
		`|(?:last )?(?:updated|published|posted|written|edited|reviewed)(?::| \d| (?:on|at|by|in)\b)|(?:photos?|pictures?|images?)(?::| by\b))`)
	pageShouts = regexp.MustCompile(`[!?…][”’"')\]]* `)
	// A verb that tells a claim without a full stop from a heading.
	pageVerb = regexp.MustCompile(`(?i)\b` + pageAux + `\b|n['’]t\b`)
	// Words for what was said before, and for falling short of it.
	pageBack  = regexp.MustCompile(`(?i)\bit\b|^this (?:is|was|did|does|has|never)|\bthis\W*$`)
	pageShort = regexp.MustCompile(`(?i)\b(?:that|there|so|last(?:s|ed)?|reach(?:es|ed)?|close|near)\b`)
	// A sentence that only says that another is not so, whatever that is about.
	pageTakesBack = regexp.MustCompile(`(?i)` +
		// "Not true.", "That is wrong."
		`^\W*(?:[\w'’-]+,? ){0,3}` + pageWrong + pageEnds + `|` + pageAlone +
		// "No longer accurate, but the report was.", "Sorry, we got it wrong."
		`|` + pageLead + pageNoSubject + `(?:false|untrue|incorrect|wrong|not so|` + pageUntrue + `)(?: (?:at all|either|really|any ?more))?` + pageNext +
		`|(?:^\W*|, |\b(?:but|and|admit|regret|out)(?: that)? )` + pageErred + `\b` +
		// "The advice is dangerously wrong for most cables."
		`|\b(?:is|are|was|were|be|been|proved|proven|turned out|(?:it|this|that)['’]s|(?:they|these|those)['’]re)(?:` + pageAside + `|(?: (?:not|also|all|just|still|now|quite|very|too|[\w-]+ly))* )(?:` + pageWrong + `|an? (?:[\w-]+ )?(?:myth|hoax|rumou?r|lie))\b` +
		// "None of it was ever true.", "The advice isn't correct."
		`|` + pageNot + ` (?:one of )?(?:[\w-]+ ){0,4}(?:true\b|(?:correct|right|accurate|the case)` + pageEnds + `)` +
		// "It is not.", "They never did."
		`|` + pageLead + `(?:it|this|that|they|these|those)(?: [a-z]+)?(?: (?:not|never(?: [a-z]+)?|no longer)|n['’]t)` + pageEnds +
		// "Nobody should believe that claim."
		`|` + pageNot + `.*\b(?:that|this|these|those)(?: [\w-]+)?` + pageEnds +
		`|\b(?:nobody|no one|nothing)\b.*\b(?:it|them)` + pageEnds +
		`|` + pageLead + `(?:that|this|these|those)\b.*\b(?:ended|expired)\b`)
	// A sentence that takes something back without saying what: "But that is wrong.",
	// "The advice is wrong.", "Nobody should believe that claim."
	pageRefersBack = regexp.MustCompile(`(?i)` + pageAlone + `|` + pageLead + `(?:(?:it|they|he|she|that|those)\b` +
		`|(?:this|these)(?:['’]|` + pageAside + `| (?:` + pageAux + `|not|never|no|also|still|now|just|only|[\w-]+ly)\b)` +
		// "This one is false.", but not "This one is from 1820."
		`|(?:the|this|these) (?:[\w-]+ )?(?:ones?|part|parts|latter|former|rest)(?:` + pageAside + `| )` + pageAux + `(?:n['’]t)?(?:,? [\w'’-]+){0,3}?,? ` + pageVerdict +
		`|(?:none|neither|nothing|nobody|no one|not (?:all|any|one|a word)) (?:of|in|about) (?:it|them|that|this|these|those)\b` +
		// "Both are false.", "Everything you just read is wrong."
		`|(?:both|all|most|some|none|neither|many|everything) ` + pageAux + `\b` +
		`|(?:all|most|much|everything|anything|nothing)(?: of what)?(?: that)? (?:i|we|you|they|he|she)(?:['’]ve| have| had)?(?: just| already)? (?:read|saw|seen|heard|said|wrote|written|told|claimed|reported|published|posted|stated)(?: (?:you|us|here|above|before|earlier|so far|today))* ` + pageAux + `\b` +
		`|` + pageNoSubject + `(?:(?:` + pageWrong + `|` + pageUntrue + `)(?: (?:for|in|at|about|to|on|as|when|if|either|really|now|yet|so|any ?more)\b|` + pageNext + `|\W*$)|` + pageUntrue + `(?: ?[^\w\s'’-]| (?:-|but|though|although|because|since) ))` +
		`|` + pageSorry + pageErred + pageAfter + `(?:\W*$|[,;] (?:but|yet|while|whereas|though|although)\b)` +
		`|what (?:i|we|you|he|she|they|it)\b` +
		`|(?:the|this|these|such|both|all|every|no|neither|our|your|their|his|her|its)(?: [\w'’-]+){0,2}? ` + pageSaid + `(?:` + pageAside + `| )(?:[\w'’-]+,? ){0,5}?` + pageVerdict + `)` +
		`|\b(?:(?:above|preceding)(?: [\w-]+)?|(?:like|of) (?:that|this|these|those|it|them)) ` + pageAux + `\b` +
		// "Experts say the claim is false.", but not "the story of Atlantis is a myth"
		`|\b(?:the|this|these|our|your|their|his|her|its)(?: [\w'’-]+)? (?:` + pageSaid + `|thing|news|versions?|posts?|reviews?)(?:` + pageAside + `| )` + pageAux + `(?:n['’]t)?(?:,? [\w'’-]+){0,3}?,? ` + pageVerdict +
		`|\b(?:that|those|such|of (?:this|these)|(?:believe|trust|accept|follow|repeat|rely on|fall for|listen to) (?:the|this|these))(?: [\w'’-]+)? ` + pageSaid + `\b` +
		`|\b(?:it|them|that|this|these|those)(?: (?:at all|either|really|now|yet|so|any ?more|again|alone|yourself|today))?\W*$` +
		`|(?:[,;:]|\b(?:and|but|so|says?|said|know|knew|found|think|thought|believe|agree|shows?|showed|heard|learn(?:ed|t)|turn(?:s|ed) out|report(?:s|ed)?|regret|afraid|confirm(?:s|ed)?|admit(?:s|ted)?|(?:tells?|told|warn(?:s|ed)?|inform(?:s|ed)?|assured?)(?: [\w'’-]+){0,3}?)(?: that)?) (?:it|this|that|they|these|those)(?:['’](?:s|re)| ` + pageAux + `(?:n['’]t)?)(?:,? [\w'’-]+){0,4}?,? ` + pageVerdict)
	// "The idea that fish never sleep", "It is a myth that fish never sleep".
	pageOwnClaim = regexp.MustCompile(`(?i)` + pageLead + pageOwn)
	pageOwn      = `(?:it(?:['’]s| (?:is|was)(?:n['’]t)?)(?: [\w'’-]+){0,4}? (?:myth|true|false|untrue|incorrect|wrong|the case|correct) (that (?:th(?:is|ese) )?[\w'’-]+)|(?:the|an?|this)(?: [\w'’-]+){0,3}? ` + pageSaid + `(?:` + pageAside + `| )((?:that(?: th(?:is|ese))?|of) [\w'’-]+))`
	// "The claim that was made", "the claim that it is safe", "the claim that these
	// help" and "the claim of the seller" do not say what the claim is.
	pageNoClaim = regexp.MustCompile(`(?i)^(?:that (?:th(?:is|ese) )?(?:` + pageAux + `|it|its|this|that|these|those|they|them|he|she|appear\w*|came|comes|started|began|spread|went|goes|follow\w*|works?|helps?|happens?|matters?|lasts?|protects?|hurts?|causes?|cures?|kills?|makes?|means?|prevents?)|of (?:the|this|that|these|those|it|its|our|your|their|his|her))$`)
	// "The claim that we made is wrong", "the story you were told about the cable".
	// What completes the claim must not follow the verb: "that we made our own
	// cables", "that we used to live in caves", "that we had to close".
	pageSomeonesClaim = regexp.MustCompile(`(?i)\b` + pageSaid + ` (?:(?:that|which) )?(?:i|we|you)(?:['’](?:ve|d|re|m))?(?: (?:may|might|have|had|did|do|both|all|just|already|once|first|also|even|never|[\w-]+ly))* (?:` +
		`(?:made|said|wrote|written|gave|given|heard|saw|read|(?:publish|print|post|report|repeat|quot|cit|shar|releas|mention|stat|describ)ed|(?:was|were|are|been) (?:told|given|sent|shown))(?: (?:in|on|for|from|by|during|after|when|while|(?:at|to) (?:the|an?|our|your))| about [a-z][\w'’-]*) ` +
		`|(?:(?:was|were|are|am|been) )?(?:ma(?:ke|de|king)|say|said|wr(?:ite|ote|itten)|g(?:ave|iven?|et|ot)|t(?:ell|old)|had|heard|read|s(?:ee|aw|een)|found|received|sent|show(?:ed|n)|used|ran|followed|(?:publish|print|post|report|repeat|quot|cit|shar|releas|mention|stat|describ)ed)(?: (?:you|us|people|readers))?` +
		`(?:,| (?:(?:online )?` + pageAdverbs + `(?:` + pageAux + `(?:n['’]t|not)?|turns|seems|appears)|above|here|before|earlier|previously|today|yesterday|(?:last|this) (?:week|month|year|time|morning|spring|summer|autumn|fall|winter)|(?:(?:an?|a few|some|many|several|` + pageNumber + `) )?(?:hour|day|week|month|year)s? ago)\b))`)
	// ", but the report we read was accurate"
	pageNextClause = regexp.MustCompile(`(?i)` + pageNext)
	// Where a copying rule goes on after what must not be copied, and what may
	// follow there that is only about who may copy, and how. Whatever is not on this
	// list counts as a message about the page, so no list of messages is needed.
	pageRuleMore  = regexp.MustCompile(`(?i)` + pageRightsMore)
	pageRulePlain = regexp.MustCompile(`(?i),? (?:(?:without|unless|except|only|with|you have) )+(?:(?:` + pagePermit + `|first|prior|previous|express(?:ed)?|explicit|written|specific|formal|proper|full|the|this|our|its|their|your|any|an?|and|or|asking(?: for)?|obtaining|getting|[\w-]+['’]s?),? )*` + pagePermit + `\b(?: (?:of|from|by) this ` + pageContent + `\b)?` +
		`|,? (?:unless|except) (?:(?:as|where|when|otherwise|expressly|explicitly) )*(?:permitted|allowed|authori[sz]ed|licen[cs]ed|agreed|otherwise (?:stated|noted|indicated|specified))\b` +
		`|,? except (?:for|in) (?:(?:the case of|your|own|personal|private|non-?commercial|educational|brief|short|fair|or) )*(?:use|quotations?|purposes)\b` +
		// "Nor sell this content", "and never remove this notice".
		`|,? (?:and|or|nor) (?:do not |never )?(?:sell|share|change|modify|edit|translate|remove|any part of|` + pageCopy + `) (?:it|them|(?:this|these|the|our) (?:` + pageContent + `|notice))\b` +
		// "Without checking whether it is outdated", "in a way that is misleading".
		`|,? without (?:first )?checking (?:that|whether|if|for)(?: [\w'’-]+){1,4}|( in any (?:[\w-]+ ){1,4})that (?:is|are|makes? it) (?:[\w-]+ly )?` + pageWrong + `\b` +
		`|,( (?:and|or|including|electronic|in|on|for|by|whether)\b)|, (?:such as|inc|ltd|llc)\b| (?:and|or) (?:in|by|for|on|from)\b`)
	// Words without which the rest says nothing about the page: they open a clause or
	// a condition, are its verb, or stand for the page.
	pageRuleSays = regexp.MustCompile(`(?i)^ (?:and|or)\b|[:;,()“”"‘–—]| - |['’]s\b|\b(?:with|without|unless|except|until|but|only|if|when|where|while|though|although|that|who|which|because|since|as|is|are|was|were|has|have|had|does|did|not|nor|never|it|them|this|these|those|(?:and|or) (?:an?|the|our))\b`)
	// A note that says itself what is wrong, "noting that the story of Atlantis is a
	// myth", and what still leaves that open: "the claim of Kestrel", "the claim that
	// Kestrel made is", or a word that may stand for the page.
	pageOwnNote = regexp.MustCompile(`(?i) without (?:[\w-]+ing|(?:the|an?) [\w-]+)(?: that|:)? \W?` + pageOwn)
	pageTopic   = regexp.MustCompile(`(?i)\b(?:stor(?:y|ies)|myths?|ideas?|notions?|theor(?:y|ies)|beliefs?|rumou?rs?) $`)
	pageStandIn = regexp.MustCompile(`(?i)\b(?:it|its|this|these|those|they|them|their|above|below|here)\b` +
		// "The page", "the first two sentences", "the place", but not "the lake". A
		// name as short as "the TV" is not compared with the page, so it counts too.
		`|\bthe (?:[\w'’-]+ ){0,2}(?:` + pageSaid + `|` + pageContent + `|former|latter|rest|others?|same|opposite|contrary|facts?|truth|sections?|passages?|posts?|reviews?|news|versions?|writers?|publishers?|owners?|subjects?|topics?|things?|places?|products?|items?|devices?|models?|events?|company|companies|business|shops?|stores?|services?|buildings?|groups?|teams?|persons?|people|m[ae]n|wom[ae]n)\b` +
		`|\bthe (?:\w{1,2}|(?:[\w'’-]+ )?ones?|(?:first|second|last|two|three|previous|following) ` + pageAux + `)\b` +
		`|^that (?:[\w'’-]+ ){1,3}?(?:[\w-]+ed|made|said|wrote|told|gave|saw|heard|read|found)(?: [\w-]+){0,2} (?:` + pageAux + `|turns|seems|appears)`)
	// "The hours are", "visitors can trust the opening hours", but not "the hours of
	// sleep are" or "the train schedule is". They are what "opens at nine" says.
	pageHours = regexp.MustCompile(`(?i)(?:^that (?:the|our) (?:(?:daily|weekly|regular|usual|current|new|listed) )?(?:hours|schedule)|\b(?:opening|closing|visiting|business) (?:hours|times?|schedule)(?: on [\w-]+)?)(?: (?:` + pageAux + `|never|always|still|change|vary|stay|remain|apply)\b|\W*$)`)
	pageOpens = regexp.MustCompile(`(?i)\b(?:open(?:s|ed)?|close[sd]?)(?: [\w'’-]+){0,3}:? (?:at|from|until|till|between|daily|every|all day|seven days|on [\w-]+days?|(?:mon|tues|wednes|thurs|fri|satur|sun|week)days?|\d+(?:[ap]m)?)\b`)
	// "Cities" and "movies", then "boxes", "headache" and "cables".
	pagePluralY = regexp.MustCompile(`(?i)([a-z]{2})ies?\b`)
	pagePlural  = regexp.MustCompile(`(?i)([a-z]{2}(?:x|ch|sh))es?\b|([a-z]{2}[^\Wi])s\b`)
	// The notice in a line, and where a sentence ends: "Accept cookies! We got it wrong!"
	pageNoticeEnds = regexp.MustCompile(`(?i)[.!?…][”’"')\]]*(?: |$)|\b(?:accept|use) cookies\b|\bcookie settings\b|\bsubscribe to\b`)
	// Words for several things said before: "None of these claims is true."
	pageSeveral = regexp.MustCompile(`(?i)\b(?:(?:any|all|none|one|some|most|much|both|neither|each) of (?:these|those|them|this|that|it)|(?:these|those) (?:[\w'’-]+ )?` + pageSaid + `|above)\b|\bthem\W*$` +
		`|^\W*(?:all|both|most|neither|none|nothing|these|those|everything (?:i|we|you))\b`)
	// The start of an item, and a line above items: "Common myths", "The claims:".
	pageItem     = regexp.MustCompile(`^(?:[-–—*•‣◦▪●○·✓✗]) ?\S|^\(?(?:\d{1,3}|[a-z])[.)] \S`)
	pageListHead = regexp.MustCompile(`(?i)^(?:[\w-]+ ){0,3}(?:myths|misconceptions|fallacies)(?: (?:about|on|of)\b.*)?:?$|^(?:[\w-]+ )?(?:claims|statements|rumou?rs|beliefs):?$|\b(?:claims?|claimed|statements|rumou?rs|beliefs|myths)\b.*:$`)
	// What tells news from claims such as "The cable is safe.": a time, or something
	// that happened. "It can be opened in the bath" has neither.
	pageStory = regexp.MustCompile(`(?i)\b(?:was|were|had|did|said|told|went|came|took|began|became|met|rose|fell|yesterday|tonight|(?:mon|tues|wednes|thurs|fri|satur|sun)day|january|february|april|june|july|august|september|october|november|december|(?:in|of) (?:march|may)|(?:in|since|until) (?:1[5-9]|20)\d\d|(?:last|this) (?:week(?:end)?|month|year|spring|summer|autumn|winter))\b` +
		`|[a-z][^\Waeiou]ed (?:the|an?|its|their|his|her)\b`) // "replaced the wall"
	// Words without which nothing is an admission, or a report by somebody else. Most
	// sentences on a long page have none and need no closer look.
	pageMayAdmit  = regexp.MustCompile(`(?i)\b(?:wrong|mistakes?|errors?)\b`)
	pageMayReport = regexp.MustCompile(`(?i)` + pageSpoke + `|` + pageSpeaks + `|\b(?:according|ignore|disregard|withdr[ae]wn?|retract(?:ed)?)\b`)
	pageNoneTrue  = regexp.MustCompile(`(?i)^\W*(?:none|neither|nothing|not (?:one|all|any)) .*\b(?:true|correct|right|accurate)\W*$`)
	pageMayAsk    = regexp.MustCompile(`(?i)\b(?:ignore|disregard)\b`)
	pageReports   = regexp.MustCompile(`(?i)\b(?:claims|statements|stories|reports|rumou?rs|myths|beliefs|theories)\b`)
	// Whose words a sentence reports: "Police said that", or ", she said on Friday".
	pageSays      = regexp.MustCompile(`(?i)^\W*((?:[\pL\d'’.-]+,? ){1,10}?)(?:` + pageAdverbs + `(?:(?:has|have|had) )?` + pageAdverbs + `(?:(` + pageSpoke + `)|` + pageSpeaks + `)) (.*)$|^\W*according to ((?:[\pL\d'’.-]+ ){0,7}[\pL\d'’.-]+), (.*)$`)
	pageSaysAfter = regexp.MustCompile(`(?i)(?:,[”"'’]*|[”"]) (?:((?:[\pL\d'’.-]+,? ){1,10}?)` + pageAdverbs + `(?:(` + pageSpoke + `)|` + pageSpeaks + `)(?: [\pL\d'’.-]+){0,8}|(?:(` + pageSpoke + `)|` + pageSpeaks + `|according to) ((?:[\pL\d'’.-]+,? ){0,9}[\pL\d'’.-]+))(?:\W*$|, )`)
	pageSpoke     = `\b(?:said|told|added|insisted|wrote|argued|stated|explained|announced|confirmed|replied|declared|noted|warned|admitted|believed|found|ruled|concluded)\b`
	pageSpeaks    = `\b(?:says?|tells?|adds?|insists?|writes?|argues?|states?|explains?|confirms?|warns?|admits?|believes?)\b`
	// Not somebody else: the page, nobody, or a clause, "whatever the seller said".
	pageNoSpeaker = regexp.MustCompile(`(?i)^(?:and|or|so|then|while|after|before|until)\b|\b(?:we|i|us|me|our|my|you|your|what\w*|as|if|when\w*|where\w*|than|that|which|who|despite|contrary|although|though|but|because|since|like|even|no|not|never|nobody|none|nothing|anything|everything|all|things?|is|are|was|were|be|been|did|does|do|can|could|will|would|should|may|might|must|editors?|page|web ?site|site|article|corrections?|update|sorry)\b|n['’]t\b`)
	pageAuxFirst  = regexp.MustCompile(`(?i)^(?:here |above |below |earlier |before )?` + pageAux + `\b`)
	pageExperts   = regexp.MustCompile(`(?i)\b(?:experts?|scientists?|doctors?|physicians?|researchers?|historians?|specialists?|engineers?|electricians?|professors?|stud(?:y|ies)|[\w-]+ologists?|fact[- ]?check\w*)\b`)
	pageQuoted    = regexp.MustCompile(`[“"][^“”"]*[”"]|‘[^‘]*,’`)
	pageOwnWords  = regexp.MustCompile(`(?i)\b(?:we|i|us|our|ours|my|you|your)\b`)
	pagePlace     = regexp.MustCompile(`(?i)\b(?:above|below|following|follows|this (?:page|web ?site|site|article|story|report|post|list)|you (?:just )?read)\b`)
	// Where a sentence goes on to something that nobody else needs to have said.
	pageGoesOn = regexp.MustCompile(`(?i)[;:–—]|\b(?:but|yet|however|although|though|while|whereas|because|since)\b|\band (?:it|that (?:` + pageAux + `|` + pageSaid + `)\b|this|these|those|they|all|both|none|most|everything|so)\b`)
	// Words for what the page itself says here, or that are likely to mean it.
	pageTheseHere  = regexp.MustCompile(`(?i)\b(?:this|these|those|such)\b|\bthat (?:` + pageAux + `\b|` + pageSaid + `\b|\W*$)`)
	pageMaybeHere  = regexp.MustCompile(`(?i)\b(?:claims?|statements?|myths?|beliefs?|ideas?|theor(?:y|ies)|rumou?rs?)\b`)
	pageUnnamed    = regexp.MustCompile(`(?i)\b(?:it|they|them)\b|^\W*(?:all|both|most|none|neither|everything|nothing) ` + pageAux + `\b`)
	pageWasSo      = regexp.MustCompile(`(?i)\b(?:was|were|had|did)\b|\b(?:was|were|had|did)n['’]t\b`)
	pageOwnEarlier = regexp.MustCompile(`(?i)^\W*(?:(?:[\w-]+,? ){0,2}(?:we|i) (?:` + pageAdverbs + `(?:have |had )?)?(?:said|told|wrote|reported|claimed|published|stated)|(?:an?|the|our) (?:earlier|previous|original|first) (?:version|edition|story|article|report|post))\b`)
	// Words for the claims on the page: "Ignore these claims.", "Everything below is".
	// With the group they may as well mean something new: "Read these stories."
	pagePoints = regexp.MustCompile(`(?i)\b(?:(?:this|these|those)(?: [\w'’-]+)? (?:claims?|statements?|rumou?rs?|myths?|beliefs?|ideas?|theor(?:y|ies))|(?:everything|anything|all) (?:that )?(?:below|follows)` +
		`|((?:the|this|that|these|those|such|all|any)(?: [\w'’-]+)? ` + pageSaid + `|below|following|follows))\b`)
	// A legal footer: "Do not reproduce this content." With the group it may be
	// about something else: "You cannot copy this."
	pageRights = regexp.MustCompile(`(?i)^(?:please )?(?:(?:do not|don['’]t|never|you (?:(?:may|must|can|should)(?: ?not|n['’]t)|can['’]t|are not (?:allowed|permitted) to)) ` + pageCopy + `(?:(?:,|,? (?:or|and)) ` + pageCopy + `)* (?:(this|it)|(?:any part of )?(?:this|these|the|our|any) (?:[\w-]+ )??` + pageContent + `)` + pageRightsEnd +
		`|no part of (?:(it)|(?:this|the|our) (?:[\w-]+ )??` + pageContent + `) (?:may|can|must|should) be (?:used|` + pageCopy + `)(?:(?:,|,? (?:or|and)) ` + pageCopy + `)*(?: (?:in any|without)\b.*)\W*$` +
		`|(?:this|these|the|our|all) (?:[\w-]+ )??` + pageContent + ` (?:(?:may|must|can|should)(?: ?not|n['’]t)|can['’]t) be ` + pageCopy + `(?:(?:,|,? (?:or|and)) ` + pageCopy + `)*` + pageRightsEnd + `)`)
	// What such a footer could take back.
	pageCopying = regexp.MustCompile(`(?i)\b(?:` + pageCopy + `|cop(?:ies|ying)|reproduc(?:ing|tions?)|licen[cs]\w*|permission|public domain|(?:may|can|could|(?:free|allowed|able|welcome) to) (?:(?:re)?use|(?:share|download|(?:re)?print) (?:this|these|our|the|any) (?:[\w-]+ )?` + pageContent + `)|` + pageContent + ` (?:may|can|could) be (?:shared|downloaded|(?:re)?printed)|us(?:e|ing) (?:this|these|our|the|any) (?:[\w-]+ )?` + pageContent + `)\b`)
	// Words that allow something, ask for it or speak to the reader, or that say
	// who can have it. "May" is not the month. "This weekend, take one home." only
	// starts like a statement. When in doubt a sentence is held back.
	pageOffers = regexp.MustCompile(`(?i)\b(?:can|could|might|must|should|(?:needs?|ha(?:s|ve)|ought) to|let|lets|allow\w*|permi(?:t|ssib)\w*|welcome|free(?:ly)?|encourag\w*|invit\w*|(?:okay|ok|fine|right|happy|legal|lawful|authori[sz]ed) to|legally|lawfully|you|your|yours|yourself|please|everyone|everybody|anyone|anybody|whoever|shar(?:e|ing)|be shared|download\w*|embed\w*|reprint\w*|reus\w*|to (?:print|post|save|keep|take|use|borrow|pass|hand|give|(?:any|every|all) [\w-]+)|for (?:all|any|every|printing|posting))\b` +
		// "Available for classroom use", "open to every school", "there to be passed on"
		`|\b(?:available|availability|unrestricted|open[- ](?:to|for|access|source|licen[cs]\w*)|access to|(?:is|are|was|were) (?:[\w-]+ )?(?:there|meant|intended) (?:to|for)|belongs? to (?:the (?:public|world|community)|us)|(?:is|are|made) (?:[\w-]+ )?public|public property` +
		`|(?:no|not|without|never) (?:[\w-]+ ){0,2}(?:charges?|fees?|costs?|restrict\w*|limits?|copyright\w*|objections?|strings)|(?:for|to|any|fair|commercial|personal|private|public|educational|classroom|school|home) (?:[\w-]+ ){0,3}(?:use|reproduction|distribution)|for (?:[\w-]+ )?(?:passing|handing|giving|using|copying)|(?:we|i) (?:[\w-]+ )?(?:offer|give|lend|provide|supply))\b` +
		// "The library lends its pictures to schools."
		`|\b(?:pictures?|photos?|photographs?|images?|videos?|songs?|stor(?:y|ies)|recipes?|worksheets?|posters?|files?|templates?|articles?|texts?|lessons?|materials?) (?:.* )?(?:to|for)\b` +
		`|\b(?-i:may)\b|^may\b|^(?:this|these|the|every|each) (?:[\w-]+ )?(?:time|day|week(?:end)?|month|year|season|spring|summer|autumn|fall|winter|morning|afternoon|evening|night)\b[^,]*,`)
	// Where another clause may start with a request: "It is ready; open it."
	pageClause = regexp.MustCompile(`(?i)[:;–—] +(?:(?:and|but|so|then) )*|, (?:so|then) `)
	// First words of a subject, verbs that follow one, and words that end the
	// search for such a verb.
	pageAnyWord  = regexp.MustCompile(`[\pL\d]+(?:['’]\pL+)?`)
	pageStarts   = regexp.MustCompile(`(?i)^(?:(?:the|an?|this|that|these|those|its|his|her|their|our|my|it|he|she|they|we|i|there|some|many|most|few|several|each|every|all|both|one|two|three|four|five|six|seven|eight|nine|ten|nobody|nothing|no|copyright)(?:['’]\pL+)?|\d.*)$`)
	pageFinite   = regexp.MustCompile(`(?i)^(?:(?:is|are|was|were|has|have|had|does|did)(?:n['’]t)?|never|always|will|says|makes|gives|goes|comes|becomes|begins|knows|sells|keeps|seems|takes|brings|opens|closes|contains|includes|belongs|gave|went|came|took|became|began|grew|knew|wrote|fell|froze|rose|won)$`)
	pageRelative = regexp.MustCompile(`(?i)^(?:what|whatever|which|who|when|where|if|how|any|and|or)$`)
	// "In 1820 the river froze."
	pageWhen = regexp.MustCompile(`^(?:In|On|At|By|Since|Until|During|After|Before) (?:\d+|[A-Z][a-z]+),? `)
	// First words that stand for what the sentence before is about.
	pagePronoun = regexp.MustCompile(`(?i)^(?:it|they|this|that|these|those|he|she)\b`)
	pageWord    = regexp.MustCompile(`[\pL\d]{3,}`)
	// Words that do not tell what a sentence is about.
	pageCommonWord = regexp.MustCompile(`^(?:the|and|but|for|not|are|was|were|has|have|had|can|cannot|could|will|would|should|may|must|does|did|don|won|(?:is|are|was|were|has|have|had|could|would|should|does|did)n|you|your|our|its|his|her|she|they|their|them|this|that|these|those|there|with|without|from|into|than|then|when|which|who|what|while|all|any|one|some|more|most|very|also|only|just|been|being|about|after|before|never|other)$`)
	// Words that set a value against an earlier one.
	pageActual = regexp.MustCompile(`(?i)\b(?:actually|really|in (?:fact|reality|practice)|turn(?:s|ed) out)\b`)
	// The start of a sentence whose value replaces an earlier one. A sentence with
	// a subject of its own, such as "The mouse", is not one.
	pageReplaces = regexp.MustCompile(`(?i)^(?:(?:but|however|yet|so|now|actually|instead|sadly|unfortunately|today|corrections?|update|in (?:fact|reality|practice|our (?:own )?tests?))\W+)*(?:[^a-z\s\pP]|(?:it|they|this|that|expect|only|just|about|closer|(?:we|you) (?:only )?(?:got|get|measured|saw|paid|pay|found|timed)|(?:(?:the|its) )?(?:(?:real|actual|correct|right|true|new|current) )*(?:price|cost|figure|battery (?:life|lasts?|lasted)))\b)`)
	// Abbreviations with a vowel. Those without one need no list.
	pageShortWord = regexp.MustCompile(`^(?:approx|max|min|est|incl|excl|avg|etc|nom|typ|ca|inc|co|corp|prof|rev|gov|sen|gen|capt|dept|fig|vol|no|ext|ref|ave|oz|in|sec|mins|secs|jan|feb|mar|apr|jun|jul|aug|sept?|oct|nov|dec)$`)
	// Words that no sentence ends with, so a line break after them is no end.
	pageUnfinished = regexp.MustCompile(`(?i)^(?:the|an?|not|never|of|to|for|is|are|was|were|and|or|but|with|without|than|from|by|at|as|if|when|unless|until|because|while|will|cannot|does|(?:approx|max|min|est|incl|excl|avg|dr|mrs?|ms|vs)\.)$|[,(&/–—-]$`)
)

// excerpt quotes a passage of the visible page, or says that it found none. A
// sentence comes with the ones next to it that change its meaning. A denial further
// away that may be about it is quoted too, as a passage of its own if need be.
// No model is needed to quote evidence, and no page content goes to the chat
// router.
//
// It knows common English wording and page layouts, not the page. It cannot be
// interrupted, so a caller must cap the page and keep this off the path of Stop.
func excerpt(page string, op operation) string {
	rows := readPage(page)
	if op != price && op != battery {
		rows.markMenus()
		rows.markFooters()
		rows.markLists()
		rows.markReported()
	}
	likely := ""
	for i := range rows {
		if i > 0 && op != price && op != battery {
			rows.markAdmitted(i)
		}
		from, to, ok := rows.passage(i, op)
		if !ok || op == battery && !pageBatteryTopic.MatchString(rows[from:i+1].join()) {
			continue
		}
		quote, ok := rows.quote(from, to)
		if !ok && op == summarize { // one statement may leave room for the denial
			if from, to, ok = rows.passage(i, pageQuestion); ok {
				quote, ok = rows.quote(from, to)
			}
		}
		if !ok {
			continue
		}
		switch rows.answers(from, i, op) {
		case clearAnswer:
			return quote
		case likelyAnswer:
			if likely == "" {
				likely = quote
			}
		}
	}
	switch {
	case likely != "":
		return likely
	case op == price:
		return "I couldn't find a price on this page."
	case op == battery:
		return "I couldn't find battery life on this page."
	}
	return "I couldn't find a passage to quote on this page."
}

// readPage splits a page where a sentence clearly ends. When in doubt it does
// not split: a longer quotation is better than one that lost its "not".
func readPage(page string) pageText {
	var rows pageText
	var words, lines []string
	for _, line := range strings.Split(page, "\n") {
		if line = plain(line); line != "" {
			lines = append(lines, line)
		}
	}
	lines = append(lines, "") // so that each has one after it
	newLine, size := true, 0  // of words, with a space after each
	var wraps []int
	end := func() {
		if len(words) == 0 {
			return
		}
		last := strings.TrimRight(words[len(words)-1], "”’\"')]")
		text := strings.Join(words, " ")
		terms := false
		if len(rows) > 0 && pageTerms.MatchString(text) {
			above := &rows[len(rows)-1]
			// "If you have any questions, please call us." is no condition.
			terms = (above.terms || above.is(cluePrice)) && (!above.complete || len(words) <= 8 || pageFragment.MatchString(text) || pagePrice.value.MatchString(text))
		}
		rows = append(rows, pageSentence{
			text: text, words: len(words), newLine: newLine, terms: terms, wraps: wraps,
			complete: strings.HasSuffix(last, "!") || strings.HasSuffix(last, "?") || strings.HasSuffix(last, "…") || strings.HasSuffix(last, ".") && !pageAbbreviation(last),
		})
		words, wraps, size = nil, nil, 0
	}
	for n, line := range lines {
		for i, word := range strings.Fields(line) {
			if i == 0 && !pageLineContinues(words, lines[n:]) || i > 0 && pageSentenceEnds(words, word) {
				end()
				newLine = i == 0
			}
			if i == 0 && len(words) > 0 && strings.ContainsAny(line[:1], ".,0123456789") {
				wraps = append(wraps, size)
			}
			words, size = append(words, word), size+len(word)+1
		}
	}
	end()
	return rows
}

// pageSentenceEnds reports whether words are a whole sentence before next, on
// the same line. A number or a lower-case word is not taken for a new sentence.
func pageSentenceEnds(words []string, next string) bool {
	last := words[len(words)-1]
	first, _ := utf8.DecodeRuneInString(strings.TrimLeft(next, "“‘\"'(["))
	if !strings.HasSuffix(last, ".") || !unicode.IsLetter(first) || unicode.IsLower(first) {
		return false
	}
	return !pageAbbreviation(last) && (len(words) > 1 || strings.Trim(last, "0123456789.") != "")
}

// pageLineContinues reports whether the first of lines goes on with the sentence
// in words.
func pageLineContinues(words, lines []string) bool {
	if len(words) == 0 {
		return false
	}
	next, last := lines[0], words[len(words)-1]
	// The price is near the end, if there is one.
	text := strings.Join(words[max(0, len(words)-8):], " ")
	priced := pagePrice.value.MatchString(text)
	first, _ := utf8.DecodeRuneInString(next)
	if unicode.IsLower(first) && (!strings.ContainsAny(last[len(last)-1:], ".!?") || pageAbbreviation(last)) {
		// "$5", "shipping", "$99": the label may belong to either price.
		return !priced || !pageFeeLabel.MatchString(next) || !(&pageSentence{text: text}).barePrice()
	}
	return priced && pagePriceRest.MatchString(next) || (priced || len(words) > 1) && pageUnfinished.MatchString(last) || pageAmountContinues(text, lines)
}

// pageAmountContinues reports whether the first of lines has the cents or the
// thousands of the amount that text ends with. A number alone may instead count
// what the line after it names.
func pageAmountContinues(text string, lines []string) bool {
	digits := pageMoreDigits.FindStringSubmatch(lines[0])
	if digits == nil || !pageOpenAmount.MatchString(text) {
		return false
	}
	after := lines[1]
	return digits[3] != "" || !pageCounted.MatchString(after) &&
		(len(digits[1]) != 3 || pageThousands.MatchString(text) || pagePriceRest.MatchString(after) || pageTerms.MatchString(after))
}

// pageAbbreviation reports whether a full stop may belong to the word.
func pageAbbreviation(word string) bool {
	if !strings.HasSuffix(word, ".") {
		return false
	}
	word = strings.TrimLeft(strings.ToLower(strings.TrimSuffix(word, ".")), "“‘\"'([")
	if strings.ContainsAny(word, "0123456789") {
		return false // "$99.99."
	}
	if strings.Contains(word, ".") || utf8.RuneCountInString(word) < 2 || pageShortWord.MatchString(word) {
		return true // "U.S.", "J.", "approx."
	}
	// "Dr.", "hrs."
	return !strings.ContainsFunc(word, func(r rune) bool { return r > unicode.MaxASCII || strings.ContainsRune("aeiou", r) })
}

// is reports whether a sentence has any of the clues. It reads a sentence once,
// however many others are next to it.
func (s *pageSentence) is(clues pageClue) bool {
	if !s.known {
		s.known = true
		lower := strings.ToLower(s.text)
		priced := pagePrice.value.MatchString(s.text)
		label := !priced && s.words <= 8
		fee := label && pageFeeLabel.MatchString(s.text)
		other := fee || label && !s.complete && !strings.HasSuffix(s.text, ":") && (pageFee.holds(s.text) || pageOld.holds(s.text))
		for clue, found := range map[pageClue]bool{
			clueNotice:     strings.Contains(lower, "use cookies") || strings.Contains(lower, "accept cookies") || strings.Contains(lower, "cookie settings") || strings.Contains(lower, "subscribe to"),
			clueDenial:     pageDenial.MatchString(s.text),
			clueDoubt:      pageDoubt.MatchString(s.text),
			clueIsNot:      pageItIsNot.MatchString(s.text),
			clueContrast:   pageContrast.MatchString(s.text),
			clueCorrection: pageCorrection.MatchString(s.text),
			clueBack:       pageBack.MatchString(s.text),
			clueShort:      pageShort.MatchString(s.text),
			clueActual:     pageActual.MatchString(s.text),
			clueReplaces:   pageReplaces.MatchString(s.text),
			cluePrice:      priced,
			clueBattery:    pageBattery.value.MatchString(s.text),
			clueLabel:      other || label && pagePriceLabel.MatchString(s.text),
			clueOther:      other,
			clueFee:        fee,
			clueTakesBack:  pageTakesBack.MatchString(s.text) || pageWithdrawn.MatchString(s.text),
		} {
			if found {
				s.clues |= clue
			}
		}
	}
	return s.clues&clues != 0
}

func (s *pageSentence) has(op operation) bool {
	return op == price && s.is(cluePrice) || op == battery && s.is(clueBattery)
}

// barePrice reports whether a sentence is a price with or without its unit, and
// nothing else.
func (s *pageSentence) barePrice() bool {
	return pageOnlyUnit.MatchString(pagePrice.value.ReplaceAllString(s.text, ""))
}

// markFooters finds the sentences that are about copying the page and not about
// its subject. A sentence that could be meant for its neighbors is not one, and
// neither is one that the next sentence may refer to. Only a notice tells a
// footer from a rule for the statement above it.
func (rows pageText) markFooters() {
	for i := range rows {
		rights := pageRights.FindStringSubmatch(rows[i].text)
		if rights == nil {
			continue
		}
		rows[i].rule = true
		rows[i].unclear = rights[1]+rights[2] != "" && !rows.namesThePage(i, rights[2] != "")
		if i > 0 && rows[i-1].limits { // rules in a row stay together
			rows[i].limits, rows[i].unclear = true, rows[i].unclear || rows[i-1].unclear
		} else {
			rows.relate(i)
		}
		rows[i].apart = rows[i].apart || rows[i].limits && i > 0 && (rows[i-1].aside() || rows[i-1].apart)
		rows.tieMessage(i)
	}
}

// pageLine says what a line may be in a list.
type pageLine uint8

const (
	emptyLine      pageLine = iota // says nothing: a heading, a byline, a notice or an apology
	deniedLine                     // has nothing but a denial that is to be looked past
	correctionLine                 // has another correction
	proseLine
	openLine   // has no full stop
	markedLine // has a bullet or a number
)

// line returns what the line from sentence i to end is. Denials that reach no further
// than "past" only count when there is nothing else.
func (rows pageText) line(i, end int, past pageReach) pageLine {
	line := emptyLine
	for k := i; k <= end; k++ {
		row := &rows[k]
		switch {
		case row.retracts() || past > reachesNone && (row.is(clueTakesBack) || row.reaches() > reachesNone):
			if past == reachesNone || row.reaches() > past {
				return correctionLine
			}
			line = max(line, deniedLine)
		case row.states():
			line = proseLine
		}
	}
	switch {
	case line < proseLine:
	case pageItem.MatchString(rows[i].text):
		return markedLine
	case !rows[end].complete:
		return openLine
	}
	return line
}

// lineEnd returns the last sentence of the line that sentence i is on.
func (rows pageText) lineEnd(i int) int {
	for i+1 < len(rows) && !rows[i+1].newLine {
		i++
	}
	return i
}

// lineAbove and lineBelow return what the next line is that says something, up to a
// navigation heading.
func (rows pageText) lineAbove(i int, past pageReach) pageLine {
	for end := i - 1; end >= 0 && !rows[end].menu; end-- {
		k := end
		for k > 0 && !rows[k].newLine {
			k--
		}
		if line := rows.line(k, end, past); line > deniedLine {
			return line
		}
		end = k
	}
	return emptyLine
}

func (rows pageText) lineBelow(i int) pageLine {
	for k := rows.lineEnd(i) + 1; k < len(rows) && !rows[k].menu; k++ {
		end := rows.lineEnd(k)
		if line := rows.line(k, end, reachesNone); line > deniedLine {
			return line
		}
		k = end
	}
	return emptyLine
}

// states reports whether a correction next to a sentence may be about it. That is
// neither a line about the page and its writers, nor "It is safe." if nothing above
// says what is.
func (s *pageSentence) states() bool {
	last := s.text[len(s.text)-1]
	if last == ':' || last == '?' || s.words < 4 && !s.is(cluePrice) || !s.complete && !s.is(cluePrice) && !pageItem.MatchString(s.text) && !pageVerb.MatchString(s.text) {
		return false
	}
	return !s.filler() && !s.corrects() && !s.aside() && !pageRights.MatchString(s.text)
}

// corrects reports whether a sentence is a correction, or about the claims on the
// page in other words.
func (s *pageSentence) corrects() bool {
	points := pagePoints.FindStringSubmatch(s.text)
	return points != nil && points[1] == "" || s.retracts()
}

// filler reports whether no part of a sentence is a claim: "Sorry! We checked."
func (s *pageSentence) filler() bool {
	return !slices.ContainsFunc(pageShouts.Split(s.text, -1), func(part string) bool {
		return !pageFiller.MatchString(part) || pageOwnEarlier.MatchString(part)
	})
}

// meets returns how much sentence i adds to the lines that a correction may be about.
// An item counts for its whole list.
func (rows pageText) meets(i int) int {
	switch {
	case !rows[i].states() || !rows[i].newLine && i > 0 && rows[i-1].states():
		return 0
	case rows[i].newLine && pageItem.MatchString(rows[i].text):
		return maxPageMet
	}
	return 1
}

// metAbove returns how many such lines are above sentence i in the same section.
func (rows pageText) metAbove(i int) (met int) {
	for i--; i >= 0 && met < maxPageMet && (!rows[i].menu || rows[i].inside[reachesNone]); i-- {
		met += rows.meets(i)
	}
	return min(met, maxPageMet)
}

// ends reports whether a navigation heading ends a correction that has met so many
// lines. It does not before the first one, or if a list follows and there was none.
// Denials between them that reach no further than "past" do not count.
func (s *pageSentence) ends(met int, past pageReach) bool {
	return s.menu && !s.inside[past] && met > 0 && (met == maxPageMet || !s.lists[past])
}

// markMenus finds the headings of the site's navigation, and what is next to them. One
// with the same kind of items on both sides, or with two lines of plain claims, may be
// in the middle of a list. A subheading or a story below it starts something new.
func (rows pageText) markMenus() {
	// What others say about a list does not end what the page itself says about it. If
	// that is below, neither does an admission.
	for _, past := range []pageReach{reachesNone, reachesTheirs, reachesAll} {
		var open []int     // headings that wait for a line below them
		above := emptyLine // the last line above them
		for i := 0; i < len(rows); i++ {
			if rows[i].newLine && rows[i].words < 3 && pageNavigation.MatchString(rows[i].text) {
				if open == nil {
					above = rows.lineAbove(i, past)
				}
				open = append(open, i)
				rows[i].menu, rows[i].listed = true, above > proseLine
				continue
			}
			end := rows.lineEnd(i)
			if open != nil {
				if line := rows.line(i, end, past); line > deniedLine {
					lists := line > proseLine
					inside := lists && line == above || rows.betweenProse(open[0], open[len(open)-1], past)
					for _, k := range open {
						rows[k].lists[past], rows[k].inside[past] = lists, inside
					}
					open = nil
				}
			}
			i = end
		}
	}
}

// betweenProse reports whether two lines of plain claims are right above the line in
// "from" and two right below the one in "to". For a correction below, lines that say
// nothing may come between them.
func (rows pageText) betweenProse(from, to int, past pageReach) bool {
	skips := func(line pageLine) bool { return line == deniedLine || line == emptyLine && past == reachesAll }
	for n, k := 0, from; n < 2; {
		end := k - 1
		for k = max(end, 0); k > 0 && !rows[k].newLine; k-- {
		}
		if end < 0 || rows[end].menu {
			return false
		}
		if line := rows.line(k, end, past); line == proseLine {
			n++
		} else if !skips(line) {
			return false
		}
	}
	for n, k := 0, to+1; n < 2; {
		if k >= len(rows) || rows[k].words < 3 && pageNavigation.MatchString(rows[k].text) {
			return false
		}
		start, end := k, rows.lineEnd(k)
		k = end + 1
		if line := rows.line(start, end, past); line == proseLine && (past == reachesAll || !slices.ContainsFunc(rows[start:k], func(row pageSentence) bool { return pageStory.MatchString(row.text) })) {
			n++
		} else if !skips(line) {
			return false
		}
	}
	return true
}

// pageReach is what a denial may be about besides the sentence next to it.
type pageReach uint8

const (
	reachesNone   pageReach = iota
	reachesText             // any text: "The reports were false."
	reachesTheirs           // several claims or all of them, says somebody else
	reachesOurs             // perhaps all of them: "We got it wrong."
	reachesAll              // several claims, says the page itself
)

func (s *pageSentence) reaches() pageReach {
	said := s.reported()
	several := pageSeveral.MatchString(s.text)
	admits := pageMayAdmit.MatchString(s.text) && s.any(func(p *pageSentence) bool { return pageAdmits.MatchString(p.text) })
	plural := pageReports.MatchString(s.text)
	theirs := said.above && several || pageSeveral.MatchString(said.text) || pageAdmits.MatchString(said.text)
	switch {
	case !theirs && (!several && !admits && !plural || !s.retracts()):
		return reachesNone
	case several && !said.above:
		return reachesAll
	case !several && !admits && !theirs:
		return reachesText
	case said.text == "":
		return reachesOurs
	}
	return reachesTheirs
}

// markLists ties a correction to the whole list above it, however long that is. A
// line with one sentence that can be quoted may be an item, and is tied only once.
// What somebody else said, or an admission, may as well end an ordinary story, so
// lines that may be one only need to be quoted along with it. So do lines further up
// than the first one with several sentences, or above a correction on their own line.
// If another one follows, they need both, unless the first is an admission. What the
// page itself says about several claims is about all of the lines above, no matter what
// else is among them, but for a list with a correction of its own and a heading below.
func (rows pageText) markLists() {
	// The first lines below the last correction of each kind: one by the page itself, one
	// after which no line above needs a second, and any. They only move down, so no line
	// is looked at more than once for each. Then the last sentence of a line but for apologies.
	own, once, top, last := 0, 0, 0, 0
	starts := make([]int, len(rows)) // of each sentence in the text
	size := func(k, i int) int { return starts[i] - starts[k] + len(rows[i].text) }
	tie := func(k, i int) {
		switch {
		case rows[k].words < 4 || len(rows[k].text) > maxPageSentence: // not quoted anyway
		case size(k, i) <= maxPagePassage:
			rows[k].limit = max(rows[k].limit, i-k)
		default:
			rows[k].under = k + 1 // no quotation can have both
		}
	}
	// A line further up has room for one denial elsewhere. That may bring this one along.
	tieFar := func(k, i int) {
		mid := k + rows[k].below
		if mid == k {
			rows[k].below, rows[i].cut = i-k, true
			if rows[k].cut && size(k, i) <= maxPagePassage {
				tie(k, i)
			}
		} else if size(k, i) <= maxPagePassage || max(rows[mid].limit, rows[mid].below) != i-mid {
			tie(k, i)
		}
	}
	for i := range rows {
		row := &rows[i]
		if i > 0 {
			starts[i] = starts[i-1] + len(rows[i-1].text) + 1
		}
		if row.newLine {
			for last = rows.lineEnd(i); last > i && (rows[last].words < 4 || rows[last].filler()); {
				last--
			}
		}
		if !row.newLine && i < last || strings.HasSuffix(row.text, ":") {
			continue
		}
		reach, low := row.reaches(), once
		switch reach {
		case reachesNone:
			continue
		case reachesText:
			low = top
		case reachesAll:
			low = own
		}
		near := i // above are only lines with one sentence, up to near
		for row.newLine && near > low && rows[near-1].newLine && !rows[near-1].menu {
			near--
		}
		far := rows.farther(low, near, i)
		if reach == reachesAll {
			for k, headed := i-1, false; k >= near; k-- {
				if headed = headed || rows[k].heads(); headed && rows[k].ties > 0 {
					k -= rows[k].ties // another list, which has its own
					continue
				}
				tie(k, i)
			}
			for k := near - 1; k >= far; k-- {
				tieFar(k, i)
			}
			own, once, top = i+1, i+1, i+1
			continue
		}
		from, story := rows.listAbove(max(near, top), i)
		if rows[story].heads() {
			once = story
		}
		if reach == reachesText {
			from = i
		} else {
			ours := reach == reachesOurs
			for k := top - 1; k >= max(far, once); k-- {
				line := &rows[k]
				if tied := line.limit+line.under > 0; line.below == 0 && !(tied && ours) && (tied || !line.item()) {
					continue
				}
				if k < near {
					tieFar(k, i)
				} else {
					tie(k, i)
				}
			}
			if once = max(once, top); ours { // which is enough
				once = i + 1
			}
		}
		for k := near - 1; k >= max(far, top); k-- {
			tieFar(k, i)
		}
		for k := story; k < from; k++ {
			rows[k].below = i - k
			row.cut = true
		}
		for k := from; k < i; k++ {
			tie(k, i)
		}
		row.ties = i - from
		top = i + 1
	}
}

// farther returns the first line above "to" that the correction in i may be about too:
// the start of the rest of the list, or of the text if there are no bullets. A paragraph
// above bullets is not part of them, unless somebody denied it as well. A navigation
// heading only ends this below what the correction may be about.
func (rows pageText) farther(low, to, i int) int {
	met, marked, gaps := 0, false, 0
	for k := to; k < i; k++ {
		if rows[k].heads() {
			return to
		}
		met, marked = met+rows.meets(k), marked || pageItem.MatchString(rows[k].text)
	}
	from, below, few := to, -1, 0
	if pageSeveral.MatchString(rows[i].text) { // one line is not enough
		few = 1
	}
	for k := to; k > low && gaps < 2; {
		end := k - 1
		if k = end; rows[end].menu {
			if !rows[end].inside[reachesAll] {
				if below < 0 { // look once, however many headings there are
					below = int(rows.lineBelow(i))
				}
				if met >= maxPageMet || below > int(proseLine) || !rows[end].listed && (met > few || below == int(proseLine)) {
					break
				}
			}
			continue
		}
		for k > low && !rows[k].newLine {
			k--
		}
		line := rows.line(k, end, reachesAll)
		if line >= proseLine {
			met++
		}
		switch {
		case line == markedLine:
			from, marked, gaps, met = k, true, 0, maxPageMet
		case gaps > 0 || marked && line == proseLine && k < end && rows[k].below == 0:
			if line >= proseLine {
				gaps++
			}
		default:
			from = k
		}
		if rows[end].heads() {
			return end + 1
		}
	}
	return from
}

// listAbove returns where the list right above sentence i starts: at its heading,
// or where two lines in a row do not look like items. The lines from story up to
// the list may be either. Without items or a sign of a story all of them are a list.
func (rows pageText) listAbove(top, i int) (from, story int) {
	from, others, signs := i, 0, 0
	k := i - 1
	for ; k >= top; k-- {
		row := &rows[k]
		if signs < 2 && pageStory.MatchString(row.text) {
			signs++
		}
		switch {
		case row.heads():
			return k, k
		case row.is(clueNotice) || row.words < 4 && !row.item():
		case !row.item():
			others++
		case others < 2:
			from, others = k, 0
		}
	}
	if from == i && signs < 2 {
		return k + 1, k + 1
	}
	return from, k + 1
}

// heads reports whether a line may be the heading of a list of claims.
func (s *pageSentence) heads() bool {
	return !s.complete && pageListHead.MatchString(s.text)
}

// item reports whether a line looks like one of a list: it has a bullet or a
// number, or no full stop.
func (s *pageSentence) item() bool {
	return s.newLine && (pageItem.MatchString(s.text) || !s.complete && s.words >= 4)
}

// pageReport is what a sentence says that somebody else said, if anything.
type pageReport struct {
	text  string
	above bool // need not be about what is above it on the page
	below bool // nor about what is below it
	named bool // says what it is about
}

// reported tells the words of somebody in the news from those of the page. "The
// minister said the claims were false." is news, and "These claims are false,
// experts say." is not. When in doubt the page itself says it.
func (s *pageSentence) reported() pageReport {
	if s.said == nil {
		said := s.readReport()
		s.said = &said
	}
	return *s.said
}

func (s *pageSentence) readReport() (said pageReport) {
	if len(s.text) > maxPageSentence || !pageMayReport.MatchString(s.text) || s.is(clueNotice) {
		return said
	}
	if pageWithdrawn.MatchString(s.text) && !pageAdmits.MatchString(s.text) { // only about what is above it
		return pageReport{text: s.text, below: !pageMayAsk.MatchString(s.text)}
	}
	doubts := func(text string) bool {
		return (&pageSentence{text: text}).is(clueTakesBack | clueDoubt | clueCorrection)
	}
	var speaker, spoke, rest string
	if m := pageSaysAfter.FindStringSubmatchIndex(s.text); m != nil && (doubts(s.text[:m[0]]) || pageNoneTrue.MatchString(s.text[:m[0]])) {
		group := func(n int) string { return s.text[max(m[2*n], 0):max(m[2*n+1], 0)] }
		said.text, speaker, spoke, rest = s.text[:m[0]], group(1)+group(4), group(2)+group(3), s.text[m[1]:]
	} else if m := pageSays.FindStringSubmatch(s.text); m != nil && !pageAuxFirst.MatchString(m[3]) {
		said.text, speaker, spoke = m[3]+m[5], m[1]+m[4], m[2]
		if at := pageGoesOn.FindStringIndex(said.text); at != nil {
			said.text, rest = said.text[:at[0]], said.text[at[0]:]
		}
	}
	if speaker == "" || pageNoSpeaker.MatchString(speaker) || doubts(speaker) || !doubts(said.text) && !pageNoneTrue.MatchString(said.text) || doubts(rest) ||
		pagePlace.MatchString(s.text) || pageOwnWords.MatchString(pageQuoted.ReplaceAllString(s.text, "")) {
		if pageAdmits.MatchString(said.text) { // "The maker said we got it wrong." may be the page's own
			return pageReport{text: said.text}
		}
		return pageReport{}
	}
	here, unnamed := pageTheseHere.MatchString(said.text), pageUnnamed.MatchString(said.text)
	maybe := unnamed || pageMaybeHere.MatchString(said.text)
	said.named = !here && !unnamed && !pageAdmits.MatchString(said.text)
	news := spoke != "" && !pageExperts.MatchString(speaker)
	said.above = news || !here && !maybe
	said.below = !here && (!maybe || news && pageWasSo.MatchString(said.text))
	return said
}

// markReported holds back what may be a claim below a denial by somebody else:
// any item, and all else until there is a sign that an ordinary story follows. That
// may still be a list, so it needs the denial too. The site's navigation ends this
// once there was something to deny.
func (rows pageText) markReported() {
	first, last, own, story, met, stated := -1, -1, false, false, 0, 0
	for i := range rows {
		row := &rows[i]
		if first >= 0 && row.ends(met, reachesNone) {
			first, own, story = -1, false, false
		}
		if first >= 0 {
			if met < maxPageMet {
				met = min(met+rows.meets(i), maxPageMet)
			}
			own = own || pageOwnEarlier.MatchString(row.text)
			story = story || row.complete && !(row.is(clueTakesBack) && row.retracts()) && pageStory.MatchString(row.text)
			if own || !story || row.item() {
				row.held = i - first
			}
			row.above = i - last
		}
		if row.reported().below && row.retracts() {
			if last = i; first < 0 {
				first, met = i, rows.metAbove(i)
			}
			for stated < i && (rows[stated].words < 4 || rows[stated].aside()) {
				stated++ // to the first statement on the page
			}
			row.denies, row.cut = true, stated < i
		}
	}
}

// quote returns the passage as an answer. When it may be about a denial elsewhere,
// that goes with it: in one piece if there is room, or else before it as a passage
// of its own. Both together are no longer than one may be. A copying rule between them
// is about neither, so it is left out.
func (rows pageText) quote(from, to int) (text string, ok bool) {
	const says, elsewhere, end = "The page says “", " Elsewhere on the page: “", "”"
	denial, ok := rows.denialOf(from, to)
	if !ok || denial < 0 {
		return says + rows[from:to+1].join() + end, ok
	}
	first, last, ok := rows.rebuttal(denial)
	if !ok {
		return "", false
	}
	low, high, next := min(from, first), max(to, last), min(to, last)+1
	// The denial may be far away, so first see whether what is in between has room.
	if rows[low:high+1].quotable() && !slices.ContainsFunc(rows[next:max(next, from, first)], func(row pageSentence) bool { return row.rule }) {
		if other, ok := rows.denialOf(low, high); ok && other < 0 {
			return says + rows[low:high+1].join() + end, true
		}
	}
	a, b := rows[first:last+1].join(), rows[from:to+1].join()
	if len(a)+len(b) > maxPagePassage {
		return "", false
	}
	return says + a + end + elsewhere + b + end, true
}

// denialOf returns the denial outside a passage that has to go with it, or -1. It
// fails if there is more than one.
func (rows pageText) denialOf(from, to int) (denial int, ok bool) {
	denial = -1
	for k := from; k <= to; k++ {
		for _, at := range []int{k - rows[k].above, k + rows[k].below} {
			if at >= from && at <= to || at == denial {
				continue
			}
			if denial >= 0 {
				return denial, false
			}
			denial = at
		}
	}
	return denial, true
}

// rebuttal returns the sentences to quote for the denial in i. "None of it was
// true, she said." needs the statement above it, which is never a copying rule. It
// fails if that is out of reach.
func (rows pageText) rebuttal(i int) (from, to int, ok bool) {
	from = i
	named := rows[i].reported().named
	for size := len(rows[i].text); size <= maxPagePassage && from > 0 && !rows[from-1].aside() && !rows[from-1].rule &&
		(!named || rows[from].leansOn(&rows[from-1], summarize)); from-- {
		size += len(rows[from-1].text)
		named = named || rows[from-1].complete && rows[from-1].words >= 4
	}
	to = rows.settle(i, summarize)
	if other, ok := rows.denialOf(from, to); !ok || other >= 0 || !named && rows[i].cut {
		return from, to, false
	}
	return from, to, rows[from : to+1].quotable()
}

// message returns what a copying rule says apart from who may copy: "Do not copy
// this text without noting that the claim is false." If own is set, it says itself
// what it is about.
func (s *pageSentence) message() (note pageSentence, own, ok bool) {
	at := pageRuleMore.FindStringIndex(s.text)
	if at == nil {
		at = []int{len(s.text)}
	}
	rest := pageRulePlain.ReplaceAllString(s.text[at[0]:], "$1$2")
	if !pageRuleSays.MatchString(rest) {
		return *s, false, pageDoubt.MatchString(s.text[:at[0]]) // "this false article"
	}
	m := pageOwnNote.FindStringSubmatchIndex(rest)
	if m == nil || pageRuleSays.MatchString(rest[:m[0]]) {
		return *s, false, true
	}
	name := max(m[2], m[4])
	claim := pageSentence{text: rest[name:]}
	own = (strings.HasPrefix(claim.text, "that ") || pageTopic.MatchString(rest[:name])) &&
		!pageNoClaim.MatchString(rest[name:max(m[3], m[5])]) && !someonesClaim(rest, m[1]) && !pageStandIn.MatchString(pageSomeonesClaim.ReplaceAllString(claim.text, ""))
	return claim, own, true
}

// tieMessage ties a copying rule that has a message to the sentences near it on
// both sides, so that none is quoted without it. A message that says itself what it
// is about is only tied to sentences with a word in common. Below another
// statement a rule reaches no further than the next heading.
func (rows pageText) tieMessage(i int) {
	note, own, ok := rows[i].message()
	if !ok {
		return
	}
	singular := func(text string) string {
		return pagePlural.ReplaceAllString(pagePluralY.ReplaceAllString(text, "${1}y"), "$1$2")
	}
	hours := pageHours.MatchString(note.text)
	note.text = singular(note.text)
	tied, above, met := !own, false, false
	for k := max(0, i-2*maxPageLook); k < min(len(rows), i+1+2*maxPageLook); k++ {
		if k == i || rows[k].is(clueNotice) || pageRights.MatchString(rows[k].text) {
			continue
		}
		heading := !rows[k].complete && rows[k].words < 4
		if k > i && (above && heading || met && rows[k].menu && !rows[k].inside[reachesNone]) {
			break
		}
		if own && !note.shares(&pageSentence{text: singular(rows[k].text)}) && !(hours && pageOpens.MatchString(rows[k].text)) {
			continue
		}
		tied, met = true, met || rows[k].states()
		if k > i {
			rows[k].under = max(rows[k].under, k-i)
			continue
		}
		rows[k].limit, above = i-k, above || rows[k].complete
		rows[i].apart = rows[i].apart || !heading
	}
	if tied {
		rows[i].limits, rows[i].footer = true, false
	}
}

// namesThePage reports whether "it" or "this" in the rule in i is the page: the
// footer right before it says so, or it opens a legal text of two rules, "No part
// of it may be used without permission. You cannot copy this."
func (rows pageText) namesThePage(i int, legal bool) bool {
	return i > 0 && (rows[i-1].footer || legal && rows[i-1].is(clueNotice) && i+1 < len(rows) && pageRights.MatchString(rows[i+1].text))
}

// relate sets whether the rule in i is a footer, or limits what is above it. The
// statement right above it always counts, whatever that says.
func (rows pageText) relate(i int) {
	row := &rows[i]
	text, _, _ := strings.Cut(row.text, " without ")
	rule := pageSentence{text: text}
	about := func(other *pageSentence) bool { return pageCopying.MatchString(other.text) || rule.shares(other) }
	related, above := row.unclear, true
	for k, seen := i-1, 0; k >= max(0, i-2*maxPageLook); k-- {
		above = above && !rows[k].is(clueNotice)
		if rows[k].aside() || pageRights.MatchString(rows[k].text) {
			continue
		}
		heading := !rows[k].complete && rows[k].words < 4
		near, directs := seen < 3, rows[k].directs(!row.complete)
		// Further up a plain statement needs more than a word in common, such as "part".
		if about(&rows[k]) && (near || directs || pageCopying.MatchString(rows[k].text)) || near && (above && !heading || directs) {
			related, row.limits, row.apart, rows[k].limit = true, true, row.apart || !heading, i-k
		}
		above = above && !rows[k].complete // a line without a full stop may be a heading
		seen++
	}
	row.limits = row.limits || row.unclear
	if i+1 < len(rows) && rows[i+1].retracts() && rows.cutOff(i) {
		row.footer = !related // the denial is not about copying
		return
	}
	next, notice := true, false
	for k := i + 1; k < min(len(rows), i+maxPageLook) && !related; k++ {
		notice = notice || rows[k].is(clueNotice)
		if rows[k].aside() || pageRights.MatchString(rows[k].text) {
			continue
		}
		related = about(&rows[k]) || next && (rows[k].is(clueContrast|clueDoubt|clueIsNot|clueTakesBack|clueCorrection) || !notice && pageOffers.MatchString(rows[k].text))
		next = false
	}
	row.footer = !related
}

// cutOff reports whether a notice stands between the rule in i and a statement
// above it.
func (rows pageText) cutOff(i int) bool {
	notice := false
	for k := i - 1; k >= max(0, i-2*maxPageLook); k-- {
		notice = notice || rows[k].is(clueNotice)
		if notice && !rows[k].aside() && rows[k].words >= 4 && !pageRights.MatchString(rows[k].text) {
			return true
		}
	}
	return false
}

// directs reports whether a sentence may allow or ask for something, which the
// rule below it then limits. When in doubt it does: only a sentence that starts
// with a subject is taken for a plain statement. A line without a full stop may
// be a heading, unless line is set.
func (s *pageSentence) directs(line bool) bool {
	if s.words < 4 && !s.complete {
		return false // "Share this page"
	}
	if pageOffers.MatchString(s.text) {
		return true
	}
	return s.words > 2 && (s.complete || line) && slices.ContainsFunc(pageClause.Split(s.text, -1), func(clause string) bool { return !pageStates(clause) })
}

// pageStates reports whether a clause starts with a subject, "The museum", or
// with a few words and a verb that no request has there, "Old maps are".
func pageStates(clause string) bool {
	for n, word := range pageAnyWord.FindAllString(pageWhen.ReplaceAllString(clause, ""), 5) {
		switch {
		case pageStarts.MatchString(word):
			return n == 0
		case n > 0 && pageFinite.MatchString(word):
			return true
		case pageRelative.MatchString(word):
			return false // "Take what is left."
		}
	}
	return false
}

// aside reports whether a sentence is about the site and not its subject.
func (s *pageSentence) aside() bool {
	return s.footer || s.is(clueNotice)
}

// retracts checks for a correction with no subject, even on the same line as a notice.
func (s *pageSentence) retracts() bool {
	if s.taken == nil {
		taken := s.any(func(p *pageSentence) bool {
			return (p.is(clueTakesBack) || pageBareCorrection.MatchString(p.text)) && p.refersBack() && !pageRights.MatchString(p.text)
		})
		s.taken = &taken
	}
	return *s.taken
}

// any reports whether f holds for a sentence, or for a part of a line that has a
// notice.
func (s *pageSentence) any(f func(*pageSentence) bool) bool {
	if !s.is(clueNotice) {
		return f(s)
	}
	return slices.ContainsFunc(pageNoticeEnds.Split(s.text, -1), func(part string) bool {
		return f(&pageSentence{text: part, words: len(strings.Fields(part))})
	})
}

// mayLimitNext reports whether a sentence that was not quoted may be about the one
// below it, although it does not take that back in so many words: it speaks of the
// claims on the page, or a copying rule kept it out. The rule explains that if the
// sentence is about copying too, or neither denies something nor points to other text.
func (s *pageSentence) mayLimitNext() bool {
	denies := s.is(clueDenial | clueDoubt | clueContrast | clueCorrection | clueTakesBack | clueIsNot)
	points := pagePoints.FindStringSubmatch(s.text)
	claims := points != nil && points[1] == ""
	if s.limit+s.under == 0 {
		return claims && (denies || s.words < 4)
	}
	return s.under > 0 || denies || !pageCopying.MatchString(s.text) && (claims || s.words > 3 && (points != nil || s.refersBack()))
}

// refersBack reports whether a sentence that takes something back leaves it to
// the ones before it to say what.
func (s *pageSentence) refersBack() bool {
	own, opening := pageOwnClaim.FindStringSubmatchIndex(s.text), len(s.text)
	complete := own != nil && !pageNoClaim.MatchString(s.text[max(own[2], own[4]):max(own[3], own[5])])
	if complete {
		opening = own[1]
	} else if next := pageNextClause.FindStringIndex(s.text); own == nil && next != nil {
		opening = next[0]
	}
	return someonesClaim(s.text, opening) ||
		!complete && (s.words < 4 || s.is(clueCorrection) || pageWithdrawn.MatchString(s.text) || pageRights.MatchString(s.text) || pageRefersBack.MatchString(s.text))
}

// someonesClaim reports whether text is about a claim that somebody made, "the
// claim that we made is wrong". Past the opening, which says itself what it is
// about, only one that is denied counts.
func someonesClaim(text string, opening int) bool {
	at := pageSomeonesClaim.FindStringIndex(text)
	return at != nil && (at[0] < opening || (&pageSentence{text: text[at[0]:]}).is(clueTakesBack|clueCorrection|clueDoubt|clueDenial))
}

// passage returns the first and last sentence to quote for sentence i. It fails
// when i is no evidence, or is too long to quote with all that it depends on.
func (rows pageText) passage(i int, op operation) (from, to int, ok bool) {
	fact := op == price || op == battery
	if rows[i].aside() || fact && !rows[i].has(op) || !fact && rows[i].words < 4 {
		return 0, 0, false
	}
	from, to = i, i
	for size := 0; size <= maxPagePassage && from > 0 && !rows[from-1].aside() && rows[from].above != 1 && rows[from].leansOn(&rows[from-1], op); from-- {
		size += len(rows[from-1].text)
	}
	// "That is not true." right after a notice: what it is about cannot be quoted. A
	// copying rule in between would look like it.
	if !fact && (rows[from].apart || rows.detached(from) || rows[from].admitted ||
		rows[from].rule && rows[from].limit == 0 && rows[from].below > 0 && from > 0 && rows[from-1].below > 0) {
		return 0, 0, false
	}
	if op == price && rows[from:i+1].quotable() {
		if to, ok = rows.prices(from, i); !ok {
			return 0, 0, false
		}
	}
	to = rows.settle(to, op)
	if !rows[from : to+1].quotable() {
		return 0, 0, false
	}
	if op != summarize || !rows[to].complete {
		return from, to, true
	}
	// A summary has a second statement if one follows directly.
	statements := 0
	for _, row := range rows[i : to+1] {
		if row.words >= 4 {
			statements++
		}
	}
	next := to + 1
	if statements > 1 || next == len(rows) || rows[next].words < 4 || rows[next].aside() || rows[next].newLine && !rows[next].complete {
		return from, to, true
	}
	if next = rows.settle(next, op); rows[from : next+1].quotable() {
		to = next
	}
	return from, to, true
}

// detached reports whether sentence i denies one that a copying rule or a notice
// kept out. "Nobody knows who wrote this book." does not. A summary starts with
// the first passage that can be quoted, so none above i can.
func (rows pageText) detached(i int) bool {
	if !rows[i].is(clueTakesBack|clueCorrection|clueContrast|clueDenial|clueIsNot) || !rows[i].refersBack() ||
		pageRights.MatchString(rows[i].text) { // a rule, which what is below it may need
		return false
	}
	for k := i - 1; k >= max(0, i-2*maxPageLook); k-- {
		notice := rows[k].is(clueNotice)
		if notice || rows[k].footer || rows[k].limits || rows[k].limit > 0 || rows[k].rule && rows[i].cut {
			// Other denials are more likely to start something new after a notice.
			return !notice || rows[i].is(clueTakesBack) || pageBareCorrection.MatchString(rows[i].text)
		}
	}
	return false
}

// markAdmitted sets whether an omitted correction above sentence i may be about
// it, once the sentence above has its mark. Any other line may be an apology or one
// of the claims, so only a heading for the site's navigation ends that, and not
// before there is a claim, or in the middle of a list. What somebody else denied is
// left to markReported.
func (rows pageText) markAdmitted(i int) {
	row, above := &rows[i], &rows[i-1]
	tied := above.limit+above.under > 0 // and so a claim itself, or a correction
	switch {
	case above.menu:
		past := reachesNone
		if above.whole {
			past = reachesTheirs
		}
		row.admitted, row.met = above.admitted && !above.ends(above.met, past), above.met
	case above.admitted:
		if row.admitted, row.met = true, above.met; row.met < maxPageMet {
			row.met = min(row.met+rows.meets(i-1), maxPageMet)
		}
	case (tied || !above.denies) && (above.retracts() || !above.aside() && (above.mayLimitNext() || rows.detached(i-1))):
		row.admitted, row.met = true, rows.metAbove(i-1)
		if tied && !above.corrects() {
			row.met = max(row.met, 1)
		}
	}
	row.whole = row.admitted && (above.whole || above.reaches() >= reachesOurs)
}

// prices returns the last sentence to quote with the price in i for the prices
// and labels below it. A label between two prices may belong to either, so none
// of them is quoted alone. It fails when the only label is that of a fee or an
// old price, or when there are too many prices to sort out.
func (rows pageText) prices(from, i int) (to int, ok bool) {
	to = i
	unnamed := rows.unnamed(from, i)
	for range maxPageLook {
		label := to + 1
		for label < len(rows) && rows[label].terms && !rows[label].is(cluePrice) {
			label++
		}
		next := label
		for next <= label+1 && rows.labels(next) {
			next++
		}
		switch {
		case unnamed && next > label && next < len(rows) && rows[next].is(cluePrice) && rows.answers(next, next, price) != noAnswer:
		case to == i:
			if next = rows.laterPrice(i); next > i {
				break
			}
			if !unnamed || !rows.labels(label) || !rows[label].is(clueOther) {
				return i, true
			}
			return label, !rows[label].is(clueFee) || !rows[i].barePrice()
		case unnamed && rows.labels(label): // "$120", "Original price", "$99", "Current price"
			return label, true
		default:
			return to, true
		}
		if to = next; len(rows[to].text) > maxPageSentence {
			return to, false
		}
		unnamed = unnamed && rows.unnamed(to, to)
	}
	return to, false
}

// laterPrice returns the current price right below the one in i, or i. A
// crossed-out price is often above the current one, without words.
func (rows pageText) laterPrice(i int) int {
	bare := rows[i].barePrice()
	for next := i + 1; next < len(rows) && next <= i+2 && !rows[next].is(clueNotice); next++ {
		if rows[next].is(cluePrice) && (bare || pageNow.MatchString(rows[next].text)) && rows.answers(i+1, next, price) == clearAnswer {
			return next
		}
	}
	return i
}

// labels reports whether sentence i only names a price above or below it.
func (rows pageText) labels(i int) bool {
	return i < len(rows) && rows[i].is(clueLabel) && (i+1 == len(rows) || !pageNoCharge.MatchString(rows[i+1].text))
}

// unnamed reports whether sentence i, read from sentence "from" on, ends with a
// price and no word before it says what it is.
func (rows pageText) unnamed(from, i int) bool {
	text := rows[from : i+1].join()
	all := pagePrice.value.FindAllStringIndex(text, -1)
	last := all[len(all)-1]
	return (!rows[i].complete || rows[i].barePrice()) && pageOnlyUnit.MatchString(text[last[1]:]) && !pagePrice.before.MatchString(text[:last[0]])
}

// leansOn reports whether a sentence may mean something else without the one
// before it.
func (s *pageSentence) leansOn(before *pageSentence, op operation) bool {
	if s.terms || strings.HasSuffix(before.text, "?") || strings.HasSuffix(before.text, ":") || before.is(clueDoubt) {
		return true
	}
	if before.complete {
		// "Shipping is not free. It costs $5."
		if op == price && !s.newLine && pageIt.MatchString(s.text) && pageFeeIs.MatchString(before.text) {
			return true
		}
		return s.is(clueContrast) || before.words < 4 && before.is(clueDenial) ||
			s.complete && s.words < 4 && !s.has(op)
	}
	if !s.newLine || before.has(op) || op == price && pageFreeLabel.MatchString(before.text) {
		return false
	}
	// "Shipping" above "Now $5".
	if op == price && pageOnlyCues.MatchString(s.text) && (pageFee.holds(before.text) || pageOld.holds(before.text)) {
		return true
	}
	// "Was" above "$120", or a sentence with a line break before its number.
	first, _ := utf8.DecodeRuneInString(s.text)
	number := !unicode.IsLetter(first)
	switch op {
	case price:
		return s.has(op) && (number || s.barePrice())
	case battery:
		return s.has(op) && (number || !pageBatteryTopic.MatchString(s.text))
	}
	return number && before.is(clueDenial)
}

// settle returns the last of the sentences after i that change what it says.
func (rows pageText) settle(i int, op operation) int {
	claim, values, denied, jumped := i, 0, false, false
	for size := 0; size <= maxPagePassage; {
		denied = denied || rows[i].is(clueDenial|clueDoubt|clueCorrection)
		to := i + 1
		if !rows.continues(i, op) {
			var value bool
			if to, value = rows.correction(claim, i, denied, jumped, op); to == i {
				return i
			}
			jumped = !value
			if value { // which may be taken back in turn
				if values++; values == maxPageLook {
					return len(rows) - 1 // too much to sort out: all of the rest, if it fits
				}
				claim, denied = to, false
			}
		}
		for ; i < to; i++ {
			size += len(rows[i+1].text)
		}
	}
	return i
}

// continues reports whether the sentence right after i changes what it says.
func (rows pageText) continues(i int, op operation) bool {
	if i+1 == len(rows) || rows[i+1].aside() {
		return false
	}
	next := &rows[i+1]
	if next.terms || rows[i].terms && !rows[i].complete && !rows[i].is(cluePrice) && next.newLine && next.is(cluePrice) {
		return true // "$9", "per month", "$90"
	}
	switch {
	case strings.HasSuffix(rows[i].text, "?") || strings.HasSuffix(rows[i].text, ":") || next.is(clueDoubt|clueIsNot):
		return true
	case !next.complete && next.words < 4: // a heading
		return false
	}
	return next.words < 4 && !next.newLine && !next.has(op) || // "Think again."
		next.is(clueContrast|clueDenial)
}

// correction returns the sentence after i that takes back the value in claim, or
// replaces it once it is denied. One other sentence may come before it. A notice
// may too, although no quotation can then have both. Without one it returns i.
func (rows pageText) correction(claim, i int, denied, jumped bool, op operation) (to int, value bool) {
	if op != price && op != battery {
		return rows.retraction(claim, i, jumped), false
	}
	others, heading := 0, false
	for to = i + 1; to < len(rows) && to <= i+maxPageLook && others < 2; to++ {
		next := &rows[to]
		if next.is(clueNotice) {
			continue
		}
		if next.has(op) && (denied || next.is(clueContrast|clueActual)) && next.replaces(&rows[claim]) &&
			(!rows[i+1:to+1].quotable() || rows.answers(i+1, to, op) != noAnswer) {
			return to, true
		}
		refers := next.has(op) || next.is(clueShort) || !heading && next.is(clueBack)
		if !jumped && (next.is(clueCorrection) || next.is(clueDoubt) && (next.complete || refers) || next.is(clueDenial) && refers) {
			return to, false
		}
		others++
		heading = !next.complete && next.words < 4
	}
	return i, false
}

// retraction is correction for a statement without a value. After the first one
// only a sentence that is no more than a retraction counts, since others are
// likely to be about something new.
func (rows pageText) retraction(claim, i int, jumped bool) int {
	for k := max(claim, i-2*maxPageLook); k <= i; k++ { // only the limit of a list reaches further
		if to := k + rows[k].limit; to > i {
			return to
		}
	}
	// "The cable is made of copper. It is safe to touch.": both are about the cable.
	subject := claim
	if claim > 0 && pagePronoun.MatchString(rows[claim].text) {
		subject--
	}
	others, heading := 0, false
	for to := i + 1; to < len(rows) && to <= i+maxPageLook && others < 2; to++ {
		next := &rows[to]
		if next.aside() && !next.retracts() {
			continue
		}
		if next.limits && !next.unclear {
			continue // about the sentence in between
		}
		if next.limits || next.aside() || next.is(clueTakesBack|clueCorrection) {
			return to
		}
		if !jumped && next.is(clueDenial) && (!heading && next.is(clueIsNot|clueBack|clueContrast) ||
			next.shares(&rows[claim]) || next.shares(&rows[subject])) {
			return to
		}
		others++
		// On a page without full stops, a longer line is a sentence.
		heading = !next.complete && (next.words < 4 || rows[claim].complete)
	}
	return i
}

// shares reports whether two sentences have a word in common that may tell what
// they are about.
func (s *pageSentence) shares(other *pageSentence) bool {
	words := map[string]bool{}
	for _, word := range pageWord.FindAllString(strings.ToLower(other.text), -1) {
		words[word] = !pageCommonWord.MatchString(word)
	}
	return slices.ContainsFunc(pageWord.FindAllString(strings.ToLower(s.text), -1), func(word string) bool { return words[word] })
}

// replaces reports whether the value in a sentence is for the same thing as the
// one in claim: it names nothing else, or starts with the same two words.
func (s *pageSentence) replaces(claim *pageSentence) bool {
	a, b := strings.SplitN(s.text, " ", 3), strings.SplitN(claim.text, " ", 3)
	return s.is(clueReplaces) || len(a) == 3 && len(b) == 3 && strings.EqualFold(a[0]+" "+a[1], b[0]+" "+b[1])
}

// quotable reports whether rows are short enough, and have neither a notice nor a
// sentence without the rule that limits it.
func (rows pageText) quotable() bool {
	size := len(rows) - 1
	for i, row := range rows {
		size += len(row.text)
		if len(row.text) > maxPageSentence || size > maxPagePassage || row.is(clueNotice) || i+row.limit >= len(rows) || max(row.under, row.held) > i {
			return false
		}
	}
	return true
}

func (rows pageText) join() string {
	var text []string
	for _, row := range rows {
		text = append(text, row.text)
	}
	return strings.Join(text, " ")
}

// answers reports whether sentence i, read from sentence "from" on, says what op
// asks for and not something like it.
func (rows pageText) answers(from, i int, op operation) pageAnswer {
	fact := pagePrice
	switch op {
	case price:
	case battery:
		fact = pageBattery
	default:
		return clearAnswer
	}
	text := rows[from : i+1].join()
	var wraps []int
	size := 0
	for _, row := range rows[from : i+1] {
		for _, at := range row.wraps {
			wraps = append(wraps, size+at)
		}
		size += len(row.text) + 1
	}
	best, this, end, fee := noAnswer, clearAnswer, 0, false
	for _, m := range fact.value.FindAllStringIndex(text, -1) {
		lead := text[end:m[0]]
		if end == 0 || !pageRange.MatchString(lead) {
			this = clearAnswer
			if words := fact.before.FindAllStringSubmatchIndex(lead, -1); words != nil {
				last := words[len(words)-1]
				if last[2] >= 0 {
					this = noAnswer
				} else if len(last) > 4 && last[4] >= 0 {
					this = likelyAnswer
				}
			}
			fee = op == price && (pageFee.holds(lead) || fee && pageSameSubject.MatchString(lead))
			if fee || op == price && (pageOld.holds(lead) || pageOnce.holds(lead)) {
				this = noAnswer
			}
		}
		end = m[1]
		for len(wraps) > 0 && wraps[0] < end {
			wraps = wraps[1:]
		}
		wrapped := len(wraps) > 0 && wraps[0] <= end+len(" . ")
		if after := fact.after.FindStringIndex(text[end:]); after != nil && (op != price || !pageCounts(lead, text[m[0]:end], text[end:], wrapped)) {
			end += after[1] // "$5 shipping, $99 keyboard"
		} else if m[0] >= len(text)-len(rows[i].text) && this > best {
			best = this
		}
	}
	return best
}
