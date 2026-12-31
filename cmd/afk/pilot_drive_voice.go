package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// voiceGap is how long AFK must have been silent before a yes began. The
// microphone tells of a sound up to 200 ms after it started, or 250 with cancelling.
const voiceGap = 300 * time.Millisecond

// voiceOpen is how much sound the microphone must have delivered before a sound is
// noticed, in tenths of a second. That is voiceGap and the time to notice it. Whatever
// begins sooner can be the end of a sentence: "I never said yes".
const voiceOpen = 6

// voiceLost is when words that did not come are taken for lost. A sound has at most
// voice.MaxDuration.
const voiceLost = voice.MaxDuration + 15*time.Second

// voiceEcho is how soon after AFK begins to talk, or goes on, a sound is most
// likely its echo from loudspeakers.
const voiceEcho = 600 * time.Millisecond

// voiceTurn is how long AFK stays quiet for a person who talked over its echo. What
// they said is lost in that, but now they can say it again. The words can also be
// its own, misheard, so it does that only voiceTurns times in a reading.
const (
	voiceTurn  = 2 * time.Second
	voiceTurns = 2
)

// voiceBreath is how long AFK talks on loudspeakers without a pause. The words of a
// sound over voice.MaxDuration are lost.
const voiceBreath = 15 * time.Second

// voiceOffer is how long AFK waits for a yes to a spoken goal, once that was read.
const voiceOffer = 20 * time.Second

// voiceLapsed is how long after that a typed yes or no may still be for that goal.
const voiceLapsed = 10 * time.Second

// voiceDrive is the part of pilotDrive that a driveVoice uses.
type voiceDrive interface {
	Do(ctx context.Context, goal string) error
	Stop() bool
	Say(text string) bool
	Answer(id int, text string) bool
	Approve(id int, yes bool) bool
	Sound() (over func()) // the person has the floor until then
	Spoken()              // and a moment longer, as the words were used
}

var (
	_ voiceDrive  = (*pilotDrive)(nil)
	_ nativeTurns = (*driveVoice)(nil)
)

// voiceState is what a front end can show. While Still is set, a picture is taken
// or a yes is checked with one. Then it shows what it did at the turn's first
// drive.Looking, and nothing about a question.
type voiceState struct {
	Hearing, Speaking, Still bool
	Words                    string // of the sound being heard, so far
	Notice                   string // the last thing AFK said for itself
	Offer                    string // a goal that was heard and waits for a yes
	Typed                    bool   // and that has to be typed
	Mic                      string // why it no longer listens
}

// driveVoice lets a person talk with a drive session. It is a front end next to
// the terminal: a nativeListener tells it what is heard, the session's events go
// to Event, and every goal, typed or from Goals, goes through Do.
//
// Each sound pauses AFK's voice and hands, until Final says what it was. That is
// decided under mu. What may block happens outside, in talk and in jobs.
type driveVoice struct {
	d       voiceDrive
	speak   func(context.Context, string) error // like nativeSpeech.speak, nil if there is none
	goals   chan string
	changed chan struct{} // the state may have
	wake    chan struct{} // there may be something to read aloud
	jobs    chan func()

	mu    sync.Mutex
	state voiceState
	echo  live.Echo

	runs, task int                // tasks so far, and the current one or zero
	starting   bool               // its goal is given, but Do has not been called
	goal       string             // that one
	typed      bool               // the next goal has to be, see errPilotLost
	dropped    bool               // and it was stopped then
	stopped    bool               // the task was, but Do has not returned
	ended      time.Time          // when the last one was over
	halted     bool               // and unlock has to tell the session
	cancel     context.CancelFunc // ends Do

	warn      string         // a warning, which nothing drops
	own, news string         // to be read aloud, in this order and before the question
	ask       *voiceQuestion // open and not answered
	lapsed    time.Time      // when the last one had no answer in time
	reading   *voiceReading
	silent    time.Time // when the last reading ended

	sound  voiceSound     // the one being heard, or the last
	over   func()         // gives the floor back, nil if that was done
	lost   *time.Timer    // ends that also if the words never come, or the session hangs
	echoes int            // sounds that began so far while AFK spoke on loudspeakers
	spent  bool           // it had its Stop, so the rest of it means nothing
	told   map[string]int // how often AFK said that for itself since it last understood words
	loud   bool           // on loudspeakers the hands wait until there is nothing more to read
	far    bool           // it is on loudspeakers, maybe late ones, so any sound while it reads may be an echo
	said   *voiceReading  // the one going on, or the last
	unsure bool           // AFK asks whether that was a Stop, and they wait for the answer
	since  time.Time      // it wants to ask that
	asked  time.Time      // it began to, or zero
	waits  int            // for the answer so far
	early  bool           // the sound that begins now may have begun before the microphone was open
}

