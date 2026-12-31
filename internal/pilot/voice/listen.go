package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// An Event reports one change while listening. Level events arrive about
// ten times a second with every other field unset.
//
// Every Onset is resolved by exactly one Final, one Dropped or the next
// Onset, unless listening ends first. Onset only means voice-like sound.
// Partial is the first evidence of words. All text is untrusted, and comes
// long after the words if the Transcriber is slow.
//
// An Onset that comes before the last one was resolved either continues that
// sound or replaces it. If it is Joined, what follows can include the words of
// every sound since the last Onset that was not. Otherwise none of their audio
// is used again, and nobody knows what words it held.
type Event struct {
	Level   float64 // 0..1, 60 dB below full scale to full scale. A muted source reads exactly 0
	Onset   bool    // someone may have started talking. Results from before it will not follow
	Joined  bool    // with Onset: the sound before it is transcribed again along with this one
	Partial string  // the words so far, but after a Joined Onset first only the newest. May change or be withdrawn
	Final   string  // the whole utterance, after a pause or at EOF
	Dropped bool    // the sound behind the last Onset is over without a Final. It held no words, unless TooLong
	// TooLong comes with Dropped: the sound, not just the quiet after it, ran
	// past MaxDuration, so nobody knows what words it held. The rest of it is
	// ignored, up to a pause.
	TooLong bool
}

const (
	frameTime = 20 * time.Millisecond

	preRoll      = 600 * time.Millisecond // kept from before an onset, for quiet first sounds
	settlePause  = 120 * time.Millisecond // start the likely final transcription
	endPause     = 700 * time.Millisecond // the utterance is over
	partialEvery = 500 * time.Millisecond
	levelEvery   = 100 * time.Millisecond
	// Speech this soon after a pause continues a transcript still on its
	// way. Later speech replaces it.
	joinPause = 2 * time.Second

	// A live source delivers samples all the time, even in silence.
	firstLimit = 5 * time.Second // until the first of them
	stallLimit = 2 * time.Second // and from then on
	// Less sleep than this hides no more than a gap within stallLimit can.
	sleepLimit = time.Second
	// Samples can fall this far behind the clock, whether late or lost. It
	// leaves room for one gap within stallLimit, blocks of samples, and a sound
	// card that is slightly slow.
	behindLimit = 3 * time.Second
)

var (
	errSlept   = errors.New("the computer was asleep. Start again")
	errBehind  = errors.New("sound from the microphone was lost or came too late. Start again")
	errStalled = errors.New("the microphone stopped delivering audio. Check that it is still connected")
	errNoFirst = errors.New("the microphone delivered no audio. Check that it is connected and not in use exclusively")

	errNoTranscriber = errors.New("no local transcriber")
)

// ListenPCM finds and transcribes the utterances in recorded 16 kHz mono
// signed 16-bit little-endian samples from r. It opens no device.
//
// It is for recorded input only. Input is paced to real time, so a file
// behaves like live speech, but one late delivery delays everything after it.
// Pauses are counted in samples and a stalled r has no time limit: words from
// before a stall can still become a Final after it, alone or with new ones. A
// caller whose r can stall must notice that and make r fail.
//
// It returns nil at EOF after resolving the last utterance, so r must report
// input that was cut short with another error. Any other error from r,
// io.ErrUnexpectedEOF included, is returned as it is and leaves that utterance
// unresolved. So does an error from t for a whole utterance, which ends
// listening too. Once ctx ends, its error is returned whatever else happened.
//
// emit is called from this goroutine only, never concurrently, and never
// after ListenPCM returns or ctx is seen to end. It must return quickly: no
// text is reported while samples wait. Every transcription has ended when
// ListenPCM returns, but unless r itself ended or failed, it can still be read
// for a moment, and a blocked Read cannot be interrupted. So close r, after
// cancelling if that is how listening ends, and do not use it again.
//
// A Whisper passed directly gets helpers started ahead of time. Wrapped in
// another Transcriber it runs as usual.
func ListenPCM(ctx context.Context, r io.Reader, t Transcriber, emit func(Event)) error {
	return listen(ctx, &pacer{r: r}, t, emit)
}

// pacer hands out one frame per frame time.
type pacer struct {
	r    io.Reader
	next time.Time
}

func (p *pacer) Read(b []byte) (int, error) {
	n, err := readFrame(p.r, b)
	now := time.Now()
	if p.next.Before(now) {
		p.next = now
	}
	time.Sleep(p.next.Sub(now))
	p.next = p.next.Add(time.Duration(n) * time.Second / bytesPerSec)
	return n, err
}

