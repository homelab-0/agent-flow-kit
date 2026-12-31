package hotkey

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// command is how the shell starts AFK with args. Every byte that means something to
// the shell or to a configuration is written as a number, so that neither can take
// a part of a path for something else.
func command(program string, args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("AFK doesn't know what to run for the key.")
	}
	var words []string
	for _, word := range append([]string{program}, args...) {
		var out strings.Builder
		plain := word != ""
		for _, c := range []byte(word) {
			switch {
			case c < ' ' || c == 0x7f:
				return "", fmt.Errorf("The path of AFK has a line break or another control character in it (%q), so the desktop can't start it for a key.", word)
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("/._-", c) >= 0:
				out.WriteByte(c)
			default:
				plain = false
				fmt.Fprintf(&out, `\%03o`, c)
			}
		}
		if plain {
			words = append(words, word)
		} else {
			words = append(words, "\"`printf '"+out.String()+"'`\"")
		}
	}
	return strings.Join(words, " "), nil
}

var program = installed // a test puts another path here

var own struct {
	sync.Once
	path string
}

// installed is the path of AFK, as it was the first time. Later the system may name a
// place that an update has moved the running program to.
func installed() (string, error) {
	own.Do(func() {
		path, _ := os.Executable()
		own.path = lasting(path)
	})
	return present(own.path)
}

// lasting is a link on PATH to the same program, if there is one. It stays when an
// update puts the program in a folder with another version in its name.
func lasting(path string) string {
	program, err := os.Stat(path)
	for _, name := range []string{filepath.Base(os.Args[0]), filepath.Base(path)} {
		link, _ := exec.LookPath(name)
		if other, failed := os.Stat(link); err == nil && failed == nil && filepath.IsAbs(link) && os.SameFile(program, other) {
			return link
		}
	}
	return path
}

func present(path string) (string, error) {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("AFK was updated or moved, so its keys would start nothing. Start AFK again.")
	}
	return path, nil
}

func (a Action) command() (string, error) {
	path, err := program()
	if err != nil {
		return "", err
	}
	return command(path, a.Args)
}

// xkb is the name a desktop has for the key. F13 and up go by their place, and so do
// digits, because on some keyboards they need Shift.
func (k Key) xkb() string {
	about, _ := find(k.Name)
	if about.code >= 191 || k.Name[0] <= '9' {
		return "code:" + strconv.Itoa(about.code)
	}
	return strings.Fields(about.syms)[0]
}

// lua and older are the key as Hyprland reads it in its two formats.
func (k Key) lua(name string) string {
	return k.join("SUPER", "CTRL", "ALT", "SHIFT", " + ", name)
}

func (k Key) older(name string) string {
	return strings.TrimSpace(k.join("SUPER", "CTRL", "ALT", "SHIFT", " ", "")) + "," + name
}

// modmask is the modifiers as numbers of XKB.
func (k Key) modmask() (mask int) {
	for bit, held := range map[int]bool{1: k.Shift, 4: k.Ctrl, 8: k.Alt, 64: k.Super} {
		if held {
			mask |= bit
		}
	}
	return mask
}
