// Package live tells spoken requests for the browser from chat. Only what the
// user says is parsed, never the text of a page.
package live

import (
	"regexp"
	"slices"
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
	stores = `(?:inbox|mailbox|e[ -]?mails?|messages|texts|chats?|dms|voicemails?|calendar|contacts|files|folders?|docs|sheets|downloads|bookmarks|notes|photos|passwords?(?: (?:manager|vault))?|keychain|accounts?|intranet|nas|` + apps + `)`
	apps   = `(?:gmail|outlook|hotmail|slack|dropbox|onedrive|icloud|whatsapp|telegram|sharepoint|evernote|notion|onenote|imessage|(?:microsoft )?teams|yahoo mail|google (?:drive|calendar|docs|sheets|photos|keep)|` +
		`discord|signal|messenger|jira|confluence|trello|1password|lastpass|bitwarden|proton ?mail)`
	shared = `(?:shared|family|team|company|work|office|school) (?:drive|calendar|chat|channel|folder|files|documents|docs|notes|photos|wiki|server|inbox|mailbox|e-?mail)`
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
	// "Focus on wireless ones" and "the wireless ones". See modifier.
	narrow  = regexp.MustCompile(`^(?:(focus on|only|show me|just) )?(.+?) (ones|options|results)(?: instead)?$`)
	focus   = regexp.MustCompile(`^(?:just )?(?:focus on|only) .* ones\b`)
	traits  = regexp.MustCompile(`^(?:(?:and |or )?` + trait + `(?:[ ,]+|$))+$`)
	brand   = regexp.MustCompile(`^[^ ,:(]+(?: [^ ,:(]+){0,2}$`)
	noBrand = regexp.MustCompile(`(?:^| )(?:for|with|of|about|to|from|by|in|on|at|and|or|not|no|without|than|is|are|loved|little|young)(?: |$)`)
	people  = regexp.MustCompile(`[^ ] (?:for|with|of|about|to|from|by) (?:[^ ]+ )?(?:loved|little|young) ones$`)
	// A correction that names no subject: "actually, wireless", "actually, only
	// the quiet". Nor does a refinement of a question or of several things.
	adrift  = regexp.MustCompile(`^(?:focus on|only|just|show me)\b|^(?:(?:the )?` + trait + `(?:[ ,]+|$))+$`)
	several = regexp.MustCompile(`,| (?:and|or) `)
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
		`[^ ] (?:open|search|read|check|send|e-?mail|text|call) (?:my|the ` + nth + `|[^ ]+'s)\b|[^ ] (?:make that|i meant?) |[^ ] i [^ ]+ (?:my|our|his|her)\b|` +
		`[^ ] (?:please|wait|actually) ` + quit + ` |[^ ] (?:(?:ignore|strike|disregard) (?:that|it|this)|don't search(?: for)? (?:that|it|this))$`)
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
	owned = regexp.MustCompile(`\b(?:in|on|from|through|inside|across|within|at|using|via|under)(?: all)?(?: of)? (?:` + whose + `|` + theirs + `) (?:[^ ]+ ){0,3}(?:` + stores + `|` + device + `|` + shared + `)\b`)
	named = regexp.MustCompile(`^the inbox\b|^(?:[^ ]+ ){0,3}(?:e[ -]?mails?|messages|texts|voicemails?) from |^(?:on|from|through|inside|across|within) (?:(?:all|of|the) )*(?:[^ ]+ )?` + stores + `\b|` +
		into + ` (?:(?:the (?:[^ ]+ ){0,2}|[^ ]+ )?(?:inbox|mailbox|e[ -]?mails?|` + shared + `|` + apps + `)|(?:the )?(?:` + stores + `|` + device + `))(?: (?:inbox|messages|account|app|folders?|channels?|chats?|files))?(?: (?:from|since|before|after|today|yesterday|last|this|about|with|for|by|that|and|or)\b.*)?$`)
	// "John's email about rent" is a place too. "What's email marketing" is not.
	letters = regexp.MustCompile(`^` + theirs + ` (?:[^ ]+ ){0,2}(?:inbox|mailbox|e[ -]?mails?|messages|texts|dms|voicemails?|contacts|chats?)\b`)
	holiday = regexp.MustCompile(`^(?:mother|father|valentine|new year)'s (?:day|eve) `)
	// "Search X for Y" looks inside X.
	lookFor   = regexp.MustCompile(` (?:for|about|from|with|since) `)
	onlyPlace = regexp.MustCompile(`^(?:(?:all|of|the|` + theirs + `) )*(?:` + places + `|` + stores + `|` + device + `|` + shared + `)$`)
	endPlace  = regexp.MustCompile(`(?:^| )(?:` + stores + `|` + shared + `)$|\b(?:my|our) `)
)

