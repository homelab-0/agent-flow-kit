package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
)

const (
	driveLogRows   = 6
	pilotCloseWait = 5 * time.Second
	driveEscape    = 100 * time.Millisecond // a key's sequence comes in one go

	driveStopKeys = "\x03\x04\x1a\x1c" // Ctrl+C, D, Z and \
	driveMuteKey  = 0x14               // Ctrl+T

	driveRead = 500 * time.Millisecond // nobody has read a question sooner

	driveLook     = 300 * time.Millisecond
	driveHeld     = time.Second // a key held down comes again within this
	driveSameStop = 5 * time.Second

	driveGoal = "Goal"

	driveOldLine = "You were typing when this question came up, so that line is no answer. Press Enter if it is still open, then answer."
	driveSayWhy  = "Say why, or press Enter to go on."
	driveClick   = "Click here first"
)

// driveTerminal shows a pilotDrive in a terminal and passes on what is typed.
//
// The terminal is usually on the screen that the loop compares pictures of. So
// it draws in place and never scrolls, has no blinking caret, and hides what
// it tells the person while a picture may be taken or a question is open:
// Pilot's own words must not look like a change in the program being used.
type driveTerminal struct {
	out  io.Writer
	size func() (width, height int)
	left func() int // how much was typed that nobody has read yet
	bulk int        // this many characters at once were pasted. Zero if the terminal always tells
	end  context.CancelFunc
	work chan func() // what typed lines lead to, in order

	mu     sync.Mutex
	d      *pilotDrive
	head   string
	log    []string
	hidden bool // the log
	checks bool // a step waits for its second look
	claim  string
	held   string // why the last yes did nothing, for the next question
	ask    *driveQuestion
	fits   bool      // all of the question is on the screen
	asked  time.Time // what was typed before this is no answer to it
	typed  []rune
	said   string // the last thing AFK said
	part   []byte // of a character that is still to come whole
	escape string // the escape sequence being read
	paste  bool
	pasted bool      // some of the line was
	bulky  bool      // what came last was pasted, by its size
	came   time.Time // when input last came
	unread int       // how much of what comes was typed before the question
	change bool      // something was typed that the floor was not told of yet
	waits  string    // says that the task waits for the person
	why    bool      // it does so after a no, for the reason
	early  bool      // that is being taken
	old    bool      // the line began before the question, or AFK's own input may be in it
	mixed  time.Time // since when AFK's own input may come in, or be in the line

	voice  atomic.Pointer[driveVoice] // nil if AFK neither hears nor speaks
	heard  chan struct{}              // the microphone may have changed
	sound  *pilotSound                // nil with --no-voice
	agreed bool                       // to what the first screen says about it
	opens  bool                       // the key to unmute is being checked
	still  bool                       // a picture may be taken, so nothing changes
	shown  string                     // what the voice last showed
	whole  bool                       // all of that is on the screen, below a question
	press  time.Time                  // when the key to mute last came
	begun  time.Time                  // when the line was
	worked bool                       // a task has had the keyboard, and AFK knows which window is its own
	tells  bool                       // the Talk key was pressed, and AFK is to say what came of it
	alert  string                     // which keys of the desktop are lost
	terms  string                     // what the first screen says of the keys
	seen   string                     // that, as far as it is on the screen
	warned bool                       // AFK has said, or is to say, that the Stop key is lost
	warns  bool                       // it is still to say so
	kept   error                      // why keys could not be given back

	stopped atomic.Int64 // when a task was, in milliseconds. Zero once there is a new goal
}

type driveQuestion struct {
	text, hint string
	id         int
	task       bool // it ends when the task goes on without an answer
	step       bool // a yes to it runs a step, once the screen was compared
	aloud      bool // it can be answered so
	reply      func(string)

	taken  bool // the answer is there. It all stays as it is until the task goes on
	spoken bool // and was not typed
	answer string
	note   string
}

