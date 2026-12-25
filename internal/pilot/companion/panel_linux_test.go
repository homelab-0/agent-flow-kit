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