// AFK waits for the answer until it was quiet for voiceWait, and for voiceLimit at
// most. It asks voiceAsks times in a row at most, or a television could make it do
// that all day. A yes or no that began less than voiceSoon after AFK began to ask is
// for something else. That is a second and the time to notice a sound. The echo of
// loudspeakers that play late, as wireless ones do, begins within that as well.
const (
	voiceWait  = 5 * time.Second
	voiceLimit = 20 * time.Second
	voiceAsks  = 3
	voiceSoon  = 1250 * time.Millisecond
)

type voiceQuestion struct {
	id     int
	goal   string    // it is about starting that, and no task is running
	since  time.Time // and it came then
	text   string
	full   string // text, before that became sayOnceMore
	permit bool   // only a yes will do
	unfit  bool   // text is not the question, because that can't be read aloud
	heard  bool   // all of it was read aloud
	silent bool   // that failed, so nobody can answer it aloud
	due    bool   // to be read
	again  bool   // one unclear yes was heard already
	others bool   // other words came since the goal was read, so a yes may be to those
	over   bool   // and all of those began while AFK read, so they may be its echo
	echoes int    // of the driveVoice when the question came, more since then mean loudspeakers
	anew   int    // times that a yes had to be asked for again because of them
	typed  bool   // that didn't help, so only a typed yes will do
}

// yesOrNo reports whether the question ends like that and has no other "yes" in it.
// Then "yes" alone is no echo of it.
func (q *voiceQuestion) yesOrNo() bool {
	before, ok := strings.CutSuffix(live.Words(q.text), " yes or no")
	return ok && !strings.Contains(" "+before+" ", " yes ")
}

// yesSoFar reports whether interim words may become a plain yes.
func yesSoFar(words string) bool {
	for yes := range plainYes {
		if words == "" || strings.HasPrefix(yes+" ", words+" ") {
			return true
		}
	}
	return false
}

type voiceReading struct {
	question *voiceQuestion
	hold     *turn.Hold
	cancel   context.CancelFunc
	since    time.Time // it began or went on
	loud     bool      // the microphone hears it
	heard    bool      // a sound began during it
	held     bool
	talked   bool   // somebody does too
	turns    int    // times that it was quiet for them
	text     string // that is read, in words
	words    string // of this text and the one before it
}

func (r *voiceReading) pause(on bool) { r.held = on; r.hold.Set(on) }

// misheard counts the words that are in neither the text nor the one before it.
func (r *voiceReading) misheard(heard []string) int {
	return len(slices.DeleteFunc(slices.Clone(heard), func(w string) bool { return strings.Contains(r.words, " "+w+" ") }))
}

// has reports whether the words were cut out of these, even inside of a word.
func (r *voiceReading) has(words string) bool {
	return strings.Contains(strings.ReplaceAll(r.words, " ", ""), strings.ReplaceAll(words, " ", ""))
}

// silence is for a reading of which nothing was heard for so long that it has no echo.
// Somebody may have put on a headset, or only repeated what AFK said.
func (v *driveVoice) silence(r *voiceReading) {
	if !r.heard && time.Since(r.since) > voiceSoon {
		v.far = false
	}
}

// echoed reports whether these words of a sound may be an echo, however badly it was
// understood. A piece of a word can look like anything.
func (s *voiceSound) echoed(words string) bool {
	heard := strings.Fields(words)
	return s.loud != nil && (len(heard) < 3 || s.loud.misheard(heard)*3 <= len(heard)*2)
}

// piece reports whether the words were cut out of AFK's own.
func (s *voiceSound) piece(words string) bool {
	return s.loud != nil && len(strings.ReplaceAll(words, " ", "")) > 3 && s.loud.has(words)
}

// own reports whether words that began while AFK read a goal back are its echo. Any others
// may correct that. But of a whole reading, up to its "yes or no", a few words are nearly
// always misheard.
func (s *voiceSound) own(words string) bool {
	if s.loud == nil {
		return false
	}
	heard := strings.Fields(words)
	return s.loud.has(words) || s.loud.misheard(heard)*5 <= len(heard)*2 && strings.HasSuffix(words, " yes or no")
}

// refuses reports whether words begin as a no and are no piece of AFK's own. The last of
// those can be cut off.
func (v *driveVoice) refuses(words string) bool {
	return !plainNo[words] && saysNo().MatchString(words) &&
		(v.said == nil || !strings.Contains(v.said.words, " "+words))
}