// The ways to say Stop, and what people put before them.
const (
	doing   = `(?:talking|speaking|listening|recording|reading|searching|looking|scrolling|clicking|opening|summarizing)`
	quit    = `(?:stop|cancel|abort)`
	that    = `(?:the|that|this|my|your)`
	soon    = `(?: (?:(?:right )?now|right away|immediately|at once|please|esc|thanks|thank you))*`
	halt    = `(?:make it )?(?:(?:stop(?: it)? )*stop|cancel|abort)(?: (?:it|that|this|doing (?:it|that|this)|` + doing + `|` + that + ` (?:search(?: request)?|request|task)|everything))?` + soon
	there   = `(?: (?:okay|ok|there|here))?`
	pause   = `(?:pause(?: it| that)?|be quiet)` + soon
	hush    = `quiet` + soon
	softly  = `(?:(?:actually|wait|no|oh|okay|ok|please|just|now|then|and|well|sorry|(?:can|could|would|will) you|i said|i(?:['’ ]d| would)? (?:want|need|like)(?: you)? to|hey|esc|` + mind + `|` + um + `)[ ,.!?]+)*`
	anyStop = softly + `(?:` + halt + `|` + pause + `|` + hush + `)`
	kinds   = `(?:bus|truck|tram|train|pit|rest|one|full|door|whistle|non)`
	more    = `(?:stop ` + doing + `|` + quit + ` ` + that + ` search for|stop (?:it|now|okay|ok|there|here)) `
)

