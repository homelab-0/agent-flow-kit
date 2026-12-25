package live

import (
	"regexp"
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
)

// pageSentence is a sentence, or a line without one, such as a heading.
type pageSentence struct {
	text     string
	words    int
	newLine  bool // starts a line
	complete bool // ends like a sentence
	known    bool // clues are set
	clues    pageClue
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
)

var (
	pagePrice = pageFact{
		value: regexp.MustCompile(`(?i)[$£€¥₹] *` + pageNumber + `(?: *` + pageCode + `\b)?|\b` + pageCode + ` *` + pageNumber + `|` + pageNumber + ` *(?:[£€¥₹]|(?:` + pageCode + `|dollars?|euros?|pounds sterling|yen)\b)`),
		before: regexp.MustCompile(`(?i)(\b(?:(?:was|were|used to|previous(?:ly)?|former(?:ly)?|original(?:ly)?|old price|list price|rrp|msrp|no longer|shipping|delivery|postage|returns?|refunds?)(?: (?:and handling|costs?|priced?|prices|sold|is|the price|only|just|for|at))*` +
			`|(?:free (?:shipping|delivery|returns?)|ships? free) (?:from|over|above|on|with|when|if|for)|instead of|(?:down|cut|reduced) from|compared? (?:at|to|with)|sav(?:es?|ings?)|discount|fees?|deposit|orders|order (?:over|above|of|from)|purchases?|spend(?:ing)?|minimum|gift cards?|coupon|voucher|credit)\b` +
			`|\b(?:over|under|above|below)\W*$)|(\bregular(?:ly)?(?: price)?\b)|\b(?:free (?:shipping|delivery|returns?)|ships? free|now|today|currently|sale|(?:cut|reduced|lowered|dropped|down|discounted) to|(?:prices?|costs?)(?: (?:is|just|only|over|under|above|below))*)\b`),
		after: regexp.MustCompile(`(?i)^(?: (?:flat[- ]rate|standard|express|return|restocking|handling|gift))* (?:shipping|delivery|postage|off|more|cashback|discount|rebate|savings?|coupon|voucher|cards?|credit|fees?|deposit|minimum|list price|rrp|msrp|million|billion)\b|^ (?:before|previously|originally|last (?:week|month|year))(?:[.,;!)]|$)`),
	}
	pageBattery = pageFact{
		value: regexp.MustCompile(`(?i)` + pageNumber + `\+?(?: *(?:-|–|to|or) *` + pageNumber + `\+?)?[ -]*(?:h|hours?|hrs?|days?|weeks?|months?)\b`),
		before: regexp.MustCompile(`(?i)(\b(?:(?:returns?|refunds?|warranty|guarantee|trial|shipping|delivery)(?: (?:period|lasts?|runs?|is))*|returned|ships?|shipped|delivered|arrives?|within|takes?|(?:re)?charg(?:es|ing)|charged in)\b)` +
			`|\b(?:batter(?:y|ies)|lasts?|lasting|runs?|run-?time|life|reach(?:es)?)\b`),
		after: regexp.MustCompile(`(?i)^[ -](?:(?:to|for|battery|limited|free|money[- ]back) )*(?:warranty|exchange|guarantee|returns?|refunds?|trial|shipping|delivery)\b|^[ -](?:(?:of|to|for|a|full|fully|fast|quick) )*(?:re)?charg(?:e|ing)\b`),
	}
	pageBatteryTopic = regexp.MustCompile(`(?i)\bbatter(?:y|ies)\b|\brun-?time\b|\b(?:per|one|single|full|each|every|between) (?:(?:full|single) )?charges?\b`)
	pageNow          = regexp.MustCompile(`(?i)\bnow\b`)
	pageFreeLabel    = regexp.MustCompile(`(?i)\b(?:free (?:shipping|delivery|returns?)|ships? free)$`)
	// Both ends of a range mean the same thing.
	pageRange = regexp.MustCompile(`(?i)^ *(?:-|–|to|or|and|/) *$`)
)

