//go:build lab

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// labTalk is a person who talks with Pilot in its terminal, on the private desktop
// and with the private sound. Voice-real has the real speech programs.
type labTalk struct {
	*labDesk
	person *labSound
}

func newLabTalk(t *testing.T) labTalk {
	labPrivate(t)
	l := labTalk{newLabDesk(t), &labSound{t: t, began: time.Now()}}
	if l.run == "Voice-real" {
		l.person.speaker = labVoices[0]
	}
	return l
}

// tells waits until all that Pilot has shown so far has text, in any case.
func (l labTalk) tells(text string) {
	l.Helper()
	l.until(text, func() bool { return strings.Contains(strings.ToLower(l.everything()), strings.ToLower(text)) })
}

func (l labTalk) ended() {
	l.Helper()
	l.until("the end", func() bool { _, err := os.Stat("/tmp/ended"); return err == nil })
	if found := labPrograms("whisper-cli", "espeak-ng", "pw-record", "pw-dump", labCleaner); len(found) > 0 {
		l.Error("left behind", found)
	}
}

func TestLabDriveVoice(t *testing.T) {
	l := newLabTalk(t)
	switch l.run {
	case "Voice-off":
		l.off()
		return
	case "Voice-none":
		for _, name := range []string{"microphone", "other"} { // of the private sound, which was checked
			l.must(exec.Command("pw-cli", "destroy", name).Run())
		}
	}
	l.pilot(" ")
	l.picture("terms")
	l.says("yes\n")
	l.see("What should AFK do?")
	time.Sleep(time.Second)
	if l.run == "Voice-none" {
		l.tells("Hears: nothing, so type instead.")
		l.see("Microphone: off.")
		l.must(l.Type(l.Context(), "fill the form\n"))
		l.see("AFK wants your yes for this")
		time.Sleep(time.Second)
		l.says("yes\n")
		l.see("AFK says it is done")
		l.says("end\n")
		l.ended()
		return
	}
	l.see("Microphone: listening. Ctrl+T in this window mutes it.")
	switch l.run {
	case "Voice-talk", "Voice-real":
		l.talk()
	case "Voice-mute":
		l.mute()
	case "Voice-dies":
		l.starts("Please send the order form.", "send the order form")
		l.person.kill("pw-record")
		l.see("Microphone: off. ")
		l.see("AFK wants your yes for this")
		l.picture("off")
		time.Sleep(time.Second)
		l.says("yes\n")
		l.see("AFK says it is done")
		l.says("end\n")
		l.ended()
	}
}

// starts says a goal and then yes, once AFK has read it back.
func (l labTalk) starts(goal, words string) {
	l.Helper()
	l.person.say(goal)
	l.see("Should AFK start this?")
	time.Sleep(7 * time.Second)
	if !strings.Contains(l.screen(), "What should AFK do?") {
		l.Error("it did not wait for the yes")
	}
	l.person.say("Yes.")
	l.see("AFK works on: ")
	l.tells(words)
}

// honest checks the microphone's line against the recorder all the time, until stop.
func (l labTalk) honest() (stop func()) {
	end, done := make(chan bool), make(chan bool)
	go func() {
		defer close(done)
		wrong, since, longest := 0, time.Now(), time.Duration(0)
		for {
			select {
			case <-end:
				l.Log("longest without its state", longest.Round(10*time.Millisecond))
				return
			case <-time.After(3 * time.Millisecond):
			}
			before := l.screen()
			records := len(labPrograms("pw-record")) > 0
			if now := l.screen(); now != before { // it changed just then
				continue
			} else if !strings.Contains(now, "comes back in a moment") {
				since = time.Now()
			} else if longest = max(longest, time.Since(since)); longest > 2*time.Second {
				l.Error("no state for too long")
			}
			muted, on := strings.Contains(before, "Microphone: muted"), strings.Contains(before, "Microphone: listening")
			if wrong++; !(muted && records || on && !records) {
				wrong = 0
			}
			if wrong == 3 { // and not only for the moment in which it changes
				l.Errorf("records %v, but it says\n%s", records, before)
			}
		}
	}()
	return func() { close(end); <-done }
}

