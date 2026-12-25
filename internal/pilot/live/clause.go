package live

import (
	"regexp"
	"slices"
	"strings"
)

// A query ends at the first comma, bracket, new line or joining word, unless
// what follows is known to continue it. No list of bad words can tell "Paris,
// Texas" from "keyboards, John is calling", so these are lists of what is safe.
// Anything else is a question to the user. That is wrong for some titles and
// names, and words that run on without any pause or joining word can still pass.
const (
	trait = `(?:(?:quiet|small|light|slim|thick|soft|fast|slow|cheap|new|old)(?:er|est)?|silent|larger?|big(?:ger)?|compact|lightweight|thin|affordable|best|used|modern|noise cancell?ing|vintage|wireless|wired|bluetooth|usb|mechanical|ergonomic|` +
		`portable|waterproof|rechargeable|backlit|gaming|electric|digital|smart|black|white|red|blue|green|yellow|orange|pink|purple|gr[ae]y|brown|silver|gold|wooden|metal|plastic|leather|cotton|organic|vegan|easy|healthy)`
	thing = `(?:keyboards?|mice|mouse|monitors?|headphones|headsets?|earbuds|speakers?|microphones?|webcams?|cameras?|printers?|laptops?|tablets?|phones?|chargers?|cables?|desks?|chairs?|shoes|cats?|dogs?)`
	// Places that follow a comma: "Paris, Texas" and "Rome, Italy".
	region = `(?:alabama|alaska|arizona|arkansas|california|colorado|connecticut|delaware|florida|georgia|hawaii|idaho|illinois|indiana|iowa|kansas|kentucky|louisiana|maine|maryland|massachusetts|michigan|minnesota|mississippi|` +
		`missouri|montana|nebraska|nevada|new (?:hampshire|jersey|mexico|york|zealand)|(?:north|south) (?:carolina|dakota|korea|africa)|ohio|oklahoma|oregon|pennsylvania|rhode island|tennessee|texas|utah|vermont|virginia|washington|` +
		`west virginia|wisconsin|wyoming|d\.?c\.?|usa|canada|england|scotland|wales|ireland|france|germany|italy|spain|portugal|greece|austria|switzerland|belgium|netherlands|denmark|norway|sweden|finland|poland|japan|china|india|australia|brazil|argentina|uk|ontario|quebec|british columbia|alberta)`
	topic    = `(?:reviews?|recipes?|songs?|lyrics|movies?|books?|games?|tools|plans|ideas|jobs|hotels|restaurants|flights|stores?|hours|tickets|prices|deals|news|weather|maps?|tips|trends|template|summary|shakers|cartoons|photography|chips|combo|breweries|sandwich(?:es)?)`
	audience = `(?: (?:for (?:kids|children|beginners|adults|seniors|students|gaming|work|home|sale|two)|near me|nearby|in ` + region + `))?`
	item     = `(?:(?:` + trait + ` )*(?:` + trait + `|` + thing + `)|` + aside + `)` + audience
	aside    = `(?:` + region + `(?: ` + topic + `)?|(?:no|without) (?:numpad|numbers|backlight|lights|rgb|wires?|cables?|subscription|ads)|for (?:two|kids|beginners)|` +
		`the (?:movie|film|book|show|series|game|album|song|band)|(?:part|season|episode|chapter) (?:\d{1,3}|` + counted + `)|size \d{1,2}(?:\.5)?|` + year + `|[a-z]+\.js|[a-z]-[a-z]|c\+\+|c#|\.net)`
	year   = `(?:19|20)\d\d`
	finite = `(?:is|are|was|were|am|has|had|have|will|can|said|says|told|called|phoned|rang|texted|emailed|asked|replied|arrived|came|went|wants|needs|sorry|ignore|don't)` // words that make a remark: "John is calling"
	amount = `[1-9]\d{0,7}`
	sum    = `(?:[$£€] ?` + amount + `(?: (?:` + cash + `))?|` + amount + ` ` + unit + `)`
)

