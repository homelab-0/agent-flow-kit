package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// voiceTalk is a driveVoice between a session and a reader that are both fake.
// Every text takes a second to read.
type voiceTalk struct {
	*driveVoice
	t *testing.T

	mu     sync.Mutex
	did    []string // by the session
	said   []string // all of it aloud, or as far as it came with "..."
	held   int
	spoken int
	refuse bool // whatever the session is told is too late
	finish context.CancelCauseFunc
}

func (f *voiceTalk) note(what string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, what)
	return !f.refuse
}
func (f *voiceTalk) Say(s string) bool            { return f.note("say " + s) }
func (f *voiceTalk) Answer(id int, s string) bool { return f.note(fmt.Sprint("answer ", id, " ", s)) }
func (f *voiceTalk) Approve(id int, yes bool) bool {
	return f.note(fmt.Sprint("approve ", id, " ", yes))
}
func (f *voiceTalk) Sound() func() {
	add := func(n int) { f.mu.Lock(); f.held += n; f.mu.Unlock() }
	add(1)
	return func() { add(-1) }
}
func (f *voiceTalk) Spoken()       { f.mu.Lock(); f.spoken++; f.mu.Unlock() }
func (f *voiceTalk) end(why error) { f.finish(why); synctest.Wait() }
func (f *voiceTalk) read(s string) { f.mu.Lock(); f.said = append(f.said, s); f.mu.Unlock() }
func (f *voiceTalk) Stop() bool    { f.note("stop"); f.finish(drive.ErrStopped); return true }
func (f *voiceTalk) Do(ctx context.Context, goal string) error {
	f.note("do " + goal)
	ctx, f.finish = context.WithCancelCause(ctx)
	<-ctx.Done()
	if why := context.Cause(ctx); why != errVoiceDone {
		return why
	}
	return nil
}

var errVoiceDone = errors.New("done")

func (f *voiceTalk) aloud(ctx context.Context, text string) error {
	for left := 10; left > 0; left-- {
		if err := turn.Wait(ctx); err != nil {
			f.read(text + "...")
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.read(text)
	return ctx.Err()
}

// got returns what was done and read since the last time, once all is quiet.
func (f *voiceTalk) got() (did, said string) {
	time.Sleep(5 * time.Second)
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	did, said = strings.Join(f.did, "|"), strings.Join(f.said, "|")
	f.did, f.said = nil, nil
	return did, said
}

func (f *voiceTalk) want(did, said string) {
	f.t.Helper()
	if gotDid, gotSaid := f.got(); gotDid != did || gotSaid != said {
		f.t.Errorf("did  %q\nwant %q\nsaid %q\nwant %q", gotDid, did, gotSaid, said)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held != 0 {
		f.t.Error("the hands still wait")
	}
}

// hear is a whole sound without interim words.
func (f *voiceTalk) hear(text string) {
	f.Onset()
	time.Sleep(time.Second)
	f.Final(text)
	synctest.Wait()
}

// goal is a spoken one, with a typed yes to it.
func (f *voiceTalk) goal(text string) {
	f.hear(text)
	f.got()
	f.Typed(true, time.Now())
	synctest.Wait()
}

// voiceTest runs do with a voice, and with a task that is under way if goal is set.
func voiceTest(t *testing.T, name, goal string, do func(f *voiceTalk)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := &voiceTalk{t: t, finish: func(error) {}}
			f.driveVoice = newDriveVoice(f, f.aloud)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go f.Run(ctx)
			go func() { // the front end
				for {
					select {
					case goal := <-f.Goals():
						_ = f.driveVoice.Do(ctx, goal)
					case <-ctx.Done():
						return
					}
				}
			}()
			if goal != "" {
				f.goal(goal)
				f.got()
			}
			do(f)
			cancel()
			time.Sleep(time.Second) // the reader looks at it only now and then
		})
	})
}

func (f *voiceTalk) confirm(id int) {
	f.Event(drive.Event{Kind: drive.Confirm, ID: id, Text: "Send the letter (this may not be possible to take back)", Line: `click 512 300 "Send"`})
}