func (t *driveTerminal) draw() {
	w, h := t.size()
	if w < 1 || h < 1 {
		w, h = 80, 24
	}
	// What clears the rest of a row would take the character in the last column.
	rows := func(text string) []string {
		w := max(1, w-1)
		return strings.Split(ansi.Hardwrap(ansi.Wrap(text, w, ""), w, true), "\n")
	}
	mic, notice, waits := t.hears()
	if t.shown = mic + notice + waits; t.still {
		notice = ""
	}
	if !t.still { // or it would be a change
		t.seen = t.alert
	}
	var lost []string // at the top, where nothing that is longer than the window hides it
	if t.seen != "" {
		lost = rows(t.seen)
	}
	all := append(lost, rows(t.head)...)
	if mic != "" {
		all = append(all, ansi.Truncate(mic, w-1, "…"))
	}
	all = append(all, "")
	prompt := "› "
	if t.d != nil && t.d.running() != nil {
		prompt = "Correct it, or type stop › "
	}
	if q := t.ask; q != nil {
		all = append(append(all, rows(strings.Replace(q.text, driveTerms, t.terms, 1))...), "")
		if q.note != "" {
			all = append(append(all, rows(q.note)...), "")
		}
		prompt = q.hint + " › "
		if t.fits = len(all) < h && ansi.StringWidth(prompt) < w-4; !t.fits {
			small := rows("AFK has a question that does not fit in this window. Make it larger to read and answer it.")
			all, t.whole = append(lost[:min(len(lost), max(1, h-1-len(small)))], small...), false
			prompt = "› "
		} else if notice != "" {
			all = append(all, rows(notice)...)
			t.whole = len(all) < h
		}
		if (q.task || q.hint == driveGoal && t.worked) && !q.taken && t.d.hands.elsewhere() { // what they type goes to another window
			prompt = driveClick + " › "
			aloud, answer := q.aloud, "answer"
			if v := t.voice.Load(); v == nil || q.task {
			} else if goal := v.State().Offer; goal == "" {
				answer = "goal"
			} else {
				_, aloud = offerWords(goal)
				aloud = aloud && !v.State().Typed
			}
			if t.fits && aloud && !strings.HasSuffix(notice, showType) && t.sound != nil && t.sound.State().State == pilotMicListening && !t.sound.State().Muted {
				prompt = driveClick + ", or say your " + answer + " › "
			}
		}
	} else if !t.hidden {
		var log []string
		for _, entry := range t.log {
			log = append(log, rows(entry)...)
		}
		all = append(all, log[max(0, len(log)-driveLogRows):]...)
		if t.checks {
			all = append(all, rows("Another model is checking the next step...")...)
		}
		for _, text := range []string{notice, waits} {
			if text != "" {
				all = append(all, rows(text)...)
			}
		}
	}
	all = all[:min(len(all), h-1)]
	line := string(t.typed) + "_"
	if t.ask != nil && t.ask.taken {
		line = t.ask.answer // without the caret, so they see that it was taken
	} else if t.ask != nil && t.old {
		line = "…_"
	} else if t.ask == nil && t.hidden && t.d != nil && t.d.running() != nil {
		line = "_" // or a line begun or dropped between two pictures would be a change
	}
	if room := w - 1 - ansi.StringWidth(prompt); ansi.StringWidth(line) > room {
		line = ansi.TruncateLeft(line, ansi.StringWidth(line)-max(room, 1), "")
	}
	// The terminal shows all of it at once, so no picture has half of it.
	fmt.Fprint(t.out, "\x1b[?2026h\x1b[H"+strings.Join(append(all, ansi.Truncate(prompt+line, w-1, "")), "\x1b[K\r\n")+"\x1b[K\x1b[J\x1b[?2026l")
}

// hears says how the microphone is, what it hears or AFK last said for itself,
// and why the task waits. A picture never shows how the microphone is, as that can
// change before it is compared with the next. The caller holds mu.
func (t *driveTerminal) hears() (mic, notice, waits string) {
	if waits = t.waits; waits != "" && t.d.hearing() {
		waits = "AFK hears somebody and waits until they have finished."
	}
	if v := t.voice.Load(); v != nil {
		s := v.State()
		if notice = s.Notice; s.Words != "" {
			notice = "Hears: " + s.Words
		}
		if s.Offer != "" {
			notice = strings.TrimSpace(showOffer + s.Offer + "\n" + notice)
			if s.Typed {
				notice = strings.Replace(notice, "Say or type", "Type", 1)
			}
		}
	}
	if t.sound == nil {
		return "", notice, waits
	}
	switch s := t.sound.State(); {
	case t.still:
		mic = "this comes back in a moment."
	case !t.agreed && !s.Muted:
		return "", notice, waits
	case s.State == pilotMicUnsure:
		mic = "may still be on. Close this window to be sure."
	case s.State == pilotMicOff && s.Why != "":
		mic = strings.TrimSpace("off. " + s.Why)
	case s.State == pilotMicMuted || s.State == pilotMicOff && s.Muted:
		mic = "muted. Ctrl+T in this window turns it on."
	case s.State == pilotMicOff:
		mic = pilotMicOpening + "."
	case s.State == pilotMicClosing || s.Muted:
		mic = "still on, but closing."
	default:
		mic = s.State + ". Ctrl+T in this window mutes it."
	}
	return "Microphone: " + mic, notice, waits
}

