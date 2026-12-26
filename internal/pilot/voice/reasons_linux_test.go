package voice

import (
	"errors"
	"os"
	"testing"
)

// Callers can tell a missing pw-record from everything else, whatever keeps it from being
// used. None of these programs starts.
func TestNoRecorderReason(t *testing.T) {
	const text = "pw-record not found. Voice needs PipeWire's recorder"
	for name, tc := range map[string]struct {
		make func(dir string)
		path string // before dir on PATH
		want bool
	}{
		"missing":        {func(dir string) { script(t, dir, "pw-dump", "exit 1") }, "", true},
		"not a program":  {func(dir string) { put(t, dir+"/pw-record", "private") }, "", true},
		"a folder":       {func(dir string) { _ = os.Mkdir(dir+"/pw-record", 0o700) }, "", true},
		"relative":       {func(dir string) { script(t, dir, "pw-record", "exit 1"); t.Chdir(dir) }, ".:", true},
		"only no lister": {func(dir string) { script(t, dir, "pw-record", "exit 1") }, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			tc.make(dir)
			t.Setenv("PATH", tc.path+dir)
			_, err := FindRecorder()
			if err == nil || errors.Is(err, ErrNoRecorder) != tc.want || (err.Error() == text) != tc.want {
				t.Errorf("found %v", err)
			}
			if got := (Input{ID: "headset"}).Listen(t.Context(), wordless, nil); got == nil || got.Error() != err.Error() || errors.Is(got, ErrNoRecorder) != tc.want {
				t.Errorf("listened %v", got)
			}
		})
	}
	if errors.Is(errors.New(text), ErrNoRecorder) || errors.Is(errNoList, ErrNoRecorder) {
		t.Error("other errors pass for it")
	}
}
