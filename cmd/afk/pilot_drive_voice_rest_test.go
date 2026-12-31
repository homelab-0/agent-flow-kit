package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

func TestPilotDriveVoiceHoldsTheHands(t *testing.T) {
	voiceTest(t, "until the words are known", letter, func(f *voiceTalk) {
		for _, text := range []string{"", "um", "the red one"} {
			f.Onset()
			f.JoinedOnset()
			f.Partial("the")
			synctest.Wait()
			if f.mu.Lock(); f.held != 1 {
				t.Error("the hands go on")
			}
			f.mu.Unlock()
			f.Final(text)
		}
		f.want("say the red one", "")
	})
	voiceTest(t, "only words that are used count as said", letter, func(f *voiceTalk) {
		for text, spoken := range map[string]int{"": 0, "um": 0, "thank you": 0, "the red one": 1} {
			f.spoken = 0
			f.hear(text)
			if f.got(); f.spoken != spoken {
				t.Error(text, f.spoken)
			}
		}
	})
	voiceTest(t, "words that never come", letter, func(f *voiceTalk) {
		f.Onset()
		for _, sign := range []func(){func() { f.Partial("and") }, f.JoinedOnset, func() {}} {
			time.Sleep(voiceLost - time.Second)
			if f.mu.Lock(); f.held != 1 || len(f.did) != 0 {
				t.Error("given up too soon", f.held, f.did)
			}
			f.mu.Unlock()
			sign()
		}
		f.want("stop", sayMissed) // they may have been a Stop
	})
}

// A session that takes nothing any more doesn't keep the floor.
func TestPilotDriveVoiceSessionHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &voiceTalk{t: t}
		f.driveVoice = newDriveVoice(f, nil) // and nobody does its jobs
		f.task = 1
		for i := range cap(f.jobs) + 1 {
			f.hear("the red one")
			if waits := i < cap(f.jobs); (f.held == 1) != waits {
				t.Error(i, f.held)
			}
		}
	})
}

// A sound and a line are two reasons for the floor, and neither ends the other.
func TestPilotDriveVoiceAndALine(t *testing.T) {
	cough, words := []string{""}, []string{"", "the red one"}
	for name, tc := range map[string]struct {
		sounds []string
		typed  func(d *pilotDrive) // while the last of them is heard
		here   bool
		after  time.Duration // they have the floor for so long after that
	}{
		"a cough":                    {cough, nil, false, 0},
		"words":                      {words, nil, false, pilotQuiet},
		"a cough and half a line":    {cough, func(d *pilotDrive) { d.Typed(true) }, true, time.Hour},
		"words and half a line":      {words, func(d *pilotDrive) { d.Typed(true) }, true, time.Hour},
		"a cough and a whole line":   {cough, func(d *pilotDrive) { d.Finished() }, true, 0},
		"a cough of who came to say": {cough, func(d *pilotDrive) { d.Keyboard(true) }, true, pilotStayWait - time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d, desk, _ := newFakeDrive(t, nil)
			desk.to(map[bool]string{true: "pilot", false: "app"}[tc.here])
			d.hands.floor = pilotFloor{here: tc.here && name != "a cough of who came to say"}
			v := newDriveVoice(d, nil)
			go v.Run(ctx)
			for _, text := range tc.sounds {
				v.Onset()
				if tc.typed != nil {
					tc.typed(d)
				}
				time.Sleep(time.Second)
				if taken, _ := d.hands.Floor(ctx); !taken {
					t.Error(name, "the hands go on while a sound is heard")
				}
				v.Final(text)
				synctest.Wait()
			}
			began := time.Now()
			for taken := true; taken && time.Since(began) < time.Hour; {
				if taken, _ = d.hands.Floor(ctx); taken {
					time.Sleep(100 * time.Millisecond)
				}
			}
			if after := time.Since(began); after != tc.after {
				t.Error(name, "the floor for", after)
			}
		})
	}
}

