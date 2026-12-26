package companion

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed companion.qml
var panelSource string

// once checks the source for pieces that must each be there exactly once.
func once(t *testing.T, want ...string) {
	t.Helper()
	for _, piece := range want {
		if strings.Count(panelSource, piece) != 1 {
			t.Errorf("want %q once", piece)
		}
	}
}

// Text from a session must stay text, and the panel must not take the keyboard.
func TestPanelDrawsPlainTextOnly(t *testing.T) {
	for _, bad := range []string{"RichText", "StyledText", "MarkdownText", "AutoText", "Qt.openUrl", "Process {", "eval(", "createQmlObject", "execDetached"} {
		if strings.Contains(panelSource, bad) {
			t.Error("found", bad)
		}
	}
	once(t, "Text {", "component Label: Text {\n        textFormat: Text.PlainText", "WlrKeyboardFocus.None")
}

// A late signal for an old frame must not count for the present question.
func TestPanelCountsFrames(t *testing.T) {
	once(t, "property int needed: 1 ", "        if (synced < needed) {\n            redraw();",
		"function onAfterAnimating() {\n                    root.prepared++;\n",
		"function onBeforeSynchronizing() {\n                    root.synced = Math.min(root.synced + 1, root.prepared);\n",
		"function unread() {\n        needed = prepared + 1;\n        swapped = false;\n        seen = false;\n        armed = false;\n")
}

// These checks cover the source. Scrolling also needs a running panel, see
// approval_scroll_linux_test.go for what Allow waits for.
func TestPanelWaitsForBothVersions(t *testing.T) {
	once(t,
		"order = message.order;",
		"text: root.view.approval\n",
		"text: root.order\n",
		"contentHeight: root.both ? stored.y + stored.height : wording.height\n",
		"readonly property bool below: question.contentY + question.height < question.contentHeight - 2\n",
		"text: scrolls || !root.whole ? root.readNote : \"\"\n",
		`text: "2. Stored order, with codes for line breaks, extra spaces and non-English characters"`+"\n",
		// A new question starts at its top, and its buttons wait again.
		`
        if (message.ask !== ask || next.approval !== view.approval) {
            turn++;
            unread();
            redraw(); // the same words under a new number may need no new frame
        }
        if (message.ask !== ask)
            question.contentY = 0;
        ask = message.ask;
        whole = message.whole;
`,
		`
                            id: stored
                            visible: root.both
`)
	if strings.Contains(panelSource, "Too long") {
		t.Error("length is only one of the reasons for a refusal")
	}
}

// Answers wait until the present question has been drawn and readable.
func TestPanelAnswersOnlyWhatWasDrawn(t *testing.T) {
	once(t, `
    function drew() {
        if (!panel.backingWindowVisible)
            return;
        if (synced < needed) {
            redraw(); // Qt can skip a copy
            return;
        }
        if (!drawn) {
            drawn = true;
            opened = true;
            recovery.stop();
            steady.restart();
            send("shown");
        }
        if (seen || view.approval === "")
            return;
        if (swapped) {
            seen = true;
            arm.restart();
        } else {
`, `
            swapped = true;
            needed = prepared + 1;
            redraw();
`, `
                function onFrameSwapped() {
                    root.drew();
                }
`, `
        id: arm
        interval: 600
        onTriggered: root.armed = root.seen
`, `
                            label: "Allow once"
                            hue: root.accent
                            subject: root.reading
                            enabled: root.armed && root.whole && root.readArmed && !more.below
                            Accessible.description: root.readNote + "\n" + root.request
                            onPressed: root.send("allow " + root.ask)
`, `
                            label: "Decline"
                            subject: root.turn
                            enabled: root.armed
                            onPressed: root.send("decline " + root.ask)
`)
	// Nothing else may say that the panel is shown or start the delay.
	once(t, `"shown"`, "arm.restart()", "drawn = true", "seen = true", "armed = root.seen")
	once(t, `send("allow "`)
	if strings.Contains(panelSource, "armed = true") {
		t.Error("only the delay may enable the answers")
	}
}

// A press counts only on a drawn panel, for what was there when it began.
func TestPanelDropsHeldPresses(t *testing.T) {
	once(t, `
        function press() {
            if (!root.drawn)
                return;
            pressed();
`, `
            onPressed: {
                began = button.subject;
                surface = root.surface;
            }
            onClicked: if (button.enabled && began === button.subject && surface === root.surface) button.press()
`, `
            unreadTerms();
            redraw(); // the same words under a new number may need no new frame
`, `
    function unreadTerms() {
        terms++;
`, `
                        filled: true
                        hue: root.accent
                        subject: root.terms
                        enabled: root.canStart
`)
}

// The buttons that close the microphone must work, and not open it by accident.
func TestPanelStopAndMute(t *testing.T) {
	once(t, "            if (word)\n                root.send(word);\n")
	once(t, `
                        label: "Stop"
                        word: "stop"
                        filled: true
                        hue: root.warn
                    }
`, `
        if (next.muted !== view.muted) {
            mutes++;
            muteGuard.restart();
        }
`, `
        id: muteGuard
        interval: 600
`, `
                        word: root.view.muted ? "unmute" : "mute"
                        subject: root.mutes
                        enabled: root.view.active && !(root.view.muted && muteGuard.running)
`)
}

// A panel that loses its screen for good must end, and Stop with it.
func TestPanelEndsWithoutAScreen(t *testing.T) {
	once(t, `
    function lost() {
        surface++;
        unread();
        steady.stop();
        if (drawn)
            losses++;
        drawn = false;
        if (!opened)
            return; // AFK limits the time to open
        if (losses > 5)
            fail("The panel kept losing its screen");
        else if (!recovery.running)
            recovery.start();
    }
`, `
        console.error(reason);
        Qt.exit(1);
`, `
        id: recovery
        interval: 3000
        onTriggered: root.fail("The panel lost its screen")
`, `
        id: steady
        interval: 10000
        onTriggered: root.losses = 0
`, `
            root.lost();
            root.reopening = true;
            reopen.restart();
`, "onBackingWindowVisibleChanged: if (!backingWindowVisible) root.lost()\n",
		"onConnectionStateChanged: if (!connected) Qt.quit()\n")
}

// ESC has no picture for a pose from before its state began.
func TestPanelPosesStartAtZero(t *testing.T) {
	once(t, "since = Date.now();\n            now = since;\n", "const t = Math.max(0, now - since);\n")
}

// The approval checks above rely on these. They too cover only the source.
func TestPanelApprovalHelpers(t *testing.T) {
	once(t,
		// Without this the stored order would never be on screen.
		"readonly property bool both: order !== \"\"\n",
		// A new number for the same words has to bring a new frame.
		"function redraw() {\n        sheet.Window.window?.update();\n    }\n",
		// A screen reader must not press Allow before a pointer could.
		"Accessible.onPressAction: if (enabled) press()\n")
}