const (
	theQuestion = sayPermit + "Send the letter (this may not be possible to take back)." + sayPermitEnd
	letter      = "write a letter"
)

func TestPilotDriveVoiceStops(t *testing.T) {
	stops := func(f *voiceTalk, text string) {
		f.Onset()
		f.Partial(text)
		synctest.Wait()
		f.mu.Lock()
		if len(f.did) != 1 || f.did[0] != "stop" {
			t.Errorf("%q: %q", text, f.did)
		}
		f.mu.Unlock()
		f.Partial(text + " and open the mail")
		f.Final(text + " and open the mail")
		if did, said := f.got(); did != "stop" || !strings.HasSuffix(said, sayStopped) {
			t.Errorf("%q: %q %q", text, did, said)
		}
		if f.goal("open the mail"); f.running() == 0 { // and then it can go on
			t.Error("no new task")
		}
	}
	for _, text := range []string{"stop", "Stop.", "no stop", "the other one stop", "stop doing that now", "cancel", "please stop it", "you need to stop", "I said to stop"} {
		voiceTest(t, "while it thinks: "+text, letter, func(f *voiceTalk) { stops(f, text) })
	}
	for _, text := range []string{"stop", "letter stop", "the stop button", "back cancel"} { // some may be an echo
		voiceTest(t, "while it speaks: "+text, letter, func(f *voiceTalk) {
			f.driveVoice.mu.Lock()
			f.news = "The stop button for the letter is at the back" // Event would not read that
			f.unlock()
			time.Sleep(500 * time.Millisecond)
			stops(f, text)
		})
	}
	for name, wait := range map[string]time.Duration{"reading a question": 500 * time.Millisecond, "a question is open": time.Minute} {
		voiceTest(t, "while "+name, letter, func(f *voiceTalk) {
			f.confirm(7)
			time.Sleep(wait)
			f.did = nil
			stops(f, "stop")
		})
	}
	for _, text := range []string{"Never mind.", "Wait a second.", "hold on"} {
		voiceTest(t, "final words only: "+text, letter, func(f *voiceTalk) { f.hear(text); f.want("stop", sayStopped) })
	}
	voiceTest(t, "wait, and what then", letter, func(f *voiceTalk) {
		f.Onset()
		f.Partial("Wait")
		f.Final("Wait, use the other one")
		f.want("say Wait, use the other one", "")
	})
}

// A Stop between the goal and the call of Do ends that task all the same.
func TestPilotDriveVoiceStopsBeforeTheTask(t *testing.T) {
	for _, taken := range []bool{false, true} {
		f := &voiceTalk{t: t, finish: func(error) {}}
		v := newDriveVoice(f, nil)
		f.driveVoice = v
		say := func(text string) { v.Onset(); v.Final(text) }
		say(letter)
		v.Typed(true, time.Now().Add(driveRead))
		if taken {
			<-v.Goals()
		}
		say("stop")
		if taken && !errors.Is(v.Do(t.Context(), letter), drive.ErrStopped) || len(v.Goals()) != 0 || slices.Contains(f.did, "do "+letter) {
			t.Error("it began", f.did)
		}
		say("open the mail")
		if v.Typed(true, time.Now().Add(driveRead)); len(v.Goals()) != 1 {
			t.Error("no next goal")
		}
	}
}