// A cough in the middle of a long text only makes it wait.
func TestPilotDriveVoiceInALongText(t *testing.T) {
	for heard, whole := range map[time.Duration]bool{2 * time.Second: true, time.Hour: false} {
		synctest.Test(t, func(t *testing.T) {
			d, desk, _ := newFakeDrive(t, nil)
			if err := d.hands.Click(t.Context(), 5, 5, "left", 1); err != nil {
				t.Fatal(err)
			}
			text := strings.Repeat("a", 3*pilotTypeRunes)
			desk.onType = func(string) {
				desk.onType = nil
				time.AfterFunc(heard, d.Sound())
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			began := time.Now()
			err := d.hands.Type(ctx, text)
			_, _, app, _ := desk.state()
			if whole && (err != nil || app != text || time.Since(began) < heard) || !whole && (!errors.Is(err, errPilotFloor) || app != text[:pilotTypeRunes] || time.Since(began) > time.Minute-pilotStayWait+time.Second) {
				t.Error(heard, err, len(app), time.Since(began))
			}
		})
	}
}

func TestPilotDriveVoiceOtherStops(t *testing.T) {
	voiceTest(t, "not every such word", letter, func(f *voiceTalk) {
		f.Onset()
		f.Partial("Find the bus stop")
		f.Partial("Find the bus stop and don't stop")
		f.Final("Find the bus stop and don't stop there")
		f.want("say Find the bus stop and don't stop there", "")
	})
	voiceTest(t, "nothing runs", "", func(f *voiceTalk) {
		f.Onset()
		f.Partial("Stop")
		f.Final("Stop.")
		f.want("", sayNothing)
		f.goal("Cancel my order") // and its own voice must not say that word
		f.want("do Cancel my order", sayWorkingOn)
	})
	voiceTest(t, "typed", letter, func(f *voiceTalk) {
		if !f.StopTask() || f.StopTask() {
			t.Error("wrong about whether a task runs")
		}
		f.want("stop", sayStopped)
	})
}

func TestPilotDriveVoiceGoalsAndCorrections(t *testing.T) {
	voiceTest(t, "goal, correction, answer", "", func(f *voiceTalk) {
		f.goal("Write a letter to my landlord.")
		f.want("do Write a letter to my landlord.", sayWorkingOn)
		f.hear("In German, please.")
		f.want("say In German, please.", "")
		f.Event(drive.Event{Kind: drive.Ask, ID: 4, Text: "Which address should it have?"})
		f.want("", "Which address should it have?")
		f.hear("yes, my old flat")
		f.want("answer 4 yes, my old flat", "")
		f.hear("no")
		f.want("say no", "")
	})
	voiceTest(t, "noise asks for nothing", "", func(f *voiceTalk) {
		for _, text := range []string{"", "Thank you.", "you", "yes", "No."} {
			f.hear(text)
		}
		f.want("", "")
		f.hear(strings.Repeat("and more ", 200))
		f.want("", sayLong)
	})
	voiceTest(t, "a question while the person talks", letter, func(f *voiceTalk) {
		f.Onset()
		f.Event(drive.Event{Kind: drive.Ask, ID: 4, Text: "Which colour?"})
		time.Sleep(time.Second)
		f.Final("use the small one")
		f.want("say use the small one", "") // the question is out of date then
	})
	voiceTest(t, "the answer came too late", letter, func(f *voiceTalk) {
		f.refuse = true
		f.hear("the small one")
		f.want("say the small one", sayLate)
	})
}

func TestPilotDriveVoiceSpeaks(t *testing.T) {
	voiceTest(t, "could not be read", letter, func(f *voiceTalk) {
		f.speak = func(context.Context, string) error { return errors.New("broken") }
		f.confirm(7)
		time.Sleep(time.Second)
		f.hear("yes")
		if f.want("", ""); f.State().Notice != sayMute+showType {
			t.Error(f.State())
		}
	})
	say := func(f *voiceTalk, text string) { f.Event(drive.Event{Kind: drive.Say, Text: text}) }
	voiceTest(t, "in order", letter, func(f *voiceTalk) {
		for _, text := range []string{"One.", "Two.", "Three."} {
			say(f, text)
			synctest.Wait()
		}
		f.Event(drive.Event{Kind: drive.Action, Text: "click 1 2"})
		f.confirm(7)
		f.want("", "One.|Three.|"+theQuestion)
		say(f, "I will click 512 300 now")
		f.want("", sayReadNews)
	})
	for text, did := range map[string]string{"": "", "use my new address": "say use my new address"} {
		voiceTest(t, "interrupted by "+text, letter, func(f *voiceTalk) {
			say(f, "This is long.")
			time.Sleep(700 * time.Millisecond) // sooner it would be an echo
			f.hear(text)
			f.want(did, map[bool]string{true: "This is long.", false: "This is long...."}[text == ""])
		})
	}
	voiceTest(t, "a word over it that was not understood", letter, func(f *voiceTalk) {
		say(f, "This is long.")
		time.Sleep(700 * time.Millisecond)
		f.Onset()
		f.Final("")
		if time.Sleep(voiceTurn - 100*time.Millisecond); !f.quiet() {
			t.Error("it talks into the next try")
		}
		f.want("", "This is long.")
	})
	voiceTest(t, "a question is never dropped", letter, func(f *voiceTalk) {
		f.confirm(7)
		time.Sleep(500 * time.Millisecond)
		f.hear("send the letter") // its own voice
		f.hear("")
		if f.want("", theQuestion); f.State().Notice != sayAgain+showLoud {
			t.Error(f.State())
		}
	})
	for want, why := range map[string]error{
		sayClaim + "It is sent." + sayCheck + sayUnchanged: errVoiceDone,
		sayUnfinish + driveWhy(drive.ErrTurns):             drive.ErrTurns,
		sayNoReason:                                        errors.New("exit <1>"),
		sayStopped:                                         drive.ErrStopped, // typed
	} {
		voiceTest(t, want, letter, func(f *voiceTalk) {
			if why == errVoiceDone {
				f.Event(drive.Event{Kind: drive.Done, Text: "It is sent"})
			}
			f.end(why)
			f.want("", want)
		})
	}
}

// quiet reports whether a reading waits.
func (f *voiceTalk) quiet() bool {
	f.driveVoice.mu.Lock()
	defer f.driveVoice.mu.Unlock()
	return f.reading != nil && f.reading.held
}

func TestPilotDriveVoiceUnclear(t *testing.T) {
	over := func(f *voiceTalk, after time.Duration, text string) { // AFK's voice, whatever it says
		f.t.Helper()
		time.Sleep(after)
		f.Onset()
		f.Final(text)
		time.Sleep(voiceWait + 700*time.Millisecond) // it asks for a second
		if f.mu.Lock(); f.held == 0 || len(f.did) > 0 {
			f.t.Error("the hands don't wait", f.did)
		}
		f.mu.Unlock()
	}
	news := func(f *voiceTalk) { f.Event(drive.Event{Kind: drive.Say, Text: "This is long."}) }
	asked := "This is long....|" + sayUnsure
	for _, text := range []string{"up", "Oh.", "uh", "okay"} {
		voiceTest(t, text+", and then nothing", letter, func(f *voiceTalk) {
			news(f)
			over(f, 700*time.Millisecond, text) // sooner it would be an echo
			f.want("", asked)
			f.hear("yes") // too late to mean that
			f.want("", "")
		})
	}
	for _, tc := range [][3]string{{"yes", "stop", sayStopped}, {"yeah", "stop", sayStopped}, {"stop", "stop", sayStopped}, {"use the blue one", "say use the blue one", ""}, {"use blue", "say use blue", ""}, {"no", "", ""}} {
		voiceTest(t, "then "+tc[0], letter, func(f *voiceTalk) {
			news(f)
			over(f, 700*time.Millisecond, "oh")
			f.hear(tc[0])
			f.want(tc[1], strings.TrimSuffix(asked+"|"+tc[2], "|"))
		})
		voiceTest(t, "over a question, then "+tc[0], letter, func(f *voiceTalk) {
			f.confirm(7)
			over(f, 200*time.Millisecond, "war key") // like an echo
			f.hear(tc[0])
			f.want(tc[1], theQuestion+"...|"+sayUnsure+map[bool]string{true: "|" + theQuestion, false: strings.TrimSuffix("|"+tc[2], "|")}[tc[0] == "no"])
		})
	}
	voiceTest(t, "its echo is no answer", letter, func(f *voiceTalk) {
		news(f)
		time.Sleep(200 * time.Millisecond)
		f.Onset()
		f.Final("war key")
		over(f, 200*time.Millisecond, sayUnsure)
		f.want("", asked)
	})
	voiceTest(t, "the question comes again after it", letter, func(f *voiceTalk) {
		for range voiceAsks { // the last time it is not asked aloud
			f.confirm(7)
			over(f, 700*time.Millisecond, "oh")
			f.want("", theQuestion+"...|"+sayUnsure+"|"+theQuestion)
		}
		f.confirm(7)
		time.Sleep(700 * time.Millisecond)
		f.hear("oh")
		f.want("", theQuestion)
		f.hear("yes")
		f.want("approve 7 true", "")
	})
	voiceTest(t, "a late yes to it does no step", letter, func(f *voiceTalk) {
		f.confirm(7)
		f.got()
		f.hear("Jess.")                    // now the question would be short
		time.Sleep(700 * time.Millisecond) // over that
		f.hear("up")
		time.Sleep(voiceWait + 1200*time.Millisecond)
		f.hear("yes") // over the whole question
		if did, said := f.got(); strings.Contains(did, "true") || !strings.Contains(said, sayUnsure+"|"+theQuestion) {
			t.Error(did, said)
		}
	})
	voiceTest(t, "the task is done before the answer", letter, func(f *voiceTalk) {
		news(f)
		time.Sleep(700 * time.Millisecond)
		f.hear("oh")
		f.Event(drive.Event{Kind: drive.Done, Text: "It is sent"})
		f.end(errVoiceDone)
		if _, said := f.got(); !strings.HasSuffix(said, "|"+sayClaim+"It is sent."+sayCheck+sayUnchanged) || f.State().Notice != "" {
			t.Error(said, f.State())
		}
	})
	for _, text := range []string{"yes", "yeah", "no"} {
		voiceTest(t, "too soon to answer it: "+text, letter, func(f *voiceTalk) {
			f.confirm(7)
			time.Sleep(700 * time.Millisecond)
			f.hear("oh")
			time.Sleep(20 * time.Millisecond)
			f.hear(text)
			f.Onset()
			time.Sleep(1400 * time.Millisecond)
			f.Final("")
			f.JoinedOnset() // it still is that sound
			f.Final(text)
			if f.driveVoice.mu.Lock(); !f.unsure {
				t.Error("it no longer asks")
			}
			f.driveVoice.mu.Unlock()
			time.Sleep(voiceWait)
			f.want("", theQuestion+"...|"+sayUnsure+"|"+theQuestion)
		})
	}
	voiceTest(t, "noise without end", letter, func(f *voiceTalk) {
		f.confirm(7)
		time.Sleep(700 * time.Millisecond)
		f.hear("oh")
		for range 6 { // 18 seconds
			time.Sleep(2900 * time.Millisecond)
			f.Onset()
			time.Sleep(100 * time.Millisecond)
			f.Final("")
		}
		time.Sleep(2100 * time.Millisecond)
		if f.mu.Lock(); f.held != 0 {
			t.Error("the hands still wait")
		}
		f.mu.Unlock()
		if _, said := f.got(); !strings.Contains(said, sayUnsure+"|"+theQuestion) {
			t.Error(said)
		}
	})
	voiceTest(t, "the task ends", letter, func(f *voiceTalk) {
		news(f)
		over(f, 700*time.Millisecond, "oh")
		if f.end(drive.ErrTurns); f.unsure {
			t.Error("it asks about nothing")
		}
		f.want("", asked+"|"+sayUnfinish+driveWhy(drive.ErrTurns))
	})
}

// On loudspeakers AFK hears itself from the start of a reading.
func TestPilotDriveVoiceLoudspeakers(t *testing.T) {
	asked := func(f *voiceTalk) {
		f.confirm(7)
		time.Sleep(200 * time.Millisecond)
		f.Onset()
	}
	voiceTest(t, "it doesn't go quiet for its echo", letter, func(f *voiceTalk) {
		asked(f)
		if f.Partial("i need your permis"); f.quiet() || !strings.HasSuffix(f.State().Notice, showLoud) {
			t.Error("the echo made it wait, or nothing tells", f.State())
		}
		time.Sleep(time.Second)
		f.Final(theQuestion)
		f.want("", theQuestion)
		f.hear("yes")
		f.want("approve 7 true", "")
	})
	voiceTest(t, "a piece of its own words", letter, func(f *voiceTalk) {
		asked(f)
		f.Final("r permissi")
		f.want("", theQuestion)
	})
	for _, answer := range []string{" Yes.", " No.", " No. Yes."} { // it is only shown that this doesn't count
		voiceTest(t, "quicker than the end of the echo:"+answer, letter, func(f *voiceTalk) {
			asked(f)
			time.Sleep(time.Second)
			f.Final(theQuestion + answer)
			f.want("", theQuestion)
		})
	}
	voiceTest(t, "a second word that is not understood", letter, func(f *voiceTalk) {
		f.speak = func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() }
		asked(f)
		f.Partial("banana melon cherry")
		f.Final("")
		time.Sleep(voiceTurn - 500*time.Millisecond)
		f.Onset()
		f.Final("")
		if time.Sleep(voiceTurn - 100*time.Millisecond); !f.quiet() {
			t.Error("the first pause ended the second")
		}
		if time.Sleep(200 * time.Millisecond); f.quiet() {
			t.Error("AFK stays quiet")
		}
	})
	voiceTest(t, "somebody talks over it", letter, func(f *voiceTalk) {
		asked(f)
		f.Partial("i need your perstop first")
		time.Sleep(time.Second)
		f.Final("i need your perstop first")
		time.Sleep(voiceTurn - 100*time.Millisecond)
		if f.mu.Lock(); f.held == 0 || len(f.said) > 1 { // the goal was read before
			t.Error("it doesn't wait for them", f.held, f.said)
		}
		f.mu.Unlock()
		f.want("", theQuestion)
		asked(f)
		f.Partial("i need your perstop first")
		f.Final("i need your perstop first")
		time.Sleep(time.Second)
		f.hear("use blue instead") // AFK is quiet, so this is no piece of an echo
		f.want("say use blue instead", theQuestion+"...")
	})
	// What was recognized as a Stop is never a piece of an echo.
	for _, text := range []string{"stop", "please stop", "wait", "war stop"} {
		voiceTest(t, text, letter, func(f *voiceTalk) {
			asked(f)
			f.Final(text)
			f.want("stop", theQuestion+"...|"+sayStopped)
		})
	}
	voiceTest(t, "an interim stop", letter, func(f *voiceTalk) {
		asked(f)
		f.Partial("stop")
		synctest.Wait()
		if f.did[len(f.did)-1] != "stop" {
			t.Error("it waits for the end of the sound", f.did)
		}
		f.Final("stop")
		f.want("stop", theQuestion+"...|"+sayStopped)
	})
	voiceTest(t, "no", letter, func(f *voiceTalk) {
		asked(f)
		f.Final("no")
		f.want("approve 7 false", theQuestion+"...")
	})
	voiceTest(t, "a long text with every fifth word misheard", letter, func(f *voiceTalk) {
		f.speak = func(ctx context.Context, text string) error { // for 40 s, whatever it is
			for range 400 {
				if err := turn.Wait(ctx); err != nil {
					return err
				}
				time.Sleep(100 * time.Millisecond)
			}
			f.read(text)
			return nil
		}
		waits := func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.held > 0 }
		const text = "Here are the names of all the people who wrote a letter to you this week."
		f.Event(drive.Event{Kind: drive.Say, Text: text})
		began, sounds := time.Now(), 0
		for time.Sleep(200 * time.Millisecond); f.State().Speaking; time.Sleep(200 * time.Millisecond) {
			f.Onset()
			f.Partial("here are the names off all")
			since := time.Now()
			for ; !f.quiet() && f.State().Speaking && (sounds != 3 || time.Since(since) < 5*time.Second); time.Sleep(100 * time.Millisecond) {
			}
			if sounds++; time.Since(since) > voiceBreath+time.Second {
				t.Error("one sound for", time.Since(since))
			}
			f.Final([]string{"here are the names off all the people who rode a letter", "hear are the names off old people who rode"}[sounds%2])
			for wait := true; wait; wait = f.quiet() {
				if time.Sleep(10 * time.Millisecond); f.State().Speaking && !waits() { // also between two texts
					t.Fatal("the hands go on")
				}
				time.Sleep(90 * time.Millisecond)
			}
		}
		if took := time.Since(began); took > 100*time.Second || sounds < 5 || sounds > 12 { // for two texts
			t.Error("it took", took, "with", sounds, "sounds")
		}
		f.want("", text+"|"+sayAgain) // aloud only once
	})
	voiceTest(t, "a long text with one sound at its beginning", letter, func(f *voiceTalk) {
		f.speak = func(ctx context.Context, text string) error {
			time.Sleep(voiceLost + 10*time.Second)
			f.read(text)
			return ctx.Err()
		}
		const text = "Here are the names of all the people who wrote a letter to you this week."
		f.Event(drive.Event{Kind: drive.Say, Text: text})
		time.Sleep(200 * time.Millisecond)
		f.Onset()
		time.Sleep(time.Second)
		f.Final("here are the names")
		synctest.Wait()
		if f.mu.Lock(); f.held != 1 {
			t.Error("the hands go on while AFK reads on loudspeakers", f.held)
		}
		f.mu.Unlock()
		time.Sleep(2 * (voiceLost + 10*time.Second)) // the goal was read before
		f.want("", text)
	})
	voiceTest(t, "a correction with words of the text, on a headset", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Say, Text: "I read the first one now."})
		time.Sleep(200 * time.Millisecond)
		f.hear("use the blue one")
		f.want("", "I read the first one now.|"+sayAgain)
	})
}