// voiceSound is what was going on when a sound began.
type voiceSound struct {
	began  time.Time // also of the one that it goes on with
	task   int
	ask    *voiceQuestion
	clear  bool          // that question had been read aloud, and AFK was silent
	busy   bool          // a task was running, or a moment ago
	joined bool          // to an earlier sound
	other  bool          // interim words were no beginning of a yes
	loud   *voiceReading // on loudspeakers when it began
	soon   *voiceReading // had begun less than voiceSoon before, or gone on
	rest   bool          // it replaced one that had no Final, so it may be the rest of that
	early  bool          // the microphone had only just been opened
	marks  bool          // its words set others of the question, so they are no yes to that
}

func newDriveVoice(d voiceDrive, speak func(context.Context, string) error) *driveVoice {
	go live.Warm() // or the first Stop would wait for it
	return &driveVoice{d: d, speak: speak, goals: make(chan string, 1), changed: make(chan struct{}, 1),
		wake: make(chan struct{}, 1), jobs: make(chan func(), 16), told: map[string]int{}}
}

// Goals delivers what was said while no task was running. Pass it to Do.
func (v *driveVoice) Goals() <-chan string { return v.goals }

// Changed says that State may be another. It doesn't count the changes.
func (v *driveVoice) Changed() <-chan struct{} { return v.changed }

func (v *driveVoice) State() voiceState {
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.state
	if v.ask != nil {
		s.Offer, s.Typed = v.ask.goal, v.ask.typed
	}
	return s
}

