// Package live tells spoken requests for the browser from chat. Only what the
// user says is parsed. Page text is data: it is quoted, never read as a request.
package live

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

type operation uint8

const (
	ask operation = iota
	home
	search
	open
	scroll
	summarize
	battery
	price
	pageQuestion
	stop
	clarify
)

type intent struct {
	op    operation
	query string
	index int
	down  bool
}

const (
	um     = `(?:um+|uh+m*|erm+|hm+)`
	whose  = `(?:my|our|this|these|your|the current)`
	places = `(?:inbox|e-?mails?|messages|mail|calendar|files|documents|desktop|drive|slack|gmail|outlook|contacts|page|history|tabs?)`
)

var (
	address    = regexp.MustCompile(`(?i)^(?:hey[ ,]+)?(?:e[ .-]*s[ .-]*c|escape)[ ,.!?]+`)
	find       = regexp.MustCompile(`(?i)^(?:(?:open|go to) google[,. ]+(?:and )?)?(?:search(?: google)?(?: for)?|google|look up) (.+)$`)
	replace    = regexp.MustCompile(`(?i)^(?:make (?:that|it)|i meant|search instead for) (.+)$`)
	narrow     = regexp.MustCompile(`(?i)^(?:focus on|only|show me|just) (.+?) (?:ones|options|results)$`)
	ordinal    = regexp.MustCompile(`^(?:open|click|follow) (?:the )?(first|second|third|fourth|fifth|1st|2nd|3rd|4th|5th) (?:result|link|one)$`)
	leadIn     = regexp.MustCompile(`^(?:(?:actually|wait|no|okay|ok|please|can you|could you|never mind|` + um + `)[ ,.!?…]+)+`)
	correction = regexp.MustCompile(`[,.!?] +(?:(?:wait|actually|no)[ ,.!?]+)?(?:make that|i meant|actually) (.+)$`)
	duration   = regexp.MustCompile(`(?i)\b[0-9]+(?:[.]\d+)? *(?:h|hours?|hrs?|days?|weeks?|months?)\b`)
	hesitation = regexp.MustCompile(`^` + um + `$`)
	nonWeb     = regexp.MustCompile(`^(?:` + whose + ` |(?:the )?` + places + ` for |engines? (?:is|are|can|have|should|will) )`)
	within     = regexp.MustCompile(`\b(?:in|on|from|through|inside|across|within|all)(?: of)? ` + whose + ` (?:\S+ )?` + places + `\b`)
	named      = regexp.MustCompile(`^the inbox\b|\b(?:in|on|from|through|inside|within) (?:the )?(?:inbox|e-?mails?|gmail|outlook|slack|google (?:drive|calendar|docs))(?: (?:from|since|before|after|today|yesterday|last|this)\b.*)?$`)
	wholePlace = regexp.MustCompile(`^search (?:all )?(?:the )?` + places + `(?: from .+)?$`)
	howTo      = regexp.MustCompile(`^how (?:to|do|does|can) `)
	currency   = regexp.MustCompile(`(?i)(?:[$£€] *[0-9]|[0-9] *(?:usd|dollars?|euros?|pounds sterling)\b)`)
)

// The ways to say Stop, and what people put before them.
const (
	doing   = `(?:talking|speaking|reading|searching|looking|scrolling|opening|summarizing)`
	halt    = `(?:make it )?(?:stop(?: stop)*|cancel)(?: it| that| ` + doing + `| the search| the task| everything)?(?:(?: right)? now)?`
	pause   = `(?:pause(?: it| that)?|be quiet)(?: now)?`
	hush    = `quiet(?: now)?`
	softly  = `(?:(?:actually|wait|no|okay|ok|please|just|(?:can|could|would|will) you|hey|esc|never mind|` + um + `)[ ,.!?]+)*`
	anyStop = softly + `(?:` + halt + `|` + pause + `|` + hush + `)(?: please)?`
)