// Loudspeakers that play late, as wireless ones do. AFK notices the echo after voiceEcho.
func TestPilotDriveVoiceLateLoudspeakers(t *testing.T) {
	const after = voiceEcho + 100*time.Millisecond
	// sound begins one while AFK asks, and reports whether AFK goes quiet for it.
	sound := func(f *voiceTalk, after time.Duration) bool {
		f.confirm(7)
		time.Sleep(after)
		f.Onset()
		return f.quiet()
	}
	learn := func(f *voiceTalk, after time.Duration, words string) {
		f.speak = func(ctx context.Context, text string) error { // for 3 s
			_, _ = f.aloud(ctx, ""), f.aloud(ctx, "")
			return f.aloud(ctx, text)
		}
		if !sound(f, after) {
			t.Error("AFK knows of loudspeakers already")
		}
		time.Sleep(time.Second)
		f.Final(words)
		time.Sleep(10 * time.Second) // until all is read
	}
	voiceTest(t, "it learns from its echo", letter, func(f *voiceTalk) {
		learn(f, after, "i need your permis")
		if sound(f, after) {
			t.Error("it goes quiet for its echo")
		}
		f.Final("r permissi")
		if did, said := f.got(); did != "" || !strings.HasSuffix(said, theQuestion) || strings.Contains(said, sayUnsure) {
			t.Error(did, said)
		}
		f.hear("yes")
		f.want("approve 7 true", "")
	})
	for _, text := range []string{"stop", "no"} {
		voiceTest(t, "and still hears "+text, letter, func(f *voiceTalk) {
			learn(f, after, "i need your permis")
			sound(f, after)
			f.got()
			f.Final(text)
			if did, _ := f.got(); did != map[string]string{"stop": "stop", "no": "approve 7 false"}[text] {
				t.Error(did)
			}
		})
	}
	for name, one := range map[string]struct {
		after time.Duration
		words string
	}{
		"two words":                      {after, "i need"},
		"a correction with AFK's words":  {after, "i need your letter first"},
		"a person who repeats the words": {voiceSoon + 100*time.Millisecond, "i need your permission"},
	} {
		voiceTest(t, "not from "+name, letter, func(f *voiceTalk) {
			learn(f, one.after, one.words)
			if !sound(f, after) {
				t.Error("it takes a headset for loudspeakers")
			}
		})
	}
	// Words 0.7 s into the news of a task, or into the goal, others into a question after that, and then a yes.
	const news = "Don't send the red letter, I said."
	for _, one := range []struct{ goal, first, then, did string }{
		{letter, "working on it now", "do not send that one", "say do not send that one"}, // from the text before
		{letter, "don t send the red", "do not send that one", "approve 7 false"},
		{letter, "don t send the red", "not that", "approve 7 false"},
		{letter, "don t send the red", "not be possible to ta", "approve 7 true"}, // the echo
		{letter, "don t send the red", "don t send the red let", "approve 7 true"},
		{letter, "don t send the red", "yes or no", "approve 7 true"},
		{letter, "don t send the red", "no no no", "approve 7 false"},
		{letter, "don t send the red", "not the letter", "approve 7 false"},
		{letter, "don t send the red", "please don t send it", "approve 7 false"},
		{letter, "working on it now", "no no no", "approve 7 false"},
		{letter, "working on it now", "not the letter", "approve 7 false"},
		{letter, "working on it now", "please don t send it", "say please don t send it"},
		{"", "write to anna", "you should write to tom", ""},
		{"", "open the mail", "you should write to tom", ""},
		{"", "you said open the", "you should write to tom", ""},
		{"", "you said open the", "don t open the mail", ""},
	} {
		voiceTest(t, one.first+", "+one.then, one.goal, func(f *voiceTalk) {
			f.speak = func(ctx context.Context, text string) error { return errors.Join(f.aloud(ctx, ""), f.aloud(ctx, text)) }
			steps := []func(){func() { f.Event(drive.Event{Kind: drive.Say, Text: news}) }, func() { f.confirm(7) }}
			if one.goal == "" { // the yes has it read again
				steps = []func(){func() { f.hear("Open the mail and write to Anna.") }, func() { f.hear("Yes.") }}
			}
			for i, words := range []string{one.first, one.then} {
				f.got()
				steps[i]()
				time.Sleep(after)
				f.onset(i == 0 && strings.HasPrefix(one.first, "open")) // a breath after the goal
				f.Final(words)
				time.Sleep(5 * time.Second)
			}
			f.hear("Yes.")
			if did, _ := f.got(); did != one.did {
				t.Error(one, did)
			}
		})
	}
	voiceTest(t, "and forgets it after a reading without one", letter, func(f *voiceTalk) {
		learn(f, after, "i need your permis")
		f.Event(drive.Event{Kind: drive.Say, Text: "I read the first one now."})
		f.got()
		if !sound(f, after) {
			t.Error("it still talks over a person with a headset")
		}
	})
	voiceTest(t, "or when the first sound comes late", letter, func(f *voiceTalk) {
		learn(f, after, "i need your permis")
		if !sound(f, voiceSoon+100*time.Millisecond) {
			t.Error("it still talks over a person with a headset")
		}
	})
}

