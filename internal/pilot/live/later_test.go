package live

import (
	"os"
	"strings"
	"testing"
)

// A bad pattern that is built late must not wait for a request to be found.
func TestLaterPatternsBuild(t *testing.T) {
	warm()
}

// The voice of a drive session builds none of its own at the start of afk.
func TestVoicePatternsAreLater(t *testing.T) {
	for _, file := range []string{"echo.go", "../../../cmd/afk/pilot_drive_voice_linux.go", "../../../cmd/afk/pilot_drive_voice_words_linux.go"} {
		source, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) || strings.Contains(string(source), "regexp.MustCompile(") || strings.Contains(string(source), "regexp.Compile(") {
			t.Error(file, err)
		}
	}
}
