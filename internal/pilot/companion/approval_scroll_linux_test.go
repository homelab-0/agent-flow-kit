package companion

import (
	"regexp"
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

// Text a pixel or two taller than its area can still be moved, and a lost
// surface starts the reading again. At 310.5 px of text in 309 px, a view left
// at 1.5 has to lead back to the top. So any excess shows the button, while the
// end of the text keeps its own tolerance.
func TestPanelLeadsBackFromTheSmallestScroll(t *testing.T) {
	once(t, `
                        id: more
                        readonly property bool below: question.contentY + question.height < question.contentHeight - 2
                        // Any excess can be scrolled, so it needs a way back even
                        // where below ignores it.
                        readonly property bool scrolls: question.contentHeight > question.height
`, `
                        text: scrolls || !root.whole ? root.readNote : ""
`)
	// The bar and the button go by it, and nothing else may hide them.
	if n := strings.Count(panelSource, "\n                        visible: more.scrolls\n"); n != 2 {
		t.Errorf("%d items show when the text scrolls", n)
	}
}

// A short question that does not fit has no note below it, so the reason takes
// the place of the title. No place or size may depend on that: one that did
// could change fits, and so itself.
func TestPanelSaysWhyAShortQuestionIsOff(t *testing.T) {
	once(t, `
    readonly property bool cramped: whole && !fits && !more.scrolls && !!panel.screen && column.height + 28 + panel.margins.bottom > panel.screen.height
`, `
                        id: asking
                        visible: !root.cramped
                        x: 12
                        y: 10
                        text: "Pilot needs your approval"
                        color: root.warn
                        font.weight: Font.DemiBold
                    }
                    Label {
                        visible: root.cramped
                        x: 12
                        y: asking.y
                        width: parent.width - 24
                        height: asking.height
                        text: root.readNote
                        color: root.warn
                        // One line, smaller if it has to be.
                        fontSizeMode: Text.HorizontalFit
                        minimumPixelSize: 8
                    }
`, `
                        y: asking.y + asking.height + 6
`)
	if n := strings.Count(panelSource, "cramped"); n != 3 {
		t.Errorf("cramped is in %d places, want its definition and the two labels", n)
	}
	if n := strings.Count(panelSource, "asking."); n != 4 {
		t.Errorf("%d uses of the place of the title", n)
	}
}

// The area of the question is limited, cuts off what it does not show, and has
// nothing drawn over it. The other checks count what is in view by its place.
func TestPanelShowsTheQuestionUncovered(t *testing.T) {
	once(t, `
                        id: question
                        x: 12
                        y: asking.y + asking.height + 6
                        width: parent.width - 24
                        height: Math.min(contentHeight, Math.max(60, (panel.screen ? panel.screen.height : 720) - 380), 360)
                        contentHeight: root.both ? stored.y + stored.height : wording.height
                        // Another layout moves the text, so readTo is wrong.
                        onContentHeightChanged: root.unreadText()
                        onWidthChanged: root.unreadText()
                        boundsBehavior: Flickable.StopAtBounds
                        clip: true
                        Label {
                            id: normal
`, "\n    onFitsChanged: redraw()\n")
	// The other checks could not tell code in a block comment from the rest.
	if strings.Contains(panelSource, "/*") {
		t.Error("found a block comment")
	}
	_, box, ok := strings.Cut(panelSource, "\n                    visible: root.view.approval !== \"\"\n")
	box, _, end := strings.Cut(box, "\n                // Says why Start is off.")
	if !ok || !end {
		t.Fatal("no box with the question")
	}
	for _, bad := range []string{"opacity", " z:", "scale:", "rotation:", "transform:", "layer."} {
		if strings.Contains(box, bad) {
			t.Errorf("found %q around the question", bad)
		}
	}
	// In the order they are drawn: the title or the reason, the question with
	// its two versions, the note, the bar and the buttons.
	want := "Label Label Flickable Label Label Rectangle Label Label Label Rectangle Action Row Action Action"
	var items []string
	for _, m := range regexp.MustCompile(`\b([A-Z]\w*) \{`).FindAllStringSubmatch(box, -1) {
		items = append(items, m[1])
	}
	if got := strings.Join(items, " "); got != want {
		t.Errorf("the box draws %s, want %s", got, want)
	}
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