var (
	// Words that take something back or limit it.
	pageDenial = regexp.MustCompile(`(?i)\b(?:not|never|cannot|none|neither|nor|hardly|no longer)\b|n['’]t\b`)
	// Words that cast doubt on what is next to them, even in a heading.
	pageDoubt = regexp.MustCompile(`(?i)\b(?:myths?|false|untrue|not (?:true|so)|incorrect|wrong|misleading|rumou?rs?|mistaken|hoax|debunked|outdated|expired|ended)\b`)
	// "It is not", as opposed to "Not included".
	pageItIsNot = regexp.MustCompile(`(?i)^(?:it|this|that|they|these|those)\b.*(?:\b(?:not|never|no)\b|n['’]t\b)`)
	// First words of a sentence that depends on the one before it.
	pageContrast = regexp.MustCompile(`(?i)^(?:but|however|yet|except|unless|although|though|actually|instead|unfortunately|sadly|in (?:fact|reality|practice)|otherwise|only (?:if|when)|that|those|no|nor|neither|none)\b`)
	// Words that announce a correction.
	pageCorrection = regexp.MustCompile(`(?i)^(?:corrections?|corrected|errat(?:um|a)|clarification|retraction)\b|^(?:update|edit)(?: \([^)]*\))?:|\bwe (?:were wrong|made an? (?:mistake|error))\b|\b(?:typo|misprint|inaccurate|exaggerated|out of date)\b`)
	// Words for what was said before, and for falling short of it.
	pageBack  = regexp.MustCompile(`(?i)\bit\b|^this (?:is|was|did|does|has|never)|\bthis\W*$`)
	pageShort = regexp.MustCompile(`(?i)\b(?:that|there|so|last(?:s|ed)?|reach(?:es|ed)?|close|near)\b`)
	// Words that set a value against an earlier one.
	pageActual = regexp.MustCompile(`(?i)\b(?:actually|really|in (?:fact|reality|practice)|turn(?:s|ed) out)\b`)
	// The start of a sentence whose value replaces an earlier one. A sentence with
	// a subject of its own, such as "The mouse", is not one.
	pageReplaces = regexp.MustCompile(`(?i)^(?:(?:but|however|yet|so|now|actually|instead|sadly|unfortunately|today|corrections?|update|in (?:fact|reality|practice|our (?:own )?tests?))\W+)*(?:[^a-z\s\pP]|(?:it|they|this|that|expect|only|just|about|closer|(?:we|you) (?:only )?(?:got|get|measured|saw|paid|pay|found|timed)|(?:(?:the|its) )?(?:(?:real|actual|correct|right|true|new|current) )*(?:price|cost|figure|battery (?:life|lasts?|lasted)))\b)`)
	// Abbreviations with a vowel. Those without one need no list.
	pageShortWord = regexp.MustCompile(`^(?:approx|max|min|est|incl|excl|avg|etc|nom|typ|ca|inc|co|corp|prof|rev|gov|sen|gen|capt|dept|fig|vol|no|ext|ref|ave|oz|in|sec|mins|secs|jan|feb|apr|aug|sept?|oct|nov|dec)$`)
	// Words that no sentence ends with, so a line break after them is no end.
	pageUnfinished = regexp.MustCompile(`(?i)^(?:the|an?|not|never|of|to|for|is|are|was|were|and|or|but|with|without|than|from|by|at|as|if|when|unless|until|because|while|will|cannot|does|(?:approx|max|min|est|incl|excl|avg|dr|mrs?|ms|vs)\.)$|[,(&/–—-]$`)
)

