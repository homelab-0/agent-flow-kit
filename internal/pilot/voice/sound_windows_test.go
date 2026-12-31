package voice

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"golang.org/x/sys/windows"
)

// TestWindowsSound uses the microphone and the loudspeakers of the person who runs it,
// only with AFK_WINDOWS_SOUND=1. It neither shows nor keeps what is said.
func TestWindowsSound(t *testing.T) {
	if os.Getenv("AFK_WINDOWS_SOUND") != "1" {
		t.Skip("set AFK_WINDOWS_SOUND to 1")
	}
	hung := time.AfterFunc(3*time.Minute, func() {
		fmt.Println("DOES NOT WORK: the test hung and was ended")
		os.Exit(1)
	})
	defer hung.Stop()
	v := windows.RtlGetVersion()
	summary := fmt.Sprintf("Windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
	say := func(what string, err error) {
		line := "works: " + what
		if err != nil {
			line = "DOES NOT WORK: " + what + ": " + err.Error()
			t.Fail()
		}
		fmt.Println(line)
		summary += "\n" + line
	}
	ctx := t.Context()
	in, err := DefaultInput(ctx)
	say("finding the microphone", err)
	speaker, err := FindSpeaker()
	say("finding a voice", err)
	say(understands(ctx))
	asleep, err := suspend.System()
	say(fmt.Sprintf("measuring sleep, %v since Windows started", asleep.Round(time.Second)), err)
	_, err = DefaultOutput(ctx)
	say("finding the sound output, not muted", err)
	var peak atomic.Int64 // of all that the output plays, in thousandths
	output := make(chan string, 1)
	go onThread(ctx, func(c *com) {
		device := c.device(plays, "")
		output <- c.describe(device).Name
		meter := c.get(device, activate, uintptr(unsafe.Pointer(guid("C02216F6-8C67-4B5B-9D00-D008E73E0064"))), everywhere, 0)
		for now := float32(0); ctx.Err() == nil && c.call(meter, 3, uintptr(unsafe.Pointer(&now))); time.Sleep(time.Millisecond) {
			peak.Store(int64(now * 1000))
		}
		peak.Store(-1)
	})
	fmt.Printf("\nThis test listens to the microphone %q for five seconds and then reads aloud on %q.\nIt shows only how loud it was. Nothing you say is saved, sent or turned into words.\nStop music and videos. Press Enter to begin, or close this window.\n", in.Name, <-output)
	hung.Stop() // people may take their time
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	hung.Reset(3 * time.Minute)

	fmt.Println("LISTENING NOW. Count aloud from one to five.")
	limited, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	deaf := fake(func(context.Context, Audio) (string, error) { return "", ErrNoSpeech })
	began, count, loudest := time.Now(), 0, 0.0
	err = in.ListenClean(limited, deaf, func(e Event) {
		if e == (Event{Level: e.Level}) {
			count, loudest = count+1, max(loudest, e.Level)
			fmt.Printf("\r%-40s", strings.Repeat("#", int(e.Level*40)))
		}
	})
	if err == context.DeadlineExceeded && count >= 35 && loudest > 0 {
		err = nil
	}
	say(fmt.Sprintf("listening, %d levels in %d ms, loudest %.2f of 1", count, time.Since(began).Milliseconds(), loudest), err)

	clean := false
	err = onThread(ctx, func(c *com) {
		client, _ := c.openInput(c.device(records, in.ID), true)
		clean = c.cancelsEcho(client)
		c.err = nil // most often it only says that there are no such effects
	})
	say(fmt.Sprintf("asking for echo cancelling, which is there: %v", clean), err)

	fmt.Println("READING ALOUD NOW. It stops in the middle for two seconds, goes on, and is then cut off.")
	reading, hold := turn.New(ctx)
	reading, end := context.WithCancel(reading)
	defer end()
	done := make(chan error, 1)
	go func() {
		_, _ = DefaultOutput(reading) // AFK asks this first, too
		done <- speaker.ReadPausable(reading, "This is a test of the voice that AFK reads with, and it goes on for a while, so that there is enough time to stop it in the middle of a word, to wait, to go on from there, and then to end it at once.", func() (bool, <-chan struct{}) { return turn.State(reading) })
	}()
	// until measures how long it takes until there is sound, or none for 60 ms.
	until := func(what string, sound bool, limit time.Duration) {
		began, last := time.Now(), time.Now()
		err := errors.New("it did not come, or the output could not be measured")
		for time.Since(began) < 5*time.Second {
			now := peak.Load()
			if now != 0 {
				last = time.Now()
			}
			if sound && now > 50 || !sound && time.Since(last) > 60*time.Millisecond {
				if err = nil; last.Sub(began) > limit {
					err = fmt.Errorf("too slow, it may take %d ms", limit.Milliseconds())
				}
				break
			}
			time.Sleep(time.Millisecond)
		}
		if what != "" {
			say(fmt.Sprintf("%s, after %d ms", what, last.Sub(began).Milliseconds()), err)
		}
	}
	// AFK takes a sound in the first 600 ms (voiceEcho) for its own, and notices one after 250.
	until("reading aloud", true, 350*time.Millisecond)
	time.Sleep(2 * time.Second)
	until("", true, time.Second) // not in a gap between words
	hold.Set(true)
	until("pausing", false, 100*time.Millisecond)
	time.Sleep(2 * time.Second)
	hold.Set(false)
	until("going on", true, time.Second)
	time.Sleep(time.Second)
	until("", true, time.Second)
	end()
	until("ending", false, 100*time.Millisecond)
	if err = <-done; err != context.Canceled {
		say("being cut off", fmt.Errorf("it ended with %v", err))
	}
	fmt.Printf("\n----- copy from here -----\n%s\n----- to here -----\n", strings.ReplaceAll(summary, cmp.Or(in.Name, "\n\n"), "(name)"))
}

// understands has one of Windows' voices make a sentence, in memory only, and whisper-cli
// write it down. It names the folder of the model on the screen and not in the summary.
func understands(ctx context.Context) (string, error) {
	const what, sentence = "turning speech into words", "Please open the calendar and read it to me."
	home, _ := os.UserHomeDir()
	model := filepath.Join(config.DataDir(home, os.Getenv), "voice", "ggml-base.en-q5_1.bin")
	fmt.Println("The speech model is to be here:", model)
	w, err := NewWhisper("", model, "en")
	if errors.Is(err, fs.ErrNotExist) {
		return what, errors.New("the speech model is not in its folder")
	} else if err != nil {
		return what, errors.New(strings.ReplaceAll(err.Error(), home, "(home)"))
	}
	defer w.Close()
	var clip Audio
	if err := onThread(ctx, func(c *com) {
		made := readSentence(c, newVoice(c), sentence)
		for i := 0; i*voiceRate/sampleRate*2+1 < len(made); i++ {
			at := i * voiceRate / sampleRate * 2
			clip.pcm = append(clip.pcm, made[at], made[at+1])
		}
	}); err != nil {
		return what, err
	}
	ready, stop := w.warm()
	defer stop()
	for _, by := range []Transcriber{w, ready} {
		began := time.Now()
		text, err := Transcribe(ctx, by, clip)
		if err == nil && !strings.Contains(strings.ToLower(text), "calendar") {
			err = fmt.Errorf("it understood %q", text)
		}
		if err != nil {
			return what, err
		}
		fmt.Printf("It took %d ms to understand a sentence.\n", time.Since(began).Milliseconds())
	}
	return what, nil
}
