package companion

import (
	"strings"
	"testing"
)

// These too only cover the source. Whether the terms can be read also needs a
// running panel. The pieces begin with a line break, so that none of them can
// be found in a comment.

// Without these two no button does anything, Stop included.
func TestPanelSendsWhatWasPressed(t *testing.T) {
	once(t, `
    function send(word) {
        link.write(word + "\n");
        link.flush();
    }
`, `
        function press() {
            if (!root.drawn)
                return;
            pressed();
            if (word)
                root.send(word);
        }
`, "link.write(")
}

// Start sends the number of the terms on screen, once.
func TestPanelNumbersStart(t *testing.T) {
	once(t, `
        const start = message.consent;
        if (start.id !== offer || start.whole !== offerWhole || next.state !== view.state || next.scope !== view.scope || next.microphone !== view.microphone) {
            unreadTerms();
            redraw(); // the same words under a new number may need no new frame
        }
        if (start.id !== offer)
            body.contentY = 0;
        offer = start.id;
        offerWhole = start.whole;
`, `
                    Action {
                        width: buttons.slot
                        label: root.view.state === "Unavailable" ? "Retry" : "Start"
                        filled: true
                        hue: root.accent
                        subject: root.terms
                        enabled: root.canStart
                        Accessible.description: {
                            if (!root.readable)
                                return root.startNote;
                            const mic = root.view.microphone;
                            const source = mic ? "\nMicrophone\n" + mic : "";
                            return root.startNote + source + "\n" + root.view.scope;
                        }
                        onPressed: {
                            root.accepted = root.offer;
                            root.send("start " + root.offer);
                        }
                    }
`, "\n    readonly property bool starting: accepted > 0 && accepted === offer\n",
		`"start `, "accepted = root", "root.canStart")
	if strings.Contains(panelSource, `"start"`) {
		t.Error("found a Start without a number")
	}
}

// Start waits until the present terms have been drawn, all in view, and
// readable for a moment.
func TestPanelStartsOnlyWhatWasDrawn(t *testing.T) {
	once(t, `
    readonly property bool offered: offerWhole && offer > 0 && idle && !view.working && view.scope !== "" && (view.state === "Unavailable" || view.state === "Ready" && view.microphone !== "")
`, `
    readonly property bool idle: !live && view.approval === ""
`, `
    readonly property bool readable: offered && agreement.visible && body.contentY <= agreement.y + 0.5 && body.contentY + body.height >= agreement.y + agreement.height - 0.5 && sheet.height >= column.height + 27 && !!panel.screen && sheet.height + panel.margins.bottom <= panel.screen.height
`, `
    readonly property bool canStart: termsArmed && readable && !starting
`, `
    onReadableChanged: {
        unreadTerms();
        redraw();
    }
`, `
        armed = false;
        unreadTerms();
    }
`, `
    function drewTerms() {
        if (!panel.backingWindowVisible || !readable || termsSeen)
            return;
        if (synced < termsNeeded) {
            redraw();
            return;
        }
        if (termsSwapped) {
            termsSeen = true;
            termsArm.restart();
        } else {
            termsSwapped = true;
            termsNeeded = prepared + 1;
            redraw();
        }
    }
`, `
    function unreadTerms() {
        terms++;
        termsNeeded = prepared + 1;
        termsSwapped = false;
        termsSeen = false;
        termsArmed = false;
    }
`, `
        id: termsArm
        interval: 600
        onTriggered: root.termsArmed = root.termsSeen
    }
`, `
            Connections {
                target: sheet.Window.window
                function onFrameSwapped() {
                    root.drewTerms();
                }
            }
`)
	// Nothing else may say that the terms were seen or start the delay.
	once(t, "termsArm.restart()", "termsSeen = true", "termsArmed = root", "property bool termsArmed: false", "property bool termsSeen: false")
	if strings.Contains(panelSource, "termsArmed = true") {
		t.Error("only the delay may enable Start")
	}
}

// The terms and the whole name of the microphone are on screen, or the panel
// says why Start is off.
func TestPanelShowsTheTermsWhole(t *testing.T) {
	once(t, `
                            Column {
                                id: agreement
                                visible: !root.view.active && root.view.scope !== ""
                                width: parent.width
                                spacing: 8
                                Block {
                                    title: "Microphone"
                                    content: root.view.microphone
                                }
                                Block {
                                    title: root.live || root.view.microphone === "" ? "This session" : root.view.state === "Unavailable" ? "If you press Retry" : "If you press Start"
                                    content: root.view.scope
                                }
                            }
`, `
        height: words.y + words.height + 10
`, `
        Label {
            id: words
            x: 12
            y: heading.y + heading.height + 3
            width: parent.width - 24
            text: block.content
            color: block.hue
            font.pixelSize: 14
            lineHeight: 1.15
            wrapMode: Text.Wrap
        }
`, `
                Label {
                    visible: root.idle
                    width: parent.width
                    height: 32
                    verticalAlignment: Text.AlignVCenter
                    text: root.startNote
`, `
                    height: Math.min(blocks.height, Math.max(80, (panel.screen ? panel.screen.height : 720) - (root.idle ? 310 : 260)), root.idle ? 600 : 420)
`,
		`"Start is off because no microphone is selected."`,
		`" is off because there are no session terms to read."`,
		`" is off because these terms cannot be accepted here."`,
		`" is off because the terms do not fit on this screen."`,
		`" needs all the terms in view."`,
		`"Retry only looks for a microphone. It does not start listening."`)
	// Only the name at the top and the route can be cut short.
	if n := strings.Count(panelSource, "elide:"); n != 2 || strings.Contains(panelSource, "maximumLineCount") {
		t.Errorf("%d labels can be cut short", n)
	}
}

// The terms never hold up the buttons that end something.
func TestPanelEndsWithoutReadingTheTerms(t *testing.T) {
	once(t, `
                    Action {
                        width: buttons.slot
                        label: "Stop"
                        word: "stop"
                        filled: true
                        hue: root.warn
                    }
`, `
                    Action {
                        width: buttons.slot
                        label: "End"
                        word: "end"
                        enabled: root.live || root.starting
                    }
`, `
                        Action {
                            width: 28
                            height: 28
                            label: "×"
                            hue: root.sub
                            word: "quit"
                            Accessible.name: "Quit Pilot"
                        }
`)
}