// The echo of a long reading is heard at its beginning, and then there is a sound of
// 29 s whose words take another 10.
func TestPilotDriveVoiceSlowWords(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, _, _ := newFakeDrive(t, nil)
		v := newDriveVoice(d, func(ctx context.Context, _ string) error {
			for range 600 {
				if err := turn.Wait(ctx); err != nil {
					return err
				}
				time.Sleep(100 * time.Millisecond)
			}
			return nil
		})
		go v.Run(t.Context())
		go func() { _ = v.Do(t.Context(), letter) }()
		wait := func() bool { d.hands.mu.Lock(); defer d.hands.mu.Unlock(); return d.hands.floor.sounds > 0 }
		during := func(length time.Duration) {
			for end := time.Now().Add(length); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if !wait() {
					t.Fatal("the hands go on, with", time.Until(end), "to go")
				}
			}
		}
		synctest.Wait()
		v.Event(drive.Event{Kind: drive.Say, Text: "Here are the names of all the people who wrote."})
		time.Sleep(200 * time.Millisecond)
		v.Onset()
		time.Sleep(time.Second)
		v.Final("here are the names")
		during(25 * time.Second)
		v.Onset()
		during(39 * time.Second)
		v.Final("of all the people who wrote")
		for v.State().Speaking {
			during(50 * time.Millisecond)
		}
		if synctest.Wait(); wait() {
			t.Error("the hands never go on")
		}
	})
}