// unsure reports whether the microphone may still be on although AFK turned it off.
func (t *driveTerminal) unsure() bool {
	return t.sound != nil && t.sound.State().State == pilotMicUnsure
}

// mute is Ctrl+T, see toggles. One that may be AFK's own only turns the microphone off.
// The caller holds mu.
func (t *driveTerminal) mute() {
	if !t.toggles(t.came) {
		return
	}
	mark, mine := t.d.Heard(), t.mixed.IsZero() || t.came.Sub(t.mixed) > driveRead
	go func() {
		mine = mine && t.d.Trusted(mark)
		t.redraw(func() {
			if t.opens && mine {
				t.sound.SetMuted(false)
			} else if t.opens {
				t.add("AFK was typing at the same moment, so the microphone stays muted. Press Ctrl+T again.")
			}
			t.opens = false
		})
	}()
}

// listens shows what the voice does until ctx ends.
func (t *driveTerminal) listens(ctx context.Context, v *driveVoice) {
	for {
		select {
		case <-v.Changed():
		case <-t.heard:
		case <-ctx.Done():
			return
		}
		t.mu.Lock()
		if mic, notice, waits := t.hears(); mic+notice+waits != t.shown {
			t.draw()
		}
		told, warns := t.told(), t.warns && t.agreed
		t.warns = t.warns && !warns
		t.mu.Unlock()
		if warns {
			v.Warn(sayKeyLost)
		}
		if told != "" {
			v.Aside(told)
		}
	}
}

// driveTalk is what the voice acts on. A spoken answer looks taken in the terminal
// as a typed one does, and the first of them counts.
type driveTalk struct {
	*pilotDrive
	t *driveTerminal
}

func (s driveTalk) Answer(id int, text string) bool {
	return s.t.answered(id, text) && s.pilotDrive.Answer(id, text)
}

func (s driveTalk) Approve(id int, yes bool) bool {
	first := s.t.answered(id, map[bool]string{true: "yes", false: "no"}[yes])
	if first && !yes { // they can say or type why
		s.stay(pilotStayWait)
	} else if !yes && s.t.undone(id) {
		return s.Say("no")
	}
	return first && s.pilotDrive.Approve(id, yes)
}

func (s driveTalk) Stop() bool {
	s.t.stopped.Store(time.Now().UnixMilli())
	return s.pilotDrive.Stop()
}

func (s driveTalk) Say(text string) bool {
	s.stay(pilotQuiet)
	s.t.redraw(func() {
		if q := s.t.ask; q != nil && q.task && !q.taken {
			q.taken, q.spoken, q.answer = true, true, text
		}
		s.t.why = false
		s.t.add("You said: " + text)
	})
	return s.pilotDrive.Say(text)
}

func (t *driveTerminal) answered(id int, text string) (first bool) {
	t.redraw(func() {
		q := t.ask
		if q == nil || q.id != id || q.taken || text == "yes" && !t.fits {
			return
		}
		first, q.taken, q.spoken, q.answer = true, true, true, text
		if !q.step {
			t.ask = nil
			t.spoil() // what they are typing comes too late
		}
	})
	return first
}

// undone reports whether a step has a typed yes, but is still to come.
func (t *driveTerminal) undone(id int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	q := t.ask
	return q != nil && q.id == id && q.step && q.taken && !q.spoken && strings.EqualFold(q.answer, "yes")
}

func (t *driveTerminal) redraw(change func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	change()
	t.draw()
}

