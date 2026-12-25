// Package live tells spoken requests for the browser from chat. Only what the
// user says is parsed, never the text of a page.
package live

import (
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
	theirs = `(?:his|her|their|[^ ]+'s?)`
	into   = `\b(?:in|on|from|through|inside|across|within)`
	places = `(?:inbox|e-?mails?|messages|mail|calendar|files|documents|desktop|drive|slack|gmail|outlook|contacts|page|history|tabs?)`
	stores = `(?:inbox|mailbox|e[ -]?mails?|messages|texts|chats?|dms|voicemails?|calendar|contacts|files|folders?|docs|sheets|downloads|bookmarks|notes|photos|passwords?|accounts?|` + apps + `)`
	apps   = `(?:gmail|outlook|hotmail|slack|dropbox|onedrive|icloud|whatsapp|telegram|sharepoint|evernote|notion|onenote|imessage|microsoft teams|yahoo mail|google (?:drive|calendar|docs|sheets|photos|keep))`
	shared = `(?:shared|family|team|company|work|office) (?:drive|calendar|chat|folder|files|documents|notes|photos)`
	device = `(?:phone|tablet|computer|laptop|desktop)`
	nth    = `(?:first|second|third|fourth|fifth|1st|2nd|3rd|4th|5th)`
	mind   = `(?:never ?mind|forget (?:it|that|about (?:it|that))|scratch that)`
	// Words that ask for something to be done. Many are also nouns, so they only
	// count before one of these objects: "send it", but not "open source".
	action = `(?:search|look up|google|open|go|click|follow|scroll|summarize|read|close|tell|show|give|send|e-?mail|call|text|message|remind|buy|pay|delete|play|book|order|sign|log|get|find|pick|choose|list|let|ask|take|put|set|turn|write|add|check|help)`
	object = `(?:me|my|our|us|it|this|that|these|those|them|him|her|the|an?|some|any|for|to|through|in|on|up|down|out|off|google|` + apps + `|[^ ]+'s)\b`
)

var (
	address    = regexp.MustCompile(`^(?:hey[ ,]+)?(?:e[ .-]*s[ .-]*c|escape)[ ,.!?]+`)
	courtesy   = regexp.MustCompile(`(?:[ ,.!?]+please|[,.!?]+ (?:thanks|thank you)(?: very much| so much)?)+[ ,.!?]*$`)
	leadIn     = regexp.MustCompile(`^(?:(?:actually|wait|no|okay|ok|please|can you|could you|` + mind + `|` + um + `)[ ,.!?]+)+`)
	hesitation = regexp.MustCompile(`^` + um + `$`)
	// The first group is a verb without "for": "search my email", "google cats".
	find    = regexp.MustCompile(`^(?:(?:open|go to) google[,. ]+(?:and )?)?(?:search(?: google)? for[,.:!?]* |(search(?: google)?|google|look up) )(?:` + um + `[,.]+ )*(.+)$`)
	replace = regexp.MustCompile(`^(?:make (?:that|it)|i meant|search instead for) (.+)$`)
	narrow  = regexp.MustCompile(`^(?:focus on|only|show me|just) (.+?) (?:ones|options|results)$`)
	ordinal = regexp.MustCompile(`^(?:open|click|follow) (?:the )?(` + nth + `) (?:result|link|one)$`)
	// "Google is down" and "Google deleted my account" are chat.
	statement = regexp.MustCompile(`^(?:(?:maps|drive|docs|photos|chrome|search) )?(?:(?:is|isn't|was|wasn't|were|has|hasn't|had|doesn't|didn't|won't|can't|couldn't|and|just|still|always|never|keeps|says|said|seems|used to|(?:does|did|will|would|can|could|should) (?:not|never|be|have))\b|` +
		`(?:[^ ]+(?:ed|s)|sent|lost|made|took|gave|told|broke|bought|found|put|shut|let|kept) (?:me|my|our|us|it|its|the|their|an?|all)\b)`)
	// A correction after a pause, or after a word that announces one.
	amend = regexp.MustCompile(`(?:[,.!?:] (?:(?:wait|actually|no|oh|okay|sorry|well|hold on|` + um + `)[ ,.!?]+)*|\b(?:(?:wait|no|sorry|actually)[ ,.!?]+)+)(?:make (?:that|it)|i meant?|search instead for|actually)[ ,:]+(?:` + um + `[,.]+ )*`)
	// A correction may be a whole request.
	again = regexp.MustCompile(`^(?:(?:please|okay|can you|could you|` + um + `)[ ,.!?]+)*((?:search .*?\b(?:for|about|from|with|since)|look up) .+)$`)
)

