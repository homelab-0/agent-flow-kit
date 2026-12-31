package live

import (
	"slices"
	"strings"
	"time"
)

// Echo is for a front end other than Session. It judges words that the
// microphone heard by the rules that Session has for them. It keeps only the
// words that were read aloud last. The caller serializes all calls, and gives
// it every readback and every sound, in order.
type Echo struct {
	playing, during bool
	voice, ref      []string
	tail            time.Time
}

// Voice says whose words were heard.
type Voice uint8

const (
	Person   Voice = iota
	Unsure         // may be an echo, or have one in it
	Readback       // most likely only an echo
)

// Begin notes what is about to be read aloud. End must follow.
func (e *Echo) Begin(text string) {
	if !time.Now().Before(e.tail) {
		e.voice = nil
	}
	e.voice = slices.Concat(e.voice, spokenWords(text)) // ref may be the old one
	e.voice = e.voice[max(0, len(e.voice)-mostAloud):]
	e.playing = true
}

func (e *Echo) End() { e.playing, e.tail = false, time.Now().Add(echoTail) }

// Onset starts a sound that is not joined to an earlier one.
func (e *Echo) Onset() {
	e.ref, e.during = nil, e.playing
	if e.playing || time.Now().Before(e.tail) {
		e.ref = e.voice
	}
}

// During reports whether something was being read aloud when the sound began.
func (e *Echo) During() bool { return e.during }

// Whose judges the words of the current sound.
func (e *Echo) Whose(text string) Voice {
	heard := spokenWords(text)
	like, short := compare(e.ref, heard, true), len(heard) <= fragment
	switch {
	case like == same && !short, e.during && short && like >= touching:
		return Readback
	case like >= mixed, short && like == touching:
		return Unsure
	}
	return Person
}

// "Stop" while something is running. As the first word it always counts. Later it
// counts unless the words before it make it a thing or chat: "the bus stop", "a
// full stop", "how to stop", "don't stop". Then it has to be at the end, or come
// after words that tell someone to do it: "you need to stop doing that".
var (
	stopBegins = later(`^` + softly + `stop\b`)
	stopWord   = later(` stop(?: |$)`)
	stopOver   = later(`^(?:(?:it|that|this|now|right|away|immediately|already|everything|okay|ok|here|there|please|stop)(?: |$))*$`)
	// normalize has made two words of "don't".
	aStop  = later(`(?:^| )(?:the|a|an|my|your|next|last|first|second|final|full|non|each|every|bus|train|tram|metro|tube|truck|pit|rest|door|tab|(?:not|never|cannot|how|[a-z]+n t)(?: to)?)$`)
	toStop = later(`(?:^| )(?:to|you|it|please|said|must|should|can|just|no|now)$`)
	// "Click stop" is about a button, but "don't click stop" may have had a pause.
	aButton   = later(`(?:^| )` + button + `$`)
	negated   = later(`(?:^| )(?:not|never|[a-z]+n t) `)
	stopApart = later(`\b(?:no ` + button + `|` + button + `[.,!?:]+) stop\b`) // "click, stop"
	// These mean Stop only if nothing else is said: "wait, use the other one". First
	// may come any words of "I told you to", then one that ends something. "It can
	// wait" and "I have enough" are answers, so before those only some may come.
	stopAlone = later(`^(?:(?:(?:` + calling + `|i|you|we|it|let s|said|told|tell|make|want|need|needs|have|has|must|should|can|could|would|to) )*` +
		`(?:stop|cancel|abort|halt|quit|cease|shut up|knock it off|cut it out|hands off|don t touch|don t do anything|leave (?:it|that|this|me|everything) alone|(?:end|kill) (?:it|that|this|everything|(?:the|this|that) task))` + rest +
		`|(?:(?:` + calling + `|that s|that is|(?:i )?said|(?:i )?told you to|(?:can|could|would|will) you|you (?:should|must|(?:need|have) to)|i (?:want|need) you to) )*` +
		`(?:freeze|whoa|wait|hold (?:on|it|up)|hang on|enough|just a (?:second|sec|moment|minute))` + rest + `)+$`)
)

const (
	button  = `(?:click|press|hit|tap|push|select|choose)(?: on)?`
	calling = `(?:oh|hey|no|okay|ok|please|well|now|just)`
	rest    = `(?: (?:a|one|just a) (?:second|sec|moment|minute|bit))?(?: (?:it|that|this|all of (?:it|that|this)|up|now|already|here|there|right|please|doing|messing around|anything|everything|else|the (?:whole )?(?:task|thing)))*(?: |$)`
)

// Stops reports whether the words so far of the current sound mean Stop. busy says
// that something is running, or was a moment ago. Then it is quicker to say so than
// Session, and words that may have an echo in them count with any word for Stop, as
// nobody can tell whose it is. Without busy, "find the next bus stop" and "cancel my
// order" can be requests. final says that all words are there. Then too many to read
// count as well while busy.
func (e *Echo) Stops(text string, final, busy bool) bool {
	if len(text) > longest {
		return final && busy
	}
	s := normalize(ending(text))
	told, buttons := false, 0
	stops, apart := stopWord().FindAllStringIndex(s, -1), stopApart().MatchString(strings.ToLower(punctuated(text)))
	for _, at := range stops {
		switch before := s[:at[0]]; {
		case !apart && aButton().MatchString(before) && !negated().MatchString(before):
			buttons++
		case !aStop().MatchString(before) && (stopOver().MatchString(s[at[1]:]) || toStop().MatchString(before)):
			told = true
		}
	}
	if final && (buttons == 0 || buttons < len(stops)) && (parse(text, "").op == stop || stopAlone().MatchString(normalize(punctuated(text)))) {
		return true
	}
	if !busy {
		return false
	}
	if told || clearStop(text) || stopBegins().MatchString(s) {
		return true
	}
	return len(e.ref) > 0 && (closes(text) || mayStop(text) && compare(e.ref, spokenWords(text), true) >= touching)
}

// StopsItself reports whether text, read aloud while something is running, could
// stop that by its own echo. The microphone may get any part of it, but each that
// counts has one of a few words in it that counts too.
func StopsItself(text string) bool {
	words := spokenWords(punctuated(text))
	e := Echo{ref: words}
	for i := range words {
		for n := i + 1; n <= min(len(words), i+4); n++ {
			part := strings.Join(words[i:n], " ")
			if (mayStop(part) || stopAlone().MatchString(part)) && e.Stops(part, true, true) {
				return true
			}
		}
	}
	return false
}

// Filler reports whether text is only a sound that people make while they think.
func Filler(text string) bool { return filler(text) }

// Speakable reports whether text can be read aloud. Code and markup can't.
func Speakable(text string) bool { return speakable(text) }

// Words returns the words of text in lower case, with one space between them.
func Words(text string) string { return strings.Join(spokenWords(punctuated(text)), " ") }

// Plain returns text in one line, without what can't be shown.
func Plain(text string) string { return plain(text) }
