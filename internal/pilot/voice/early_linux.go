package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync"
)

// Early overlaps one local transcription with the end of one recording.
// Create it after consent and defer Cancel before closing the transcriber.
type Early struct {
	ctx    context.Context
	cancel context.CancelFunc
	t      Transcriber

	// Serialize starting, finishing and joining. The worker never takes mu
	// and publishes text by closing done, so we can join with mu held.
	mu  sync.Mutex
	job *attempt
}

type attempt struct {
	ctx      context.Context
	stop     context.CancelFunc
	done     chan struct{}
	snapshot Audio
	text     string
}

// NewEarly does no work until RecordWithEarly hears a pause.
func NewEarly(ctx context.Context, t Transcriber) *Early {
	ctx, cancel := context.WithCancel(ctx)
	return &Early{ctx: ctx, cancel: cancel, t: t}
}

// Cancel discards the turn and joins any transcription. It may be called
// repeatedly, including while recording or finishing.
func (e *Early) Cancel() {
	if e == nil || e.cancel == nil {
		return
	}
	e.cancel() // Wake a concurrent Finish before waiting for the lock.
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.job != nil {
		<-e.job.done
		e.job = nil
	}
}

func (e *Early) start(pcm []byte) *attempt {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.job != nil || e.ctx.Err() != nil {
		return nil
	}
	ctx, stop := context.WithCancel(e.ctx)
	job := &attempt{
		ctx: ctx, stop: stop, done: make(chan struct{}),
		snapshot: Audio{pcm: bytes.Clone(pcm)},
	}
	e.job = job
	go func() {
		defer close(job.done)
		// Transcribe returns empty text on any error. A failed guess must
		// never replace the normal transcription or expose a partial result.
		job.text, _ = Transcribe(ctx, e.t, job.snapshot)
	}()
	return job
}

// Finish returns checked text once the recorder has stopped. Use it once
// per Early. Without a usable guess this is a normal full transcription.
func (e *Early) Finish(ctx context.Context, audio Audio) (string, error) {
	if e == nil || e.t == nil {
		return "", errors.New("no local transcriber")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.cancel()
	stop := context.AfterFunc(ctx, e.cancel)
	defer stop()

	var text string
	var err error
	if job := e.job; job != nil {
		// Recheck the final audio, including samples flushed on interrupt.
		if ctx.Err() != nil || !bytes.HasPrefix(audio.pcm, job.snapshot.pcm) ||
			!silentPCM(audio.pcm[len(job.snapshot.pcm):]) {
			job.stop()
		}
		<-job.done
		e.job = nil
		if job.ctx.Err() == nil {
			text = job.text
		}
	}
	if text == "" && ctx.Err() == nil {
		text, err = Transcribe(e.ctx, e.t, audio)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e.ctx.Err() != nil {
		return "", e.ctx.Err()
	}
	return text, err
}

// pauseDetector reads complete 20 ms frames from the bounded capture, so
// splitting a sample or a frame across pipe writes doesn't change the scan.
type pauseDetector struct {
	*capture
	early                 *Early
	finish                <-chan struct{}
	offset, active, quiet int
	job                   *attempt
}

func silentPCM(pcm []byte) bool { return (Audio{pcm: pcm}).silent() }

func (p *pauseDetector) Write(b []byte) (int, error) {
	n, err := p.capture.Write(b)
	if p.job != nil {
		// Cancel promptly, but keep draining the recorder. Finish or Cancel
		// joins the helper before another transcription can run.
		if p.job.ctx.Err() == nil && !silentPCM(b[:n]) {
			p.job.stop()
		}
		return n, err
	}
	const frame = bytesPerSec / 50
	pcm := p.buf.Bytes()
	for len(pcm)-p.offset >= frame {
		p.observe(pcm[p.offset : p.offset+frame])
		p.offset += frame
	}
	if p.quiet >= 15 && err == nil && silentPCM(pcm[p.offset:]) {
		select {
		case <-p.finish: // Don't start on the final flush.
		default:
			p.job = p.early.start(pcm[:p.offset])
		}
	}
	return n, err
}

func (p *pauseDetector) observe(frame []byte) {
	// Four consecutive frames with appreciable signal screen out clicks.
	// The threshold only gates speculation. Require 300 ms of digital
	// silence to start, and exact zeros thereafter, just like Audio.silent.
	// An open, noisy mic may get no speedup, but even a very quiet word
	// after the pause must reach the final pass.
	if p.active >= 4 {
		if silentPCM(frame) {
			p.quiet++
		} else {
			p.quiet = 0
		}
		return
	}
	strong := 0
	for i := 0; i < len(frame); i += 2 {
		s := int16(binary.LittleEndian.Uint16(frame[i:]))
		if s >= 256 || s <= -256 {
			strong++
		}
	}
	if strong >= len(frame)/2/8 { // at least one in eight samples
		p.active++
	} else {
		p.active = 0
	}
}