// excerpt quotes one continuous passage of the visible page, or says that it
// found none. A sentence comes with the ones next to it that change its meaning.
// No model is needed to quote evidence, and no page content goes to the chat
// router.
func excerpt(page string, op operation) string {
	rows := readPage(page)
	likely := ""
	for i := range rows {
		from, to, ok := rows.passage(i, op)
		if !ok || op == battery && !pageBatteryTopic.MatchString(rows[from:i+1].join()) {
			continue
		}
		quote := "The page says “" + rows[from:to+1].join() + "”"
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
	var words []string
	newLine := true
	end := func() {
		if len(words) == 0 {
			return
		}
		last := strings.TrimRight(words[len(words)-1], "”’\"')]")
		rows = append(rows, pageSentence{
			text: strings.Join(words, " "), words: len(words), newLine: newLine,
			complete: strings.HasSuffix(last, "!") || strings.HasSuffix(last, "?") || strings.HasSuffix(last, "…") || strings.HasSuffix(last, ".") && !pageAbbreviation(last),
		})
		words = nil
	}
	for _, line := range strings.Split(page, "\n") {
		for i, word := range strings.Fields(plain(line)) {
			if i == 0 && !pageLineContinues(words, word) || i > 0 && pageSentenceEnds(words, word) {
				end()
				newLine = i == 0
			}
			words = append(words, word)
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

// pageLineContinues reports whether next, at the start of a line, goes on with
// the sentence in words.
func pageLineContinues(words []string, next string) bool {
	if len(words) == 0 {
		return false
	}
	last := words[len(words)-1]
	first, _ := utf8.DecodeRuneInString(next)
	if unicode.IsLower(first) && (!strings.ContainsAny(last[len(last)-1:], ".!?") || pageAbbreviation(last)) {
		return true
	}
	return len(words) > 1 && pageUnfinished.MatchString(last)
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
			cluePrice:      pagePrice.value.MatchString(s.text),
			clueBattery:    pageBattery.value.MatchString(s.text),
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

// barePrice reports whether a sentence is a price and nothing else.
func (s *pageSentence) barePrice() bool {
	return strings.Trim(pagePrice.value.ReplaceAllString(s.text, ""), " .") == ""
}

// passage returns the first and last sentence to quote for sentence i. It fails
// when i is no evidence, or is too long to quote with all that it depends on.
func (rows pageText) passage(i int, op operation) (from, to int, ok bool) {
	fact := op == price || op == battery
	if rows[i].is(clueNotice) || fact && !rows[i].has(op) || !fact && rows[i].words < 4 {
		return 0, 0, false
	}
	from, to = i, i
	for size := 0; size <= maxPagePassage && from > 0 && !rows[from-1].is(clueNotice) && rows[from].leansOn(&rows[from-1], op); from-- {
		size += len(rows[from-1].text)
	}
	if op == price {
		// A crossed-out price is often above the current one, without words.
		bare := rows[i].barePrice()
		for next := i + 1; next < len(rows) && next <= i+2 && !rows[next].is(clueNotice); next++ {
			if rows[next].has(op) && (bare || pageNow.MatchString(rows[next].text)) && rows.answers(i+1, next, op) == clearAnswer {
				to = next
				break
			}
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
	if statements > 1 || next == len(rows) || rows[next].words < 4 || rows[next].is(clueNotice) || rows[next].newLine && !rows[next].complete {
		return from, to, true
	}
	if next = rows.settle(next, op); rows[from : next+1].quotable() {
		to = next
	}
	return from, to, true
}

// leansOn reports whether a sentence may mean something else without the one
// before it.
func (s *pageSentence) leansOn(before *pageSentence, op operation) bool {
	if strings.HasSuffix(before.text, "?") || strings.HasSuffix(before.text, ":") || before.is(clueDoubt) {
		return true
	}
	if before.complete {
		return s.is(clueContrast) || before.words < 4 && before.is(clueDenial) ||
			s.complete && s.words < 4 && !s.has(op)
	}
	if !s.newLine || before.has(op) || op == price && pageFreeLabel.MatchString(before.text) {
		return false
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
	if i+1 == len(rows) || rows[i+1].is(clueNotice) {
		return false
	}
	next := &rows[i+1]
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
		return i, false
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

// replaces reports whether the value in a sentence is for the same thing as the
// one in claim: it names nothing else, or starts with the same two words.
func (s *pageSentence) replaces(claim *pageSentence) bool {
	a, b := strings.SplitN(s.text, " ", 3), strings.SplitN(claim.text, " ", 3)
	return s.is(clueReplaces) || len(a) == 3 && len(b) == 3 && strings.EqualFold(a[0]+" "+a[1], b[0]+" "+b[1])
}

func (rows pageText) quotable() bool {
	size := len(rows) - 1
	for _, row := range rows {
		size += len(row.text)
		if len(row.text) > maxPageSentence || size > maxPagePassage || row.is(clueNotice) {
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
	best, this, end := noAnswer, clearAnswer, 0
	for _, m := range fact.value.FindAllStringIndex(text, -1) {
		if lead := text[end:m[0]]; end == 0 || !pageRange.MatchString(lead) {
			this = clearAnswer
			if words := fact.before.FindAllStringSubmatchIndex(lead, -1); words != nil {
				last := words[len(words)-1]
				if last[2] >= 0 {
					this = noAnswer
				} else if len(last) > 4 && last[4] >= 0 {
					this = likelyAnswer
				}
			}
		}
		end = m[1]
		if after := fact.after.FindStringIndex(text[end:]); after != nil {
			end += after[1] // "$5 shipping, $99 keyboard"
		} else if m[0] >= len(text)-len(rows[i].text) && this > best {
			best = this
		}
	}
	return best
}
