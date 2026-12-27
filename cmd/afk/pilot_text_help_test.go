package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// A bare afk pilot can open the voice panel, so advice for someone who wants to type or
// needs a private link has to name --text or --print. This reads the sources, because the
// page is JavaScript and some of the texts are not for this system.
func TestPilotTextAdviceNamesItsMode(t *testing.T) {
	advice := regexp.MustCompile(`(?i)\b(?:run|use|open|from|or) afk pilot\b( (?:--text|--print|voice|talk|writer|inspect|stop)\b)?`)
	for file, want := range map[string][]string{
		"pilot_voice.go":                                {"To type instead, run afk pilot --text."},
		"pilot_voice_linux.go":                          {"To type instead, run afk pilot --text."},
		"pilot_voice_other.go":                          {"Use afk pilot --text to type in your browser.", "Use afk pilot --text to type instead."},
		"pilot_writer_other.go":                         {"Use afk pilot --text for the text companion."},
		"../../internal/pilot/desktop/inspect_other.go": {"Use afk pilot --text for the text companion"},
		"../../internal/pilot/server.go":                {"Run afk pilot --text to open it again, or afk pilot --print for a new link."},
		"../../internal/pilot/pilot.js": {
			"Session ended. Run afk pilot --text to reconnect.",
			"finish('Run afk pilot --text to reconnect.')",
			"Run afk pilot --text to start, or afk pilot --print for a private link.",
			"Run afk pilot --print for a fresh link.",
		},
	} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range want {
			if !strings.Contains(string(source), text) {
				t.Errorf("%s does not say %q", file, text)
			}
		}
		for _, found := range advice.FindAllStringSubmatch(string(source), -1) {
			if found[1] == "" {
				t.Errorf("%s says %q without --text or --print", file, found[0])
			}
		}
	}
}

func TestPilotUsageNamesTextAndVoice(t *testing.T) {
	const line = "\n  afk pilot [--text|--print]         voice panel (Sway, Hyprland) or text companion in your browser\n"
	if strings.Count(usage, line) != 1 || strings.Count(usage, "\n  afk pilot ") != 1 {
		t.Error("afk --help does not name the voice panel and the text companion once")
	}
}