var (
	// Fixed phrases with a comma or a joining word, or with a verb after one.
	idiom = regexp.MustCompile(`\b(?:rock, paper, scissors|eat, pray, love|talk and text|point and click|buy one and get one|drag and drop|find and replace|search and rescue|now and then|open source|black and white|law and order|buy or rent)\b`)
	link  = regexp.MustCompile(`[,:] (?:(?:and|or) )?| ?[(\[]| (?:and|or|but|then|also|because)(?: |$)`)
	only  = regexp.MustCompile(`^` + item + `$`)
	// After "and": one word, or a few words that have no room for a verb.
	joinedTo = regexp.MustCompile(`^(?:[^ ]+|[^ ]+ ` + topic + `|the [^ ]+(?: of [^ ]+)?|[^ ]+ of (?:` + trait + ` )*[^ ]+)` + audience + `$`)
	command  = regexp.MustCompile(`^(?:` + action + `|` + quit + `|yes|no|nope|nah|sorry|forget|actually|okay|ok|wait|mine|it|that|this|so|then|not)(?: |$)`)
	// "Between" explains one "and", but not "between mice and John is calling".
	between = regexp.MustCompile(`\bbetween [^,]*$`)
	remark  = regexp.MustCompile(`(?:^| )(?:` + finite + `(?: |$)|[^ ]+'s [^ ]+ing$)`)
	// A plain list: "desks, lamps and chairs", but not "John, called and left".
	series  = regexp.MustCompile(`^([^,]+)((?:, [^ ,]+)+,? (?:and|or) [^ ,]+)$`)
	resumed = regexp.MustCompile(`^[^ ]+ (?:it|them)$`) // "how to buy a house and sell it"
	// A limit has a number and says what it limits. Other numbers may be codes.
	number   = regexp.MustCompile(`(?:^| )(?:\d+|zero|oh|` + counted + `)$`)
	quantity = regexp.MustCompile(`[$£€] ?\d|\d ?%|(?:\d|\b` + counted + `\b).*\b(?:` + unit + `|` + bound + `|percent)\b|\b(?:` + compared + `|between) .*(?:\d|\b` + counted + `\b)`)
	code     = regexp.MustCompile(`\d{7}|\d{3}[ -]\d{3}|^\d{4,}$|\b(?:(?:zero|oh|one|two|three|four|five|six|seven|eight|nine)(?: |$)){3}|(?:\b\d ){3}`)
	years    = regexp.MustCompile(`^` + year + `$`)
	// "Under 1000000 dollars" has the digits of a phone number, but it says what
	// they count. Nothing else may stand between two pauses. Longer numbers may
	// still be those of a card, and no number is safe near a word like "pin".
	explicit = regexp.MustCompile(`^(?:(?:for )?` + compared + ` ` + sum + `|` + sum + ` ` + bound + `|between (?:[$£€] ?)?` + amount + `(?: ` + unit + `)? and ` + sum + `)\)?(?:, | and | or |$)`)
)

// oneThing reports whether everything after the first pause or joining word of
// a query is known to belong to it.
func oneThing(query string) bool {
	s := abbreviation.ReplaceAllStringFunc(query, func(match string) string { return strings.ReplaceAll(match, ". ", " ") })
	s = idiom.ReplaceAllString(s, "phrase")
	if m := series.FindStringSubmatch(s); m != nil && !slices.ContainsFunc(link.Split(m[2], -1), func(item string) bool {
		// "Phone 12, 13 and 14", but not "keyboards, 4, 8 and 2".
		return command.MatchString(item) || remark.MatchString(item) || isCode(item) || number.MatchString(item) && !number.MatchString(m[1])
	}) {
		return oneThing(m[1])
	}
	links := link.FindAllStringIndex(s, -1)
	for i, at := range links {
		end := len(s)
		if i+1 < len(links) {
			end = links[i+1][0]
		}
		word, rest := strings.Trim(s[at[0]:at[1]], " ,:(["), strings.Trim(s[at[1]:end], ` ,:)]"”`)
		pair := between.FindString(s[:at[0]])
		if strings.Contains(pair, " and ") {
			pair = ""
		}
		if isCode(rest) && !(word == "and" && number.MatchString(s[:at[0]])) && // "between 1000 and 1500"
			(secrets.MatchString(s) || !explicit.MatchString(s[at[1]:]) && !explicit.MatchString(pair+s[at[0]:])) {
			return false
		}
		if only.MatchString(rest) || limitsOnly(rest) && quantity.MatchString(rest) || rest == "" && word == "" {
			continue
		}
		if word != "and" && word != "or" || command.MatchString(rest) {
			return false
		}
		paired := pair != "" && strings.Count(rest, " ") < 4 && !remark.MatchString(rest)
		if !joinedTo.MatchString(rest) && !paired && !(question.MatchString(s) && resumed.MatchString(rest)) {
			return false
		}
	}
	return true
}