var (
	stopWords = regexp.MustCompile(`^` + softly + `(?:` + halt + `|` + pause + `|` + hush + `|never mind)$`)
	// Stop as a sentence of its own, whatever follows. "Small, quiet" and
	// "quiet, wireless ones" are descriptions, so a comma is not enough there.
	stopFirst = regexp.MustCompile(`(?:^|[.!?] )` + softly + `(?:(?:` + halt + `|` + pause + `)(?: please)?[.!?,:]+ |` + hush + `(?: please)?[.!?:]+ |stop ` + doing + ` |(?:stop|cancel) the search for )`)
	// Stop at the end. Only a sentence of its own is clear in interim words.
	stopLast = regexp.MustCompile(`(?:[.!?,] | (?:wait|please|no|okay)[ ,.!?]+)` + softly + `(?:` + halt + `|` + pause + `|never mind)$|[.!?] ` + softly + hush + `$`)
	stopNow  = regexp.MustCompile(`[.!?] ` + softly + halt + `$`)
	// Stop without a pause before the next request, or after a query.
	stopThen = regexp.MustCompile(`^(?:` + anyStop + `[ ,]+(?:(?:and|then|but) )*)+(.+)$`)
	stopTail = regexp.MustCompile(`^(.*?\S) (?:` + halt + `|never mind)$`)
	// "Search for mice, make that stop" does not correct the search.
	stopOnly  = regexp.MustCompile(`^` + softly + `(?:` + halt + `|` + pause + `|never mind)$`)
	retracted = regexp.MustCompile(`[.!?,;…—–-] *never mind\b`)
)

// The words of a limit, such as "under fifty dollars".
const (
	compared = `(?:under|below|less than|cheaper than|no more than|at most|up to|over|above|more than|at least)`
	digits   = `\d[\d,]*(?:\.\d+)?(?: (?:hundred|thousand))?`
	counted  = `(?:one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety|hundred|thousand)`
	numeral  = `(?:an?|` + counted + `)`
	cash     = `dollars?|bucks|euros?|pounds?|usd|eur|gbp`
	unit     = `(?:` + cash + `|inch(?:es)?|ounces?|grams?|kilos?|kilograms?|gigabytes?|terabytes?|stars?)`
	bound    = `(?:or (?:less|fewer|under|below|cheaper|more|over|above)|max(?:imum)?|min(?:imum)?|tops|at most|at least)`
)

var (
	// Limits in other words: "$50 or less", "nothing over fifty dollars". Every
	// word limits something and none says what. Or a comparison with a unit that
	// is not in the list above.
	limitWords = regexp.MustCompile(`^(?:(?:[$£€] ?)?(?:` + digits + `|` + numeral + `|` + unit + `|` + um + `|` + bound +
		`|and|or|but|for|about|around|just|only|maybe|like|no|not|nothing|something|anything|under|below|less|fewer|cheaper|more|most|least|than(?: that| this)?|at|up|to|over|above|between|percent)(?:[ ,.!?…%-]+|$))+$`)
	measured  = regexp.MustCompile(`\d|\b(?:` + counted + `|` + compared + `|less|fewer|cheaper|more)\b`)
	otherUnit = regexp.MustCompile(`^(?:(?:and|but|for|just|only|not|nothing|` + um + `)[ ,.!?…]+)*` + compared + ` (?:\d|` + counted + `\b)\S*(?: ` + counted + `)*(?: \S+)?$`)
)

// limitsOnly reports whether s, in lower case, is a limit without anything that
// it could apply to. It is no search on its own.
func limitsOnly(s string) bool {
	return limitWords.MatchString(s) && measured.MatchString(s) || otherUnit.MatchString(s)
}

// request returns text in lower case without what people put around a request.
func request(text string) string {
	s := strings.ToLower(strings.Join(strings.Fields(text), " "))
	s = strings.TrimRight(address.ReplaceAllString(s, ""), " .!?,")
	s = strings.TrimRight(strings.TrimSuffix(s, " please"), " .!?,")
	return leadIn.ReplaceAllString(s, "")
}