func TestPilotDriveVoiceMicrophone(t *testing.T) {
	voiceTest(t, "fails in silence", letter, func(f *voiceTalk) {
		runs := 0
		f.Listen(t.Context(), func(context.Context) error { runs++; f.driveVoice.Stop(); return errNativeMicChanged })
		f.want("", sayDeaf+sentence(errNativeMicChanged.Error()))
		if s := f.State(); runs != 1 || f.running() == 0 || s.Mic != errNativeMicChanged.Error() || !strings.HasPrefix(s.Notice, sayDeaf) {
			t.Error(runs, s)
		}
	})
	voiceTest(t, "fails in the middle of a sound", letter, func(f *voiceTalk) {
		f.Onset()
		f.Listen(t.Context(), func(context.Context) error { f.driveVoice.Stop(); return errNativeMicEnded })
		did, said := f.got() // in one text or in two
		if want := sayMissed + " " + sayDeaf + sentence(errNativeMicEnded.Error()); did != "stop" || strings.ReplaceAll(said, "|", " ") != want {
			t.Errorf("%q %q", did, said)
		}
	})
	voiceTest(t, "loses the words of a sound", letter, func(f *voiceTalk) {
		f.Onset()
		f.Onset()
		f.Final("and make it blue") // may be the rest of a sentence
		f.want("stop", sayMissed)
		f.goal("open the mail")
		f.want("do open the mail", sayWorkingOn)
	})
	voiceTest(t, "loses the rest of a Stop", letter, func(f *voiceTalk) {
		f.Onset()
		f.Partial("stop that and")
		f.Onset()
		f.Final("open the mail")
		f.want("stop", sayStopped+" "+sayMissedOne)
	})
	voiceTest(t, "works again", letter, func(f *voiceTalk) {
		f.Listen(t.Context(), func(context.Context) error { return errNativeMicEnded })
		f.Listen(t.Context(), func(context.Context) error {
			if mic := f.State().Mic; mic != "" {
				t.Error("still shows", mic)
			}
			return nil
		})
	})
}