// readFrame fills b unless r ends or fails first. io.ReadFull would drop an
// error that comes with the last bytes, and report a short end of input like
// a reader's own io.ErrUnexpectedEOF. Here only io.EOF means the end.
func readFrame(r io.Reader, b []byte) (n int, err error) {
	for n < len(b) && err == nil {
		var more int
		more, err = r.Read(b[n:])
		n += more
	}
	if n == len(b) && err == io.EOF {
		err = nil // the next Read reports it again
	}
	return n, err
}

type warmer interface {
	warm() (Transcriber, func())
}

func listen(ctx context.Context, r io.Reader, t Transcriber, emit func(Event)) error {
	return run(ctx, r, t, emit, nil)
}

// listenLive is ListenPCM for a microphone. Samples are used as soon as they
// come, so a late delivery delays nothing after it. A microphone has no end:
// EOF, no samples at first or none for stallLimit are errors, which leave the
// last utterance unresolved. So is it if the computer slept for sleepLimit
// since the start, if nobody can tell, or once samples are more than behindLimit
// behind. No event follows any of these, but one can still be on its way when
// the computer falls asleep.
//
// Time spent in emit counts as delay, and words that arrive meanwhile wait for
// it. Time spent in t does not. A few short gaps can add up to the limit, since
// samples that are lost look the same as ones that are late.
//
// stallLimit covers only the time spent waiting for r. If emit takes so long
// that two seconds of samples wait for it, reading stops until it returns, and
// the part of a gap before that does not count. So a gap longer than stallLimit
// can go unnoticed then. behindLimit still applies, to that gap and all other
// delay together.
//
// If r is an io.Closer, it is closed as soon as listening is over, also when emit
// panics. The transcriber and its helpers can take a while to end after that, and
// no microphone should stay open for them. Close must not wait for either.
func listenLive(ctx context.Context, r io.Reader, t Transcriber, emit func(Event)) error {
	return run(ctx, r, t, emit, suspend.System)
}

// guard notices when words from a microphone can be too old to use. run asks
// it before it uses samples or text, and again before each event, because the
// callback for the one before can have taken long. Recorded input has none.
type guard struct {
	sleep   suspend.Watch
	stalled chan struct{} // closed once a time limit for samples has passed
	stall   error         // what that means
	heard   time.Duration // all samples so far
	began   time.Time     // when the first was recorded, going by whichever were the least late
	err     error         // the first problem. It stays, so nothing follows an event that was held back
}

func (g *guard) check() error {
	if g == nil {
		return nil
	}
	if g.err == nil {
		g.err = g.look()
	}
	return g.err
}

func (g *guard) look() error {
	slept, err := g.sleep.Asleep()
	if err != nil {
		return sleepUnknown(err)
	}
	if slept >= sleepLimit {
		return errSlept
	}
	select {
	case <-g.stalled:
		return g.stall
	default:
	}
	if g.heard > 0 && time.Since(g.began)-g.heard > behindLimit {
		return errBehind
	}
	return nil
}

// frame counts samples that are about to be used.
func (g *guard) frame() {
	g.heard += frameTime
	if began := time.Now().Add(-g.heard); g.began.IsZero() || began.Before(g.began) {
		g.began = began
	}
	g.stall = errStalled
}

func sleepUnknown(err error) error {
	return fmt.Errorf("cannot tell whether the computer was asleep: %w", err)
}