// A query may contain Stop only as part of a subject. No list of remarks can
// tell "keyboards stop John walked in" from a subject, so these are the subjects
// and what may follow them. Anything else is a question. The word is marked with
// \x01 in these patterns.
const (
	halted  = `\x01(?:stop|cancel|abort)`
	process = `(?:working|loading|charging|smoking|vesting|printing|responding|squeaking|syncing|crashing|freezing|leaking)`
	noun    = `\x01(?:stop (?:motion|signs?|lights?|buttons?|loss|limits?|words?|codons?|orders?)|cancel (?:culture|buttons?))`
	owner   = `(?:(?:my|our|your|his|her|their|this|the|an?) )?`
	being   = `(?:dogs?|cats?|pupp(?:y|ies)|kittens?|pets?|birds?|baby|babies|toddlers?|kids?|child(?:ren)?|people|(?:wo)?m[ae]n|adults)`
	system  = `(?:(?:windows|android|iphone|mac|linux)(?: \d{1,2})?|computer|browser|apps?|car)`
	// What may follow a subject: known words and short phrases such as "in Ohio".
	// Any place may follow "in", but only known words follow "with" or "to".
	place = `(?:(?:the|an?|my|your|this) )?(?:(?:new|san|santa|los|las|north|south|east|west|st\.?|` + trait + `) )?[^ ]+(?: (?:street|avenue|road|square|park|city|station|airport|train|line|grammar|limit))?`
	fact  = `(?:` + trait + `|` + thing + `|` + topic + `|` + region + `|` + year + `|near me|nearby|open now|today|(?:wait )?times?|schedules?|routes?|locations?|signs?|lights?|buttons?|loss|limits?|orders?|shops?|clothing|(?:women|men|kid|children)'s|trash can|showers?|` +
		`bench(?:es)?|shelters?|animation|software|apps?|films?|videos?|kits?|aids?|devices?|tutorials?|examples?|list|table|chart|design|wiring|meaning|definition|strateg(?:y|ies)|trading|laws?|options|results|album|cast|[a-z]{1,3}[ -]?\d{1,4}|topic)`
	detail = `(?:(?:,? (?:and|or)|,)? (?:` + fact + `|(?:in|on|near|at|around|outside|vs\.?) ` + place + `|flights (?:to|from) ` + place + `|(?:to|for|from|of|with|without|by) ` + owner + `(?:` + trait + ` )?(?:` + fact + `|` + being + `|sale)))*`
	state  = `(?: (?:(?:is|are|was|were)(?: (?:not |too )?[^ ]+)?|not working|works?|means?))?`
	about  = detail + state + detail + `$`
	// What pills, apps and the like stop.
	trouble = `(?:(?:my|your|an?|the) )?(?:cough(?:s|ing)?|hiccups|colds?|(?:back |foot |knee |tooth |head)?(?:pain|ache)s?|bleeding|snoring|itching|sweating|diarrhea|nausea|hair loss|spam(?: calls| emails| texts)?|ads|pop-?ups|noise|leaks?|rust|mou?ld|bugs|mosquitoes|weeds|viruses)`
	anyone  = `(?:i|you|we|they|he|she|it|people)`
	// What people, pets and things stop doing. "Calling" may be a remark.
	habit = `(?:` + process + `|running|ringing|dripping|beeping|buffering|overheating|updating|sleeping|napping|dreaming|growing|crying|sneezing|coughing|sweating|itching|bleeding|vomiting|snoring|barking|whining|meowing|scratching|biting|chewing|` +
		`digging|jumping|shedding|peeing|vaping|gambling|overeating|swearing|worrying|overthinking|procrastinating|stuttering|breastfeeding|drinking)`
	habits  = `(?:` + habit + `|biting ` + owner + `nails|getting (?:signed|logged|locked) out|(?:drinking|eating|taking) (?:coffee|tea|alcohol|soda|caffeine|sugar|salt|meat|dairy|gluten|melatonin|medication|medicine|antibiotics|vitamins|supplements))`
	fixture = `(?:taps?|faucets?|toilets?|sinks?|showers?|pipes?|drains?|roofs?|nose)`
	// Any one word may name a booking: "my hotel reservation". See misnamed.
	member  = `(?:subscription|membership)s?`
	booked  = `(?:` + member + `|(?:account|order|flight|booking|reservation|appointment|free trial|payment|download|installation|shutdown|merge|rebase|print job)s?)`
	booking = `(?:(?:my|our|your|his|her|their|this|the|an?) (?:[^ ]+ )?` + booked + `|[^ ]+ ` + member + `|` + booked + `)`
	// What a question may stop, to its last word.
	target = `(?:` + trouble + `|` + habits + `|it|them|search engines?|nosebleeds?|a nosebleed|headaches?|acne|dandruff|heartburn|anxiety|panic attacks|(?:the )?(?:ants|rats|flies|fleas)|` + booking + `|` +
		owner + `(?:(?:` + system + `|automatic|push|phone|e-?mail|text|spam|junk|unwanted) )*(?:updates?|notifications?|(?:robo)?calls|(?:e-?)?mails?|texts|alerts|autoplay|autocorrect)|` +
		owner + `(?:` + process + `|running|ringing|dripping|beeping|barking|crying|leaky|runny) (?:` + being + `|` + thing + `|` + fixture + `)|` +
		`(?:it|them|search engines?|` + owner + `(?:` + being + `|` + thing + `|` + system + `|` + fixture + `)|` + trouble + `) (?:from [a-z]+ing(?: (?:me|us|it|(?:the )?furniture))?|that (?:is|are|keeps?) ` + habit + `|that (?:has|have) a leak))`
	manner = `(?: (?:fast|quickly|naturally|permanently|forever|at (?:night|home|work)|(?:in|on|for|with|without|during) ` + owner + `(?:` + trait + ` )?(?:` + being + `|` + thing + `|` + system + `|` + region + `|public|pregnancy|house|kitchen|garden)|` + topic + `|apps?))*`
)