// What a front end shows must not change a picture, and nothing heard may stay.
func TestPilotDriveVoiceState(t *testing.T) {
	voiceTest(t, "", letter, func(f *voiceTalk) {
		f.confirm(7)
		f.got()
		for _, step := range []func(){func() {}, f.Onset, func() { f.Partial("yes") }, func() { f.Final("yes") }, func() { f.got() }} {
			if step(); f.State().Still {
				t.Error("may not show the question", f.State())
			}
		}
		for _, one := range []struct {
			kind  string
			still bool
		}{{drive.Looking, true}, {"checking", true}, {drive.Acting, true}, {drive.Action, false}, {drive.Looking, true}, {drive.Waiting, false}, {drive.Looking, true}, {drive.Thinking, false}} {
			if f.Event(drive.Event{Kind: one.kind}); f.State().Still != one.still {
				t.Error(one.kind, f.State())
			}
		}
		if s := f.State(); s != (voiceState{Notice: s.Notice}) || strings.Contains(s.Notice, "yes") {
			t.Error(s)
		}
	})
}

// The question stays open through what is no answer and no step.
func TestPilotDriveVoiceOtherEvents(t *testing.T) {
	voiceTest(t, "", letter, func(f *voiceTalk) {
		f.confirm(7)
		time.Sleep(500 * time.Millisecond)
		f.Event(drive.Event{Kind: "checking", Text: "a second look"})
		f.Event(drive.Event{Kind: drive.Waiting})
		f.want("", theQuestion)
		f.hear("yes")
		f.want("approve 7 true", "")
		f.Event(drive.Event{Kind: drive.Held, Text: "Something on the screen changed after you were asked, so AFK did not do that step"})
		f.Event(drive.Event{Kind: drive.Looking})
		f.Event(drive.Event{Kind: drive.Say, Text: "I look again."})
		f.want("", sayHeld+"Something on the screen changed after you were asked.|I look again.")
		f.Event(drive.Event{Kind: drive.Held, Text: "You said yes, but that step did not work, or only in part"})
		f.want("", "You said yes, but that step did not work, or only in part.")
		f.Event(drive.Event{Kind: drive.Held, Text: "You clicked Cancel"})
		f.want("", sayHeld+sayHeldWhy)
	})
	// With the real loop, a sound right after the yes.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var v *driveVoice
		d, desk, _ := newFakeDrive(t, func(_ *pilotDrive, e drive.Event) { v.Event(e) },
			"click 5 5 \"the form\"", "confirm \"send it\"\npress enter at 5 5 \"sends it\"", "HOLD")
		f := &voiceTalk{t: t}
		v = newDriveVoice(d, f.aloud)
		f.driveVoice = v
		go v.Run(ctx)
		go func() { _ = v.Do(ctx, letter) }()
		f.got()
		v.Onset()
		v.Final("Yes.")
		v.Onset()
		time.Sleep(time.Second)
		v.Final("")
		if _, said := f.got(); !strings.HasPrefix(said, sayHeld) {
			t.Error(said)
		}
		if _, _, app, _ := desk.state(); app != "" {
			t.Error("the step was done", app)
		}
	})
}

