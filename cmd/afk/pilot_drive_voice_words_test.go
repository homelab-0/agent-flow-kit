package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/drive"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
)

func TestPilotDriveVoiceWords(t *testing.T) {
	live.Warm() // a bad pattern must not wait for its first use
	for text, fit := range map[string]bool{
		"It costs 1,200 dollars on 3 May 2027, or 12 a month": true, "The meeting is at 10:30 and/or later": true,
		"click 5 5": false, "I click at (512, 300)": false, `type "hello"`: false, "press ctrl+l": false, "x=5": false, "run rm --force": false, "a | b": false, "<b>": false,
	} {
		if (aloud(text) != "") != fit {
			t.Error(text)
		}
	}
	for _, text := range []string{sayNothing, sayStopped, sayMissed, sayMissedOne, sayAgain, sayLate, sayOver, sayLong, sayTypeGoal, sayTypeEnd, sayWorkingOn, sayOffer, sayOfferEnd, sayStart, sayTypeIt, sayDropped, sayPermit, sayPermitEnd, sayOnceMore,
		sayTypeYes, sayReadAsk, sayReadNews, sayRefused, sayHeld, sayHeldWhy, sayClaim, sayCheck, sayUnchanged, sayUnfinish, sayNoReason, sayDeaf, sayMute, sayMicOn, sayMicOff, sayKeyLost, sayUnsure} {
		if live.StopsItself(text) || aloud(text) == "" {
			t.Error("AFK must not say", text)
		}
	}
	lost := strings.Fields(live.Words(sayKeyLost)) // any piece of it can come back
	for i := range lost {
		for j := i + 1; j <= len(lost); j++ {
			if piece := strings.Join(lost[i:j], " "); live.StopsItself(piece) || plainYes[piece] || plainNo[piece] || maybeYes(piece) || nearlyYesNo(piece) {
				t.Error("an echo could be an answer:", piece)
			}
		}
	}
	for _, text := range []string{sayPermitEnd, sayOnceMore} {
		if q := (voiceQuestion{text: text}); !q.yesOrNo() {
			t.Error("an echo could be a yes:", text)
		}
	}
	if q := (voiceQuestion{text: "Click yes." + sayPermitEnd}); q.yesOrNo() {
		t.Error("its echo could be a yes")
	}
	for text, want := range map[string]bool{
		"Great.": true, "That looks good.": true, "perfect": true, "Nice!": true, "Looks good.": true, "I like it": true, "I like the red one": false, "That's great, thank you": true, "Good job": true,
		"good, now send it": false, "nice but bigger": false, "use the good one": false, "not good": false, "that looks wrong": false,
	} {
		if praise().MatchString(live.Words(text)) != want {
			t.Error(text)
		}
	}
	for words, want := range map[string]bool{
		"yes": true, "yeah": true, "jess": true, "sure thing": true, "yes yes yes": true, "do it": true,
		"not sure": false, "yes but wait": false, "don t do it": false, "yes the red one please": false, "maybe": false,
	} {
		if maybeYes(words) != want {
			t.Error(words)
		}
	}
	text, fit := questionWords(drive.Event{Kind: pilotAllow, Text: "send pictures to cli · Elsewhere\nWhy it changed: limit"})
	if text != sayPermit+"send pictures to cli, Elsewhere. Why it changed: limit."+sayPermitEnd || !fit {
		t.Error(text, fit)
	}
	for kind, want := range map[string]string{drive.Ask: sayReadAsk, drive.Confirm: sayTypeYes, pilotAllow: sayTypeYes} {
		if text, fit := questionWords(drive.Event{Kind: kind, Text: "click 5 5"}); text != want || fit {
			t.Error(kind, text, fit)
		}
	}
	if got := newsWords(drive.Event{Kind: drive.Done, Text: "It is sent", Changed: true}); got != sayClaim+"It is sent."+sayCheck {
		t.Error(got)
	}
	if endWords(errors.New("exit <1>")) != sayNoReason || endWords(drive.ErrTurns) != sayUnfinish+driveWhy(drive.ErrTurns) {
		t.Error("why it ended")
	}
}