// spoil keeps the line that is being typed from counting. It has to go on until
// its Enter, or the end of it would count as a line, and a stop could be lost.
func (t *driveTerminal) spoil() {
	if len(t.typed) > 0 || t.paste || len(t.escape) > 1 || len(t.part) > 0 {
		t.old = true
	}
	if t.old && t.ask != nil && !t.ask.taken {
		t.ask.note = driveOldLine
	}
}

// question opens q. Nothing typed until then can answer it, nor can the rest of
// a line that was under way.
func (t *driveTerminal) question(q *driveQuestion) {
	t.redraw(func() {
		t.ask, t.hidden, t.asked = q, true, time.Now()
		t.unread = t.left()
		t.spoil()
	})
}

// act does what a line asks for. The task waits for that, or a step could slip
// in between the Enter and the stop.
func (t *driveTerminal) act(do func()) (acts, release func()) {
	release = t.d.Hold()
	return func() { defer release(); do() }, release
}

// refuse says why the line that just ended was not used. They will write it
// again, so they keep the floor. The caller holds mu.
func (t *driveTerminal) refuse(q *driveQuestion, why string) {
	if t.d.Typed(false); q != nil {
		q.note = why
	} else {
		t.add(why)
	}
}

func (t *driveTerminal) add(text string) {
	t.log = append(t.log[max(0, len(t.log)-driveLogRows):], text)
}

// tell shows what the task does, and then the voice says it. A question that does
// not fit on the screen can't be answered aloud either.
func (t *driveTerminal) tell(e drive.Event) {
	t.event(e)
	if v := t.voice.Load(); v != nil {
		t.mu.Lock()
		if t.ask != nil && t.ask.task && !t.fits {
			e.Text = ""
		}
		t.mu.Unlock()
		v.Event(e)
	}
}

// event shows what the task does.
func (t *driveTerminal) event(e drive.Event) {
	t.mu.Lock()
	t.checks = e.Kind == drive.Checking
	t.still = e.Kind == drive.Looking
	t.mu.Unlock()
	switch e.Kind {
	case drive.Checking:
		t.redraw(func() {})
		return
	case drive.Acting:
		return
	case drive.Waiting: // no picture is taken now
		t.redraw(func() {
			if q := t.ask; q != nil && q.taken && !strings.EqualFold(q.answer, "yes") { // or it would hide what they go on to type
				if t.ask = nil; q.step && q.answer != "" && (!q.spoken || q.answer == "no") {
					t.why = true
				}
			}
			if t.why {
				e.Text = driveSayWhy
			}
			t.hidden, t.waits = false, e.Text
		})
		return
	case drive.Ask:
		t.question(&driveQuestion{id: e.ID, text: "AFK asks: " + e.Text, hint: "Your answer", task: true, aloud: true, reply: func(text string) {
			t.late(t.d.Answer(e.ID, text))
		}})
		return
	case drive.Confirm, pilotAllow:
		text, step := "AFK wants to "+e.Text, e.Kind == drive.Confirm
		if step {
			t.mu.Lock()
			held := t.held
			t.held = ""
			t.mu.Unlock()
			text = strings.TrimSpace(held + "\n\nAFK wants your yes for this: " + e.Text + "\n\nThe one step that a yes runs:\n" + e.Line)
		}
		_, aloud := questionWords(e)
		q := &driveQuestion{id: e.ID, text: text, hint: "Type yes, or anything else to refuse", task: true, step: step, aloud: aloud}
		q.reply = func(answer string) {
			yes := strings.EqualFold(answer, "yes")
			switch {
			case yes || answer == "" || strings.EqualFold(answer, "no"):
				t.late(t.d.Approve(e.ID, yes))
			default: // which also refuses it
				t.late(t.d.Say(answer))
			}
		}
		t.question(q)
		return
	}
	t.redraw(func() {
		if q := t.ask; q != nil && q.task { // Looking also takes it away
			if t.ask = nil; !q.taken {
				t.spoil() // nobody answered in time
			}
		}
		t.hidden, t.waits, t.why = e.Kind == drive.Looking || e.Kind == drive.Stopped, "", false
		switch e.Kind {
		case drive.Say:
			t.said = "AFK: " + e.Text
			t.add(t.said)
		case drive.Held:
			t.held = e.Text + ". It looks again first."
			t.add(t.held)
		case drive.Action:
			t.held = ""
			t.add("· " + driveWords(e.Text))
		case drive.Done:
			t.claim = "AFK says it is done: " + e.Text + "\nThat is its own claim. Check the result yourself."
			if !e.Changed {
				t.claim += " The screen looks the same as when it began."
			}
		}
	})
	if e.Kind == drive.Looking {
		time.Sleep(40 * time.Millisecond) // until the terminal shows it
	}
}