// What a query must not contain. See runsOn.
var (
	// The full stop in "U.S. stop signs" or "Dr. Seuss" ends no sentence.
	abbreviation = regexp.MustCompile(`^[a-z]\. |\b(?:(?:[a-z]\. ?)+[a-z]|dr|mr|mrs|ms|st|mt|vs|prof)\. |\bno\. \d`)
	thinking     = regexp.MustCompile(`\b` + um + `\b`)
	nextSentence = regexp.MustCompile(`[.!?]["”']* +[^ ]`)
	question     = regexp.MustCompile(`^(?:how|what|why|when|where|who|which|is|are|can|should|does|do|if)\b`)
	// "Keyboards, actually no", "keyboards, don't", "red, stop signs".
	retracted = regexp.MustCompile(`(?:[,:] |\b(?:actually|wait|no|please) )(?:(?:actually|wait|oh|no|well|okay|please)[ ,.!?]+)*(?:(?:actually|no|nope|nah)(?:$|[,.!?])|(?:don't|do not|wait|sorry|hold on|hang on|i changed|on second thought|or rather|not (?:that|really|now)|nothing|forget|` + mind + `)\b)|[,:] (?:please )?` + quit + `\b`)
	// Another request or statement after a pause or "and".
	joined = regexp.MustCompile(`(?:[,:]|\b(?:and|then|also)) (?:(?:and|then|also|please|now|just|so|but|can you|could you)[ ,]+)*` + action + ` ` + object +
		`|[,:] (?:(?:and|then|also|so|but|because)[ ,]+)*(?:(?:call|remind|tell|ask|e-?mail)|(?:i|we|let|you|he|she|they|it|that|there|this|here)(?:'[a-z]+)?|my|our|the password|` + action + `$)(?: |$)`)
	// The same without a pause. A question may contain these words.
	blurted = regexp.MustCompile(`[^ ] [("“]?(?:(?:my|our) (?:[^ ]+ ){1,3}|the (?:password|passcode|code|pin) )(?:is|are|was|were)\b|\b(?:and|but|so|because) i (?:need|want|have|am|will|think|don't|can't)\b|` +
		`[^ ] (?:open|search|read|check|send|e-?mail|text|call) (?:my|the ` + nth + `|[^ ]+'s)\b|[^ ] (?:make that|i meant?) `)
	// What may replace a search or narrow one down is a thing. "What I said",
	// "tell me" and "a reminder to call" are not.
	clause = regexp.MustCompile(`^(?:i|you|we|he|she|they|it|that|this|these|those|to|for|if|so|and|but|or|no|nope|not|nothing|none|never|don't|do not|really)(?:'[a-z]+)?(?:[ ,]|$)|^(?:wait|sorry|hold on|hang on)(?:,|$| a )|^` + action + `(?:$| ` + object + `)|` +
		` (?:i|we|he|she|they)(?:'[a-z]+)? |^(?:an?|the) (?:[^ ]+ to |(?:reminder|alarm|timer|appointment|meeting)\b)|^(?:the )?(?:` + nth + `|last|next|previous|other|top|bottom) (?:result|link|one|option|page)s?$`)
	pointing = regexp.MustCompile(`^(?:it|that|this|them|him|her|these|those)(?: up| for me| again| instead)*$`)
	emphasis = regexp.MustCompile(`^(?:(?:the|only|just|show me|focus on)(?: |$))+`)
	anyOnes  = regexp.MustCompile(`^(?:|how .*|what .*|which .*|who .*|all|any|some|other|more|both|different|same|last|next|my|our|your|` + nth + `)$`)
)