// A spoken goal starts only after a yes.
func TestPilotDriveVoiceOffer(t *testing.T) {
	offer := func(goal string) string { return "|" + sayOffer + goal + sayOfferEnd }
	for _, one := range []struct {
		after     time.Duration // AFK began to read it, for a second
		hears     string
		did, said string
	}{
		{4 * time.Second, "Yes.", "do Open the mail.", "|" + sayWorkingOn},
		{4 * time.Second, "No.", "", "|" + sayDropped},
		{4 * time.Second, "Stop.", "stop", "|" + sayDropped},
		{4 * time.Second, "Open the letters.|Yes.", "do Open the letters.", offer("Open the letters.") + "|" + sayWorkingOn},
		{4 * time.Second, "Jess|Jess", "", "|" + sayOnceMore + "|" + sayDropped},
		{4 * time.Second, "Thank you.|okay then|", "", "|" + sayOnceMore},
		{voiceOffer + 2*time.Second, "Yes.", "", ""},
		{1700 * time.Millisecond, "Open the mail now.|Yes.", "do Open the mail now.", offer("Open the mail now.") + "|" + sayWorkingOn}, // it was misheard
		{500 * time.Millisecond, "After two hours.", "", ""},                                                                            // such an echo would go on for ever
		{1500 * time.Millisecond, "Should I start?", "", "|" + sayAgain},
	} {
		voiceTest(t, one.hears, "", func(f *voiceTalk) {
			f.hear("Open the mail.")
			time.Sleep(one.after)
			for text := range strings.SplitSeq(one.hears, "|") {
				f.hear(text)
				time.Sleep(3 * time.Second)
			}
			f.want(one.did, offer("Open the mail.")[1:]+one.said)
		})
	}
	// Words into the reading of a goal, and whether a yes after them makes AFK read it again.
	for name, one := range map[string]struct {
		after time.Duration
		words string
		again bool
	}{
		"like it":                  {700 * time.Millisecond, "Open the red folder.", true},
		"like it, at once":         {100 * time.Millisecond, "Open the red folder.", true},
		"okay, at once":            {100 * time.Millisecond, "Okay, red one.", true},
		"right, at once":           {100 * time.Millisecond, "Right one please.", true},
		"other words":              {700 * time.Millisecond, "Is it raining there?", true},
		"right after it":           {1300 * time.Millisecond, "Open the red folder.", true},
		"its echo":                 {100 * time.Millisecond, "You said, open the bread folder. Shall nice start. Yes or no?", false},
		"its echo, really heard":   {100 * time.Millisecond, "You said, open the bread folder. Sure nice start, yes or no?", false},
		"with the goal misheard":   {100 * time.Millisecond, "You said, open the bed folder. Sure nice start, yes or no?", false},
		"its echo, badly heard":    {100 * time.Millisecond, "You can open the bed folder", true}, // or a correction
		"thanks, which is no goal": {700 * time.Millisecond, "Thank you.", false},
		"polite, into it":          {700 * time.Millisecond, "Open Firefox please.", true},
		"polite, after it":         {1900 * time.Millisecond, "Open Firefox please.", true},
		"okay":                     {1900 * time.Millisecond, "Okay red folder.", true},
		"right":                    {1900 * time.Millisecond, "The right folder.", true},
		"words that got lost":      {1900 * time.Millisecond, "", true},
		"a yes, not plain enough":  {1900 * time.Millisecond, "Okay, sure.", false},
	} {
		voiceTest(t, name, "", func(f *voiceTalk) {
			whole := sayOffer + "Open the bread folder." + sayOfferEnd
			f.hear("Open the bread folder.")
			time.Sleep(one.after)
			if one.words == "" {
				f.Onset()
				f.driveVoice.Stop()
			} else {
				f.hear(one.words)
			}
			if f.State().Offer != "Open the bread folder." {
				t.Error(f.State())
			}
			if _, said := f.got(); one.again && strings.Contains(said, sayOnceMore) {
				t.Error(said)
			}
			f.hear("Yes.")
			if !one.again {
				f.want("do Open the bread folder.", sayWorkingOn)
				return
			}
			if one.after == 100*time.Millisecond { // which may be its echo from loudspeakers
				whole = sayStart
			}
			f.want("", whole)
			f.hear("Yes.")
			f.want("do Open the bread folder.", sayWorkingOn)
		})
	}
	// A long goal on loudspeakers, as real speech programs heard AFK read it.
	for _, garbled := range []string{"The data making there in both places, but I'm really informed", "The beta mace in the other window and repeat."} {
		for _, twice := range []bool{false, true} {
			voiceTest(t, fmt.Sprint(garbled, twice), "", func(f *voiceTalk) {
				echo := func(words, of string) { time.Sleep(100 * time.Millisecond); f.hear(words); f.want("", of) }
				goal := "Add the number to the orders table of the database in the other window."
				f.hear(goal)
				time.Sleep(voiceEcho)
				f.hear("Art the dumb hungry") // so late that AFK can't tell yet that this is an echo
				echo(garbled, sayOffer+goal+sayOfferEnd)
				f.hear("Yes.")
				if !twice {
					echo("I heard something while I read. Should I start that. Yes or no?", sayStart)
					f.hear("Yes.")
					f.want("do "+goal, sayWorkingOn)
					return
				}
				echo(garbled, sayStart)
				f.hear("Yes.")
				echo("I can tell your voice for mine", sayTypeIt)
				for _, yes := range []string{"Yes.", "Jess"} {
					f.hear(yes)
					if did, _ := f.got(); did != "" || !strings.Contains(f.State().Notice, sayTypeIt) || f.State().Offer != goal {
						t.Error(yes, did, f.State())
					}
				}
				f.Typed(true, time.Now())
				f.want("do "+goal, sayWorkingOn)
			})
		}
	}
	voiceTest(t, "its own words, or theirs", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Say, Text: "I open the mail for you now."})
		time.Sleep(1500 * time.Millisecond)
		f.end(errVoiceDone)
		if f.hear("open the mail for you now"); f.State().Notice != sayAgain {
			t.Error(f.State())
		}
	})
}