var (
	subjects = regexp.MustCompile(strings.Join([]string{
		// "Stop signs", "why cancel culture is bad".
		noun + about, `^(?:is|are) ` + noun + ` [a-z]+$`,
		// "Bus stop times", "the last stop in Queens". "The red one" is no place.
		`(?:^| )(?:bus|truck|tram|train|pit|rest|full|door|whistle|non|emergency|the|an?|last|next|first|final|f|street|avenue|road|square|station) \x01stop` + about,
		`(?:^| )one \x01stop (?:shop|clothing|(?:women|men|kid|children)'s)` + about,
		`(?:^\x01cancel (?:[^ ]+ ){1,3}|^[^ ]+ \x01cancel my )(?:subscription|membership|free trial|prime)` + about, `\bnoise \x01cancel` + about,
		// Titles and set phrases.
		`^\x01stop (?:i'm in love|in the name of love|making sense|and (?:shop|go)|snoring|drinking|hair loss|spam calls)` + about, `(?:^|^musical )\x01stop the world(?: i want to get off)?` + about,
		`^(?:` + anyone + ` )?(?:don't|never) \x01stop (?:me now|believin[g']?|the music|(?:he|she|it|they) (?:is|are) [a-z]+ing)` + about,
		`\b(?:band|album|song|nirvana) \x01` + mind + `(?: the [^ ]+)?` + about, `^\x01never mind the bollocks` + about,
		// Stop as the verb of a question or of a subject: "how to stop hiccups",
		// "keyboards stop working". The words before it only show that it is a verb.
		// What follows may still be a remark, so all of it must be known too. "Can you
		// stop" is no question: people say it to stop the search.
		halted + ` ` + process + manner + `(?: when (?:it|the (?:` + thing + `|screen|lid|app)) is [a-z]+| is it (?:dead|broken))?$`, halted + ` when the (?:` + thing + `|screen|lid|app) is [a-z]+$`,
		`(?:(?:^|[^ ] )(?:how|when|where|what|whether|ways?|tips|time|things to do) to|\bwhat (?:happens|to do|to expect) (?:if|when|before|after) ` + anyone + `|` +
			`^(?:how|when|where) (?:can|could) ` + anyone + `|^(?:can|should) (?:i|we)|^(?:how|when|where|why) (?:do|does|did|should) ` + anyone + `) ` +
			halted + ` (?:my (?:dogs?|cats?|puppy|nose) (?:is|are) ` + habit + `|` + target + manner + `(?:(?:,? (?:and|or)|,) ` + target + manner + `)*)$`,
		`(?:(?:^| )(?:to|that|which|who|can|could|will|would|may|might|must|should)|^(?:do|does|did|can|could|will|would) [^ ]+) \x01stop (?:` + trouble + `|(?:me|us|you|them) ` + habit + `|it ` + process + `)` + manner + `$`,
		`^(?:why|when|how|where) (?:do|does|did) (?:(?:the|my|your|an?) )?[^ ]+ \x01stop (?:` + habit + `|here)` + manner + `$`,
		`\b(?:won't|doesn't|didn't|can't) \x01stop [a-z]+ing` + manner + `$`,
		`\b(?:reasons?|why|when|how to (?:make|help|get)) (?:[^ ]+ )?(?:(?:people|kids|children|babies|dogs|cats|ones) \x01stop ` + habit + manner + `|people \x01stop [a-z]+ing (?:me|us|you|it|(?:that )?they are [a-z]+))$`,
	}, "|"))
	// "Wants membership" is no name of a booking.
	misnamed = regexp.MustCompile(` (?:it|them|` + finite + `) ` + booked)
)