// Where a browser must not look. See private.
var (
	pauses = regexp.MustCompile(`(?:[ .,!?:"“”()]|\b(?:` + um + `|like|you know)\b)+`)
	nonWeb = regexp.MustCompile(`^(?:` + whose + ` |in |(?:the )?` + places + ` for |(?:engines?|results?) (?:is|are|can|have|should|will) )`)
	within = regexp.MustCompile(`\b(?:in|on|from|through|inside|across|within|all)(?: all)?(?: of)? ` + whose + ` (?:[^ ]+ ){0,3}` + places + `\b`)
	howTo  = regexp.MustCompile(`^how (?:to|do|does|can) `)
	// Anything else that is the user's may be private too, unless it is a place in
	// the world, a part of the body or the like: "shoes in my size".
	mine   = regexp.MustCompile(into + `(?: all)?(?: of)? (?:my|our) `)
	public = regexp.MustCompile(into + ` (?:my|our) (?:[^ ]+ ){0,2}(?:sizes?|colou?r|style|area|city|town|state|country|county|region|neighbou?rhood|street|zip code|time zone|language|age|price range|budget|life|way|own|` +
		`head|mind|heart|eyes?|ears?|nose|mouth|teeth|throat|hair|face|skin|chest|stomach|back|neck|shoulders?|arms?|hands?|fingers?|hips?|legs?|knees?|foot|feet|toes?|body|blood|` +
		`house|home|apartment|bedroom|bathroom|kitchen|basement|attic|roof|walls?|lawn|garden|yard|garage|car|truck|bike|pool)\b`)
	owned = regexp.MustCompile(into + `(?: all)?(?: of)? (?:` + whose + `|` + theirs + `) (?:[^ ]+ ){0,3}(?:` + stores + `|` + device + `)\b`)
	named = regexp.MustCompile(`^the inbox\b|^(?:[^ ]+ ){0,3}(?:e[ -]?mails?|messages|texts|voicemails?) from |^(?:on|from|through|inside|across|within) (?:(?:all|of|the) )*(?:[^ ]+ )?` + stores + `\b|` +
		into + ` (?:the (?:[^ ]+ ){0,2}|[^ ]+ )?(?:inbox|mailbox|e[ -]?mails?|` + shared + `|` + apps + `)(?: (?:inbox|messages|account|app|folders?|channels?|chats?|files))?(?: (?:from|since|before|after|today|yesterday|last|this|about|with|for|by|that|and|or)\b.*)?$`)
	// "Search X for Y" looks inside X.
	lookFor   = regexp.MustCompile(` (?:for|about|from|with|since) `)
	onlyPlace = regexp.MustCompile(`^(?:(?:all|of|the|` + theirs + `) )*(?:` + places + `|` + stores + `|` + device + `)$`)
	endPlace  = regexp.MustCompile(`(?:^| )` + stores + `$|\b(?:my|our) `)
)

// The ways to say Stop, and what people put before them.
const (
	doing   = `(?:talking|speaking|listening|recording|reading|searching|looking|scrolling|clicking|opening|summarizing)`
	quit    = `(?:stop|cancel|abort)`
	that    = `(?:the|that|this|my|your)`
	soon    = `(?: (?:(?:right )?now|right away|immediately|at once|please|esc|thanks|thank you))*`
	halt    = `(?:make it )?(?:(?:stop(?: it)? )*stop|cancel|abort)(?: (?:it|that|this|doing (?:it|that|this)|` + doing + `|` + that + ` (?:search(?: request)?|request|task)|everything))?` + soon
	pause   = `(?:pause(?: it| that)?|be quiet)` + soon
	hush    = `quiet` + soon
	softly  = `(?:(?:actually|wait|no|oh|okay|ok|please|just|now|then|and|well|sorry|(?:can|could|would|will) you|i said|i(?:['’ ]d| would)? (?:want|need|like)(?: you)? to|hey|esc|` + mind + `|` + um + `)[ ,.!?]+)*`
	anyStop = softly + `(?:` + halt + `|` + pause + `|` + hush + `)`
	more    = `(?:stop ` + doing + `|` + quit + ` ` + that + ` search for) `
)

