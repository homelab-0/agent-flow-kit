package companion

import (
	_ "embed"
	"strings"
	"testing"
)

//go:embed companion.qml
var panelSource string

// Text from a session must stay text.
func TestPanelDrawsPlainTextOnly(t *testing.T) {
	src := panelSource
	for _, bad := range []string{"RichText", "StyledText", "MarkdownText", "AutoText", "Qt.openUrl", "Process {", "eval(", "createQmlObject", "execDetached"} {
		if strings.Contains(src, bad) {
			t.Error("found", bad)
		}
	}
	if strings.Count(src, "Text {") != 1 || !strings.Contains(src, "component Label: Text {\n        textFormat: Text.PlainText") {
		t.Error("every string must go through Label")
	}
	if !strings.Contains(src, "WlrKeyboardFocus.None") {
		t.Error("the panel must not take the keyboard")
	}
}

// These checks cover the source. Scrolling also needs a running panel.
func TestPanelWaitsForBothVersions(t *testing.T) {
	src := panelSource
	for _, want := range []string{
		"order = message.order;",
		"text: root.order\n",
		"contentHeight: root.both ? stored.y + stored.height : wording.height\n",
		"readonly property bool below: question.contentY + question.height < question.contentHeight - 2\n",
		"enabled: root.armed && root.whole && !more.below\n",
		"onTriggered: root.armed = root.seen\n",
		"subject: root.mutes\n",
		"began === button.subject && surface === root.surface",
		`text: !root.whole ? "This cannot be approved here." : question.contentHeight <= question.height + 2 ? "" : more.below ? "Scroll to the end to allow." : "End of request."` + "\n",
		// A new question starts at its top, and its buttons wait again.
		`
        if (message.ask !== ask) {
            ask = message.ask;
            armed = false;
            question.contentY = 0;
            arm.restart();
        }
`,
		`
                            id: stored
                            visible: root.both
`,
	} {
		if strings.Count(src, want) != 1 {
			t.Errorf("want %q once", want)
		}
	}
	if strings.Contains(src, "Too long") {
		t.Error("length is only one of the reasons for a refusal")
	}
}
