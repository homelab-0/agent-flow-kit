package voice

import (
	"context"
	"errors"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	voiceRate = 22050 // samples a second, as Windows' older voices have them

	streamRead, streamSeek, baseStream = 3, 5, 15   // ISpStream
	setOutput, getVoice, speak         = 13, 19, 20 // ISpVoice
)

var createStream = ole32.NewProc("CreateStreamOnHGlobal")

// Speaker reads with the voice that is chosen in Windows. No text leaves this process.
type Speaker struct{}

func newVoice(c *com) *object {
	return c.create("96749377-3391-11D2-9EE3-00C04F797396", "6C44DF74-72B9-4992-A1EC-EF996E0422D4")
}

func FindSpeaker() (*Speaker, error) {
	limited, cancel := context.WithTimeout(context.Background(), answerLimit)
	defer cancel()
	if err := onThread(limited, func(c *com) { c.get(newVoice(c), getVoice) }); err != nil {
		return nil, errors.New("readback needs a voice. Choose one in Windows' settings for text to speech")
	}
	return &Speaker{}, nil
}

func (s *Speaker) Close() {}

// ReadPausable reads text aloud on the default output of this moment and stays with
// that. state must not block. Like turn.State, it returns the hold together with the
// notification of its next change. A nil state never pauses.
//
// A hold stops the sound wherever it is, and so does the end of ctx. Only what the
// device itself has already taken plays on. The time limit includes every hold.
func (s *Speaker) ReadPausable(ctx context.Context, text string, state func() (bool, <-chan struct{})) error {
	if len(text) > 4096 {
		return errors.New("answer too long for readback")
	}
	limited, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	// Some makers' voices take \ for the start of a command.
	text = readable(strings.ReplaceAll(text, `\`, " "))
	sound, made := make(chan []byte, 1), make(chan error, 1)
	go func() {
		err := onThread(limited, func(c *com) { makeSound(limited, c, text, sound) })
		if made <- err; err != nil {
			cancel() // what was said so far is not all
		}
	}()
	err := onThread(limited, func(c *com) { play(limited, c, sound, state) })
	cancel()
	if other := <-made; err == nil {
		err = other
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errors.New("readback failed or timed out")
	}
	return nil
}

// makeSound has text read into memory, one sentence at a time, so that the first sound
// comes soon. It closes sound after all of it.
func makeSound(ctx context.Context, c *com, text string, sound chan<- []byte) {
	voice := newVoice(c)
	for _, sentence := range strings.SplitAfter(text, ". ") {
		samples := readSentence(c, voice, sentence)
		if c.err != nil {
			return
		}
		select {
		case sound <- samples:
		case <-ctx.Done():
			c.err = ctx.Err()
			return
		}
	}
	close(sound)
}

func readSentence(c *com, voice *object, text string) []byte {
	const notXML, fromStart, fromEnd = 16, 0, 2
	defer c.free(len(c.held))
	stream := c.create("715D9C59-4442-11D2-9605-00C04F8EE628", "12E3CCA9-7518-44C5-A5E7-BA5A79CB929E")
	memory := new(*object)
	if c.err == nil {
		r, _, _ := createStream.Call(0, 1, uintptr(unsafe.Pointer(memory)))
		c.check(r)
	}
	bytes := c.keep(*memory)
	c.call(stream, baseStream, uintptr(unsafe.Pointer(bytes)), uintptr(unsafe.Pointer(guid("C31ADBAE-527F-4FF5-A230-F62BB61FF70C"))), uintptr(unsafe.Pointer(pcm16(voiceRate))))
	c.call(voice, setOutput, uintptr(unsafe.Pointer(stream)), 0)
	words, _ := windows.UTF16FromString(text) // which has no zero in it
	c.call(voice, speak, uintptr(unsafe.Pointer(unsafe.SliceData(words))), notXML, 0)
	var size uint64
	c.call(bytes, streamSeek, 0, fromEnd, uintptr(unsafe.Pointer(&size)))
	c.call(bytes, streamSeek, 0, fromStart, 0)
	samples, count := make([]byte, min(size, 64<<20)), uint32(0)
	c.call(bytes, streamRead, uintptr(unsafe.Pointer(unsafe.SliceData(samples))), uintptr(len(samples)), uintptr(unsafe.Pointer(&count)))
	return samples[:count&^1]
}

// play plays what comes from sound until that is closed and all of it was heard.
func play(ctx context.Context, c *com, sound <-chan []byte, state func() (bool, <-chan struct{})) {
	client, out := c.open(c.device(plays, ""), voiceRate, 0, "F294ACFC-3146-4483-A7BF-ADDCA7C260E2")
	var size, before uint32
	if !c.call(client, bufferSize, uintptr(unsafe.Pointer(&size))) {
		return
	}
	defer func() { (&com{}).call(client, stop) }()
	var rest []byte
	running, moved := false, time.Now()
	for c.err == nil {
		held, changed := false, (<-chan struct{})(nil)
		if state != nil {
			held, changed = state()
		}
		if held == running {
			c.call(client, map[bool]int{true: stop, false: start}[held])
			running = !held
		}
		var waiting uint32 // samples that Windows has yet to play
		if !c.call(client, padding, uintptr(unsafe.Pointer(&waiting))) {
			return
		}
		if held || waiting != before {
			before, moved = waiting, time.Now()
		} else if time.Since(moved) > answerLimit {
			c.err = errors.New("the sound does not go on")
		}
		if len(rest) == 0 && sound == nil && waiting == 0 {
			return
		}
		if n := min(int(size)-int(waiting), len(rest)/2); n > 0 && !held {
			var room *[1 << 20]byte
			if c.call(out, getBuffer, uintptr(n), uintptr(unsafe.Pointer(&room))) && room != nil {
				copy(room[:], rest[:2*n])
				rest = rest[2*n:]
			}
			c.call(out, releaseBuffer, uintptr(n), 0)
		}
		more := sound
		if len(rest) > 0 {
			more = nil
		}
		select {
		case <-ctx.Done():
			c.err = ctx.Err()
		case <-changed:
		case samples, ok := <-more:
			if rest = samples; !ok {
				// The device can still hold the end when Windows has none left.
				sound, rest = nil, make([]byte, 2*voiceRate*3/10)
			}
		case <-time.After(pollEvery):
		}
	}
}