// explained reports whether the word for Stop at s[at:] belongs to the subject
// around it. Nothing in s may be left over.
func explained(s string, at int) bool {
	return subjects.MatchString(s[:at]+"\x01"+s[at:]) && !misnamed.MatchString(s)
}

// unexplained reports whether part of a request has a Stop that may be meant as
// one, with more words after it. Stop at the end has rules of its own.
func unexplained(part string) bool {
	s := strings.ToLower(thinking.ReplaceAllString(part, ""))
	if m := find.FindStringSubmatch(s); m != nil {
		s = m[2]
	} else if m := replace.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = strings.Join(strings.Fields(strings.NewReplacer(`"`, "", "“", "", "”", "", "stop-", "stop ", "cancel-", "cancel ", "-stop", " stop").Replace(s)), " ")
	for _, at := range quitting.FindAllStringIndex(s, -1) {
		// A longer part is no query, and is not read again at every Stop.
		if at[1] < len(s) && (len(s) > 256 || !explained(s, at[0])) {
			return true
		}
	}
	return false
}

func isCode(s string) bool { return code.MatchString(s) && !years.MatchString(s) }

const (
	secret = `(?:pass ?(?:words?|codes?|phrases?)|pin(?: (?:code|number))?|(?:security|access|verification|login|door|gate|alarm|entry|recovery|backup|unlock|one time) (?:code|key|pin|phrase)|` +
		`social security number|ssn|cvv|cvc|(?:card|account|routing) number|api key)`
	are     = `(?:is|was|are|were|equals|=|became|will be|has been)`
	someone = `(?:my|our|his|her|their|your|the|a|[^ ]+'s?)`
)

