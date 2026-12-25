package companion

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for the panel. It opens no window.
func TestMain(m *testing.M) {
	if socket := os.Getenv("AFK_TEST_PANEL"); socket != "" {
		fakePanel(socket, os.Getenv("AFK_TEST_PANEL_MODE"))
		return
	}
	os.Exit(m.Run())
}

// runtimeDir gives run a private folder, which it has to leave empty.
func runtimeDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "afk") // a test's own folder can be too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("left behind: %v, %v", left, err)
		}
		os.RemoveAll(dir)
	})
	t.Setenv("XDG_RUNTIME_DIR", dir)
}

// standIn makes the command for a fake panel, which inherits nothing else. A
// test can add AFK_TEST_PANEL_MODE.
func standIn(_, socket string) (*exec.Cmd, error) {
	cmd := exec.Command(os.Args[0])
	// With -race a process that is done would still sleep for a second.
	cmd.Env = []string{"AFK_TEST_PANEL=" + socket, "GORACE=atexit_sleep_ms=0"}
	return cmd, nil
}

// insisted is the last question that "insist" answers.
const insisted = 40

func fakePanel(socket, mode string) {
	switch mode {
	case "broken":
		fmt.Fprintln(os.Stderr, "ERROR: no layer-shell\x1b[31m here")
		os.Exit(3)
	case "silent":
		time.Sleep(time.Minute)
		os.Exit(8)
	}
	c, err := net.Dial("unix", socket)
	if err != nil {
		os.Exit(4)
	}
	in := bufio.NewReader(c)
	if _, err := in.ReadString('\n'); err != nil { // the sprites
		os.Exit(5)
	}
	var last message
	for first := true; ; first = false {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if json.Unmarshal([]byte(line), &last) != nil {
			os.Exit(6)
		}
		if first && last.View.Transcript != "early" && mode != "unseen" {
			fmt.Fprintln(c, "shown")
		}
		// The transcript scripts what this panel sends.
		for word := range strings.SplitSeq(last.View.Transcript, ",") {
			switch word {
			case "":
			case "early": // a press before the first view is drawn
				fmt.Fprint(c, "start\nshown\n")
			case "die":
				os.Exit(7)
			case "deaf":
				time.Sleep(time.Minute)
			case "hang up": // but go on running, and take views
				_ = c.(*net.UnixConn).CloseWrite()
				time.Sleep(time.Minute)
			case "fail": // the connection goes first, then the process
				c.Close()
				time.Sleep(100 * time.Millisecond)
				fmt.Fprintln(os.Stderr, "ERROR: lost the screen")
				os.Exit(3)
			case "refuse", "stick": // take no more views, but press on
				if word == "refuse" {
					_ = c.(*net.UnixConn).CloseRead()
				}
				for {
					if _, err := fmt.Fprintf(c, "stop\nallow %d\n", last.Ask+1); err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			case "insist": // like stick, but for all the questions to come
				presses := "stop\n"
				for id := range insisted {
					presses += fmt.Sprintf("allow %d\n", id+1)
				}
				for {
					if _, err := fmt.Fprint(c, presses); err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			case "allow", "decline":
				fmt.Fprintln(c, word, last.Ask)
			case "stale":
				fmt.Fprintf(c, "allow %d\ndecline %[1]d\n", last.Ask-1)
			case "whole?", "detail?": // can it be allowed, and is it what the detail says?
				if word == "whole?" && last.Whole || word == "detail?" && last.View.Approval == last.View.Detail {
					fmt.Fprintln(c, "mute") // yes
				} else {
					fmt.Fprintln(c, "unmute")
				}
			default:
				if part, ok := strings.CutPrefix(word, "cut "); ok {
					fmt.Fprint(c, part)
					c.Close()
					time.Sleep(time.Minute)
				}
				fmt.Fprintln(c, word)
			}
		}
	}
}