func (t *driveTerminal) late(took bool) {
	if !took {
		t.redraw(func() { t.add("That came too late and was not used.") })
	}
}

// driveWords puts an action line in plain words.
func driveWords(line string) string {
	verb, rest, _ := strings.Cut(line, " ")
	words := map[string]string{"move": "Moves the mouse to", "click": "Clicks at", "drag": "Drags from and to", "scroll": "Scrolls at", "type": "Types", "press": "Presses", "wait": "Waits, in milliseconds,"}
	if words[verb] == "" {
		return line
	}
	return words[verb] + " " + rest
}

// stop ends the task, or without one the whole session. Soon after another stop it
// is the same one, such as a spoken one that they thought was not heard.
func (t *driveTerminal) stop() {
	stopped := t.d.Stop()
	if v := t.voice.Load(); v != nil && v.StopTask() {
		stopped = true // it may have been about to begin
	}
	switch now := time.Now().UnixMilli(); {
	case stopped:
		t.stopped.Store(now)
	case now-t.stopped.Load() >= driveSameStop.Milliseconds():
		t.end()
	default:
		go t.redraw(func() {
			if t.ask != nil {
				t.ask.note = "AFK has stopped already. To finish, type end."
			}
		})
	}
}

// read takes what is typed until the terminal is gone.
func (t *driveTerminal) read(in io.Reader) {
	defer func() { t.d.Stop(); t.end() }()
	buf := make([]byte, 1024)
	for {
		n, err := in.Read(buf)
		at := time.Now()
		// Ctrl+C, D, Z or \ comes before anything else that may be waited for.
		if bytes.ContainsAny(buf[:n], driveStopKeys) {
			t.stop()
		}
		t.take(buf[:n], at)
		if err != nil {
			return
		}
	}
}

func (t *driveTerminal) take(input []byte, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(input) == 0 {
		return
	}
	if t.escape == "\x1b" && (input[0] != '[' && input[0] != 'O' || at.Sub(t.came) > driveEscape) {
		t.escape, t.typed, t.change = "", nil, true // it was the key itself, which clears the line
	}
	bulky := t.bulk > 0 && !t.paste && t.escape == "" && !bytes.ContainsRune(input, 0x1b) &&
		(ansi.StringWidth(string(input)) >= t.bulk || t.bulky && at.Sub(t.came) < driveEscape)
	if t.bulky = bulky; bulky {
		t.paste = true
		defer func() { t.paste = false }()
	}
	t.came = at
	early := len(input)
	if at.Sub(t.asked) >= driveRead {
		early = min(early, t.unread)
	}
	if !at.Before(t.asked) {
		t.unread = max(0, t.unread-len(input))
	}
	if early > 0 {
		t.early = true
		t.feed(input[:early])
		t.early = false
		t.spoil()
	}
	t.feed(input[early:])
	if t.change {
		t.change = false
		t.d.Typed(len(t.typed) > 0 && (t.mixed.IsZero() || at.Sub(t.mixed) > driveRead))
	}
	t.draw()
}

func (t *driveTerminal) feed(input []byte) {
	t.part = append(t.part, input...)
	for len(t.part) > 0 && utf8.FullRune(t.part) {
		r, n := utf8.DecodeRune(t.part)
		t.part = t.part[n:]
		if t.escape == "\x1b" && r != '[' && r != 'O' {
			t.escape = "" // Escape or Alt, and then a key that counts
		}
		t.change = t.change || r != 0x1b && r != driveMuteKey && t.escape == ""
		switch {
		case r == 0x1b:
			t.escape = "\x1b"
		case t.escape != "": // ESC [ or ESC O and all up to a letter or ~
			if t.escape += string(r); len(t.escape) == 2 && (r == '[' || r == 'O') || r < '@' && len(t.escape) < 16 {
				continue
			}
			if t.escape == "\x1b[I" || t.escape == "\x1b[O" { // the window got or lost the keyboard
				t.d.Keyboard(t.escape == "\x1b[I")
			}
			t.paste = t.escape == "\x1b[200~" || t.paste && t.escape != "\x1b[201~"
			t.escape = ""
		case strings.ContainsRune(driveStopKeys, r): // which also ends the line
			t.typed, t.old, t.pasted, t.mixed = nil, t.paste, false, time.Time{}
		case t.paste && unicode.IsControl(r) && !((r == '\r' || r == '\n') && t.stops()): // no other pasted key counts
			if len(t.typed) > 0 {
				t.typed, t.pasted = append(t.typed, ' '), true
			}
		case r == '\r' || r == '\n':
			t.enter()
			t.change = false
			continue
		case r == driveMuteKey:
			t.mute()
		case r == 0x7f || r == '\b':
			t.typed = t.typed[:max(0, len(t.typed)-1)]
		case r == 0x15:
			t.typed = nil
		case unicode.IsPrint(r) && len(t.typed) < 2000:
			if len(t.typed) == 0 {
				t.begun = t.came
			}
			t.typed, t.pasted = append(t.typed, r), t.pasted || t.paste
		}
	}
}

