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
		fakePanel(socket)
		return
	}
	os.Exit(m.Run())
}

// standIn makes the command for a fake panel, which inherits nothing else.
func standIn(_, socket string) (*exec.Cmd, error) {
	cmd := exec.Command(os.Args[0])
	// With -race a process that is done would still sleep for a second.
	cmd.Env = []string{"AFK_TEST_PANEL=" + socket, "GORACE=atexit_sleep_ms=0"}
	return cmd, nil
}

func fakePanel(socket string) {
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
		if first && last.View.Transcript != "early" {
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
