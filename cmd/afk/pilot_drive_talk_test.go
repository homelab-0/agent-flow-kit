package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// talkRun is a whole session with a voice, after the yes if that fits the screen.
func talkRun(t *testing.T, name string, plan drivePlan, script []string, do func(g *driveRig, f *soundTest)) {
	soundRun(t, name, func(f *soundTest) { // whose own voice is not used
		f.got()
		plan.sound = func(ctx context.Context) *pilotSound { f.sound = f.parts.find(ctx); return f.sound }
		g := newDriveRig(f.t, plan, script...)
		g.mu.Lock()
		g.w = 80
		g.mu.Unlock()
		g.see(driveStart, `Hears: the microphone "Desk headset"`, "say stop")
		if f.driveVoice = g.term.voice.Load(); len(f.opened) > 0 {
			t.Error("open before the yes")
		}
		g.key("yes\r")
		g.see("Microphone: listening. Ctrl+T in this window mutes it.")
		do(g, f)
		g.keys.Close()
		if err := g.over(); err != nil || f.freed != 2 || f.opened[len(f.opened)-1] != "closed" {
			t.Error("the microphone or a program is still there", err, f.freed, f.opened)
		}
	})
}

const talkSend = "confirm \"send\"\npress enter at 5 5 \"send\""

func TestPilotDriveTalk(t *testing.T) {
	talkRun(t, "all of it", drivePlan{}, []string{clickApp, talkSend, `ask "which"`, `done "sent"`}, func(g *driveRig, f *soundTest) {
		g.see("Say it or type it")
		f.goal("Write a mail.")
		g.see("AFK works on: Write a mail.", "yes for this: send")
		time.Sleep(5 * time.Second) // it is read aloud
		f.Onset()
		f.Partial("yes")
		g.see("Hears: yes")
		f.Final("Yes.")
		g.see("AFK asks: which")
		time.Sleep(5 * time.Second)
		g.now("the re") // too late
		f.hear("The blue one.")
		g.key("d one\r")
		g.see("AFK says it is done: sent", "say your goal › _")
		if _, _, app, _ := g.desk.state(); app != "<enter>" || !strings.Contains(strings.Join(g.frames(), ""), "refuse › yes") {
			t.Error("app got", app)
		}
		turns := g.link.seen()
		if last := turns[len(turns)-1].Goal; !strings.Contains(last, "answered: The blue one.") || strings.Contains(last, "red one") {
			t.Error(last)
		}
		time.Sleep(20 * time.Second)
		f.hear("And.") // as "end" is often heard
		f.hear("End.")
		if _, said := f.got(); !strings.Contains(said, sayPermit+"send."+sayPermitEnd) || !strings.HasSuffix(said, sayTypeEnd) || len(g.link.seen()) != 4 {
			t.Error(said, len(g.link.seen()))
		}
		g.key("end\r")
		g.ended <- g.over()
	})
	talkRun(t, "a spoken goal comes first", drivePlan{}, []string{clickApp, "HOLD"}, func(g *driveRig, f *soundTest) {
		g.key("write a le")
		f.hear("Read my mail.")
		time.Sleep(2 * time.Second)
		if f.hear("Yes."); len(g.link.seen()) > 0 {
			t.Error("a model has a picture already")
		}
		g.see("AFK works on: Read my mail.")
		g.key("tter\r")
		g.see("That line came too late", "Clicks")
		if n := len(g.link.seen()); n > 2 {
			t.Error("it was taken for a correction", n)
		}
		f.hear("Stop.")
		g.see("You stopped it", "What should AFK do?")
	})
	talkRun(t, "a typed yes after a spoken one", drivePlan{goal: "go"}, []string{clickApp, talkSend}, func(g *driveRig, f *soundTest) {
		g.see("yes for this: send")
		time.Sleep(5 * time.Second)
		g.now("ye")
		f.hear("Yes.")
		g.key("s\r")
		g.see("AFK says it is done")
		if _, _, app, _ := g.desk.state(); app != "<enter>" || !strings.Contains(strings.Join(g.frames(), ""), "Your yes came too late") {
			t.Error("app got", app)
		}
	})
	talkRun(t, "a typed no after a spoken yes", drivePlan{goal: "go"}, []string{clickApp, talkSend}, func(g *driveRig, f *soundTest) {
		g.see("yes for this: send")
		time.Sleep(5 * time.Second)
		g.now("n")
		f.hear("Yes.")
		g.key("o\r")
		g.see("AFK says it is done")
		if _, _, app, _ := g.desk.state(); app != "" {
			t.Error("app got", app)
		}
	})
	voiceTest(t, "a typed goal comes first", "", func(f *voiceTalk) {
		v := newDriveVoice(f, nil)
		v.Onset()
		v.Final("one")
		v.Typed(true, time.Now().Add(driveRead))
		go func() { _ = v.Do(f.t.Context(), "two") }()
		synctest.Wait()
		if s := v.State(); strings.Join(f.did, "|") != "do two" || s.Notice != sayLate || len(v.Goals()) != 0 {
			t.Error(f.did, s)
		}
		f.end(errVoiceDone)
	})
}