// run listens to a microphone if it gets a clock, and to a recording if not.
func run(ctx context.Context, r io.Reader, t Transcriber, emit func(Event), clock suspend.Clock) (err error) {
	if t == nil {
		return errNoTranscriber
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Ask the caller's context whether it has ended. One derived from a type
	// that the context package does not know can hear of it later.
	caller := ctx
	defer func() {
		// Deferred first to run last: helpers can take a while to exit below,
		// and the caller can end meanwhile.
		if ended := caller.Err(); ended != nil {
			err = ended
		}
	}()
	var g *guard
	if clock != nil {
		sleep, err := suspend.Start(clock)
		if err != nil {
			return sleepUnknown(err)
		}
		g = &guard{sleep: sleep, stalled: make(chan struct{}), stall: errNoFirst}
	}
	ctx, cancel := context.WithCancel(ctx)
	if w, ok := t.(warmer); ok {
		var stop func()
		t, stop = w.warm()
		defer stop()
	}
	l := &listener{ctx: ctx, t: t, results: make(chan result), emit: func(e Event) {
		if g.check() == nil && caller.Err() == nil {
			emit(e)
		}
	}}
	defer func() {
		cancel()
		if c, ok := r.(io.Closer); ok && g != nil {
			c.Close()
		}
		if l.last != nil {
			<-l.last
		}
	}()

	// Two seconds of slack for a slow callback. Reading waits after that.
	frames := make(chan []byte, 100)
	// Time a live source where it is read. After a slow callback the loop below
	// can find samples from after a gap, and would not know there was one.
	var stalled <-chan struct{}
	var stall func()
	var watchdog *time.Timer
	if g != nil {
		stalled, stall = g.stalled, sync.OnceFunc(func() { close(g.stalled) })
		watchdog = time.AfterFunc(firstLimit, stall)
	}
	var readErr error
	go func() {
		defer close(frames)
		limit := firstLimit
		for {
			frame := make([]byte, frameBytes)
			began := time.Now()
			n, err := readFrame(r, frame)
			if g != nil && (!watchdog.Stop() || time.Since(began) >= limit) {
				stall() // what came after a gap does not count
				return
			}
			if n == frameBytes { // a trailing partial frame is dropped
				select {
				case frames <- frame:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr = err
				return
			}
			if g != nil {
				limit = stallLimit
				watchdog.Reset(limit)
			}
		}
	}()

	for {
		// Audio goes first, so speech that already arrived can still
		// overtake a transcript that became ready at the same moment.
		var frame []byte
		var ok, heard bool
		var text *result
		select {
		case frame, ok = <-frames:
			heard = true
		default:
			select {
			case frame, ok = <-frames:
				heard = true
			case res := <-l.results:
				text = &res
			case <-stalled:
			case <-ctx.Done():
			}
		}
		if caller.Err() != nil {
			return caller.Err()
		}
		if g != nil && ok {
			g.frame()
		}
		// Chance decided above if several were ready, so look for a problem
		// before using either.
		if err := g.check(); err != nil {
			return err
		}
		if text != nil {
			if err := l.result(*text); err != nil {
				return err
			}
		}
		if heard && ok {
			l.frame(frame)
		} else if heard {
			if g != nil && (readErr == io.EOF || readErr == io.ErrUnexpectedEOF) {
				return errStalled
			}
			if readErr != io.EOF {
				return readErr
			}
			frames = nil
			l.finish()
		}
		if g != nil && g.err != nil {
			return g.err // an event was held back
		}
		if frames == nil && l.u == nil {
			return caller.Err() // emit may have held back the last event
		}
	}
}

// utterance is speech from its onset, with pre-roll, to the closing pause.
type utterance struct {
	pcm    []byte
	newest int  // where the latest onset's pre-roll begins, after joining
	quiet  int  // frames since the last sound
	since  int  // frames since the last partial started
	closed bool // the pause is over and only the transcript is missing
	ready  bool // text covers all of pcm that has sound
	text   string
	shown  string
}

type result struct {
	job   *decode
	text  string
	err   error
	early bool // more is coming from the same job
}

// decode is one transcription. Its result counts only while it is current.
type decode struct {
	stop   context.CancelFunc
	settle bool
}

// listener is owned by the listen loop. Transcriptions run beside it and
// one waits for the previous helper to exit.
type listener struct {
	ctx     context.Context
	t       Transcriber
	emit    func(Event)
	results chan result

	vad     detector
	ring    []byte // the last preRoll of audio
	u       *utterance
	job     *decode
	last    chan struct{} // closed when the newest transcription has ended
	tooLong bool          // ignore an endless sound until it pauses
	quiet   int
	peak    float64
	count   int
}

func frameCount(d time.Duration) int { return int(d / frameTime) }

func (l *listener) frame(pcm []byte) {
	v := l.vad.frame(pcm)
	l.peak = max(l.peak, v.rms)
	if l.count++; l.count%frameCount(levelEvery) == 0 {
		l.emit(Event{Level: level(l.peak)})
		l.peak = 0
	}
	// Every sound ends with a longer pause than preRoll, so at the next onset
	// this has nothing of the sound before.
	l.ring = append(l.ring, pcm...)
	l.ring = l.ring[max(0, len(l.ring)-frameCount(preRoll)*frameBytes):]
	if l.tooLong {
		if l.quiet++; v.sound {
			l.quiet = 0
		}
		l.tooLong = l.quiet < frameCount(endPause)
		return
	}
	u := l.u
	if u == nil || u.closed {
		if u != nil {
			u.quiet++
		}
		if v.onset {
			l.onset()
		}
		return
	}

	u.since++
	if len(u.pcm)+len(pcm) <= maxPCM {
		u.pcm = append(u.pcm, pcm...)
	} else if v.sound { // quiet that does not fit is not needed
		l.cancel()
		l.u, l.tooLong, l.quiet = nil, true, 0
		l.emit(Event{Dropped: true, TooLong: true})
		return
	}
	if v.sound {
		if u.quiet >= frameCount(settlePause) {
			l.cancel() // the text no longer covers everything said
			u.ready = false
		}
		u.quiet = 0
	} else {
		u.quiet++
	}
	switch {
	case u.quiet == frameCount(settlePause):
		l.settle()
	case u.quiet >= frameCount(endPause):
		u.closed = true
		l.resolve()
	case u.quiet < frameCount(settlePause) && u.since >= frameCount(partialEvery) && l.job == nil:
		u.since = 0
		l.start(false, u.pcm[u.newest:])
	}
}

func (l *listener) onset() {
	l.cancel()
	next, joined := &utterance{pcm: bytes.Clone(l.ring)}, false
	if u := l.u; u != nil && u.quiet <= frameCount(joinPause) {
		// u has its closing pause already. Add only what came after that.
		after := l.ring[max(0, len(l.ring)-(u.quiet-frameCount(endPause))*frameBytes):]
		if len(u.pcm)+len(after) < maxPCM {
			next.pcm = append(u.pcm, after...)
			next.newest = len(next.pcm) - len(l.ring)
			joined = true
		}
	}
	l.u = next
	l.emit(Event{Onset: true, Joined: joined})
}

// settle transcribes the utterance while its closing pause is still
// running. Usually the text is ready when the pause is over.
func (l *listener) settle() {
	l.cancel()
	if l.u.newest > 0 {
		// Report the newest words by themselves first. A "stop" after a
		// slow transcript must not be hidden inside a longer sentence.
		l.start(true, l.u.pcm[l.u.newest:], l.u.pcm)
	} else {
		l.start(true, l.u.pcm)
	}
}

// finish closes an utterance cut off by the end of the input.
func (l *listener) finish() {
	if l.u == nil || l.u.closed {
		return
	}
	l.u.closed = true
	if !l.u.ready && (l.job == nil || !l.job.settle) {
		l.settle()
	}
	l.resolve()
}

func (l *listener) resolve() {
	u := l.u
	if !u.closed || !u.ready {
		return
	}
	l.u = nil
	if u.text == "" {
		l.emit(Event{Dropped: true})
	} else {
		l.emit(Event{Final: u.text})
	}
}

func (l *listener) cancel() {
	if l.job != nil {
		l.job.stop()
		l.job = nil
	}
}

// start transcribes each clip in turn and reports the last as the result.
// The clips are not written again: later appends only touch what follows.
func (l *listener) start(settle bool, clips ...[]byte) {
	ctx, stop := context.WithCancel(l.ctx)
	job := &decode{stop: stop, settle: settle}
	before, done := l.last, make(chan struct{})
	l.job, l.last = job, done
	go func() {
		defer close(done)
		defer stop()
		if before != nil {
			<-before
		}
		for i, pcm := range clips {
			r := result{job: job, early: i < len(clips)-1}
			r.text, r.err = Transcribe(ctx, l.t, Audio{pcm: pcm})
			select {
			case l.results <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
}

func (l *listener) result(r result) error {
	if r.job != l.job {
		return nil // superseded while it was being delivered
	}
	if !r.early {
		l.job = nil
	}
	if r.err != nil && !errors.Is(r.err, ErrNoSpeech) {
		if r.job.settle && !r.early {
			return r.err
		}
		return nil // the settled transcription will report a real problem
	}
	if r.text != "" && r.text != l.u.shown {
		l.u.shown = r.text
		l.emit(Event{Partial: r.text})
	}
	if r.job.settle && !r.early {
		l.u.text, l.u.ready = r.text, true
		l.resolve()
	}
	return nil
}

func level(rms float64) float64 {
	if rms <= 0 {
		return 0
	}
	return min(1, max(0, 1+20*math.Log10(rms)/60))
}

// begin takes the steps to a recording. Each can take a while, and permission can end
// meanwhile, so it asks before every one of them.
func begin(ctx context.Context, steps ...func() error) error {
	for _, step := range steps {
		if err := turn.Check(ctx); err != nil {
			return err
		}
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// microphone lets listenLive end the recorder, any number of times.
type microphone struct {
	io.Reader
	end func()
}

func (m microphone) Close() error { m.end(); return nil }