// stops reports whether the line is a stop, however it came.
func (t *driveTerminal) stops() bool {
	return strings.EqualFold(strings.TrimSpace(string(t.typed)), "stop")
}

// enter acts on a whole line. The caller holds mu.
func (t *driveTerminal) enter() {
	text, q, old, pasted := strings.TrimSpace(string(t.typed)), t.ask, t.old || t.early, t.pasted
	// With letters of AFK's before it, which only a running task can have typed.
	late := t.d.running() != nil && strings.HasSuffix(strings.ToLower(text), "stop")
	stop := t.stops() || (old || !t.mixed.IsZero()) && late
	t.typed, t.old, t.pasted = nil, false, false
	if text != "" {
		t.mixed = time.Time{}
	}
	switch {
	case text == "" || stop || strings.EqualFold(text, "yes") || t.d.running() == nil:
		t.d.Finished()
	case t.why || q != nil && q.step && !q.taken: // a no, and people go on to say why, in more than one line
		t.d.Typed(false)
	default:
		t.d.typed(false, pilotGoesOn, true)
	}
	switch {
	case stop:
		acts, _ := t.act(t.stop)
		go acts()
	case old && q != nil && !q.taken:
		t.refuse(q, driveOldLine)
	case old && text != "":
		t.refuse(nil, "That line came too late and was not used. Type it again if you still want it.")
	case old:
	case pasted && q != nil && !q.taken && strings.EqualFold(text, "yes"): // the model may have pasted it
		t.refuse(q, "A pasted yes does not count. Type it.")
	case q != nil && !q.taken && q.hint == driveGoal && t.voice.Load() != nil && (strings.EqualFold(text, "yes") || strings.EqualFold(text, "no")):
		if yes := strings.EqualFold(text, "yes"); yes && !t.whole {
			q.note = "Make this window larger, so that you can read all of the goal first."
		} else {
			t.voice.Load().Typed(yes, t.begun)
		}
	case q != nil && !q.taken && q.hint == driveGoal && t.voice.Load() != nil && nearlyYesNo(text) && t.voice.Load().Unclear(): // it said so
	case q != nil && q.spoken && strings.EqualFold(text, "yes"): // anything else is a second thought
		t.add("Your yes came too late. You had answered aloud.")
	case (q == nil || q.taken) && text != "":
		mark := t.d.Heard()
		acts, release := t.act(func() {
			if !t.d.Trusted(mark) {
				if late {
					t.stop()
					return
				}
				t.redraw(func() { t.refuse(nil, "AFK was typing at the same moment, so your line was not used. Type it again.") })
				return
			}
			t.redraw(func() { t.add("You: " + text) })
			t.late(t.d.Say(text))
		})
		if !t.later(acts) {
			release()
		}
	case q != nil && !q.taken && t.fits && (text != "" || q.hint != "Your answer"):
		if q.taken, q.answer = true, text; !q.task {
			t.stopped.Store(0)
		}
		mark := t.d.Heard()
		t.later(func() {
			trusted := !q.task || t.d.Trusted(mark)
			if !trusted && late {
				t.stop()
				return
			}
			t.redraw(func() {
				if !trusted {
					q.taken = false
					t.refuse(q, "AFK was typing at the same moment, so your answer was not used. Type it again.")
				} else if !q.step && t.ask == q {
					t.ask = nil
				}
			})
			if trusted {
				q.reply(text)
			}
		})
	}
}

