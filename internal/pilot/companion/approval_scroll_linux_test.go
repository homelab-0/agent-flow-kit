package companion

import (
	"strings"
	"testing"
)

// These checks cover the source of what Allow waits for, not its behavior in a
// running panel. The pieces begin with a line break, so that none of them can
// be found in a comment.

// All of a question has to be drawn without a gap, and its end for a moment.
func TestPanelAllowNeedsTheWholeQuestion(t *testing.T) {
	once(t, `
    function drewText() {
        if (!panel.backingWindowVisible || view.approval === "" || readSeen)
            return;
        if (synced < lookNeeded) {
            redraw();
            return;
        }
        if (!lookSwapped) {
            lookSwapped = true;
            lookNeeded = prepared + 1;
            redraw();
            return;
        }
        if (lookTop <= readTo) {
            if (lookEnd >= question.contentHeight - 2) {
                readTo = question.contentHeight;
                readSeen = true;
                readArm.restart();
                return;
            }
            // A line that is cut off at the bottom has to be shown again.
            readTo = Math.max(readTo, lookEnd - strip);
        }
        lookAgain();
`, `
        if (fits && question.contentY <= readTo && (atEnd || question.contentY + question.height - strip > readTo))
            redraw();
    }
`, `
    function look() {
        lookTop = Math.max(lookTop, question.contentY);
        lookEnd = fits ? Math.min(lookEnd, question.contentY + question.height) : 0;
    }
`, `
    function lookAgain() {
        lookNeeded = prepared + 1;
        lookSwapped = false;
        lookTop = 0;
        lookEnd = Infinity;
    }
`, `
                function onAfterAnimating() {
                    root.prepared++;
                    root.look();
                }
`, `
            Connections {
                target: sheet.Window.window
                function onFrameSwapped() {
                    root.drewText();
                }
            }
`, `
        id: readArm
        interval: 600
        onTriggered: root.readArmed = root.readSeen
    }
`, `
    readonly property bool fits: sheet.height >= column.height + 27 && !!panel.screen && sheet.height + panel.margins.bottom <= panel.screen.height
    readonly property bool atEnd: fits && !more.below
`, "\n    readonly property int strip: 40 ")
	// Nothing else may say how much was drawn or start the delay.
	once(t, "readSeen = true", "readArm.restart()", "readArmed = root", "readArmed = false", "property bool readSeen: false", "property bool readArmed: false", "property real readTo: 0 ")
	if n := strings.Count(panelSource, "readTo = "); n != 3 {
		t.Errorf("%d places set readTo", n)
	}
	if strings.Contains(panelSource, "readArmed = true") {
		t.Error("only the delay may enable Allow")
	}
}

// Whatever makes the drawn part wrong, or takes the end out of view, counts.
// A drag of the old question must not move the new one.
func TestPanelReadsAnewAfterAChange(t *testing.T) {
	once(t, `
    onAtEndChanged: waitAgain()
    onOrderChanged: unreadText()
    onSurfaceChanged: unreadText()
    onTurnChanged: {
        unreadText();
`, `
        question.cancelFlick();
        question.enabled = false;
        question.enabled = true;
    }
`, `
    function waitAgain() {
        reading++;
        readSeen = false;
        readArmed = false;
        lookAgain();
    }
`, `
    function unreadText() {
        readTo = 0;
        waitAgain();
    }
`, `
                        onContentHeightChanged: root.unreadText()
                        onWidthChanged: root.unreadText()
`)
}

// There is a way back to skipped text, also without a pointer. The note keeps
// its height, because the height of the panel decides what the note says.
// At 321 px with only 320 drawn, even a one-pixel gap needs a way back.
func TestPanelLeadsBackToSkippedText(t *testing.T) {
	once(t, `
    readonly property string readNote: {
        if (!whole)
            return "This cannot be approved here.";
        if (!fits)
            return "Allow is off because this does not fit on the screen.";
        if (question.contentY > readTo)
            return "Some text was skipped. Allow needs all of it shown.";
        return more.below ? "Scroll to the end to allow." : "End of request.";
`, `
                        height: scrolls ? 30 : text ? implicitHeight : 0
`, `
                        id: onward
                        readonly property real place: Math.floor(Math.min(root.readTo, question.contentHeight - question.height))
                        visible: more.scrolls
`, `
                        label: "Keep reading"
                        subject: root.turn
                        enabled: question.contentY > root.readTo || Math.abs(question.contentY - place) > 1
                        onPressed: {
                            question.cancelFlick();
                            question.contentY = place;
                        }
`)
}

// Neither version may be cut short, hidden or left out for a screen reader.
func TestPanelShowsBothVersionsWhole(t *testing.T) {
	once(t, `
                            id: wording
                            y: root.both ? normal.height + 3 : 0
                            width: parent.width - 8
                            text: root.view.approval
                            color: root.ink
                            font.pixelSize: 14
                            lineHeight: 1.15
                            wrapMode: Text.Wrap
                        }
`, `
                            id: stored
                            visible: root.both
                            y: exact.y + exact.height + 3
                            width: wording.width
                            text: root.order
                            color: root.ink
                            font.pixelSize: 14
                            lineHeight: 1.15
                            horizontalAlignment: Text.AlignLeft
                            wrapMode: Text.Wrap
                        }
`, `
    readonly property string request: both ? normal.text + "\n" + view.approval + "\n" + exact.text + "\n" + order : view.approval
`)
}