// Nothing is said yes to that is not whole on the screen, nor offered.
func TestPilotDriveTalkFits(t *testing.T) {
	talkRun(t, "", drivePlan{}, []string{clickApp, talkSend, clickApp, talkSend}, func(g *driveRig, f *soundTest) {
		high := func(h int) { g.mu.Lock(); defer g.mu.Unlock(); g.h = h }
		defer high(24)
		f.goal("Write a mail.")
		g.see("yes for this: send")
		time.Sleep(5 * time.Second)
		high(7) // after it was read aloud
		g.term.redraw(func() {})
		f.hear("Yes.")
		f.got()
		if _, _, app, _ := g.desk.state(); app != "" {
			t.Error("app got", app)
		}
		high(24)
		g.key("stop\r")
		g.see("You stopped it")
		high(7)
		time.Sleep(20 * time.Second)
		f.goal("Write a mail.")
		g.see("does not fit")
		time.Sleep(5 * time.Second)
		f.hear("Yes.")
		_, said := f.got()
		if _, _, app, _ := g.desk.state(); app != "" || !strings.Contains(said, sayTypeYes) {
			t.Error(app, said)
		}
	})
}

func TestPilotDriveTalkMute(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, `ask "which"`, talkSend}, func(g *driveRig, f *soundTest) {
		g.see("AFK asks: which")
		g.key("the \x14blue")
		g.see("Microphone: muted. Ctrl+T in this window turns it on.", "answer › the blue_")
		sent := g.term.d.hands.sending(false)
		g.now("\x14")
		synctest.Wait()
		sent(true) // so that key may have been AFK's own
		time.Sleep(time.Second)
		g.see("Microphone: muted.")
		g.now("\x14")
		g.see("Microphone: listening.")
		sent = g.term.d.hands.sending(false)
		g.now("\x14") // which is enough to mute
		g.see("Microphone: muted.")
		g.now("\x14")
		synctest.Wait()
		g.now("\x14") // they thought better of it
		sent(false)
		time.Sleep(time.Second)
		g.see("Microphone: muted.")
		g.key("\rthe blue\r") // with that key in it, the line doesn't count
		g.see("yes for this: send")
		g.key("yes\r\x14") // no second thought
		g.see("AFK says it is done")
		if turns := g.link.seen(); !strings.Contains(turns[2].Goal, "answered: the blue") {
			t.Error(turns[2].Goal)
		}
		if _, _, app, _ := g.desk.state(); app != "<enter>" {
			t.Error("app got", app)
		}
	})
}

// A picture shows the same as the one before it, whatever is heard or pressed.
func TestPilotDriveTalkStill(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, "HOLD"}, func(g *driveRig, f *soundTest) {
		g.thinking()
		g.term.tell(drive.Event{Kind: drive.Looking})
		before := g.screen()
		g.now("\x14")
		f.Onset()
		f.Partial("so")
		time.Sleep(time.Second)
		if now := g.screen(); now != before || strings.Contains(now, "listening") {
			t.Errorf("it changed from\n%s\nto\n%s", before, now)
		}
		g.term.tell(drive.Event{Kind: drive.Thinking})
		g.see("Microphone: muted.")
		g.term.tell(drive.Event{Kind: drive.Looking}) // compared with the first
		if now := g.screen(); now != before {
			t.Error(now)
		}
	})
}