var (
	stopWords = regexp.MustCompile(`^` + anyStop + `$`)
	// Stop as a sentence of its own, whatever follows. "Small, quiet" and
	// "quiet, wireless ones" are descriptions, so a comma is not enough there.
	stopFirst = regexp.MustCompile(`(?:^|[.!?] )` + softly + `(?:(?:` + halt + `|` + pause + `)[.!?,:]+ |` + hush + `[.!?:]+ |` + more + `)`)
	// Stop at the end. Only a sentence of its own is clear in interim words.
	stopLast = regexp.MustCompile(`(?:[.!?,] | (?:wait|please|no|okay)[ ,.!?]+)` + softly + `(?:` + halt + `|` + pause + `|` + mind + `)$|[.!?] ` + softly + hush + `$`)
	stopNow  = regexp.MustCompile(`[.!?] ` + softly + halt + `$`)
	// Stop between commas, after a request.
	stopAmid = regexp.MustCompile(`^(.+?), ` + softly + `(?:` + halt + `[.!?,:]+ |` + more + `)`)
	// Stop without a pause before the next request, or after a request.
	stopThen = regexp.MustCompile(`^(?:` + anyStop + `[ ,]+(?:(?:and|then|but) )*)+(.+)$`)
	stopTail = regexp.MustCompile(`^(.*?[^ ]) (?:` + halt + `|` + mind + `)$`)
	// "Search for mice, make that stop" does not correct the search.
	stopOnly = regexp.MustCompile(`^` + softly + `(?:` + halt + `|` + pause + `|` + mind + `)$`)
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
	if rest := address.ReplaceAllString(s, ""); rest != "" {
		s = rest
	}
	s = courtesy.ReplaceAllString(strings.TrimRight(s, " .!?,"), "")
	return leadIn.ReplaceAllString(s, "")
}

func normalize(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return strings.ContainsRune(" .,!?:;“”'\"-\n", r)
	}), " ")
}

var (
	// Transcribers may end words that were cut off with an ellipsis or a dash.
	breaks = strings.NewReplacer("…", ". ", " — ", ". ", "—", ". ", " – ", ". ", " - ", ". ", ";", ". ", " | ", ". ", "•", ". ", "。", ". ", "、", ", ", "﹫", "@", "’", "'", "‘", "'", "ʼ", "'")
	glued  = regexp.MustCompile(`(?i)([^ .!?,]{2}[.!?,])(` + quit + `|pause|quiet|never|actually|make|wait|please|my|i|i'm|open|search|then|and)\b`)
)

// ending returns text as a request with plain punctuation. Every pause that is
// longer than a comma becomes a full stop.
func ending(text string) string {
	s := strings.Map(func(r rune) rune {
		if hidden(r) {
			return -1
		}
		if r >= '！' && r <= '～' { // full-width forms of ASCII
			return r - '！' + '!'
		}
		return r
	}, text)
	s = breaks.Replace(strings.TrimRight(plain(s), " –"))
	return request(glued.ReplaceAllString(s, "$1 $2"))
}