// A Stop at an open question, the next goal and another Stop, all before the first
// task has let go.
func TestPilotDriveVoiceStillEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &slowDrive{gate: make(chan struct{})}
		v := newDriveVoice(s, nil)
		go func() { _ = v.Do(t.Context(), letter) }()
		synctest.Wait()
		say := func(text string) { v.Onset(); v.Final(text) }
		v.Event(drive.Event{Kind: drive.Confirm, ID: 1, Text: "send it"})
		say("stop")
		say("open the mail")
		v.Event(drive.Event{Kind: drive.Confirm, ID: 2, Text: "send it"}) // of the first one still
		say("stop")
		close(s.gate)
		synctest.Wait()
		if v.State().Still || v.running() != 0 {
			t.Error(v.State(), v.running())
		}
	})
}

// Whoever says Stop again, or just as the task ends, wants no new task.
func TestPilotDriveVoiceStopsAgain(t *testing.T) {
	for i, text := range []string{"Stop!", "I said stop!", "I told you to stop!", "You need to stop.", "I said to stop", "Why don't you stop?", "AFK, stop.",
		"Let's stop here.", "Cancel the whole thing", "Cancel all of it.", "Don't do anything else", "Quit messing around", "It has to stop.", "Everything must stop", "Stop doing anything", "Stop the whole thing."} {
		for name, end := range map[string]func(f *voiceTalk){
			"a spoken Stop": func(f *voiceTalk) { f.hear("Stop!") },
			"a typed Stop":  func(f *voiceTalk) { f.StopTask() },
			"its end":       func(f *voiceTalk) { f.end(errVoiceDone) },
			"a failure":     func(f *voiceTalk) { f.end(drive.ErrTurns) },
		} {
			voiceTest(t, text+" after "+name, letter, func(f *voiceTalk) {
				end(f)
				time.Sleep(time.Duration(i) * 400 * time.Millisecond)
				f.did = nil
				f.hear(text)
				if did, said := f.got(); did != "" || !strings.HasSuffix(said, sayNothing) {
					t.Errorf("%q %q", did, said)
				}
				f.goal("Find the bus stop")
				f.want("do Find the bus stop", sayWorkingOn)
			})
		}
	}
	voiceTest(t, "it began in time", letter, func(f *voiceTalk) {
		f.hear("stop")
		time.Sleep(9 * time.Second)
		f.Onset()
		time.Sleep(2 * time.Second)
		f.Final("Stop the music")
		f.want("stop", sayStopped+"|"+sayNothing)
		f.goal("Stop the music") // a goal again
		f.want("do Stop the music", sayWorkingOn)
	})
}

// slowDrive is a session that only notes the order of what it is told.
type slowDrive struct {
	voiceTalk
	gate chan struct{}
}

func (s *slowDrive) Sound() func() { s.note("hold"); return func() { s.note("let go") } }
func (s *slowDrive) Stop() bool    { return s.note("stop") }
func (s *slowDrive) Do(ctx context.Context, _ string) error {
	<-ctx.Done()
	<-s.gate
	return drive.ErrStopped
}

func TestPilotDriveVoiceStopsBeforeTheHandsGoOn(t *testing.T) {
	for name, do := range map[string]func(v *driveVoice){
		"final words":  func(v *driveVoice) { v.Final("never mind") },
		"lost sound":   func(v *driveVoice) { v.Stop() },
		"interim word": func(v *driveVoice) { v.Partial("stop"); v.Final("stop") },
	} {
		synctest.Test(t, func(t *testing.T) {
			s := &slowDrive{gate: make(chan struct{})}
			close(s.gate)
			v := newDriveVoice(s, nil)
			go func() { _ = v.Do(t.Context(), letter) }()
			synctest.Wait()
			v.Onset()
			if do(v); strings.Join(s.did[:3], ",") != "hold,stop,let go" {
				t.Error(name, s.did)
			}
			synctest.Wait()
		})
	}
}