// However a session ends, the microphone and the programs go with it.
func TestPilotDriveTalkEnds(t *testing.T) {
	for name, end := range map[string]func(g *driveRig, f *soundTest){
		"the terminal goes": func(g *driveRig, _ *soundTest) { g.keys.Close() },
		"ctrl+c": func(g *driveRig, _ *soundTest) {
			g.now("\x03")
			g.see("Goal ›")
			time.Sleep(driveSameStop)
			g.now("\x03")
		},
		"after one more task": func(g *driveRig, _ *soundTest) {
			g.now("\x03")
			g.see("Goal ›")
			time.Sleep(driveRead)
			g.now("go\r")
			g.see("AFK says it is done")
			g.now("\x03")
		},
		"in a word": func(g *driveRig, f *soundTest) { f.Onset(); g.now("\x03"); g.see("Goal ›"); g.keys.Close() },
	} {
		talkRun(t, name, drivePlan{goal: "go"}, []string{clickApp, talkSend}, func(g *driveRig, f *soundTest) {
			g.see("yes for this: send") // while AFK reads that
			end(g, f)
			g.ended <- g.over()
		})
	}
}

func TestPilotDriveTalkWaits(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, "THINK " + clickApp}, func(g *driveRig, f *soundTest) {
		g.see("Clicks")
		f.Onset()
		g.see("AFK hears somebody and waits until they have finished.")
		if strings.Contains(g.screen(), "Press Enter") {
			t.Error(g.screen())
		}
		f.Final("")
		g.see("AFK says it is done")
	})
}

// On loudspeakers the hands wait while AFK reads what it is about to do, and then do it.
func TestPilotDriveTalkLoud(t *testing.T) {
	const says = "I open the next page of the list now, so that I can see the rest of it."
	talkRun(t, "", drivePlan{goal: "go"}, []string{"say \"" + says + "\"\nwait 700\n" + clickApp}, func(g *driveRig, f *soundTest) {
		g.see("AFK: I open")
		time.Sleep(150 * time.Millisecond)
		f.Onset()
		time.Sleep(4 * time.Second)
		f.Final(says)
		g.see("AFK says it is done")
		if log, _, _, _ := g.desk.state(); !strings.Contains(log, "click") || len(g.link.seen()) != 2 {
			t.Error(log, len(g.link.seen()))
		}
	})
}

// What is typed while a goal waits for its yes.
func TestPilotDriveTalkOffer(t *testing.T) {
	for _, one := range [][3]string{{"yes\r", "AFK works on: Read my mail."}, {"no\r", sayDropped}, {"write a letter\r", "AFK works on: write a letter"}, {"stop\r", sayDropped}, {"\x03", sayDropped}} {
		talkRun(t, one[0], drivePlan{}, []string{clickApp}, func(g *driveRig, f *soundTest) {
			f.hear("Read my mail.")
			g.see(showOffer+"Read", "Goal ›")
			time.Sleep(driveRead)
			g.now(one[0])
			if g.see(one[1]); one[1] == sayDropped && len(g.link.seen()) > 0 {
				t.Error("it began")
			}
		})
	}
	talkRun(t, "nearly", drivePlan{}, []string{clickApp}, func(g *driveRig, f *soundTest) {
		for _, line := range strings.Split("y|n|yes.|OK|sure|no.|no thanks|nope|don't|?|cancel|go|alright|all right|yess|nevermind|forget it|quit|exit|skip|abort|that's right|confirm|not that one|stop it", "|") {
			time.Sleep(4 * time.Second)
			f.hear("Read my mail.")
			time.Sleep(4 * time.Second)
			g.now(line + "\r")
			if g.see(showYesNo, showOffer); f.State().Offer == "" || len(g.link.seen()) > 0 {
				t.Error(line, g.screen())
			}
			g.now("no\r")
			g.see(sayDropped)
		}
		g.now("ok\r") // with nothing to say yes to, it is a goal as before
		g.see("AFK works on: ok")
	})
	for _, goal := range []string{"undo", "save it", "go right", "play yes sir", "go home", "skip the song", "start firefox"} {
		if nearlyYesNo(goal) {
			t.Error(goal)
		}
	}
	talkRun(t, "two stops", drivePlan{}, nil, func(g *driveRig, f *soundTest) {
		f.hear("Read my mail.")
		time.Sleep(3 * time.Second)
		f.hear("Stop.")
		g.see(sayDropped)
		g.now("\x03")
		g.see("AFK has stopped already.")
	})
	talkRun(t, "a yes to nothing", drivePlan{}, []string{clickApp}, func(g *driveRig, f *soundTest) {
		g.see("Goal ›")
		time.Sleep(driveRead)
		g.now("yes") // begun before they could read it
		f.hear("Read my mail.")
		time.Sleep(time.Second)
		g.now("\r")
		time.Sleep(30 * time.Second)
		if g.see(showLapsed); len(g.link.seen()) > 0 || strings.Contains(g.screen(), showOffer) {
			t.Error(g.screen())
		}
		f.hear("Read my mail.")
		time.Sleep(26 * time.Second)
		g.see(showLapsed)
		g.now("no thanks\r")
		if g.see(sayLate); len(g.link.seen()) > 0 {
			t.Error(g.screen())
		}
		time.Sleep(voiceLapsed)
		g.now("no thanks\r")
		g.see("AFK works on: no thanks")
	})
}