var (
	stopWords = regexp.MustCompile(`^` + anyStop + `$`)
	// Stop as a sentence of its own, whatever follows. "Small, quiet" and
	// "quiet, wireless ones" are descriptions, so a comma is not enough there.
	stopFirst = regexp.MustCompile(`(?:^|[.!?] )` + softly + `(?:(?:` + halt + there + `|` + pause + `)[.!?,:]+ |` + hush + `[.!?:]+ |` + more + `)`)
	// Stop at the end. Only a sentence of its own is clear in interim words.
	stopLast = regexp.MustCompile(`(?:[.!?,] | (?:wait|please|no|okay|actually|and|then)[ ,.!?]+)` + softly + `(?:` + halt + `|` + pause + `|` + mind + `)` + there + `$|[.!?] ` + softly + hush + `$`)
	stopNow  = regexp.MustCompile(`[.!?] ` + softly + halt + `$`)
	// Stop between commas.
	stopAmid = regexp.MustCompile(`(?:, ` + softly + `|: (?:(?:please|wait|no|okay|actually)[ ,]+)+)(?:` + halt + there + `[.!?,:]+ |` + more + `)`)
	// Stop without a pause before the next request, or after a request.
	stopThen = regexp.MustCompile(`^(?:` + anyStop + `[ ,]+(?:(?:and|then|but) )*)+(.+)$`)
	stopTail = regexp.MustCompile(`^(.*?[^ ]) (?:` + halt + `|` + mind + `)(` + there + `)$`)
	// Stop without a pause on either side: before another request, or before a
	// remark such as "that is wrong".
	stopMid = regexp.MustCompile(`^(?:(.*?[^ ]) )?(?:` + halt + `|` + mind + `)` + there + ` (?:(?:and|then|but|no|okay) )*(?:(?:search (?:for|google|my|the)|look up|open (?:the|my|google)|scroll (?:up|down)|click|summarize|go to|focus on|make (?:that|it))\b|((?:that|it|this)(?:'s| is| was)|i (?:said|meant))\b)`)
	// Words before a "stop" that belong to it: "bus stop", "how to stop", "don't stop".
	notStop = regexp.MustCompile(`(?:^| )(?:to|not|never|don't|won't|can't|cannot|didn't|doesn't|i|you|we|they|he|she|it|` + kinds + `)$`)
	// Stop without a pause before a remark: a sentence such as "John is calling",
	// "sorry", or a request for something else, such as "tell John". The second
	// group is the start of that sentence. The others may be a remark or not:
	// "stop calling me", "stop my boss just left".
	stopSaid = regexp.MustCompile(` ` + softly + `(?:` + halt + `|` + mind + `)` + there + ` (?:(?:and|then|but|no|okay) )*(?:(?:(?:i|we|he|she|they)(?:'[a-z]+)?|[^ ]+'(?:re|m|ll|ve|d)|there's|here's) [a-z]|` +
		`(?:sorry|oh|hey|actually)(?: |$)|(?:some|every|any|no)thing ` + finite + ` |(?:tell|remind) |` + action + ` (?:me|my|our|us|him|her|them|it)(?: |$)|([a-z]+ing (?:to )?(?:me|us|my|our)(?: |$))|((?:[^ .!?,:]+ ){1,6}?` + finite + `(?: |$)|[^ .!?,:]+'s [^ ]+ing$)|` +
		`((?:you|my|our|someone|somebody|[^ ]+'s)(?: |$)))`)
	// What only looks like such a sentence: "stop signs are", "stop working is",
	// "stop when it is", "stop trash can", "stop 9 am".
	stopNoun = regexp.MustCompile(`^(?:motion|signs?|buttons?|lights?|loss) | (?:can|will)$|\d am\b|(?:^| )(?:how|what|which|who|why|when|where|if|whether|after|before|until|because|once|while|as|that|than) |[^ ] (?:` + quit + `|` + mind + `) `)
	stopVerb = regexp.MustCompile(`^[a-z]+ing `)
	// "The bus stop" and "the last stop" may be places, so a remark after them
	// leaves it open what to search for. "Pills that stop ..." has no Stop at all.
	stopKind = regexp.MustCompile(`(?:^| )(?:the|an?|` + kinds + `)$`)
	stopThat = regexp.MustCompile(`(?:^| )(?:that|which|who|will|would|can|could|should|may|might|must|did|does)$`)
	// Any word for Stop. Without one, nothing above can match.
	quitting = regexp.MustCompile(`\b(?:` + quit + `|` + mind + `)\b`)
	pausing  = regexp.MustCompile(`[.!?,:]+ `)
	bridge   = regexp.MustCompile(`(?: (?:and|then|but|or|actually|now|just|okay|please|wait|no))+$`)
	// Requests without words of their own end at Stop, whatever follows.
	stopFixed = regexp.MustCompile(`^(.*?[^ .!?,:])[,:]?(?: (?:please|wait|no|okay|actually),?)* ` + quit + `(?: |$)`)
	// "Search for the last stop, Lego movie" may name a stop, unless a request
	// or a remark about the search follows.
	stopName   = regexp.MustCompile(`(?:^| )(?:last|next|first|final|f|street|avenue|road|square|station)$`)
	stopComma  = regexp.MustCompile(` stop[,:] `)
	stopTitle  = regexp.MustCompile(`^` + aside + `$`)
	stopRemark = regexp.MustCompile(`^(?:that|it|this|i|you|no|now|please|okay|ok|there|here|right|thanks?)\b`)
	// Chat: "stop there and pick up milk", "at the light, stop, then turn left".
	stopChat  = regexp.MustCompile(`\bstop (?:it from ([^ ]+)|(?:there|here) (?:on (?:the|my|your|our)|and (?:pick up|grab|buy|eat))\b)`)
	stopTold  = regexp.MustCompile(`^([^.!?]*), stop, then (` + action + ` [^.!?]+)$`)
	stopDoing = regexp.MustCompile(` ` + doing + `$`)
	// Chat: "show me which options stop", "only after the results stop", "just tell
	// me when the results stop", "only some options stop", "only loved ones stop".
	stopTopic = regexp.MustCompile(`^(?:(?:the|only|just|show me|focus on|please) )*(?:how|what|which|who|why|when|where|if|whether|after|before|until|because|once|while|as|don't|do not|never)\b|` +
		` (?:tell me|wondering|asking) (?:how|what|which|who)\b| (?:why|when|where|whether|if)(?: the)?(?: [^ ]+)? (?:ones|options|results)(?: instead)?$|` +
		`^(?:only|just) (?:(?:the|my|our|your|his|her|their|very) )*(?:loved|little|young) ones\b`)
	// Chat only if nothing else is said. "Only some options cancel that" is Stop.
	stopSome = regexp.MustCompile(`^only (?:some|certain|most|many|a few|few) (?:[^ .!?,:]+ ){0,3}(?:ones|options|results)(?: instead)? stop(?: that)?$`)
	// "Show me options" and "show me Nike ones for work" are requests.
	stopAll = regexp.MustCompile(`^((?:just )?(?:show me|focus on) (?:[^ ]+ )*?(?:ones|options|results))(?: (?:with|without|for|from|in|under) (.+))?$`)
	// "Make that Nike ones stop John is calling" has no subject of its own, so it
	// ends at Stop too. "Reasons old ones stop working" is a subject.
	stopOnes = regexp.MustCompile(`^(.+? ones)(?: instead)? ` + quit + `(?: ` + doing + `\b.*|[ ,.!?:]+(.*))?$`)
	// "Why cancel culture is bad" and "what stop words are" are questions.
	stopAsked = regexp.MustCompile(`^(?:what|how|why|when|where)$`)
	stopTheme = regexp.MustCompile(`^(?:[a-z]+ing|motion|signs?)\b`)
	// "Search for mice, make that stop" does not correct the search.
	stopOnly = regexp.MustCompile(`^` + softly + `(?:` + halt + there + `|` + pause + `|` + mind + `)$`)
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

// Transcribers may end words that were cut off with an ellipsis or a dash.
var breaks = strings.NewReplacer("…", ". ", " -- ", ". ", "--", ". ", "- and ", "- and ", "- or ", "- or ", " — ", ". ", "—", ". ", " – ", ". ", " - ", ". ", "- ", ". ", ";", ". ", " | ", ". ", "•", ". ", "。", ". ", "、", ", ", "﹫", "@", "’", "'", "‘", "'", "ʼ", "'")

// "Keyboards -John is calling", but not "noise-cancelling" or "-5 degrees".
var dashed = regexp.MustCompile(` -+(\pL|\d{3})`)

// ending returns text as a request with plain punctuation.
func ending(text string) string { return request(punctuated(text)) }

// punctuated returns text with plain punctuation. Every pause that is longer than
// a comma becomes a full stop.
func punctuated(text string) string {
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
	return spaced(dashed.ReplaceAllString(s, ". $1"))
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
	s := continued(chatty(ending(text)))
	return stopWords.MatchString(normalize(s)) || stopFirst.MatchString(s) || stopNow.MatchString(s)
}

// chatty returns s with other words for a "stop" that is clearly part of chat.
func chatty(s string) string {
	// "Hey, stop, then close it" has only openers before Stop, so it is no chat.
	if m := stopTold.FindStringSubmatch(s); m != nil && !stopWords.MatchString(normalize(m[1]+" stop")) && !strings.Contains(m[1]+m[2], "stop") && !command.MatchString(m[1]) && read(request(m[1]), "").op == ask && read(request(m[2]), "").op == ask {
		return m[1] + ", halt, then " + m[2]
	}
	return stopChat.ReplaceAllStringFunc(s, func(match string) string {
		if stopDoing.MatchString(match) {
			return match
		}
		return "halt" + strings.TrimPrefix(match, "stop")
	})
}

// stops reports whether final words mean Stop. What follows Stop is never read
// as a request or passed on as chat.
func stops(text string) bool {
	s := chatty(ending(text))
	if clearStop(text) || stopOnly.MatchString(normalize(s)) || stopFirst.MatchString(s) || stopLast.MatchString(s) {
		return true
	}
	// Treat a trailing courtesy as part of the command. ending removed it from s.
	some := func(said string) bool {
		return stopSome.MatchString(said) && !courtesy.MatchString(strings.ToLower(punctuated(text)))
	}
	// "Stop search for mice" is Stop. "Stop by the store" is chat.
	if m := stopThen.FindStringSubmatch(s); stopAmid.MatchString(s) || m != nil && read(request(m[1]), "").op != ask || !some(s) && stopsAfter(s, false) {
		return true
	}
	// Stop may end the words since the last pause, or the whole sentence: "search
	// for Paris, Texas stop. Search for mice". Stop right after a pause has rules of
	// its own above, so it does not end the sentence here.
	start, first := 0, 0
	marks := continued(s) // the same length as s
	for _, at := range append(pausing.FindAllStringIndex(marks, -1), []int{len(s), len(s)}) {
		pause, part, sentence, rest := marks[at[0]:at[1]], s[start:at[0]], s[first:at[0]], s[at[1]:]
		// Stop does not span a pause. So a part without it cannot end the sentence,
		// and a long list is not read again at every comma.
		named := quitting.MatchString(part)
		ends := func(said string) bool {
			return stopsAfter(said, true) && !(pause == "" && some(said)) && !(strings.ContainsAny(pause, ",:") && titled(said, rest))
		}
		if named && (ends(part) || first < start && !stopOnly.MatchString(normalize(part)) && ends(sentence)) {
			return true
		}
		start = at[1]
		if strings.ContainsAny(pause, ".!?") {
			first = start
		}
	}
	if m := stopFixed.FindStringSubmatch(s); m != nil {
		switch read(request(m[1]), "").op {
		case home, open, scroll, summarize, battery, price:
			return true
		}
	}
	return false
}

// titled reports whether "stop" at the end of a search may be part of a title
// or place that goes on after a comma.
func titled(said, rest string) bool {
	before, ok := strings.CutSuffix(said, " stop")
	return ok && !bridge.MatchString(before) && read(request(before), "any earlier search").op == search && (stopName.MatchString(before) || stopTitle.MatchString(rest)) &&
		!stopRemark.MatchString(rest) && !stopOnly.MatchString(normalize(rest)) && read(request(rest), "any earlier search").op == ask
}

// stopsAfter reports whether s has a request or chat and then Stop, without a
// pause. "Scroll down stop" is Stop. "Search for stop" and "why did you stop"
// are not. If more follows s, "search for the bus stop" is not Stop either.
func stopsAfter(s string, more bool) bool {
	if before, meant := remarked(s); meant == stop && requested(before) {
		return true
	}
	if m := stopMid.FindStringSubmatch(s); m != nil && !notStop.MatchString(m[1]) && (m[2] == "" || strings.TrimSpace(leadIn.ReplaceAllString(m[1]+" ", "")) == "" || requested(m[1])) {
		return true
	}
	m := stopTail.FindStringSubmatch(s)
	if m == nil || strings.HasSuffix(m[1], " to") || (more || m[2] != "") && notStop.MatchString(m[1]) {
		return false
	}
	return requested(m[1])
}

// requested reports whether the words before a Stop are a request.
func requested(before string) bool {
	before = request(bridge.ReplaceAllString(before, ""))
	op := read(before, "any earlier search").op
	if op == clarify {
		// "Search for keyboards stop calling me" is unclear because of its own Stop,
		// but another Stop after it is not.
		if find.MatchString(before) || replace.MatchString(before) {
			if _, meant := remarked(before); meant == clarify {
				return true
			}
		}
		// "Show me hotel options", "make that Nike ones" or a list with a remark in
		// it is too unclear to search, but still a request.
		if m := narrow.FindStringSubmatch(before); m != nil {
			return m[1] == "" || !stopTopic.MatchString(before)
		}
		op = read(series.ReplaceAllString(before, "$1"), "any earlier search").op
	}
	if m := stopAll.FindStringSubmatch(before); m != nil {
		return !stopTopic.MatchString(m[1]) && !question.MatchString(m[2]) && !notStop.MatchString(before)
	}
	return op != ask && op != clarify
}

// remarked looks for Stop and then a remark, without a pause between them. It
// returns stop and the words before Stop, or clarify if this may also be a "bus
// stop" or "stop calling me", or ask if there is no such Stop.
func remarked(s string) (before string, meant operation) {
	for at := 0; ; {
		m := stopSaid.FindStringSubmatchIndex(s[at:])
		if m == nil {
			return "", meant
		}
		before, subject, perhaps := s[:at+m[0]], "", m[2] >= 0 || m[6] >= 0
		if m[4] >= 0 {
			subject = s[at+m[4] : at+m[5]]
		}
		last := before[strings.LastIndexByte(before, ' ')+1:]
		place := stopKind.MatchString(last) || stopName.MatchString(last)
		if stopAsked.MatchString(last) {
			// Another Stop after the subject still counts.
			theme := link.Split(s[at+m[0]+1:], 2)[0]
			if words := quitting.FindAllStringIndex(s[at+m[0]:], 2); len(words) == 1 && words[0][0] == 1 && explained(before+" "+theme, len(before)+1) {
				at += m[0] + 1
				continue
			}
		}
		switch {
		case stopNoun.MatchString(subject) || stopVerb.MatchString(subject) || stopThat.MatchString(last):
		case place && (perhaps || strings.HasSuffix(subject, "ing")) || m[6] >= 0 && strings.HasSuffix(s[:at+m[6]], "cancel "):
			// "One stop women's clothing", "Netflix cancel my subscription".
		case place || perhaps && !notStop.MatchString(last):
			meant = clarify
		case !notStop.MatchString(last):
			return before, stop
		}
		at += m[0] + 1
	}
}

// parse reads final words. Anything that is not clearly a request is chat, and
// a request that is unclear or out of bounds is a question. Stop comes first.
func parse(text, previous string) intent {
	lines := unwrapped(text)
	if stops(text) || strings.ContainsAny(text, newLines) && stops(lines) {
		return intent{op: stop}
	}
	said := ending(text)
	i := read(said, previous)
	if i.op == search && slices.ContainsFunc(append(amend.Split(said, -1), i.query), unexplained) || i.op == ask && trailing(said) {
		return intent{op: clarify}
	}
	if i.op == search && (strings.ContainsFunc(text, hidden) || strings.ContainsAny(text, newLines) && read(ending(lines), previous) != i) {
		return intent{op: clarify}
	}
	return i
}

// trailing reports whether chat is a request and then a Stop that may be meant
// as one: "show me Nike ones stop John just walked in".
func trailing(s string) bool {
	at := quitting.FindStringIndex(s)
	return at != nil && at[0] > 0 && !pausing.MatchString(s[:at[0]]) && stopAll.MatchString(request(bridge.ReplaceAllString(s[:at[0]-1], ""))) && requested(s[:at[0]-1]) && unexplained(s)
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
	corrects, refines := false, false // what the first part does to an earlier search
	if m := find.FindStringSubmatch(s); m != nil {
		verb, phrase = m[1], m[2]
		if verb != "" && verb != "look up" && statement.MatchString(phrase) {
			return intent{op: ask}
		}
	} else if m := replace.FindStringSubmatch(s); m != nil {
		phrase, corrects = m[1], true
	} else if m := narrow.FindStringSubmatch(s); m != nil && m[1] != "" {
		phrase, corrects, refines = s, true, true
	} else {
		return intent{op: ask}
	}
	// The last correction counts, and is checked like a request of its own. What
	// it corrects must still be one plain query.
	parts := amend.Split(phrase, -1)
	for i, part := range parts {
		if _, meant := remarked(part); meant == stop || endsInStop(part) || (i > 0 || corrects) && (stopOnly.MatchString(part) || stopsAtOnes(part)) {
			return intent{op: stop}
		}
	}
	if corrects && previous == "" || len(parts) > 8 || len(phrase) > 2048 {
		return intent{op: clarify}
	}
	for i, part := range parts {
		how := fresh
		if i > 0 || corrects {
			part, how = modifier(part)
		}
		if i == 0 && refines && how == fresh || runsOn(part) {
			return intent{op: clarify}
		}
	}
	return settle(parts, verb, previous, corrects)
}

// How a correction refers to the search that it corrects.
type reference uint8

const (
	fresh   reference = iota // it names its own subject: "earbuds", "gifts for loved ones"
	unsure                   // "hotel options", which may be another subject
	vague                    // "vegan options", which may be one too
	focused                  // "focus on wireless ones"
	bare                     // "wireless ones"
	branded                  // "Nike ones", which is only clear after another "ones"
)

// modifier returns what a correction adds to a search, or all of it if it names
// its own subject. Only traits before "ones" are always clear. "Focus on" and
// "only" can also add a brand, but "show me hotel options" may be about something
// else. So may "vegan options", and no list can tell it from "wireless options".
func modifier(s string) (string, reference) {
	m := narrow.FindStringSubmatch(s)
	if m == nil {
		return s, fresh
	}
	verb, words, noun := m[1], emphasis.ReplaceAllString(m[2], ""), m[3]
	trait, named := traits.MatchString(words), brand.MatchString(words) && !noBrand.MatchString(words)
	switch {
	case trait && noun != "ones":
		return words, vague
	case verb != "" && (trait || named && focus.MatchString(s)):
		return words, focused
	case verb != "":
		return words, unsure
	case trait:
		return words, bare
	case noun == "results" || noun == "options" && !named || noun == "ones" && people.MatchString(s):
		return s, fresh
	case noun == "ones" && named:
		return words, branded
	}
	return words, unsure
}

// settle returns the search that a query and its corrections ask for. Verb and
// corrects say how the first part was put.
func settle(parts []string, verb, previous string, corrects bool) intent {
	last := len(parts) - 1
	phrase, earlier := parts[last], ""
	how, corrected := fresh, fresh
	if last > 0 || corrects {
		if m := again.FindStringSubmatch(phrase); m != nil {
			i := read(m[1], previous)
			if _, how := modifier(i.query); how == bare || how == vague || how != fresh && strings.HasSuffix(i.query, " ones") {
				return intent{op: clarify}
			}
			return i
		}
		phrase, how = modifier(phrase)
		if last > 1 || last == 1 && corrects {
			earlier, corrected = modifier(parts[last-1])
		}
		if how == unsure || how == vague || how == branded && corrected == fresh || last > 0 && how == fresh && adrift.MatchString(phrase) ||
			corrected != fresh && strings.HasSuffix(phrase, " results") {
			return intent{op: clarify}
		}
	}
	base := previous
	if last > 0 && how != fresh {
		// "Focus on wireless ones" needs what was said before it, which must be a
		// search of its own. An earlier search is no substitute.
		before := settle(parts[:last], verb, previous, corrects)
		if before.op != search {
			return intent{op: clarify}
		}
		if corrected != fresh && (last == 1 || how != focused) {
			// "Nike ones, actually Adidas ones": the second takes the first one's
			// place, so nothing of the first is searched.
			replaced := append(slices.Clone(parts[:last-1]), parts[last])
			if corrected == focused {
				replaced[last-1] = "focus on " + phrase + " ones"
			}
			return settle(replaced, verb, previous, corrects)
		}
		if corrected != fresh && !(traits.MatchString(phrase) && traits.MatchString(earlier)) {
			return intent{op: clarify}
		}
		base = before.query
	}
	// An earlier search must be one thing too, whichever turn it is from.
	if subject := strings.ToLower(base); how != fresh && (several.MatchString(subject) || question.MatchString(subject)) {
		return intent{op: clarify}
	}
	if last > 0 {
		verb, corrects = "", true
	}
	// "Make it under fifty dollars" does not say what to search for, and "search
	// my email for invoices" is outside this browser grant.
	if filler(phrase) || pointing.MatchString(phrase) || corrects && (how == fresh && limitsOnly(phrase) || clause.MatchString(phrase)) ||
		how != fresh && anyOnes.MatchString(phrase) || private(phrase, verb) {
		return intent{op: clarify}
	}
	query := phrase
	if how != fresh {
		query = refine(phrase, base)
		if private(strings.ToLower(base), "") || private(query, "") || discloses(query) {
			return intent{op: clarify}
		}
	}
	if len(query) > 256 || strings.TrimSpace(query) == "" || strings.ContainsAny(query, "@\\") || strings.Contains(query, "://") {
		return intent{op: clarify}
	}
	return intent{op: search, query: query}
}

var (
	connection = regexp.MustCompile(`\b(?:wired|wireless)\b`)
	things     = regexp.MustCompile(`\b` + thing + `\b`)
	// "Wireless" among the traits before a subject, or between a brand and a
	// known thing. In "books about wireless networks" it is part of the subject.
	connected      = regexp.MustCompile(`^((?:` + trait + ` )*)(?:wired|wireless) (.+)$`)
	connectedBrand = regexp.MustCompile(`^((?:[^ ,]+ ){1,3}?)(?:wired|wireless) ((?:` + trait + ` )*` + thing + `(?: .*)?)$`)
)

// refine adds a modifier to the previous query. It keeps the original noun
// phrase when the user refers back to "ones", without a "wired" or "wireless"
// that the modifier takes back.
func refine(modifier, previous string) string {
	lead, rest := "", previous
	for _, prefix := range []string{"the best ", "best ", "top "} {
		if strings.HasPrefix(rest, prefix) {
			lead, rest = prefix, strings.TrimPrefix(rest, prefix)
			break
		}
	}
	for traits.MatchString(modifier) && connection.MatchString(modifier) {
		m := connected.FindStringSubmatch(rest)
		if m == nil {
			if m = connectedBrand.FindStringSubmatch(rest); m == nil || noBrand.MatchString(m[1]) || things.MatchString(m[1]) {
				break
			}
		}
		rest = m[1] + m[2]
	}
	return lead + modifier + " " + rest
}

// endsInStop reports whether a query ends in Stop without a pause. "Keyboards
// cancel" does. "How to cancel" is a query.
func endsInStop(query string) bool {
	tail := stopTail.FindStringSubmatch(query)
	return strings.HasSuffix(query, " stop") || tail != nil && tail[1] != "how to" && (tail[2] == "" || !notStop.MatchString(tail[1]))
}

// stopsAtOnes reports whether a correction such as "Nike ones" is followed by
// Stop, whatever comes next.
func stopsAtOnes(s string) bool {
	m := stopOnes.FindStringSubmatch(s)
	if m == nil || question.MatchString(s) || stopTheme.MatchString(m[2]) {
		return false
	}
	_, how := modifier(emphasis.ReplaceAllString(m[1], ""))
	return how == bare || how == branded
}

// runsOn reports whether a query goes on after its end: with another sentence,
// request or statement, or by taking the query back. Nobody can tell where such
// a query ends, so none of it is searched.
func runsOn(query string) bool {
	s := thinking.ReplaceAllString(query, "")
	if retracted.MatchString(s) || discloses(s) || !oneThing(s) {
		return true
	}
	if at := stopComma.FindStringIndex(s); at != nil && !notStop.MatchString(s[:at[0]]) && !stopName.MatchString(s[:at[0]]) {
		return true
	}
	if _, meant := remarked(s); meant == clarify && !question.MatchString(s) {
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
	if owned.MatchString(s) || named.MatchString(s) || !question.MatchString(s) && letters.MatchString(holiday.ReplaceAllString(s, "")) || mine.MatchString(public.ReplaceAllString(s, "")) {
		return true
	}
	// "Search Google Keep" leaves "keep" after the verb.
	isPlace := func(s string) bool {
		return onlyPlace.MatchString(s) || strings.HasSuffix(verb, "google") && onlyPlace.MatchString("google "+s)
	}
	if at := lookFor.FindStringIndex(s); at != nil && verb != "" {
		return isPlace(s[:at[0]]) || endPlace.MatchString(s[:at[0]])
	}
	return strings.HasPrefix(verb, "search") && isPlace(s)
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