func TestPilotDriveVoiceShortAnswers(t *testing.T) {
	const colours = "Should it be the red one or the blue one?"
	ask := func(f *voiceTalk, wait time.Duration) {
		f.Event(drive.Event{Kind: drive.Ask, ID: 4, Text: colours})
		time.Sleep(wait)
	}
	for _, text := range []string{"Blue.", "The blue one.", "red one"} {
		voiceTest(t, text, letter, func(f *voiceTalk) {
			for range 3 {
				ask(f, 1500*time.Millisecond)
				f.hear(text)
				f.want("answer 4 "+text, colours)
			}
		})
	}
	// What may be its own voice is not an answer, but the person can see that.
	for text, wait := range map[string]time.Duration{"blue": 500 * time.Millisecond, "red": time.Second + voiceGap/2, "red one or the blue one": 1500 * time.Millisecond} {
		voiceTest(t, "not "+text, letter, func(f *voiceTalk) {
			ask(f, wait)
			f.hear(text)
			if did, _ := f.got(); did != "" || !strings.HasPrefix(f.State().Notice, sayAgain) {
				t.Error(did, f.State().Notice)
			}
		})
	}
	voiceTest(t, "a longer one is told aloud, but once", letter, func(f *voiceTalk) {
		const letters = "Is it the letter from last week or the one from today?"
		f.Event(drive.Event{Kind: drive.Ask, ID: 4, Text: letters})
		time.Sleep(1500 * time.Millisecond)
		f.hear("the letter from last week")
		time.Sleep(500 * time.Millisecond)
		f.hear("may have been my own voice") // the echo of that
		f.want("", letters+"|"+sayAgain)
		f.hear("the letter from last week")
		f.want("answer 4 the letter from last week", "")
	})
	// A question that needs a yes is no easier.
	voiceTest(t, "a step", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Confirm, ID: 7, Text: "Press yes"})
		time.Sleep(1500 * time.Millisecond)
		if f.hear("yes"); f.ask == nil {
			t.Error("its own voice agreed")
		}
	})
}

func TestPilotDriveVoiceIsQuiet(t *testing.T) {
	again := func(f *voiceTalk, hear func(), want string) {
		t.Helper()
		hear()
		f.want("", want)
		hear()
		hear()
		if f.want("", ""); f.State().Notice != want {
			t.Error(f.State().Notice)
		}
		f.goal("open the mail") // words that were understood
		f.StopTask()
		f.got()
		hear()
		f.want("", want)
	}
	voiceTest(t, "music", "", func(f *voiceTalk) {
		again(f, func() { f.Onset(); time.Sleep(30 * time.Second); f.driveVoice.Stop(); f.driveVoice.Final("") }, sayMissedOne)
	})
	voiceTest(t, "television", "", func(f *voiceTalk) { again(f, func() { f.hear("Stop.") }, sayNothing) })
	voiceTest(t, "praise", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Say, Text: "It is blue now."})
		time.Sleep(500 * time.Millisecond)
		f.hear("That looks good.")
		f.want("", "It is blue now.")
		f.end(errVoiceDone)
		f.hear("Great!")
		f.want("", "")
	})
}

// Whatever part of a text comes back, it does not stop the task.
func TestPilotDriveVoiceDoesNotStopItself(t *testing.T) {
	voiceTest(t, "a step", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Confirm, ID: 7, Text: "Cancel the subscription"})
		f.want("", sayTypeYes)
	})
	for _, kind := range []string{drive.Ask, drive.Say, drive.Done, drive.Confirm} {
		for _, text := range []string{"Wait for the bus stop", "I pressed Cancel"} {
			said := newsWords(drive.Event{Kind: kind, Text: text})
			if kind == drive.Ask || kind == drive.Confirm {
				said, _ = questionWords(drive.Event{Kind: kind, Text: text})
			}
			words := strings.Fields(said)
			for i := range words {
				for n := i + 1; n <= len(words); n++ {
					var e live.Echo
					e.Begin(said)
					e.Onset()
					if part := strings.Join(words[i:n], " "); e.Stops(part, true, true) || e.Stops(part, false, true) {
						t.Fatalf("%q would stop itself with %q", said, part)
					}
				}
			}
		}
	}
}

// The same with the real session and loop.
func TestPilotDriveVoiceWithASession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var v *driveVoice
		d, desk, link := newFakeDrive(t, func(_ *pilotDrive, e drive.Event) { v.Event(e) },
			"click 5 5 \"the form\"", "confirm \"send it\"\npress enter at 5 5 \"sends it\"", "HOLD", `ask "Which printer?"`)
		f := &voiceTalk{t: t}
		v = newDriveVoice(d, f.aloud)
		f.driveVoice = v
		go v.Run(ctx)
		var err error
		go func() { err = v.Do(ctx, letter) }()
		f.want("", sayPermit+"send it."+sayPermitEnd)
		f.hear("Yes.")
		f.got()
		if _, _, app, _ := desk.state(); app != "<enter>" {
			t.Error("the app got", app)
		}
		f.hear("and print it")
		f.got()
		if turns := link.seen(); !strings.Contains(turns[len(turns)-1].Goal, "Correction from the person: and print it") {
			t.Error(turns[len(turns)-1].Goal)
		}
		f.Onset()
		f.Partial("stop")
		if f.got(); !errors.Is(err, drive.ErrStopped) {
			t.Error(err)
		}
	})
}