// later runs do outside the lock. More lines than fit are not read.
func (t *driveTerminal) later(do func()) bool {
	select {
	case t.work <- do:
		return true
	default:
		return false
	}
}

// line asks for one line outside a task. What comes from spoken counts too.
func (t *driveTerminal) line(ctx context.Context, text, hint string, spoken <-chan string) (string, bool) {
	reply := make(chan string, 1)
	q := &driveQuestion{text: text, hint: hint, aloud: spoken != nil, reply: func(s string) { reply <- s }}
	t.question(q)
	for {
		var look <-chan time.Time
		if hint == driveGoal && t.worked { // no task looks where the keyboard is
			look = time.After(driveLook)
		}
		select {
		case <-look:
			_, _ = t.d.hands.Floor(ctx)
		case s := <-reply:
			return s, ctx.Err() == nil
		case s := <-spoken:
			first := false
			t.redraw(func() {
				if first = !q.taken; first {
					t.ask = nil
					t.spoil() // what they are typing comes too late
				}
			})
			if first {
				return s, ctx.Err() == nil
			}
		case <-ctx.Done():
			return "", false
		}
	}
}

// drivePlan is what the start screen tells and what a session is made of.
type drivePlan struct {
	goal, monitor string
	away          bool // the terminal isn't on the desktop to drive
	windowed      bool // see pilotHands
	open          func(context.Context) (pilotDesk, error)
	link          func(context.Context, func(context.Context, pilotSight) error) pilotLink
	look          func(context.Context, func(context.Context, pilotSight) error) pilotSecond
	listen        func(asked func(byte) byte) (io.Closer, error)
	first         func(context.Context, *drivePlan) error // asks for what isn't known, and sets keys, note and monitor
	keys          config.Pilot
	note          string                            // of how asking for a key went
	desktop       driveDesktop                      // that is asked for them
	sound         func(context.Context) *pilotSound // nil to neither hear nor speak
}

