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