// hidden reports whether r shows nothing, so that it could split a word that
// the checks look for. Speech has no such characters.
func hidden(r rune) bool {
	return !unicode.IsPrint(r) && !unicode.IsSpace(r) || r == unicode.ReplacementChar || r == '\u2800' ||
		unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// continued returns s with a comma for each full stop that ends no sentence.
func continued(s string) string {
	return abbreviation.ReplaceAllStringFunc(s, func(match string) string { return strings.ReplaceAll(match, ". ", ", ") })
}

// clearStop reports whether words that may still change already mean Stop.
// "Never mind" does not: "search for ..." can follow it. Nor do words that a
// longer query could contain, such as "bus stop" or "search for quiet".
func clearStop(text string) bool {
	s := continued(ending(text))
	return stopWords.MatchString(normalize(s)) || stopFirst.MatchString(s) || stopNow.MatchString(s)
}

// stops reports whether final words mean Stop. What follows Stop is never read
// as a request or passed on as chat.
func stops(text string) bool {
	s := ending(text)
	if clearStop(text) || stopOnly.MatchString(normalize(s)) || stopFirst.MatchString(s) || stopLast.MatchString(s) {
		return true
	}
	// "Stop search for mice" is Stop. "Stop by the store" is chat.
	for _, m := range [][]string{stopThen.FindStringSubmatch(s), stopAmid.FindStringSubmatch(s)} {
		if m != nil && read(request(m[1]), "").op != ask {
			return true
		}
	}
	// "Scroll down stop" is Stop. "Search for stop" and "why did you stop" are not.
	m := stopTail.FindStringSubmatch(s)
	if m == nil || strings.HasSuffix(m[1], " to") {
		return false
	}
	op := read(request(m[1]), "any earlier search").op
	return op != ask && op != clarify
}

// parse reads final words. Anything that is not clearly a request is chat, and
// a request that is unclear or out of bounds is a question. Stop comes first.
func parse(text, previous string) intent {
	if stops(text) {
		return intent{op: stop}
	}
	i := read(ending(text), previous)
	if i.op == search && strings.ContainsFunc(text, hidden) {
		return intent{op: clarify}
	}
	return i
}

// read reads a request that does not start with Stop.
func read(s, previous string) intent {
	switch s {
	case "open google", "go to google":
		return intent{op: home}
	case "search", "search for", "search google", "search google for", "open google and search", "open google and search for", "google", "look up":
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
	var verb, phrase string
	var replaced, narrowed bool
	if m := find.FindStringSubmatch(s); m != nil {
		verb, phrase = m[1], m[2]
		if verb != "" && verb != "look up" && statement.MatchString(phrase) {
			return intent{op: ask}
		}
	} else if m := replace.FindStringSubmatch(s); m != nil {
		phrase, replaced = m[1], true
	} else if m := narrow.FindStringSubmatch(s); m != nil {
		phrase, narrowed = m[1], true
	} else {
		return intent{op: ask}
	}
	if previous == "" && (replaced || narrowed) {
		return intent{op: clarify}
	}
	// The last correction counts, and is checked like a request of its own. What
	// it corrects must still be one plain query.
	parts := amend.Split(phrase, -1)
	for i, part := range parts {
		if endsInStop(part) || (i > 0 || replaced) && stopOnly.MatchString(part) {
			return intent{op: stop}
		}
		if runsOn(part) {
			return intent{op: clarify}
		}
	}
	if len(parts) > 1 {
		verb, phrase, replaced = "", parts[len(parts)-1], true
	}
	if m := again.FindStringSubmatch(phrase); m != nil && replaced {
		return read(m[1], previous)
	}
	if narrowed {
		phrase = emphasis.ReplaceAllString(phrase, "")
	}
	// "Make it under fifty dollars" does not say what to search for, and "search
	// my email for invoices" is outside this browser grant.
	if filler(phrase) || pointing.MatchString(phrase) || replaced && limitsOnly(phrase) || narrowed && anyOnes.MatchString(phrase) ||
		(replaced || narrowed) && clause.MatchString(phrase) || private(phrase, verb) {
		return intent{op: clarify}
	}
	query := phrase
	if narrowed {
		query = refine(phrase, previous)
	}
	if len(query) > 256 || strings.TrimSpace(query) == "" || strings.ContainsAny(query, "@\\") || strings.Contains(query, "://") {
		return intent{op: clarify}
	}
	return intent{op: search, query: query}
}

// refine adds a modifier to the previous query. It keeps the original noun
// phrase when the user refers back to "ones".
func refine(modifier, previous string) string {
	lead, rest := "", previous
	for _, prefix := range []string{"the best ", "best ", "top "} {
		if strings.HasPrefix(rest, prefix) {
			lead, rest = prefix, strings.TrimPrefix(rest, prefix)
			break
		}
	}
	if modifier == "wireless" || modifier == "wired" {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, "wired "), "wireless ")
	}
	return lead + modifier + " " + rest
}

// endsInStop reports whether a query ends in Stop without a pause. "Keyboards
// cancel" does. "How to cancel" is a query.
func endsInStop(query string) bool {
	tail := stopTail.FindStringSubmatch(query)
	return strings.HasSuffix(query, " stop") || tail != nil && tail[1] != "how to"
}

// runsOn reports whether a query goes on after its end: with another sentence,
// request or statement, or by taking the query back. Nobody can tell where such
// a query ends, so none of it is searched.
func runsOn(query string) bool {
	s := thinking.ReplaceAllString(query, "")
	if retracted.MatchString(s) {
		return true
	}
	s = continued(s)
	return nextSentence.MatchString(s) || joined.MatchString(s) || !question.MatchString(s) && blurted.MatchString(s)
}

// private reports whether a query asks to look somewhere that is not the public
// web. Hesitations and pauses do not hide a place. After a verb without "for", as
// in "search Slack for the code", the query may start with the place.
func private(query, verb string) bool {
	s := strings.TrimSpace(pauses.ReplaceAllString(query, " "))
	if nonWeb.MatchString(s) || within.MatchString(s) {
		return true
	}
	if howTo.MatchString(s) {
		return false
	}
	if owned.MatchString(s) || named.MatchString(s) || mine.MatchString(public.ReplaceAllString(s, "")) {
		return true
	}
	if at := lookFor.FindStringIndex(s); at != nil && verb != "" {
		return onlyPlace.MatchString(s[:at[0]]) || endPlace.MatchString(s[:at[0]])
	}
	return strings.HasPrefix(verb, "search") && onlyPlace.MatchString(s)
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