// A step with a typed yes waits for a sound that began before that.
func TestPilotDriveTalkNoBeforeYes(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, talkSend}, func(g *driveRig, f *soundTest) {
		g.see("yes for this: send")
		time.Sleep(5 * time.Second)
		f.Onset()
		g.now("yes\r")
		time.Sleep(time.Second)
		f.Final("No.")
		g.see("AFK says it is done")
		if _, _, app, _ := g.desk.state(); app != "" {
			t.Error("app got", app)
		}
	})
}

// The microphone's line is true from the first yes on, and a key held down ends muted.
func TestPilotDriveTalkKey(t *testing.T) {
	talkRun(t, "", drivePlan{}, nil, func(g *driveRig, f *soundTest) {
		if strings.Contains(strings.Join(g.frames(), ""), "muted") {
			t.Error("it was never muted")
		}
		for range 2 { // from listening, and then from muted
			for i := range 6 {
				g.now("\x14")
				synctest.Wait()
				time.Sleep(map[bool]time.Duration{true: 600 * time.Millisecond, false: 30 * time.Millisecond}[i == 0])
			}
			g.see("Microphone: muted. Ctrl+T in this window turns it on.")
			time.Sleep(driveHeld)
		}
	})
}

// With all that can come together, two rows of a small terminal are left.
func TestPilotDriveTalkFirstScreen(t *testing.T) {
	long := pilotSight{Harness: "opencode", Model: "claude-opus-5-6", Place: "Anthropic", Cost: "Gateway plan"}
	other := pilotSight{Harness: "codex", Model: "gpt-5.6-codex-max", Place: "OpenAI", Cost: "Plan"}
	mic := voice.Input{ID: "1", Name: "Family 17h/19h HD Audio Controller Analog Stereo"}
	for n := range 1 << 6 {
		is := func(bit int) bool { return n>>bit&1 == 1 }
		p, s := drivePlan{away: is(0), goal: "Write a letter to my landlord."}, &pilotSound{mic: mic, label: "Unmeasured · tiny.en"}
		if is(1) {
			p.monitor = "HDMI-A-1"
		}
		if is(2) {
			s.hears = soundProgram{}
		} else {
			s.missing = []string{pilotSoundWhy(errNoSpeechModel)}
		}
		if s.quiet = is(3); is(3) || is(4) {
			s.reads = soundProgram{}
		}
		term := &driveTerminal{out: io.Discard, size: func() (int, int) { return 80, 22 }, head: "AFK Pilot · works on your desktop with the mouse and keyboard"}
		term.ask = &driveQuestion{text: p.terms("", long, is(5), pilotLookTerms(long, other, true)) + "\n" + s.Lines(), hint: driveStart}
		if term.draw(); !term.fits {
			t.Error(n, "\n"+term.ask.text)
		}
	}
}

// After a spoken no they can type why, and what they say ends that wait.
func TestPilotDriveTalkNo(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, talkSend}, func(g *driveRig, f *soundTest) {
		g.see("yes for this: send")
		time.Sleep(5 * time.Second)
		f.hear("No.")
		time.Sleep(10 * time.Second)
		if _, focus, _, _ := g.desk.state(); focus != "pilot" || !strings.Contains(g.screen(), driveSayWhy) {
			t.Error(focus, g.screen())
		}
		f.hear("Take the blue one instead.")
		time.Sleep(3 * time.Second)
		if !strings.Contains(g.screen(), "AFK says it is done") {
			t.Error(g.screen())
		}
	})
}