// unlock first ends the session's task if halt decided so. Then it lets everyone
// look at what has changed.
func (v *driveVoice) unlock() {
	halted, cancel := v.halted, v.cancel
	v.halted = false
	v.mu.Unlock()
	if halted {
		v.d.Stop()
		if cancel != nil {
			cancel() // in case the session has not begun yet
		}
		v.mu.Lock() // only now the hands may go on
		if !v.state.Hearing {
			v.giveBack()
		}
		v.mu.Unlock()
	}
	for _, c := range []chan struct{}{v.changed, v.wake} {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Run speaks and acts on what is heard until ctx ends.
func (v *driveVoice) Run(ctx context.Context) {
	var both sync.WaitGroup
	both.Go(func() { v.talk(ctx) })
	both.Go(func() {
		for {
			select {
			case job := <-v.jobs:
				job()
			case <-ctx.Done():
				return
			}
		}
	})
	both.Wait()
}

// Listen runs a nativeListener. If that fails, the person is told and the session
// goes on without it. It is never started again here.
func (v *driveVoice) Listen(ctx context.Context, run func(context.Context) error) {
	v.mu.Lock()
	v.state.Mic = ""
	v.unlock()
	err := run(ctx)
	if err == nil || ctx.Err() != nil {
		return
	}
	v.mu.Lock()
	defer v.unlock()
	v.state.Mic = live.Plain(err.Error())
	v.say(strings.TrimSpace(v.own + " " + sayDeaf + sentence(aloud(err.Error())))) // own may say what was missed
}

// Do carries out one goal and says how that ended.
func (v *driveVoice) Do(ctx context.Context, goal string) error {
	v.mu.Lock()
	if v.dropped {
		v.starting, v.dropped, v.stopped, v.task = false, false, false, 0
		v.unlock()
		return drive.ErrStopped
	}
	v.state.Notice = ""
	v.closeQuestion()
	late := v.starting && goal != v.goal // for what was said
	if !v.starting || late {
		v.runs++
		v.task, v.typed = v.runs, false
	}
	if v.takeBack(); late {
		v.hush()
		v.say(sayLate)
	}
	task := v.task
	v.starting, v.stopped = false, false
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v.cancel = cancel
	v.unlock()
	err := v.d.Do(ctx, goal)
	v.mu.Lock()
	defer v.unlock()
	v.typed = errors.Is(err, errPilotLost)
	if v.task != task { // it was stopped, and the next goal is here already
		return err
	}
	if v.ask != nil && v.ask.goal == "" { // else it is about the next task
		v.closeQuestion()
	}
	v.state.Still = false
	if v.unsure {
		v.sure()
		v.release()
	}
	switch {
	case err == nil || v.stopped: // that was told
	case errors.Is(err, drive.ErrStopped) && !errors.Is(err, drive.ErrStuck):
		v.hush()
		v.say(sayStopped)
	default:
		v.news = endWords(err)
	}
	v.task, v.stopped, v.ended = 0, false, time.Now()
	return err
}

// takeBack reports whether a goal was still waiting to be taken.
func (v *driveVoice) takeBack() bool {
	select {
	case <-v.goals:
		return true
	default:
		return false
	}
}

// StopTask is for a Stop that was not spoken. It reports whether a task was running,
// or about to.
func (v *driveVoice) StopTask() bool {
	v.mu.Lock()
	defer v.unlock()
	running := v.running() != 0 || v.ask != nil
	if running {
		v.halt(sayStopped)
	}
	return running
}

func (v *driveVoice) running() int {
	if v.stopped {
		return 0
	}
	return v.task
}

// busy also counts the time in which a person may say Stop once more. In other words,
// that would be a goal.
func (v *driveVoice) busy() bool {
	return v.running() != 0 || time.Since(v.ended) < 10*time.Second
}

// halt ends all work.
func (v *driveVoice) halt(reply string) {
	v.hush()
	v.unsure = false
	if v.running() == 0 {
		if v.ask != nil {
			v.ask, v.halted = nil, true // the session hears of this Stop as well
			v.say(sayDropped)
		} else {
			v.once(sayNothing)
		}
		return
	}
	v.ask, v.state.Still = nil, false
	clear(v.told)
	v.stopped, v.ended = true, time.Now()
	v.say(reply)
	if v.starting && v.takeBack() {
		v.task, v.starting, v.stopped = 0, false, false
		return
	}
	v.dropped, v.halted = v.starting, true
}

// Event gets the events of the session.
func (v *driveVoice) Event(e drive.Event) {
	v.mu.Lock()
	defer v.unlock()
	if v.stopped || v.starting { // it is from a stopped task
		return
	}
	switch e.Kind {
	case drive.Waiting: // also while a question is open
		v.state.Still = false
		return
	case drive.Looking:
		v.state.Still = true
	case drive.Acting: // the step comes right after the look
	case drive.Say, drive.Ask, drive.Confirm, pilotAllow, drive.Done, drive.Action, drive.Held, drive.Thinking, drive.Stopped:
		v.state.Still = false
	default: // it may come while a question is open
		return
	}
	v.closeQuestion()
	switch e.Kind {
	case drive.Ask, drive.Confirm, pilotAllow:
		text, fit := questionWords(e)
		v.state.Notice = ""
		v.ask = &voiceQuestion{id: e.ID, text: text, full: text, permit: e.Kind != drive.Ask, unfit: !fit, due: true}
	case drive.Say, drive.Done:
		v.news = newsWords(e)
	case drive.Held:
		v.say(heldWords(e))
	}
}

// closeQuestion is for a session that went on, with an answer or without.
func (v *driveVoice) closeQuestion() {
	if v.reading != nil && v.reading.question != nil {
		v.reading.cancel()
	}
	v.ask = nil
}

// say has AFK say something for itself. Without a voice it can still be shown.
func (v *driveVoice) say(text string) { v.own, v.state.Notice = text, text }

// once says text aloud only if it didn't do so since words were last understood. A
// television could make it do that all day.
func (v *driveVoice) once(text string) {
	if v.state.Notice = text; v.told[text] == 0 {
		v.own = text
	}
}

// hush drops all that AFK was saying or about to say. An open question stays.
func (v *driveVoice) hush() {
	if v.reading != nil {
		v.reading.cancel()
	}
	v.own, v.news = "", ""
}

// talk reads aloud what there is, one text after the other, while nobody talks.
func (v *driveVoice) talk(ctx context.Context) {
	before := ""
	for ctx.Err() == nil {
		v.mu.Lock()
		text, q := v.next()
		if text == "" {
			if v.loud && !v.state.Hearing {
				v.loud = false
				v.release()
			}
			v.mu.Unlock()
			select {
			case <-v.wake:
			case <-ctx.Done():
			}
			continue
		}
		reading, cancel := context.WithCancel(ctx)
		reading, hold := turn.New(reading)
		v.reading, v.state.Speaking = &voiceReading{question: q, hold: hold, cancel: cancel, since: time.Now(), text: live.Words(text), words: before + " " + live.Words(text) + " "}, true
		v.said, before = v.reading, " "+live.Words(text)
		v.echo.Begin(text)
		v.unlock()
		err := errors.New("no voice")
		if v.speak != nil {
			err = v.speak(reading, text)
		}
		v.mu.Lock()
		v.echo.End()
		if err == nil && reading.Err() == nil {
			v.silence(v.reading)
		}
		v.reading, v.state.Speaking, v.silent = nil, false, time.Now()
		if v.unsure && !v.state.Hearing {
			v.release()
		}
		if err == nil && reading.Err() == nil && q != nil {
			q.heard, q.silent = !q.unfit, false
		} else if v.speak == nil && q == nil { // the notice stays
		} else if err != nil && reading.Err() == nil {
			v.state.Notice = sayMute
			if q != nil {
				q.silent = true
				v.state.Notice += showType
			}
		}
		cancel()
		v.unlock()
	}
}

func (v *driveVoice) next() (text string, q *voiceQuestion) {
	switch {
	case v.state.Hearing:
	case v.warn != "":
		text, v.warn = v.warn, ""
	case v.own != "":
		text, v.own = v.own, ""
		v.told[text]++
	case v.unsure && v.asked.IsZero():
		text, v.asked = sayUnsure, time.Now()
		v.told[text]++
	case v.unsure:
	case v.news != "":
		text, v.news = v.news, ""
	case v.ask != nil && v.ask.due:
		q = v.ask
		text, q.due, q.heard = q.text, false, false
	}
	return text, q
}

// Onset starts a sound. If the one before it has no Final, its words are lost.
func (v *driveVoice) Onset() { v.onset(false) }

// JoinedOnset goes on with the sound before it, whose words will come again.
func (v *driveVoice) JoinedOnset() { v.onset(true) }

func (v *driveVoice) onset(joined bool) {
	v.mu.Lock()
	defer v.unlock()
	v.awaits()
	if v.state.Hearing && joined {
		v.sound.joined = true
		return
	}
	rest := v.state.Hearing
	if rest && v.spent {
		v.say(strings.TrimSpace(v.own + " " + sayMissedOne))
	}
	v.lose()
	v.state.Hearing, v.spent = true, false
	v.echo.Onset()
	began := time.Now()
	if joined {
		began = v.sound.began
	}
	v.sound = voiceSound{began: began, task: v.running(), ask: v.ask, joined: joined, rest: rest, busy: v.busy(),
		clear: v.ask != nil && v.ask.heard && !v.echo.During() && time.Since(v.silent) >= voiceGap && !v.early, early: v.early}
	// If AFK went quiet for its own echo, it would hear itself in pieces of a word,
	// and nobody could tell what those are. So it goes on until it hears other words.
	if r := v.reading; r != nil {
		v.silence(r)
		r.heard = true
		if time.Since(r.since) < voiceSoon {
			v.sound.soon = r
		}
		r.loud = r.loud || v.far || time.Since(r.since) < voiceEcho
		v.loud = v.loud || r.loud
		if r.loud && !r.held {
			v.sound.loud = r
			if !strings.HasSuffix(v.state.Notice, showLoud) {
				v.state.Notice += showLoud
			}
			v.breathe(r)
		} else {
			r.pause(true)
		}
	}
	before := v.over
	if v.over = v.d.Sound(); before != nil {
		before()
	}
}

// awaits gives the words of a sound their time, from its last sign of life.
func (v *driveVoice) awaits() {
	if v.lost != nil {
		v.lost.Stop()
	}
	v.lost = time.AfterFunc(voiceLost, v.Stop)
}

func (v *driveVoice) giveBack() {
	if v.over != nil {
		v.lost.Stop()
		v.over()
		v.over = nil
	}
}

// breathe ends a long echo with a pause.
func (v *driveVoice) breathe(r *voiceReading) {
	v.echoes++
	this := v.echoes
	time.AfterFunc(voiceBreath, func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.reading == r && v.state.Hearing && v.echoes == this {
			r.pause(true)
		}
	})
}

// lose is for a sound whose words will never come. They may have been a Stop.
func (v *driveVoice) lose() {
	lost := v.state.Hearing && !v.spent
	v.state.Hearing, v.state.Words = false, ""
	switch {
	case lost && v.running() != 0:
		v.halt(sayMissed)
	case lost:
		if v.ask != nil {
			v.ask.others, v.ask.over = true, false
		}
		v.hush()
		v.once(sayMissedOne)
	}
}

// Stop is what a nativeListener calls when the words of a sound are lost, and also
// whenever it ends. With no sound, nothing was missed, and the task goes on.
func (v *driveVoice) Stop() {
	v.mu.Lock()
	defer v.unlock()
	v.lose()
	v.release()
}

// Partial gets the words so far. They can only stop a task.
func (v *driveVoice) Partial(text string) {
	v.mu.Lock()
	defer v.unlock()
	if v.state.Hearing {
		v.awaits()
	}
	if v.state.Hearing && !v.spent {
		v.state.Words = live.Plain(text)
		v.sound.other = v.sound.other || !yesSoFar(live.Words(text))
		if v.running() != 0 && v.echo.Stops(text, false, true) {
			v.spent = true
			v.halt(sayStopped)
		}
		if r := v.reading; r != nil && !r.held && r.turns < voiceTurns {
			// The last word may not be over.
			if heard := strings.Fields(live.Words(text)); len(heard) == 0 || r.misheard(heard[:len(heard)-1]) == 0 {
				return
			}
			r.talked = true
			r.turns++
			r.pause(true)
		}
	}
}

// Final gets all words of a sound, or none if it was no speech.
func (v *driveVoice) Final(text string) {
	v.mu.Lock()
	defer v.unlock()
	if v.state.Hearing {
		v.state.Hearing, v.state.Words = false, ""
		v.decide(text)
	}
}

// decide does what the words of a sound ask for. What they mean depends on what
// was going on when it began, not only on what is now.
func (v *driveVoice) decide(text string) {
	words, q, now := live.Words(text), v.ask, v.running()
	// A late echo is the beginning of the text. A person repeats the goal in it, or answers the
	// one before. If the first echo comes after voiceEcho, AFK still goes quiet for that.
	if r := v.sound.soon; r != nil && strings.Count(words, " ") > 1 {
		at := strings.Index(strings.ReplaceAll(r.text, " ", ""), strings.ReplaceAll(words, " ", "")) // a short word may be missing
		v.far = v.far || at >= 0 && at < 5
	}
	// What is left of a "stop" over AFK's voice is often "up", "so", "uh" or "oh". If
	// the microphone was opened in the middle of it, it is "top", "up" or nothing.
	short := now != 0 && v.sound.task == now && strings.Count(words, " ") < 2 && !plainYes[words] && !plainNo[words] && (v.sound.early || v.echo.During() && words != "") ||
		v.sound.early && now != 0 && strings.HasPrefix(words, "top ")
	refused := q != nil && q.permit && v.refuses(words)
	soon := v.asked.IsZero() || v.sound.began.Sub(v.asked) < voiceSoon
	switch {
	case v.spent, (words == "" || live.Filler(text)) && !short:
		// A word over AFK's voice is often not understood, but the next one in silence.
		if r := v.reading; r != nil && r.held && !r.talked && words == "" && r.turns < voiceTurns {
			r.talked = true
			r.turns++
		}
		v.resume()
		return
	case (now != 0 || !v.sound.rest) && v.echo.Stops(text, true, v.sound.busy || v.busy()):
		v.halt(sayStopped)
		v.release()
		return
	case v.sound.rest: // AFK is about to say that it missed something
		v.resume()
		return
	case v.unsure && soon && (plainYes[words] || plainNo[words] || maybeYes(words)):
		v.resume()
		return
	case v.unsure && (plainYes[words] || v.sound.loud == nil && maybeYes(words)):
		v.halt(sayStopped)
		v.release()
		return
	case v.unsure && !refused && (short || chatter[words] || v.echo.Whose(text) != live.Person || v.sound.echoed(words)): // it still asks
		v.resume()
		return
	case v.unsure && plainNo[words]: // to that, not to a question before it
		v.unsure = false
		clear(v.told)
		v.hush()
		v.release()
		return
	}
	v.unsure = false
	whose := v.echo.Whose(text)
	permit, answers := q != nil && q.permit, q != nil && v.sound.ask == q
	if answers && v.sound.clear && !v.sound.joined && (!permit && len(strings.Fields(words)) <= 3 || now == 0 && v.sound.began.Sub(v.silent) >= voiceEcho) {
		whose = live.Person // "Blue" is an answer to "the red one or the blue one?", and a misheard goal is said again
	}
	if q != nil && (now == 0 || maybeYes(words)) && corrects(words) && !v.sound.own(words) {
		v.sound.marks, q.over = true, v.echo.During() && (q.over || !q.others)
		q.others = true // unless they are the new goal
	}
	switch {
	case permit && plainNo[words]: // whoever said it, no is the safe answer
		v.approve(q, false)
	case refused && (short || whose != live.Person || v.sound.echoed(words) || now == 0 && v.echo.During() || v.sound.task != now):
		if v.approve(q, false); q.goal == "" { // others go on as a correction, which refuses too
			v.say(sayRefused)
		}
	case q != nil && q.typed && v.echo.During(): // the screen goes on saying what to do
		v.resume()
	case short && !(permit && maybeYes(words)) && (v.sound.loud == nil || whose != live.Readback) && !v.sound.piece(words):
		v.wasThatStop()
	case !answers && praise().MatchString(words):
		v.resume()
	case whose == live.Readback, v.sound.echoed(words):
		if whose == live.Person && len(strings.Fields(words)) > 2 && (q == nil || q.goal == "") {
			v.once(sayAgain) // more likely a sentence than a piece of an echo, but a yes to a goal could fall into this
		} else if answers || whose != live.Readback || now == 0 { // it may still have been an answer, or a goal
			v.again()
		}
		v.resume()
	case permit && (plainYes[words] || maybeYes(words) || praise().MatchString(words)):
		if s := v.sound; answers && s.clear && !s.joined && !s.other && plainYes[words] && !cutOff(text) && (whose == live.Person || q.yesOrNo()) {
			if !q.others {
				v.approve(q, true)
				return
			}
			v.askAnew(q)
		} else {
			v.onceMore(q)
		}
	case whose == live.Unsure:
		v.repeat()
	case !answers && v.sound.ask != nil && (plainYes[words] || plainNo[words]):
		v.reply(sayLate) // for a question that is gone
	case (!answers || now == 0) && (plainYes[words] || chatter[words] || now == 0 && plainNo[words]):
		v.resume()
	case v.sound.task != now && v.sound.task == 0:
		v.reply(sayLate) // another goal came first
	case v.sound.task != now:
		v.reply(sayOver)
	case len(text) > maxHeard: // only without a task. With one it counts as a Stop
		v.reply(sayLong)
	case now == 0 && (words == "end" || words == "and"): // which are often taken for each other
		v.reply(sayTypeEnd)
	case now == 0 && q != nil && v.echo.During(): // or AFK could read back its own echo, over and over
		v.again()
		v.resume()
	case now == 0 && v.typed:
		v.reply(sayTypeGoal)
	case now == 0:
		v.offer(live.Plain(text))
	case answers && !permit:
		v.tell(func() bool { return v.d.Answer(q.id, live.Plain(text)) })
	default: // this also refuses a step that waits for a yes
		v.tell(func() bool { return v.d.Say(live.Plain(text)) })
	}
}

// offer asks whether to start a goal that was heard. It may be misheard, or was not
// meant for AFK at all.
func (v *driveVoice) offer(goal string) {
	text, fit := offerWords(goal)
	v.d.Spoken()
	v.hush()
	v.state.Notice = ""
	v.ask = &voiceQuestion{goal: goal, since: time.Now(), text: text, full: text, permit: true, unfit: !fit, due: true, echoes: v.echoes}
	v.lapse(v.ask, voiceOffer)
	v.release()
}

// lapse drops that goal if there is no answer. A sound that began in time may be one.
func (v *driveVoice) lapse(q *voiceQuestion, after time.Duration) {
	time.AfterFunc(after, func() {
		v.mu.Lock()
		defer v.unlock()
		end := q.since.Add(voiceOffer)
		if v.silent.After(q.since) {
			end = v.silent.Add(voiceOffer)
		}
		switch left := time.Until(end); {
		case v.ask != q:
		case q.due || v.reading != nil || v.state.Hearing && v.sound.began.Before(end):
			v.lapse(q, time.Second)
		case left > 0:
			v.lapse(q, left)
		default:
			v.ask, v.state.Notice, v.lapsed = nil, showLapsed, time.Now()
		}
	})
}

// Typed is a yes or no in a line that was begun then, while no task was running. Only
// who could read the goal can have meant it.
func (v *driveVoice) Typed(yes bool, begun time.Time) {
	v.mu.Lock()
	defer v.unlock()
	if q := v.ask; q == nil || q.goal == "" || begun.Sub(q.since) < driveRead {
		v.state.Notice = sayLate
	} else {
		v.approve(q, yes)
	}
}

// Unclear is for a typed line that is nearly a yes or no. A goal goes on waiting. It
// reports false if there is none and was none a moment ago.
func (v *driveVoice) Unclear() bool {
	v.mu.Lock()
	defer v.unlock()
	if v.ask != nil {
		v.state.Notice = showYesNo
	} else if time.Since(v.lapsed) < voiceLapsed {
		v.state.Notice = sayLate
	} else {
		return false
	}
	return true
}

const maxHeard = 1024 // bytes, as the stop words of a longer text are not read

// release lets the hands go on, or leaves that to unlock, which first has to stop
// the session.
//
// On loudspeakers a "stop" can be lost while AFK reads, so they wait for the end of
// that.
func (v *driveVoice) release() {
	if v.unsure && time.Since(v.since) >= voiceLimit {
		v.sure()
	}
	if v.unsure {
		v.waits++
		this := v.waits
		time.AfterFunc(voiceWait, func() {
			v.mu.Lock()
			defer v.unlock()
			if v.unsure && v.waits == this && !v.state.Hearing && v.reading == nil {
				v.sure()
				v.release()
			}
		})
		return
	}
	if !v.halted && !v.loud {
		v.giveBack()
	}
}

// wasThatStop is for a word or two over AFK's voice that are nothing clear. Those are
// never a goal, a correction or an answer.
func (v *driveVoice) wasThatStop() {
	if v.told[sayUnsure] >= voiceAsks {
		v.state.Notice = showUnsure
		v.resume()
		return
	}
	v.hush()
	this := time.Now()
	v.state.Notice, v.unsure, v.since, v.asked = showUnsure, true, this, time.Time{}
	if q := v.ask; q != nil { // once more after this, and all of it, as a late yes may mean this
		q.text, q.due, q.heard = q.full, true, false
	}
	time.AfterFunc(voiceLimit, func() {
		v.mu.Lock()
		defer v.unlock()
		if v.unsure && v.since == this && !v.state.Hearing { // or that sound may be the answer
			v.release()
		}
	})
}

// sure no longer waits for the answer. News that came meanwhile stays.
func (v *driveVoice) sure() {
	if v.unsure = false; v.state.Notice == showUnsure {
		v.state.Notice = ""
	}
	if v.reading != nil {
		v.reading.cancel()
	}
}

// resume goes on as before a sound that asked for nothing.
func (v *driveVoice) resume() {
	if r := v.reading; r != nil && r.talked { // the hands wait as well
		r.talked = false
		this := r.turns
		time.AfterFunc(voiceTurn, func() {
			v.mu.Lock()
			defer v.unlock()
			if !v.state.Hearing && r.turns == this {
				v.resume()
			}
		})
		return
	} else if r != nil {
		r.pause(false)
		r.since = time.Now()
	}
	v.release()
}

// reply says why the words were not used. An open question comes after that.
func (v *driveVoice) reply(why string) {
	v.hush()
	v.say(why)
	v.release()
}

// repeat is for words that may be AFK's own voice. It is asked for once, or the
// echo of that could go on forever. A question that is being read goes on.
func (v *driveVoice) repeat() {
	if v.reading == nil || v.reading.question == nil {
		v.hush()
	}
	v.again()
	v.resume()
}

// again asks for the words once more. A sound that began while AFK spoke is most
// often its echo, and then nobody waits for that. So it is only shown.
func (v *driveVoice) again() {
	switch v.state.Notice = sayAgain; {
	case v.sound.loud != nil:
		v.state.Notice += showLoud
	case !v.echo.During():
		v.once(sayAgain)
	}
}

// onceMore is for a yes that doesn't count. The second one refuses the step.
func (v *driveVoice) onceMore(q *voiceQuestion) {
	v.hush()
	switch {
	case q.due: // it is about to be read
	case q.silent: // perhaps it can be read by now
		q.due = true
	case q.typed, !v.sound.marks && q.others && q.over && v.echoes > q.echoes:
		v.askAnew(q)
		return
	case q.again:
		if v.approve(q, false); q.goal == "" {
			v.say(sayRefused)
		}
		return
	default:
		q.again, q.due = true, true
		if q.heard && !q.others {
			q.text = sayOnceMore
		}
	}
	v.release()
}

// askAnew is for a yes that may be to other words. On loudspeakers a long goal comes back
// so garbled that AFK's own voice passes for those. So it isn't read there again, and if
// the short question doesn't help either, the yes has to be typed.
func (v *driveVoice) askAnew(q *voiceQuestion) {
	v.hush()
	loud := q.goal != "" && v.echoes > q.echoes
	switch q.anew++; {
	case q.typed:
		v.once(sayTypeIt)
	case loud && q.anew > 1:
		q.typed = true
		v.say(sayTypeIt)
	default:
		if q.text = q.full; loud && q.over {
			q.text = sayStart
		}
		q.others, q.over, q.due, q.heard = false, false, true, false
	}
	v.release()
}

func (v *driveVoice) approve(q *voiceQuestion, yes bool) {
	if q.goal == "" {
		v.tell(func() bool { return v.d.Approve(q.id, yes) })
		return
	}
	v.d.Spoken()
	v.release()
	v.hush()
	clear(v.told)
	if v.ask = nil; !yes {
		v.say(sayDropped)
		return
	}
	v.runs++
	v.task, v.starting, v.stopped = v.runs, true, false
	v.takeBack()
	v.goal = q.goal
	v.goals <- v.goal
	v.say(sayWorkingOn)
}

// tell passes something on to the current task. The hands wait until it knows. A
// sound from now on calls a yes into question.
func (v *driveVoice) tell(pass func() bool) {
	v.d.Spoken()
	v.hush()
	clear(v.told)
	v.ask = nil
	task := v.running()
	job := func() {
		v.mu.Lock()
		same := v.running() == task && !v.starting
		v.mu.Unlock()
		took := same && pass()
		v.mu.Lock()
		defer v.unlock()
		if !took && v.running() == task {
			v.say(sayLate)
		}
		if !v.state.Hearing {
			v.release()
		}
	}
	select {
	case v.jobs <- job:
	default: // the session hangs
		v.say(sayLate)
		v.release()
	}
}
