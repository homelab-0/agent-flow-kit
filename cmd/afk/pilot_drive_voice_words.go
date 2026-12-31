package main

import (
	"strings"
	"unicode"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
)

// All words that the voice of a drive session knows or says are here. None that
// it says may count as Stop, or its own echo could stop the task.
// Only a question for a yes may have that word in it, and only in "yes or no" at its
// end. What comes back of that is "no" or "yes or no", but not "yes" alone.
const (
	sayNothing   = "Nothing is running."
	sayStopped   = "Okay, I ended it."
	sayMissed    = "I missed something you said, so I ended what I was doing. Tell me again what you want."
	sayMissedOne = "I missed something you said. Tell me again what you want."
	sayAgain     = "That may have been my own voice. Please say it once more."
	sayLate      = "That came too late, so I did nothing with it."
	sayOver      = "The task was over before you finished. If you want something new, please say it again."
	sayLong      = "That was too long. Please say it in fewer words."
	sayTypeGoal  = "I can only tell which window is mine by what you type there. Please type this goal."
	sayTypeEnd   = "If you want to finish, please type end."
	sayWorkingOn = "I'm working on it now."
	sayOffer     = "You said: "
	sayOfferEnd  = " Should I start? Yes or no?"
	sayStart     = "I heard something while I read. Should I start what is on the screen? Yes or no?"
	sayTypeIt    = "I can't tell your voice from mine here, so please type yes or no."
	sayDropped   = "Okay, I won't start that."
	sayPermit    = "I need your permission first. "
	sayPermitEnd = " Should I? Yes or no?"
	sayOnceMore  = "Sorry, that was not clear. Should I? Please say yes or no."
	sayTypeYes   = "I need your permission for something that I can't read aloud. Please read it on the screen and type your answer."
	sayReadAsk   = "I have a question that I can't read aloud. Please read it on the screen."
	sayReadNews  = "I wrote something that I can't read aloud. You can read it on the screen."
	sayRefused   = "I left that step out."
	sayHeld      = "I did not do that step. "
	sayHeldWhy   = "The reason is on the screen."
	sayClaim     = "I think I'm done. "
	sayCheck     = " Please check the result yourself."
	sayUnchanged = " The screen looks the same as when I began."
	sayUnfinish  = "I did not finish. "
	sayNoReason  = "I did not finish. The reason is on the screen."
	sayDeaf      = "I can't hear you any more, so please type from now on. "
	sayMute      = "I couldn't read this aloud."
	sayMicOn     = "The microphone is on."
	sayMicOff    = "The microphone is off."
	sayKeyLost   = "I have lost the key that you chose for me. My window says more."
	sayUnsure    = "I didn't get that. Should I end here?"
)

// These are only shown. Two have the word in them.
const (
	showLoud   = " On loudspeakers a spoken stop can take a few seconds, so type stop."
	showUnsure = "I didn't get that. Was it stop? Say yes or stop, or say again what you want."
	showOffer  = "Should AFK start this? Say or type yes or no, or give another goal: "
	showYesNo  = "Type yes to start it, or no."
	showLapsed = "Nobody said yes to that goal, so AFK did not start it."
	showType   = " Please read it on the screen and type your answer."
)

const yesWords = `y|ye|ya|yes|yess|yse|yea|yeah|yep|yup|ok|okay|k|sure|fine|right|alright|all right|correct|absolutely|definitely|please|pls|thanks|thank you|then|that i?s|i do|do it|start|start it|go ahead|go for it|sure thing|confirm|proceed|of course`

func oneOf(words string) map[string]bool {
	set := map[string]bool{}
	for w := range strings.SplitSeq(words, "|") {
		set[w] = true
	}
	return set
}

