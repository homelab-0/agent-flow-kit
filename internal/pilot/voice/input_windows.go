package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const (
	lookEvery = 250 * time.Millisecond // whether the microphone is still the right one
	deafLimit = 3 * time.Second        // of nothing but zeros, before asking why

	errNotFound = syscall.Errno(0x80070490)
)

var errPrivacy = errors.New("Windows' privacy settings keep AFK from the microphone. Open Settings, Privacy & security, Microphone (in Windows 10: Settings, Privacy, Microphone). Turn on the access to the microphone, for apps, and for desktop apps further down. Then start again")

// Input is one microphone. ID is Windows' own, which survives unplugging and restarts.
// Name is for people, and several microphones can have the same one.
type Input struct{ ID, Name string }

// Recorder is Windows itself, so there is nothing to find or close.
type Recorder struct{}

func FindRecorder() (Recorder, error) { return Recorder{}, nil }
func (Recorder) Close()               {}

// DefaultInput names the default microphone without recording. It is the
// default at this moment, and people can change it at any time.
func DefaultInput(ctx context.Context) (Input, error) {
	limited, cancel := context.WithTimeout(ctx, answerLimit)
	defer cancel()
	found := make(chan Input, 1)
	err := onThread(limited, func(c *com) { found <- c.describe(c.device(records, "")) })
	switch {
	case ctx.Err() != nil:
		return Input{}, ctx.Err()
	case err == errNotFound:
		return Input{}, errors.New("no default microphone. Connect one or choose it in Windows' settings under System, Sound")
	case err != nil:
		return Input{}, fmt.Errorf("could not ask Windows for the microphone: %w", err)
	}
	return <-found, nil
}

// DefaultOutput returns the name of what this computer plays sound on. It is an error
// if there is nothing, or if that or AFK in the volume mixer is muted or at volume 0.
func DefaultOutput(ctx context.Context) (string, error) {
	limited, cancel := context.WithTimeout(ctx, answerLimit)
	defer cancel()
	found := make(chan string, 1)
	err := onThread(limited, func(c *com) {
		device := c.device(plays, "")
		name := c.describe(device).Name
		volume := c.get(device, activate, uintptr(unsafe.Pointer(guid("5CDF2C82-841E-4546-9722-0CF74078229A"))), everywhere, 0)
		mixer := c.get(device, activate, uintptr(unsafe.Pointer(guid("BFA971F1-4D5E-40BB-935E-967039BFBEE4"))), everywhere, 0)
		app := c.get(mixer, 4, 0, 0) // AFK's ISimpleAudioVolume
		if c.silent(volume, masterVolume, masterMuted) || c.silent(app, 4, 6) {
			name = ""
		}
		found <- name
	})
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err == nil {
		if name := <-found; name != "" {
			return name, nil
		}
	} else if err != errNotFound {
		return "", fmt.Errorf("could not ask Windows for the sound output: %w", err)
	}
	return "", errors.New("this computer has no sound output, or it is muted")
}

// ListenClean is Listen without what this computer's own loudspeakers play, if Windows
// says that it does that for this microphone. If not, it is Listen. As on Linux, nobody
// is told which, so the caller has to expect an echo.
func (i Input) ListenClean(ctx context.Context, t Transcriber, emit func(Event)) error {
	return i.listen(ctx, true, t, emit)
}

// Listen opens this microphone and reports speech until ctx ends, which also
// closes the microphone. It never moves to another one. It returns an error if this
// one disappears or is muted in Windows, or if it was the default and another one is
// now. It opens nothing once turn.Check refuses ctx, and returns that refusal.
//
// Audio stays in memory and only reaches t. The rules for emit are those of
// ListenPCM. The microphone is closed by the time Listen returns, unless Windows
// hangs. Then it returns ErrStillOn, even if ctx has ended.
func (i Input) Listen(ctx context.Context, t Transcriber, emit func(Event)) error {
	return i.listen(ctx, false, t, emit)
}

func (i Input) listen(ctx context.Context, clean bool, t Transcriber, emit func(Event)) (err error) {
	if t == nil {
		return errNoTranscriber
	}
	// Only the recording's. listenLive takes the end of ctx for the caller's.
	recording, cancel := context.WithCancel(ctx)
	r, w := io.Pipe()
	closed := make(chan struct{})
	var ended error // read it only after closed
	go func() {
		defer close(closed)
		ended = i.why(onThread(recording, func(c *com) { i.record(recording, c, clean, w) }))
		w.CloseWithError(ended)
	}()
	mic := microphone{r, func() { cancel(); r.Close() }}
	defer func() { // also if emit panics, which must stay visible, so don't recover
		mic.Close()
		<-closed
		if ended == errHung {
			err = ErrStillOn
		} else if ctx.Err() != nil {
			err = ctx.Err()
		}
	}()
	return listenLive(ctx, mic, t, emit)
}