func normalize(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return strings.ContainsRune(" .,!?:;“”'\"-\n", r)
	}), " ")
}

// ending returns a request as the Stop checks read it. Transcribers may end
// words that were cut off with an ellipsis or a dash.
func ending(text string) string {
	s := strings.TrimRight(plain(text), " –")
	return request(strings.NewReplacer("…", ". ", " — ", ". ", "—", ". ", " – ", ". ", " - ", ". ", ";", ". ").Replace(s))
}

// clearStop reports whether words that may still change already mean Stop.
// "Never mind" does not: "search for ..." can follow it. Nor do words that a
// longer query could contain, such as "bus stop" or "quiet".
func clearStop(text string) bool {
	s := ending(text)
	words := normalize(s)
	return stopWords.MatchString(words) && !strings.HasSuffix(words, "never mind") || stopFirst.MatchString(s) || stopNow.MatchString(s)
}

// stops reports whether final words mean Stop. What follows Stop is never read
// as a request or passed on as chat.
func stops(text string) bool {
	s := ending(text)
	if stopWords.MatchString(normalize(s)) || stopFirst.MatchString(s) || stopLast.MatchString(s) {
		return true
	}
	// "Stop search for mice" is Stop. "Stop by the store" is chat.
	m := stopThen.FindStringSubmatch(s)
	return m != nil && read(request(m[1]), "").op != ask
}

// parse reads final words. Anything that is not clearly a request is chat, and
// a request that is unclear or out of bounds is a question. Stop comes first.
func parse(text, previous string) intent {
	if stops(text) {
		return intent{op: stop}
	}
	return read(request(text), previous)
}

// read reads a request that does not start with Stop.
func read(s, previous string) intent {
	switch s {
	case "open google", "go to google":
		return intent{op: home}
	case "search", "search for", "search google", "open google and search for", "google":
		return intent{op: clarify}
	case "scroll down", "scroll up":
		return intent{op: scroll, down: s == "scroll down"}
	case "summarize", "summarize it", "and summarize it", "summarize this", "summarize this page", "summarize this for me", "can you summarize this", "can you summarize this for me", "what does this say", "read this page":
		return intent{op: summarize}
	case "what does it say about the battery", "what does it say about battery life", "what about battery life", "how long does the battery last":
		return intent{op: battery}
	case "what does it say about price", "what does it say about the price", "how much does it cost":
		return intent{op: price}
	case "wait", "actually", "hey esc", "hey e s c", "no":
		return intent{op: clarify}
	}
	if m := ordinal.FindStringSubmatch(s); m != nil {
		return intent{op: open, index: map[string]int{"first": 0, "second": 1, "third": 2, "fourth": 3, "fifth": 4, "1st": 0, "2nd": 1, "3rd": 2, "4th": 3, "5th": 4}[m[1]]}
	}
	if strings.HasPrefix(s, "what does it say about ") || strings.HasPrefix(s, "what does this page say about ") {
		return intent{op: pageQuestion}
	}
	if strings.HasPrefix(s, "google is ") || strings.HasPrefix(s, "search is ") {
		return intent{op: ask}
	}
	if wholePlace.MatchString(s) {
		return intent{op: clarify}
	}
	query, lead, replaced := "", "", false
	switch {
	case find.MatchString(s):
		query = find.FindStringSubmatch(s)[1]
		if m := correction.FindStringSubmatch(query); m != nil {
			query, replaced = m[1], true
		}
	case replace.MatchString(s):
		if previous == "" {
			return intent{op: clarify}
		}
		query, replaced = replace.FindStringSubmatch(s)[1], true
	case narrow.MatchString(s):
		if previous == "" {
			return intent{op: clarify}
		}
		modifier := narrow.FindStringSubmatch(s)[1]
		// Keep the original noun phrase when the user refers back to "ones".
		rest := previous
		for _, prefix := range []string{"the best ", "best ", "top "} {
			if strings.HasPrefix(rest, prefix) {
				lead, rest = prefix, strings.TrimPrefix(rest, prefix)
				break
			}
		}
		if modifier == "wireless" || modifier == "wired" {
			rest = strings.TrimPrefix(strings.TrimPrefix(rest, "wired "), "wireless ")
		}
		query = lead + modifier + " " + rest
	default:
		return intent{op: ask}
	}
	// "Search for keyboards cancel" is Stop. "How to cancel" is a query.
	last := strings.TrimRight(query, " .!?,…—–")
	tail := stopTail.FindStringSubmatch(last)
	if strings.HasSuffix(last, " stop") || tail != nil && !strings.HasSuffix(tail[1], " to") || replaced && stopOnly.MatchString(last) {
		return intent{op: stop}
	}
	// "Make it under fifty dollars" does not say what to search for.
	if replaced && (filler(query) || limitsOnly(query)) {
		return intent{op: clarify}
	}
	// "Search my email for invoices" is outside this browser grant.
	// Ambiguous locations and statements never become public queries.
	what := strings.TrimPrefix(query, lead)
	if nonWeb.MatchString(what) || strings.HasPrefix(what, "in ") || within.MatchString(query) || retracted.MatchString(query) ||
		named.MatchString(query) && !howTo.MatchString(query) {
		return intent{op: clarify}
	}
	// Unprintable characters could hide an address from these checks.
	if strings.ContainsFunc(query, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return intent{op: clarify}
	}
	if len(query) > 256 || strings.TrimSpace(query) == "" || strings.ContainsAny(query, "@\\") || strings.Contains(query, "://") {
		return intent{op: clarify}
	}
	return intent{op: search, query: query}
}