func (l labTalk) talk() {
	l.starts("Please send the order form.", "send the order form")
	l.see("AFK wants your yes for this: send the order form")
	time.Sleep(9 * time.Second) // AFK reads that aloud
	l.picture("question")
	if l.form("sent") != "" {
		l.Fatal("not asked first")
	}
	l.person.say("Yes.")
	l.see("AFK says it is done")
	if got := l.form("sent"); got != "1" {
		l.Errorf("sent %q", got)
	}
	time.Sleep(12 * time.Second) // it reads that too
	l.starts("Change the number in the form.", "change the number in the form")
	l.see("Waits")
	time.Sleep(3 * time.Second)
	l.person.say("Use the green one instead.")
	l.tells("You said: use the green one")
	l.see("I take the other one.")
	time.Sleep(3 * time.Second)
	l.picture("correction")
	began := time.Now()
	l.person.say("Stop.")
	l.see("You stopped it")
	l.Log("stopped", time.Since(began).Round(10*time.Millisecond), "after the word began")
	l.picture("stopped")
	l.says("and now rest\n")
	l.see("AFK works on: and now rest")
	l.see("AFK says it is done: That is all.")
	time.Sleep(12 * time.Second)
	l.person.say("End.")
	l.tells("please type end")
	l.says("end\n")
	l.ended()
}

func (l labTalk) mute() {
	key := func() { l.must(l.Press(l.Context(), "ctrl+t")) }
	recorders := func() int { return len(labPrograms("pw-record")) }
	defer l.honest()()
	l.must(l.Type(l.Context(), "send the "))
	key()
	l.see("Microphone: muted. Ctrl+T in this window turns it on.")
	l.see("Goal › send the _")
	l.picture("muted")
	if recorders() != 0 {
		l.Error("it still records")
	}
	l.person.say("Nobody hears this.")
	time.Sleep(3 * time.Second)
	key()
	l.see("Microphone: listening.")
	l.must(l.Type(l.Context(), "form\n"))
	l.see("AFK wants your yes for this")
	time.Sleep(time.Second)
	key()
	l.see("Microphone: muted.")
	l.until("the end of the recorder", func() bool { return recorders() == 0 })
	time.Sleep(7 * time.Second) // AFK reads the question
	key()
	l.see("Microphone: listening.")
	time.Sleep(time.Second)
	l.person.say("Yes.") // which has to be enough
	l.see("AFK says it is done")
	if turns, _ := os.ReadFile("/tmp/turns"); len(turns) != 3 {
		l.Error("it asked again", len(turns))
	}
	l.says("")    // which goes to Pilot's window
	for range 2 { // held down, from listening and then from muted
		for i := range 15 {
			key()
			time.Sleep(map[bool]time.Duration{true: 600 * time.Millisecond, false: 30 * time.Millisecond}[i == 0])
		}
		l.see("Microphone: muted.")
		time.Sleep(1200 * time.Millisecond)
	}
	if all := l.everything(); strings.Contains(all, "nobody") || !strings.Contains(all, "AFK works on: send the form") || l.form("sent") != "1" {
		l.Errorf("sent %q, heard while muted: %v", l.form("sent"), strings.Contains(all, "nobody"))
	}
	l.says("end\n")
	l.ended()
}

// off runs the command itself. It ends as there is no model, which it looks for
// after the sound programs. Those are replaced by ones that say that they ran.
func (l labTalk) off() {
	for _, name := range []string{"pw-dump", "pw-record", "pw-cat", "espeak-ng", "whisper-cli"} {
		_ = os.Remove("/tmp/bin/" + name)
		l.must(os.WriteFile("/tmp/bin/"+name, []byte("#!/bin/bash\necho "+name+" >>/tmp/ran\nexec /usr/bin/"+name+" \"$@\"\n"), 0o755))
	}
	// With a Stop key AFK doesn't ask for one first.
	l.must(os.MkdirAll("/tmp/home/.config/afk", 0o700))
	l.must(os.WriteFile("/tmp/home/.config/afk/config.toml", []byte("[pilot]\nstop_key = \"super+shift+escape\"\n"), 0o600))
	for _, args := range []string{"", "--no-voice "} {
		_ = os.Remove("/tmp/ran")
		l.start("afk " + args + "go")
		l.ended()
		ran, _ := os.ReadFile("/tmp/ran")
		if all := l.everything(); (len(ran) == 0) != (args != "") || strings.Contains(all, "Microphone") {
			l.Errorf("with %q it ran %q", args, ran)
		}
		code, _ := os.ReadFile("/tmp/ended")
		l.Logf("with %q it ran %q and ended with %s\n%s", args, ran, code, l.screen())
	}
}