var (
	secrets = regexp.MustCompile(`\b` + secret + `\b`)
	// Questions about secrets that do not contain one.
	aboutSecrets = regexp.MustCompile(`\b` + secret + ` (?:managers?|generators?|reviews?|rules|requirements|protectors?|reset|strength|polic(?:y|ies)|checkers?)\b|` +
		`\b` + secret + ` ` + are + ` (?:wrong|incorrect|invalid|expired|stolen|leaked|compromised|lost|forgotten|hacked|required|rejected|disabled|locked|not (?:working|accepted|recognized)|too (?:short|long|weak))(?: (?:on|in|for|after)\b|$)|` +
		`^(?:what|where|which|who|how(?: many)?(?: [^ ]+)?)(?:'s| ` + are + `) (?:` + someone + ` )?(?:[^ ]+ ){0,2}` + secret + `(?: (?:for|on|at|in|of|to)\b|$)|` +
		`\b(?:arduino|gpio|hdmi|usb) pin \d{1,2}\b`)
	// The secret before or after its value: "the password for the door is ...",
	// "... is John's password", "using ... as my password" and "pin 1234".
	disclosed = regexp.MustCompile(`\b` + secret + `(?:'s [^ ]| (?:(?:for|to|of|on|at|in|from) (?:[^ ]+ ){1,5}?)?` + are + `(?: |$))|` +
		`[^ ] (?:` + are + `|as) (?:` + someone + ` )?(?:[^ ]+ ){0,2}` + secret + `\b|` +
		`\b` + secret + `(?: [^ ]+)? (?:\d[\d -]*|` + counted + `(?: ` + counted + `)*)$|\b\d{3}-\d{2}-\d{4}\b|\b(?:\d{4}[ -]){3}\d{4}\b`)
	// "Jobs at" a site is no address. "Someone at example dot org" is one.
	business = regexp.MustCompile(`\b(?:jobs|careers|deals|sales?|prices|coupons?|discounts?|returns?|shopping) at |\bpolka dot\b`)
	mailbox  = regexp.MustCompile(`\bat (?:sign )?(?:(?:[^ ]+ ){1,3}?dot [a-z]{2,}|[^ ]+\.[a-z]{2,}|gmail|hotmail|outlook|yahoo|icloud|proton ?mail)\b`)
)

// discloses reports whether a query seems to contain a secret or somebody's
// e-mail address, whoever it belongs to.
func discloses(query string) bool {
	s := strings.TrimSpace(pauses.ReplaceAllString(query, " "))
	return disclosed.MatchString(aboutSecrets.ReplaceAllString(s, "topic")) ||
		mailbox.MatchString(business.ReplaceAllString(query, "")) || mailbox.MatchString(business.ReplaceAllString(s, ""))
}

var (
	unspaced = regexp.MustCompile(`(?i)([^ .!?,]{2}[.!?])(\pL{2}|i\b)|([^ .!?,:]{2}[,:])(\pL)|(\pL{2}[,:])(\d)|(\pL{2}[.!?])(\d{3})`)
	// Names with a full stop inside, such as "node.js" and "docs.example.org".
	dotted  = regexp.MustCompile(`(?i)^["“(]*(?:[a-z0-9-]+\.)+(?:js|ts|py|net|com|org|edu|gov|io|ai|app|dev|(?-i:uk|eu|tv|fm)|html|css|json|pdf|txt|exe|md)(?:[/:?].*)?["”).,!?]*$`)
	wrapped = regexp.MustCompile(`^[\pL'’-]+[.!?,]*$`)
)

// spaced puts the missing space after punctuation: "keyboards.Forget it".
func spaced(text string) string {
	words := strings.Fields(text)
	for i, word := range words {
		if !dotted.MatchString(word) {
			for range 2 { // matches may share letters
				word = unspaced.ReplaceAllString(word, "$1$3$5$7 $2$4$6$8")
			}
			words[i] = word
		}
	}
	return strings.Join(words, " ")
}

const newLines = "\r\n\v\f\u0085\u2028\u2029"

// unwrapped returns text with a full stop before each line that may be another
// sentence. A line with a single plain word other than Stop is only wrapped.
func unwrapped(text string) string {
	var b strings.Builder
	pending := false // whether the text so far needs a full stop
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(newLines, r) }) {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		if pending && (len(words) > 1 || !wrapped.MatchString(words[0]) || stopOnly.MatchString(normalize(line))) {
			b.WriteByte('.')
		}
		b.WriteString(" " + line)
		pending = !strings.ContainsAny(words[len(words)-1][len(words[len(words)-1])-1:], ".!?,:;")
	}
	return b.String()
}
