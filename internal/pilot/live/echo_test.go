package live

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestEchoStops(t *testing.T) {
	// yes stops at once, final only when all is said, and no does not.
	for want, sentences := range map[string]string{
		"yes": `stop|no stop|the other one stop|stop that and go back|cancel|abort|not that. Stop.|okay stop|hey, stop it|STOP!|Stop, stop, stop|
			you need to stop|I said to stop|tell it to stop|I want you to stop|I'd like you to stop now|please make it stop|you have to stop that|you should stop|can you stop|
			I told you to stop doing that|I said stop clicking things|you must stop right now|we need to stop here|that's wrong stop|just stop|try to stop it please|
			that one stop|don't click stop|don't click, stop|click stop, no, stop|Click, stop!|no click stop|Press on, stop|don't press stop|stop the music|stop sharing|cancel that|cancel it|pause|everything must stop|why don't you stop|it needs to stop immediately|no no no stop|will you please stop it`,
		"final": `never mind|halt|quit|Hold on.|wait|Wait!|wait a second|wait a minute please|hang on|hold it|okay, hold on a moment|no wait|wait, wait|just a second|
			that's enough|enough|shut up|freeze|whoa|hey, wait|oh no, wait|quit it|hold on, hold on|you need to cancel|end it|End the task.|kill it|cease|enough already|quit doing that|wait up|leave it alone|
			don't touch anything|hands off|please just end this now|I want you to quit|cancel the whole thing now|Cancel all of it.|don't do anything else|don't do anything|quit messing around|I told you to wait|no, wait up|
			can you wait a second|you need to wait|that is enough|okay, that is enough now|let's cancel this`,
		"no": `find the bus stop|find it and don't stop|open the stop|click the cancel button|use the red one|nonstop flights|put a full stop at the end|add a full stop|
			wait, use the other one|quit the game|hold on to the old one|wait for the page|halt and catch fire is a series|the train stop|don't stop|
			don't you wait|never stop|how to stop|press quit|It can wait.|I can wait|let's wait|I have enough|no, I can wait|we have to wait|it has to wait a minute|No, click stop.|don't do anything to the first one|quit messing with the colours|click stop|press stop|Hit stop.|tap stop|then press stop please|click on stop|click on stop sharing|end the call|kill the lights|leave it|don't touch the first one|
			cease and desist letter|the end|hands off to Bob|enough space for two|you need to cancel the order|there is enough space|a door stop|please do not stop|show the last stop here|it didn't stop|find stopwatches`,
	} {
		for text := range strings.SplitSeq(sentences, "|") {
			text = strings.TrimSpace(text)
			var quiet Echo
			if interim, final := quiet.Stops(text, false, true), quiet.Stops(text, true, true); interim != (want == "yes") || final != (want != "no") {
				t.Errorf("%q is %s, but interim %v, final %v", text, want, interim, final)
			}
		}
	}
	var quiet Echo
	if long := strings.Repeat("a", longest+1); quiet.Stops(long, false, true) || !quiet.Stops(long, true, true) || quiet.Stops(long, true, false) {
		t.Error("too long to read")
	}
	for text, want := range map[string]bool{"Stop.": true, "hold on": true, "I told you to stop": true, "tell it to stop": true, "Cancel the whole thing.": true, "It can wait.": false, "cancel the whole order": false, "end the task": true,
		"find the next bus stop": false, "cancel my order": false, "quit the game": false, "click stop": false, "stop the music": false} {
		if quiet.Stops(text, true, false) != want || quiet.Stops(text, false, false) {
			t.Errorf("nothing runs: %q", text)
		}
	}
}

func TestEchoWhose(t *testing.T) {
	const voice = "The button for the letter is at the back"
	for _, c := range []struct {
		at    time.Duration // after the reading began, which takes a second
		text  string
		want  Voice
		stops bool
	}{
		{0, "button for the letter is", Readback, false},
		{0, "the letter", Readback, false},
		{0, "use another colour", Person, false},
		{0, "letter cancel", Readback, true},
		{2 * time.Second, "the letter", Unsure, false},
		{2 * time.Second, "yes", Person, false},
		{2 * time.Second, "open the cancel", Unsure, true},
		{4 * time.Second, "the letter", Person, false},
		{4 * time.Second, "open the cancel", Person, false},
	} {
		synctest.Test(t, func(t *testing.T) {
			var e Echo
			e.Begin(voice)
			if c.at > 0 {
				time.Sleep(time.Second)
				e.End()
				time.Sleep(c.at - time.Second)
			}
			e.Onset()
			if e.Whose(c.text) != c.want || e.Stops(c.text, false, true) != c.stops || e.During() != (c.at == 0) {
				t.Error(c, e.Whose(c.text), e.Stops(c.text, false, true))
			}
		})
	}
}
