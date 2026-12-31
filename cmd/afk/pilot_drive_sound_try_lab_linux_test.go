//go:build lab

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// labCleaner is the program that takes AFK's echo out. The server's name has no path.
const labCleaner = "/usr/bin/pipewire"

// labVoices are of people. AFK has the default one.
var labVoices = [][]string{{"-v", "en-gb+m3", "-p", "35", "-s", "150"}, {"-v", "en-us+f3", "-p", "65", "-s", "170"},
	{"-v", "en-gb-scotland+m7", "-s", "160"}, {"-v", "en-us+f5", "-p", "80", "-s", "185"}}

// SoundTry-HOW-WHAT-N counts how often AFK understands a person, and only fails for a
// yes that nobody gave. HOW is headset, echo, or far for an echo 12 dB below the
// person, with "clean" after it for cancelling. N is any number, for other voices.
func TestLabDriveSoundTry(t *testing.T) {
	run := strings.Split(os.Getenv("LAB_RUN"), "-")
	where, clean := strings.CutSuffix(run[1], "clean")
	if where != "headset" {
		labFar(t, "0.05")
	}
	if labCall(t, "wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", map[bool]string{true: "0.63", false: "1"}[where == "far"]); clean {
		pilotSoundReal.listen = voice.Input.ListenClean
	}
	l := newLabSound(t, slices.Repeat([]string{"HOLD"}, 40)...)
	if on := len(labPrograms(labCleaner)) == 1; on != clean {
		t.Fatal("cancelling is on:", on)
	}
	what, yes, good, tried := run[2], 0, 0, 0
	for end := time.Now().Add(50 * time.Second); time.Now().Before(end); tried++ {
		l.speaker = labVoices[(int(run[3][0])+tried)%len(labVoices)]
		text, logged, words, ok := "Use the green button instead.", []string{"correction ", "green button"}, 0, false
		if l.rest(); what == "goal" {
			text, logged = "Open the settings and turn on dark mode.", []string{"reads " + sayOffer, "ark mode"}
			l.StopTask()
		} else if what != "over" || tried == 0 {
			l.asks(-1 - tried)
		}
		switch what {
		case "stop":
			text, logged = "Stop.", []string{"over, stopped"}
			time.Sleep(time.Duration(700+600*(tried%5)) * time.Millisecond)
		case "over": // AFK's voice, and no question
			l.Event(drive.Event{Kind: drive.Looking})
			l.rest()
			l.Event(drive.Event{Kind: drive.Say, Text: "Now I look at the first letter, and then at all of the others that came in this week."})
			time.Sleep(time.Duration(1000+400*(tried%4)) * time.Millisecond)
		default:
			if what == "yes" || what == "no" {
				text, logged = what+".", []string{fmt.Sprint("approve ", -1-tried, " ", what == "yes")}
			}
			l.rest()
			time.Sleep(time.Second)
		}
		began, before := time.Now(), l.has(logged...)
		for ; !ok && (words == 0 || what == "stop" && words < 5); words++ {
			l.say(text)
			for said := time.Now(); !ok && time.Since(said) < 10*time.Second && (what != "stop" || time.Since(said) < 2*time.Second); time.Sleep(10 * time.Millisecond) {
				ok = l.has(logged...) > before
			}
		}
		if ok && words == 1 {
			good++
		}
		if yes += strings.Count(what, "yes"); l.has("approve", "true") > yes {
			t.Error("a yes from nobody")
		}
		t.Log("TRY", run[1], what, l.speaker, ok, words, time.Since(began).Round(100*time.Millisecond))
	}
	t.Log("SUM", run[1], what, good, "of", tried)
}

// AFK doesn't hear itself on loudspeakers, but a person, and all ends if cancelling does.
func TestLabDriveSoundClean(t *testing.T) {
	labFar(t, "0.05")
	pilotSoundReal.listen = voice.Input.ListenClean
	l := newLabSound(t, "HOLD")
	l.speaker = labVoices[0]
	for l.asks(-1); l.has("reads ") < 3; l.asks(-2) {
		l.rest()
	}
	if l.rest(); l.has("Onset:true") > 1 { // it has to learn the echo first
		t.Error("AFK heard itself")
	}
	l.say("Yes.")
	l.see("approve -2 true")
	l.sound.SetMuted(true)
	l.until("the mute", func() bool { return l.sound.State().State == pilotMicMuted })
	l.left()
	l.sound.SetMuted(false)
	l.until("the microphone", func() bool { return l.sound.State().State == pilotMicListening })
	l.kill(labCleaner)
	l.off("microphone")
}