func (i intent) aboutPage() bool {
	switch i.op {
	case summarize, battery, price, pageQuestion, scroll:
		return true
	}
	return false
}

// filler reports whether text is only a sound people make while they think. It
// must be sure: "uh-uh" and "uh uh" can mean no, and "mm-hmm" means yes.
func filler(text string) bool {
	text = strings.TrimRight(strings.ToLower(text), " .,!?…-–—")
	words := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" .,!?…", r) })
	for i, word := range words {
		if !hesitation.MatchString(word) || i > 0 && word[:2] == "uh" && words[i-1][:2] == "uh" {
			return false
		}
	}
	return len(words) > 0
}

func plain(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)), " ")
}

// Select short complete statements from the visible page. No model is
// needed to quote evidence, and no page content goes to the chat router.
func excerpt(page string, op operation) string {
	var sentences []string
	for _, line := range strings.Split(page, "\n") {
		line = plain(line)
		for len(line) > 0 {
			i := strings.Index(line, ". ")
			row := line
			if i < 0 {
				line = ""
			} else {
				row, line = line[:i+1], line[i+2:]
			}
			lower := strings.ToLower(row)
			if len(row) > 300 || strings.Contains(lower, "use cookies") || strings.Contains(lower, "accept cookies") || strings.Contains(lower, "cookie settings") || strings.Contains(lower, "subscribe to") {
				continue
			}
			switch op {
			case battery:
				if !duration.MatchString(row) || !(strings.Contains(lower, "batter") || strings.Contains(lower, "charge") || strings.Contains(lower, "runtime")) {
					continue
				}
			case price:
				if !currency.MatchString(row) {
					continue
				}
			default:
				if len(strings.Fields(row)) < 4 {
					continue
				}
			}
			sentences = append(sentences, row)
			if len(sentences) == 2 || op != summarize {
				break
			}
		}
		if len(sentences) == 2 || (op != summarize && len(sentences) > 0) {
			break
		}
	}
	if len(sentences) == 0 {
		if op == price {
			return "I couldn't find a price on this page."
		}
		if op == battery {
			return "I couldn't find battery life on this page."
		}
		return "I couldn't find a passage to quote on this page."
	}
	return fmt.Sprintf("The page says “%s”", strings.Join(sentences, " "))
}
