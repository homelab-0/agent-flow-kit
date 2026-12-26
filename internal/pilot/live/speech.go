package live

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	echoTail    = 2 * time.Second // how long after a readback a sound may still be from it
	mostAloud   = 4096            // bytes in one readback, and words to compare with
	fragment    = 3               // words that are too few to tell from an echo
	echoReply   = "That may have been my own voice, so I did nothing. If it was you, please say it again."
	brokeOff    = " (I stopped there because I heard something else.)"
	silentReply = " (I couldn't read this aloud.)"
)

// speakable reports whether text is prose. Code and markup are only shown.
func speakable(text string) bool {
	return text != "" && len(text) <= mostAloud && !strings.ContainsAny(text, "<>{}[]`")
}

// tell shows a reply, reads words of it aloud if it can, and ends t. keep, if any,
// records what t has verified. That is done first, so words that interrupt the
// readback can already refer to it.
func (s *Session) tell(t turn, words, reply string, keep func()) {
	aloud := s.options.Speak != nil && speakable(words)
	if !s.update(t, func() {
		if keep != nil {
			keep()
		}
		s.asking = false // or the next turn would forget the search before it
		if aloud {
			s.begin(words)
			s.publish("Speaking", reply)
		} else {
			s.invalidate()
			s.publish("Listening", reply)
		}
	}) || !aloud {
		return
	}
	if s.play(t, words) != nil {
		reply += silentReply
	}
	s.update(t, func() {
		s.invalidate()
		s.publish("Listening", reply)
	})
}

// begin notes, under the state lock, what is about to be read aloud. play must
// follow. What was read just before can still be heard too. That can be several
// readbacks, if each was soon interrupted.
func (s *Session) begin(words string) {
	if !time.Now().Before(s.tail) {
		s.voice = nil
	}
	s.voice = slices.Concat(s.voice, spokenWords(words)) // s.reference may be the old one
	s.voice = s.voice[max(0, len(s.voice)-mostAloud):]
	s.playing, s.reading = true, true
}

// play reads words aloud once the turn is not on hold and still permitted. Only
// one call runs at a time, because every turn waits for its own.
func (s *Session) play(t turn, words string) error {
	err := act(t.ctx, func(ctx context.Context) error { return s.options.Speak(ctx, words) })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playing, s.tail = false, time.Now().Add(echoTail)
	return err
}

// likeness says how much words resemble what was read aloud.
type likeness uint8

const (
	apart    likeness = iota
	touching          // a word in common
	mixed             // may be an echo with other words, or a misheard one
	same              // is most likely an echo
)

func spokenWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
}

// compare allows for one misheard, missing or extra word in four. An echo often
// comes just before what a person says, because the readback pauses only then. So
// other words may also follow it, or come first.
func compare(voice, heard []string, chat bool) likeness {
	n := len(heard)
	if n == 0 || len(voice) == 0 {
		return apart
	}
	run := min(3, len(voice), n)
	wrong := distance(voice, heard)
	switch {
	case wrong <= n/4:
		return same
	case n-wrong >= 3 && wrong <= n/2, distance(voice, heard[:run]) == 0, distance(voice, heard[n-run:]) == 0,
		chat && n > 1 && distance(voice, heard[:2]) == 0:
		return mixed
	case wrong < n:
		return touching
	}
	return apart
}

// distance returns how many words to change, add or leave out to find heard
// somewhere in voice.
func distance(voice, heard []string) int {
	row := make([]int, len(voice)+1) // for no words, which are found anywhere
	for i, word := range heard {
		corner := row[0]
		row[0] = i + 1
		for j, said := range voice {
			change := corner
			if !alike(word, said) {
				change++
			}
			corner = row[j+1]
			row[j+1] = min(change, corner+1, row[j]+1)
		}
	}
	least := len(heard)
	for _, d := range row {
		least = min(least, d)
	}
	return least
}

// alike reports whether two words are the same but for an ending: "open" and
// "opened". Interim words can be cut off like that too.
func alike(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return a == b || len(a) >= 4 && strings.HasPrefix(b, a)
}

// halting finds the words for Stop among words with one space between them. Other
// words may contain them: "stopwatch", "quietly".
var halting = regexp.MustCompile(`(?:^| )(?:` + quit + `|pause|quiet|` + mind + `)(?: |$)`)

// mayStop reports whether a person may have said Stop anywhere in text. The parser
// needs a pause or a request before it, and an echo is neither. The readback may have
// had the same word itself. Its echo can't be told from a Stop, so it counts too.
func mayStop(text string) bool {
	return halting.MatchString(strings.Join(spokenWords(punctuated(text)), " "))
}

// closing finds the same words, and what may belong to them, at the end only: "stop
// it please".
var closing = regexp.MustCompile(`(?:^| )(?:` + halt + `|` + pause + `|` + hush + `|` + mind + `)` + there + `(?: ` + um + `)*$`)

// closes reports whether text ends in what may be a Stop. A person can say it right
// after a remark that has nothing to do with the readback.
func closes(text string) bool {
	return closing.MatchString(strings.Join(spokenWords(punctuated(text)), " "))
}

// familiar reports whether interim words may leave the current turn alone, because
// they seem to be its own readback. Anything else that is going on ends as usual.
func (s *Session) familiar(text string) bool {
	if !s.reading || len(text) > longest || mayStop(text) {
		return false
	}
	heard := spokenWords(text)
	like := compare(s.reference, heard, false)
	return like == same || like >= touching && len(heard) <= fragment
}

// overheard deals with final words that may come from a readback, and reports
// whether it did. They never start anything. A likely echo of the current turn
// lets it go on, and a late one changes nothing. If a person may have said some of
// it, above all a Stop, the turn ends, and the reply asks to say it again. The
// reply is not read aloud, or it could cause the next echo.
func (s *Session) overheard(text, missed string) bool {
	if len(s.reference) == 0 {
		return false
	}
	plan, heard := parse(text, s.query), spokenWords(text)
	op := plan.op
	like, short := compare(s.reference, heard, op == ask), len(heard) <= fragment
	// Whatever comes before it, a Stop at the end is neither chat nor what to search
	// for. Interim words can end in one that the final words lack. Then it counts too,
	// even if it was misheard and a result is opening, because a click can't be taken
	// back. It doesn't if they go on after it: "where can I stop", "... for coffee".
	halts := closes(text) || s.halted && !mayStop(text)
	// With a word of the readback, a word for Stop is not chat, however little else
	// is alike. Nor is it what to search for, if "search for" may be the echo.
	switch op {
	case ask, clarify:
		halts = halts || like >= touching && mayStop(text)
	case search:
		halts = halts || like >= touching && stops(plan.query)
	}
	// A search still has to be approved, and "search for" is in a question that is
	// read aloud. So a short one may share a word with it. Nothing else may.
	if !halts && like < mixed && !(short && (op == ask || op != search && like == touching)) {
		return false
	}
	if !halts && op == ask && (like == same && !short || s.reading && short && like >= touching) {
		if !s.reading {
			s.revoke()
		}
		s.resume()
		return true
	}
	s.revoke()
	s.status = Status{Transcript: shown(text)}
	s.publish("Listening", after(missed, echoReply))
	return true
}
