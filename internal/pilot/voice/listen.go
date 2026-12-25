package voice

import (
	"context"
	"errors"
	"io"
	"math"
	"time"
)

// An Event reports one change while listening. Level events arrive about
// ten times a second with every other field unset.
//
// Every Onset is resolved by exactly one Final, one Dropped or the next
// Onset, unless listening ends first. Onset only means voice-like sound.
// Partial is the first evidence of words. All text is untrusted.
//
// An Onset that comes before the last one was resolved either continues that
// sound or replaces it. If it is Joined, what follows can include the words of
// every sound since the last Onset that was not. Otherwise none of their audio
// is used again.
type Event struct {
	Level   float64 // 0..1, 60 dB below full scale to full scale. A muted source reads exactly 0
	Onset   bool    // someone may have started talking. Results from before it will not follow
	Joined  bool    // with Onset: the sound before it is transcribed again along with this one
	Partial string  // the words of the newest speech so far. May change or be withdrawn
	Final   string  // the whole utterance, after a pause
	Dropped bool    // the sound behind the last Onset is over without a Final. It held no words, unless TooLong
	// TooLong comes with Dropped: the sound ran past MaxDuration, so nobody
	// knows what words it held. The rest of it is ignored, up to a pause.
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
)

// ListenPCM finds and transcribes the utterances in 16 kHz mono signed 16-bit
// little-endian samples from r. It opens no device. Input is paced to real
// time, so a file behaves like live speech. It returns nil at EOF after
// resolving the last utterance. Any other error from r, io.ErrUnexpectedEOF
// included, is returned as it is and leaves that utterance unresolved.
//
// emit is called from this goroutine only, never concurrently, and never
// after ListenPCM returns or ctx is seen to end. It must return quickly.
// Every transcription has ended when ListenPCM returns. A Read blocked in r
// cannot be interrupted, so close r after cancelling.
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
	if t == nil {
		return errors.New("no local transcriber")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	caller := ctx
	ctx, cancel := context.WithCancel(ctx)
	if w, ok := t.(warmer); ok {
		var stop func()
		t, stop = w.warm()
		defer stop()
	}
	l := &listener{ctx: ctx, t: t, results: make(chan result), emit: func(e Event) {
		if ctx.Err() == nil {
			emit(e)
		}
	}}
	defer func() {
		cancel()
		if l.last != nil {
			<-l.last
		}
	}()

	// Two seconds of slack for a slow callback. Reading waits after that.
	frames := make(chan []byte, 100)
	var readErr error
	go func() {
		defer close(frames)
		for {
			frame := make([]byte, frameBytes)
			n, err := readFrame(r, frame)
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
		}
	}()

	for {
		// Audio goes first, so speech that already arrived can still
		// overtake a transcript that became ready at the same moment.
		var frame []byte
		var ok, heard bool
		select {
		case frame, ok = <-frames:
			heard = true
		default:
			select {
			case frame, ok = <-frames:
				heard = true
			case res := <-l.results:
				if err := l.result(res); err != nil {
					return err
				}
			case <-ctx.Done():
			}
		}
		if caller.Err() != nil {
			return caller.Err()
		}
		if heard && ok {
			l.frame(frame)
		} else if heard {
			if readErr != io.EOF {
				return readErr
			}
			frames = nil
			l.finish()
		}
		if frames == nil && l.u == nil {
			return nil
		}
	}
}

// utterance is speech from its onset, with pre-roll, to the closing pause.
type utterance struct {
	pcm    []byte
	newest int  // where the latest onset begins, after joining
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
	ring    []byte // recent audio outside an utterance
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
	if l.tooLong {
		if l.quiet++; v.sound {
			l.quiet = 0
		}
		l.tooLong = l.quiet < frameCount(endPause)
		return
	}
	u := l.u
	if u == nil || u.closed {
		l.ring = append(l.ring, pcm...)
		l.ring = l.ring[max(0, len(l.ring)-int(preRoll/frameTime)*frameBytes):]
		if u != nil {
			u.quiet++
		}
		if v.onset {
			l.onset()
		}
		return
	}

	u.pcm = append(u.pcm, pcm...)
	u.since++
	if len(u.pcm) > maxPCM {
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
	next, joined := &utterance{pcm: l.ring}, false
	if u := l.u; u != nil && u.quiet <= frameCount(joinPause) && len(u.pcm)+len(l.ring) < maxPCM {
		next.pcm = append(u.pcm, l.ring...)
		next.newest = len(u.pcm)
		joined = true
	}
	l.u, l.ring = next, nil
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