func TestPilotDriveVoiceYes(t *testing.T) {
	for _, one := range []struct {
		name      string
		hear      func(f *voiceTalk)
		did, said string
	}{
		{"plain", func(f *voiceTalk) { f.hear("Yes.") }, "approve 7 true", ""},
		{"polite", func(f *voiceTalk) { f.hear("Yes, please") }, "approve 7 true", ""},
		{"no", func(f *voiceTalk) { f.hear("No, thanks.") }, "approve 7 false", ""},
		{"other words", func(f *voiceTalk) { f.hear("yes but change the date first") }, "say yes but change the date first", ""},
		{"not sure", func(f *voiceTalk) { f.hear("not sure") }, "say not sure", ""},
		{"misheard, then clear", func(f *voiceTalk) { f.hear("Jess"); time.Sleep(4 * time.Second); f.hear("yes") }, "approve 7 true", sayOnceMore},
		{"misheard twice", func(f *voiceTalk) { f.hear("Jess"); time.Sleep(4 * time.Second); f.hear("Jess") }, "approve 7 false", sayOnceMore + "|" + sayRefused},
		{"joined", func(f *voiceTalk) { f.Onset(); f.JoinedOnset(); f.Final("yes") }, "", sayOnceMore},
		{"more in interim words", func(f *voiceTalk) { f.Onset(); f.Partial("yes if you"); f.Final("yes") }, "", sayOnceMore},
		{"meant for another", func(f *voiceTalk) { f.hear("The other please."); time.Sleep(4 * time.Second); f.hear("yes") }, "", theQuestion + "|" + theQuestion},
		{"noise", func(f *voiceTalk) { f.hear(""); f.hear("um") }, "", ""},
		{"praise", func(f *voiceTalk) { f.hear("great") }, "", sayOnceMore},
		{"cut off", func(f *voiceTalk) { f.hear("Yes-") }, "", sayOnceMore},
		{"a question", func(f *voiceTalk) { f.hear("Yes?") }, "", sayOnceMore},
		{"interim words of a yes", func(f *voiceTalk) {
			f.Onset()
			f.Partial("Yes")
			f.Partial("Yes, go")
			f.Final("Yes, go ahead.")
		}, "approve 7 true", ""},
	} {
		voiceTest(t, one.name, letter, func(f *voiceTalk) {
			f.confirm(7)
			f.want("", theQuestion)
			one.hear(f)
			f.want(one.did, one.said)
		})
	}
	// Talk to somebody else is no yes, however often it is heard.
	for _, texts := range [][2]string{{"Okay.", "Yeah, sure."}, {"yeah", "yeah"}, {"Go ahead", "Go ahead"}, {"Yes,", "Yes,"}, {"yes yes", "do it"}} {
		voiceTest(t, "twice "+texts[1], letter, func(f *voiceTalk) {
			f.confirm(7)
			f.got()
			f.hear(texts[0])
			f.want("", sayOnceMore)
			f.hear(texts[1])
			f.want("approve 7 false", sayRefused)
		})
	}
	// Both questions end in "yes or no". A quick yes is no echo of that, the rest may be.
	for name, one := range map[string]struct {
		hear func(f *voiceTalk)
		did  string
	}{
		"yes":       {func(f *voiceTalk) { f.hear("Yes.") }, "approve 7 true"},
		"no":        {func(f *voiceTalk) { f.hear("no") }, "approve 7 false"},
		"yes or no": {func(f *voiceTalk) { f.hear("yes or no") }, ""},
		"or no":     {func(f *voiceTalk) { f.hear("or no") }, ""},
		"joined":    {func(f *voiceTalk) { f.JoinedOnset(); f.Final("yes") }, ""},
		"interim":   {func(f *voiceTalk) { f.Onset(); f.Partial("yes or"); f.Final("yes") }, ""},
	} {
		for _, again := range []bool{false, true} {
			voiceTest(t, "right after the question: "+name, letter, func(f *voiceTalk) {
				f.confirm(7)
				if again {
					f.got()
					f.hear("Jess")
				}
				time.Sleep(time.Second + voiceGap)
				one.hear(f)
				if did, _ := f.got(); did != one.did && !(again && did == "approve 7 false") {
					t.Errorf("%s, again %v: %q", name, again, did)
				}
			})
		}
	}
	voiceTest(t, "began too early", letter, func(f *voiceTalk) {
		f.confirm(7)
		time.Sleep(500 * time.Millisecond)
		f.Onset()
		time.Sleep(2 * time.Second)
		f.Final("yes")
		f.want("", theQuestion)
		// Too soon after the end is no better: it may have begun before.
		f.confirm(8)
		time.Sleep(time.Second + voiceGap/2)
		f.hear("yes")
		f.want("", theQuestion+"|"+sayOnceMore)
		f.confirm(9)
		time.Sleep(time.Second + voiceGap)
		f.hear("yes")
		f.want("approve 9 true", theQuestion)
	})
	voiceTest(t, "the next question", letter, func(f *voiceTalk) {
		f.confirm(7)
		f.got()
		f.Onset()
		f.Event(drive.Event{Kind: drive.Looking})
		f.Final("yes")
		f.want("", sayLate)
		f.confirm(8)
		f.got()
		f.Onset()
		f.Event(drive.Event{Kind: drive.Looking})
		f.confirm(9)
		f.Final("yes")
		f.want("", theQuestion)
		f.refuse = true // it ends at the same moment
		f.hear("yes")
		f.want("approve 9 true", sayLate)
	})
	voiceTest(t, "its own voice", letter, func(f *voiceTalk) {
		f.Event(drive.Event{Kind: drive.Confirm, ID: 7, Text: "Click yes"})
		time.Sleep(500 * time.Millisecond)
		f.hear("yes")
		f.want("", sayPermit+"Click yes."+sayPermitEnd)
		f.Event(drive.Event{Kind: drive.Confirm, ID: 8, Text: "Click yes"})
		time.Sleep(time.Second + voiceGap)
		f.hear("yes")
		f.want("", sayPermit+"Click yes."+sayPermitEnd+"|"+sayOnceMore)
	})
	for name, text := range map[string]string{"unfit": "Click 512, 300", "a new provider": "send pictures of your screen to cli with m2 · Elsewhere · cost: free\nWhy it changed: limit"} {
		voiceTest(t, name, letter, func(f *voiceTalk) {
			f.Event(drive.Event{Kind: pilotAllow, ID: -1, Text: text})
			f.got()
			f.hear("yes")
			if did, _ := f.got(); (did == "approve -1 true") != (name != "unfit") {
				t.Error(did)
			}
		})
	}
}

func TestPilotDriveVoiceLateWords(t *testing.T) {
	voiceTest(t, "words after the task ended", letter, func(f *voiceTalk) {
		f.Onset()
		f.end(errVoiceDone)
		f.Final("no the red one")
		f.want("", sayOver)
	})
}