// Who talks need not click first, if AFK listens.
func TestPilotDriveTalkElsewhere(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "go"}, []string{clickApp, "confirm \"send\"\n" + clickApp}, func(g *driveRig, f *soundTest) {
		g.see("yes for this: send")
		g.desk.to("mail")
		g.see(driveClick + ", or say your answer › _")
		g.term.sound.SetMuted(true)
		g.see(driveClick + " › _")
		g.term.sound.SetMuted(false)
		g.see(driveClick + ", or say your answer › _")
		time.Sleep(5 * time.Second) // it is read aloud
		f.hear("Yes.")
		g.see("AFK says it is done")
		g.see(driveClick + ", or say your goal › _")
		f.hear("Read my mail.")
		g.see(driveClick + ", or say your answer › _")
		f.driveVoice.mu.Lock()
		f.ask.typed = true
		f.driveVoice.unlock()
		g.see("this? Type yes or no", driveClick+" › _")
		f.hear("No.")
		time.Sleep(5 * time.Second)
		f.hear("Click 10, 20.") // which can't be read aloud
		g.see(driveClick + " › _")
		g.desk.to("pilot")
		g.see("Goal › _")
	})
}

// Only a typed goal shows which window is Pilot's.
func TestPilotDriveTalkLost(t *testing.T) {
	talkRun(t, "", drivePlan{goal: "first"}, []string{clickApp, "HOLD", clickApp}, func(g *driveRig, f *soundTest) {
		g.thinking()
		g.desk.mu.Lock()
		g.desk.list, g.desk.focus = 1, "app"
		g.desk.mu.Unlock()
		g.key("go on\r")
		g.see("Not finished", "lost track of the windows", "Pilot's window")
		time.Sleep(20 * time.Second)
		f.hear("Read my mail.")
		g.see(sayTypeGoal[:40], "Goal ›")
		if _, said := f.got(); !strings.Contains(said, "lost track") || !strings.HasSuffix(said, sayTypeGoal) {
			t.Error(said)
		}
		g.desk.to("pilot")
		g.key("second\r")
		g.see("AFK says it is done")
		time.Sleep(20 * time.Second)
		f.goal("Read my mail.")
		g.see("AFK works on: Read my mail.")
	})
}

// The screen never says that a microphone is off which may still be on.
func TestPilotDriveTalkHangs(t *testing.T) {
	const line = "Microphone: may still be on. Close this window to be sure."
	for name, end := range map[string]func(g *driveRig){
		"mute": func(g *driveRig) { g.now("\x14"); g.see(line); g.now("\x14") },
		"time": func(*driveRig) { time.Sleep(grantTime) },
		"end":  func(g *driveRig) { g.key("end\r") },
	} {
		talkRun(t, name, drivePlan{}, nil, func(g *driveRig, f *soundTest) {
			f.hangs.Store(true)
			end(g)
			if name != "end" {
				g.see(line, "please type from now on")
			}
			g.keys.Close()
			g.ended <- g.over()
			if all := strings.Join(g.frames(), ""); !g.term.unsure() || strings.Contains(all, "Microphone: off") || strings.Contains(all, "Microphone: muted") {
				t.Error(name, all)
			}
		})
	}
}

func TestPilotDriveTalkWithout(t *testing.T) {
	talkRun(t, "the recorder ends", drivePlan{}, []string{clickApp}, func(g *driveRig, f *soundTest) {
		f.broken <- errors.New("the microphone went away")
		g.see("Microphone: off. The microphone went away.", "please type from now on")
		g.key("go\r")
		g.see("AFK says it is done")
	})
	soundRun(t, "nothing there", func(f *soundTest) {
		f.parts.recognizer = func(func() error) (nativeRecognizer, string, error) { return nil, "", errNoSpeechModel }
		f.parts.reader = func() (nativeReader, error) { return nil, errors.New("none") }
		for _, plan := range []drivePlan{{}, {sound: f.parts.find}} {
			g := newDriveRig(f.t, plan, clickApp)
			g.see(driveStart)
			g.key("\x14yes\r")
			g.see("Type end to finish")
			g.key("go\r")
			g.see("AFK says it is done")
			all := strings.Join(g.frames(), "")
			for _, word := range []string{"Hears: nothing", "Microphone: off. "} {
				if strings.Contains(all, word) != (plan.sound != nil) {
					t.Error(all)
				}
			}
			g.key("end\r")
			if err := g.over(); err != nil {
				t.Error(err)
			}
		}
	})
}