var (
	plainYes = oneOf("yes|yes please|yes do it|yes go ahead")
	plainNo  = oneOf("no|no no|nope|no thanks|no thank you|no don t|don t|do not|don t do it|do not do it|no don t do it|not now|no not now|not yet|no not yet")
	// chatter is what a recognizer also hears in noise. It asks for nothing.
	chatter = oneOf("you|thanks|thank you|thank you very much|okay|ok|bye|bye bye|yeah|yep")

	// praise asks for nothing either.
	praise = live.Later(`^(?:(?:oh|wow|yes|okay|ok|ah) )?(?:(?:that |this |it )?(?:looks|sounds|s|is) )?(?:(?:very|really|so|pretty) )?(?:i (?:really )?(?:like|love) (?:it|that|this)|great|good|nice|perfect|excellent|awesome|cool|lovely|wonderful|amazing|brilliant|fantastic|beautiful|well done)(?: (?:job|work|one|so far|thanks|thank you))*$`)

	// A yes that was misheard, or a word that some people say for it.
	likeYes = live.Later(`\b(?:yes|yess|yeah|yea|yep|yup|ya|yah|yet|yesterday|jess|chess|guess|less|dress|ass|s|es|sure|okay|ok|right|correct|absolutely|please|ahead|do it|agree|agreed)\b`)
	unlike  = live.Later(`\b(?:no|not|nope|never|don t|t|wait|but)\b`)

	// yesNo is what people type for a yes or no, and no goal: "y", "ok sure", "no thanks".
	yesNo   = live.Later(`^(?:(?:` + yesWords + `|n|no|nah|nope|no way|not (?:now|yet|(?:that|this)(?: one)?)|don t|do not|never ?mind|(?:cancel|abort|quit|exit|skip|stop|forget|leave)(?: (?:it|that|this))?|wrong|wait|hold on) ?)+$|^go$`)
	yesOnly = live.Later(`^(?:(?:` + yesWords + `) ?)+$`)

	// saysNo begins what may refuse a step, whatever comes after it.
	saysNo = live.Later(`^(?:(?:oh|please|well|actually|i said) )*(?:no|nope|nah|not|never|don t|do not|wait|hold on)\b`)

	// Coordinates and the lines that the model writes. Prices and dates are neither.
	pilotLine = live.Later(`(?i)\b(?:move|click|drag|scroll)(?: (?:at|to|on|from))? \(?-?\d+[ ,]+-?\d+|\bpress (?:ctrl|alt|shift|super)\b|\b(?:ctrl|alt|shift|super)\+|\btype "|\bwait \d+$|\(\d+, ?\d+\)|\b[xy] ?[=:] ?\d|\b(?:coordinates?|position|pixels?) \(?\d|(?:^|\s)(?:sudo |[$#] |~?/\w+/|--[a-z])|&&|\|`)
)

// maybeYes reports whether words may be a yes that is not plain enough.
func maybeYes(words string) bool {
	return strings.Count(words, " ") < 3 && likeYes().MatchString(words) && !unlike().MatchString(words)
}

// corrects reports whether words after a question may be about something else, so
// that a yes after them may be too: "The other one please", but not "Okay, sure".
func corrects(words string) bool {
	perhaps := maybeYes(words) && (!strings.Contains(words, " ") || yesOnly().MatchString(words))
	return !plainYes[words] && !chatter[words] && !perhaps && !praise().MatchString(words)
}

// nearlyYesNo reports whether a typed line is an answer rather than a goal.
func nearlyYesNo(text string) bool {
	return yesNo().MatchString(live.Words(text)) || !strings.ContainsFunc(text, unicode.IsLetter)
}

// cutOff reports whether the recognizer was not sure that it was a whole sentence,
// or heard a question: "Yes-", "Yes,", "Yes?".
func cutOff(text string) bool {
	return strings.ContainsAny(text, "-–—?…") || strings.Contains(text, "..") || strings.HasSuffix(strings.TrimRight(text, " \"”'"), ",")
}

// aloud returns text as it can be read aloud, or nothing if it is not fit for that.
// Its own echo must not stop the task: "cancel the subscription".
func aloud(text string) string {
	text = live.Plain(text)
	if !live.Speakable(text) || pilotLine().MatchString(text) || live.StopsItself(text) {
		return ""
	}
	return text
}

// sentence ends text like one, so that what follows is heard as the next.
func sentence(text string) string {
	if text != "" && !strings.ContainsAny(text[len(text)-1:], ".!?") {
		return text + "."
	}
	return text
}

// offerWords reads a goal back, all of it, as any word can be misheard.
func offerWords(goal string) (text string, fit bool) {
	if text = aloud(goal); text == "" {
		return sayTypeYes, false
	}
	return sayOffer + sentence(text) + sayOfferEnd, true
}

// questionWords is a question as it is read aloud. fit is false if that can't be
// done, and the text only says so.
func questionWords(e drive.Event) (text string, fit bool) {
	text = aloud(strings.NewReplacer("\n", ". ", " · ", ", ").Replace(e.Text))
	switch {
	case e.Kind == drive.Ask && text == "":
		return sayReadAsk, false
	case e.Kind == drive.Ask:
		return text, true
	case text == "":
		return sayTypeYes, false
	}
	return sayPermit + sentence(text) + sayPermitEnd, true
}

// heldWords says why a step was not done after a yes.
func heldWords(e drive.Event) string {
	text, held := strings.CutSuffix(e.Text, ", so AFK did not do that step")
	switch why := aloud(text); {
	case why != "" && held:
		return sayHeld + sentence(why)
	case why != "": // it may be done in part
		return sentence(why)
	}
	return sayHeld + sayHeldWhy
}

// newsWords is what the model said, or its claim that it is done.
func newsWords(e drive.Event) string {
	text := aloud(e.Text)
	if text == "" {
		text = sayReadNews
	}
	switch {
	case e.Kind == drive.Done && e.Changed:
		return sayClaim + sentence(text) + sayCheck
	case e.Kind == drive.Done:
		return sayClaim + sentence(text) + sayCheck + sayUnchanged
	}
	return text
}

// endWords says why a task ended that the model did not call done.
func endWords(err error) string {
	if why := aloud(driveWhy(err)); why != "" {
		return sayUnfinish + why
	}
	return sayNoReason
}