// record writes what this microphone hears to w until c has an error.
func (i Input) record(ctx context.Context, c *com, clean bool, w io.Writer) {
	device := c.device(records, i.ID)
	was := i.isDefault(c)
	i.look(c, device, was)
	var client, sound *object
	if c.err == nil {
		c.err = begin(ctx, func() error { client, sound = c.openInput(device, clean); return c.err },
			func() error { c.call(client, start); return c.err })
	}
	if c.err != nil {
		return
	}
	defer func() { (&com{}).call(client, stop) }()
	began, looked, heard := time.Now(), time.Now(), false
	for c.err == nil {
		if time.Since(looked) >= lookEvery {
			i.look(c, device, was)
			if c.err == nil && !heard && time.Since(began) > deafLimit && denied() {
				c.err = errPrivacy
			}
			looked = time.Now()
		}
		var data *[1 << 20]byte
		var frames, flags uint32
		c.call(sound, getBuffer, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0)
		if c.err == nil && frames == 0 {
			select {
			case <-ctx.Done():
				c.err = ctx.Err()
			case <-time.After(pollEvery):
			}
			continue
		}
		samples := make([]byte, 2*frames)
		if flags&2 == 0 && data != nil { // or it is silence, whatever data holds
			copy(samples, data[:])
		}
		heard = heard || !(Audio{pcm: samples}).silent()
		if c.call(sound, releaseBuffer, uintptr(frames)) {
			_, c.err = w.Write(samples) // fails once nobody listens any more
		}
	}
}

// openInput first asks for sound that is made for a program that understands speech, if
// clean. The kind for calls has echo cancelling on more devices, but makes Windows turn
// other programs down, and only those can refuse that.
func (c *com) openInput(device *object, clean bool) (client, sound *object) {
	const capture, speech = "C8ADBD64-E71E-48A0-A4DE-185C395CD317", 9
	if n := len(c.held); clean && c.err == nil {
		if client, sound = c.open(device, sampleRate, speech, capture); c.cancelsEcho(client) {
			return client, sound
		}
		c.free(n)
		c.err = nil
	}
	return c.open(device, sampleRate, 0, capture)
}

// look fails if this microphone can't be used, or not any longer.
func (i Input) look(c *com, device *object, was bool) {
	defer c.free(len(c.held))
	volume := c.get(device, activate, uintptr(unsafe.Pointer(guid("5CDF2C82-841E-4546-9722-0CF74078229A"))), everywhere, 0)
	silent := c.silent(volume, masterVolume, masterMuted)
	is := i.isDefault(c)
	if c.err == nil && silent {
		c.err = fmt.Errorf("the microphone %s is muted in Windows, or its volume is 0. Change that in Windows' settings under System, Sound, then start again", i.Name)
	} else if c.err == nil && was && !is {
		c.err = fmt.Errorf("Windows now uses another microphone than %s by default. Check which one you want, then start again", i.Name)
	}
}

func (i Input) isDefault(c *com) bool {
	defer c.free(len(c.held))
	before := c.err
	now := c.describe(c.device(records, ""))
	if before == nil && c.err == errNotFound {
		c.err = nil // there is none
	}
	return now.ID == i.ID
}

// why makes a sentence of Windows' errors.
func (i Input) why(err error) error {
	number, ok := err.(syscall.Errno)
	if !ok {
		return err
	}
	switch number {
	case 0x80070005: // access denied
		return errPrivacy
	case errNotFound, 0x88890004, 0x88890026: // unplugged, switched off or set up anew
		return fmt.Errorf("the microphone %s is not connected any more, or its settings in Windows have changed. Check it, then start again", i.Name)
	case 0x8889000A:
		return fmt.Errorf("another program uses the microphone %s and lets no other have it", i.Name)
	}
	return fmt.Errorf("Windows could not use the microphone %s: %w (%#x)", i.Name, err, uint32(number))
}

// denied reports whether a privacy switch for the microphone is off. Where Windows
// keeps them isn't documented, so this only explains a silence.
func denied() bool {
	const path = `Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\microphone`
	off := func(root registry.Key, path string) bool {
		key, _ := registry.OpenKey(root, path, registry.QUERY_VALUE)
		defer key.Close()
		value, _, _ := key.GetStringValue("Value") // nothing if there is no such key
		return value == "Deny"
	}
	return off(registry.LOCAL_MACHINE, path) || off(registry.CURRENT_USER, path) || off(registry.CURRENT_USER, path+`\NonPackaged`)
}
