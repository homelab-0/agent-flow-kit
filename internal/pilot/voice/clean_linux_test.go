package voice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// cleaning is listening with a pipewire that adds its node to the graph.
func cleaning(t *testing.T, pipewire string) (dir string) {
	t.Helper()
	dir = listening(t, withDefault("laptop"), "head -c 128000 /dev/zero; exec sleep 60")
	t.Setenv("XDG_RUNTIME_DIR", dir)
	script(t, dir, "pipewire", "D="+dir+`; echo $$ >> $D/pids; cp "$2" $D/config; echo "$1 $2" >> $D/helpers
node=$(sed -n 's/.*source.props = { node.name = "\([^"]*\)".*/\1/p' "$2")
added() { sed '1s/^\[*/[{"type":"PipeWire:Interface:Node","info":{"props":{"node.name":"'$node'","media.class":"Audio\/Source\/Internal"}}},/' $D/graph > $D/next && mv $D/next $D/graph; }
`+pipewire)
	return dir
}

// left fails if a program still runs, as none may once ListenClean has returned.
func left(t *testing.T, dir string) {
	t.Helper()
	pids, err := os.ReadFile(dir + "/pids")
	for _, pid := range strings.Fields(string(pids)) {
		if n, _ := strconv.Atoi(pid); alive(n) {
			t.Error("still running", n, err)
		}
	}
}

var cleanNode = regexp.MustCompile(`--target (afk-[A-Z0-9]{26}) `)

func TestInputListenClean(t *testing.T) {
	const works = "added; exec sleep 60"
	for name, tc := range map[string]struct {
		pipewire string
		targets  int // recorders of the cancelled sound
		plain    int // and of the microphone itself
	}{
		"works":         {works, 1, 0},
		"no module":     {"exit 254", 0, 1},
		"never starts":  {"exec sleep 60", 0, 1},
		"is not linked": {"touch $D/mute; " + works, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := cleaning(t, tc.pipewire)
			// A recorder that gets nothing exits, as pw-record does without its target.
			script(t, dir, "pw-record", `echo "$*" >> `+dir+`/starts; echo $$ >> `+dir+`/pids
case "$*" in *afk-*) [ -e `+dir+`/mute ] && exit 1;; esac; head -c 128000 /dev/zero; exec sleep 60`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := Input{"headset", "Headset"}.ListenClean(ctx, wordless, func(Event) {
				if left, _ := filepath.Glob(dir + "/afk-voice-*"); len(left) > 0 {
					t.Error("the config is still there", left)
				}
				cancel()
			})
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
			left(t, dir)
			ran := starts(dir)
			config, _ := os.ReadFile(dir + "/config")
			if len(cleanNode.FindAllString(ran, -1)) != tc.targets || strings.Count(ran, "--target headset ") != tc.plain || strings.Count(ran, "\n") != tc.targets+tc.plain ||
				!strings.Contains(string(config), `target.object = "headset"`) || strings.Contains(string(config), "%!") {
				t.Errorf("recorders %s\n%s", ran, config)
			}
		})
	}
}

// Once it was heard, the microphone is never opened again.
func TestInputListenCleanEndsOnce(t *testing.T) {
	dir := cleaning(t, "added; exec sleep 60")
	script(t, dir, "pw-record", `echo "$*" >> `+dir+`/starts; head -c 64000 /dev/zero; exit 1`)
	err := Input{"headset", "Headset"}.ListenClean(t.Context(), wordless, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "Headset stopped") || strings.Count(starts(dir), "\n") != 1 {
		t.Error(err, starts(dir))
	}
	left(t, dir)
}

func TestInputListenCleanTidies(t *testing.T) {
	dir := cleaning(t, "exit 1")
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead, keep := fmt.Sprintf("afk-voice-%d-1", gone.Process.Pid), []string{fmt.Sprintf("afk-voice-%d-1", os.Getppid()), "afk-voice-notes-1", "afk-voice-0-1", "other"}
	for _, name := range append(keep, dead) {
		if err := os.MkdirAll(filepath.Join(dir, name, "in"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_ = Input{"headset", "Headset"}.listenClean(t.Context(), wordless, func(Event) {})
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error("removed", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, dead)); !os.IsNotExist(err) {
		t.Error("left", dead, err)
	}
}

func TestInputListenCleanOpensNothing(t *testing.T) {
	dir, refusal := cleaning(t, "added; exec sleep 60"), errors.New("refused")
	refused := Input{"headset", "Headset"}.ListenClean(turn.WithCheck(t.Context(), func() error { return refusal }), wordless, func(Event) {})
	gone := Input{"gone", "Gone"}.ListenClean(t.Context(), wordless, func(Event) {})
	if _, err := os.Stat(dir + "/helpers"); err == nil || starts(dir) != "" || !errors.Is(refused, refusal) || gone == nil || !strings.Contains(gone.Error(), "Gone is not connected") {
		t.Error("something was opened, or not for this reason", refused, gone)
	}
}