// run is a whole session: the start screen, then one goal after another.
func (t *driveTerminal) run(ctx context.Context, in io.Reader, p drivePlan) error {
	ctx, t.end = context.WithCancel(ctx)
	defer t.end()
	t.work = make(chan func(), 16)
	d := &pilotDrive{on: t.tell}
	d.hands = &pilotHands{windowed: p.windowed, turns: func() { t.redraw(func() {}) }, mixed: func() {
		t.redraw(func() {
			if t.mixed = time.Now(); len(t.typed) > 0 {
				d.Typed(false)
			}
			t.spoil()
		})
	}}
	t.redraw(func() { t.d, t.head, t.hidden = d, "AFK Pilot · getting ready. Ctrl+C ends it.", true })
	go t.read(in)
	desk, err := p.open(ctx)
	if err != nil {
		return err
	}
	d.hands.pilotDesk = desk
	d.link, d.look = p.link(ctx, d.allow), p.look(ctx, d.allowSecond)
	defer d.Close()
	go func() {
		for {
			select {
			case do := <-t.work:
				do()
			case <-ctx.Done():
				return
			}
		}
	}()
	listener, err := p.listen(pilotAsked(t.stop, t.talk))
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := d.Own(ctx, p.away); err != nil {
		return err
	}
	release := func() {}
	defer func() { release() }() // after the sound, so that the Stop key works until that is closed
	do, sound, spoken := d.Do, "", (<-chan string)(nil)
	if p.sound != nil {
		s := p.sound(ctx)
		defer s.Close() // the microphone first
		t.heard, sound = make(chan struct{}, 1), "\n"+s.Lines()
		t.redraw(func() { t.sound = s })
		if s.Hears() || s.Speak() != nil {
			v := newDriveVoice(driveTalk{d, t}, s.Speak())
			t.voice.Store(v)
			go v.Run(ctx)
			go t.listens(ctx, v)
			do = v.Do
			if s.Hears() {
				spoken = v.Goals()
			}
		}
	}
	hears := t.sound != nil && t.sound.Hears()
	keys := newDriveKeys(p.desktop, p.keys, t.stop, func() { t.talk(time.Now()) })
	d.refuses = keys.refuses
	stops := driveTerms
	if release = t.holds(ctx, keys, hears); p.note != "" {
		stops += "\n" + p.note
	}
	sight, err := d.Prepare(ctx)
	if ctx.Err() != nil {
		return nil
	} else if err != nil {
		return err
	}
	t.redraw(func() { t.head = "AFK Pilot · works on your desktop with the mouse and keyboard" })
	if answer, _ := t.line(ctx, p.terms(stops, sight, desk.DetectsLock(), pilotLookTerms(sight, d.second, d.look.Slow()))+sound, "Type yes to start", nil); !strings.EqualFold(answer, "yes") {
		return nil
	}
	d.look.Begin()
	// The yes was typed in Pilot's own window, so that surely has the focus.
	if err := d.Own(ctx, p.away); err != nil {
		return err
	}
	t.redraw(func() { t.agreed = true })
	t.listen()
	if spoken != nil { // if that fails, the screen says why
		_ = t.sound.Open(ctx, t.voice.Load(), t.listen)
	}
	goal, last, lost := p.goal, "", false
	for {
		for goal == "" {
			var ok bool
			how, from := "What should AFK do? Type end to finish.", spoken
			if lost { // only what is typed shows which window is Pilot's
				from = nil
			} else if spoken != nil && t.sound.State().State != pilotMicOff && !t.unsure() {
				how = "What should AFK do? Say it or type it. Type end to finish."
			}
			if goal, ok = t.line(ctx, last+how, driveGoal, from); !ok || strings.EqualFold(goal, "end") {
				return nil
			}
		}
		t.redraw(func() {
			t.head, t.log, t.said, t.claim, t.held = "AFK works on: "+pilotPlain(goal), nil, "", "", ""
			t.mixed = time.Time{}
		})
		t.stopped.Store(0)
		if lost { // the goal was typed in Pilot's own window
			if err := d.Own(ctx, p.away); err != nil {
				return err
			}
		}
		err := do(ctx, goal)
		lost = errors.Is(err, errPilotLost)
		if ctx.Err() != nil {
			return nil
		}
		t.mu.Lock()
		said := t.said
		t.worked = !lost
		last, t.head = t.claim, "AFK Pilot · waits for you"
		t.mu.Unlock()
		if err != nil {
			last = "Not finished. " + driveWhy(err)
		}
		last, goal = strings.TrimSpace(said+"\n"+last)+"\n\n", ""
	}
}

func (p drivePlan) terms(stops string, sight pilotSight, lock bool, second string) string {
	monitor := "your only monitor"
	if p.monitor != "" {
		monitor = "the monitor " + p.monitor
	}
	text := "Sees: everything on " + monitor + ". It takes a picture before each step.\nPictures go to: " + sight.String() + "\n" + second +
		"\nUses: your mouse and keyboard, in any program it can see.\n" + stops
	if p.away {
		text += "\nThis terminal: outside that desktop, it seems. If it is on it, do not start."
	}
	if !lock {
		text += "\nLock screen: AFK would not notice it and go on, so stop AFK before you lock."
	}
	if p.goal != "" {
		text += "\nGoal: " + pilotPlain(p.goal)
	}
	return text
}

func pilotPlain(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
}

// driveWhy says why a task ended without the model calling it done.
func driveWhy(err error) string {
	switch {
	case errors.Is(err, computer.ErrAway):
		return "The screen is locked, or Windows is asking for an administrator's permission. AFK can't see or answer that."
	case errors.Is(err, computer.ErrLocked):
		return "The screen is locked."
	case errors.Is(err, drive.ErrStopped) && !errors.Is(err, drive.ErrStuck):
		return "You stopped it."
	case errors.Is(err, drive.ErrTurns):
		return "It used all the steps a task may take."
	case errors.Is(err, drive.ErrTime):
		return "It used all the time a task may take."
	}
	if errors.Is(err, drive.ErrStuck) {
		return "AFK could not get any further: " + pilotPlain(err.Error())
	}
	return "It ended because of this: " + pilotPlain(err.Error())
}

// Close lets go of everything. It does not wait long for what hangs.
func (d *pilotDrive) Close() {
	d.Stop()
	var both sync.WaitGroup
	both.Go(d.link.Close)
	both.Go(d.look.Close)
	both.Go(func() { _ = d.hands.Close() })
	closed := make(chan struct{})
	go func() { both.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(pilotCloseWait):
	}
}
