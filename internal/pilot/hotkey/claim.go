package hotkey

import (
	"errors"
	"fmt"
	"time"
)

// ErrUnknown says that this desktop can't tell what a key is used for.
var ErrUnknown = errors.New("AFK can't tell which keys this desktop uses")

// patience is how long the desktop may take for one call of this package, and
// afterwards to take back what a claim that failed has got. Together it is under 2 s.
const patience, regret = 1600 * time.Millisecond, 300 * time.Millisecond

// stamina is how long AFK tries to get its keys back after a reload. A test waits less.
var stamina = 10 * time.Second

// Action is what a key does.
type Action struct {
	Key  Key
	Args []string // what AFK is run with, where the desktop starts a program for a key
	Do   func()   // what is called, where the system tells AFK itself; each time on a goroutine of its own

	Locked bool // also while the screen is locked
}

// Claimed are keys that AFK has until Close.
type Claimed struct {
	lost  chan error
	close func() error
}

// Close gives the keys back. Calling it again returns the same.
func (c *Claimed) Close() error { return c.close() }

// Lost gets one error when the keys are gone and couldn't be had again. AFK then no
// longer follows the desktop: close and claim anew to try once more. AFK doesn't notice
// when another program removes its keys without a reload.
func (c *Claimed) Lost() <-chan error { return c.lost }

func usable(actions []Action) error {
	seen := map[Key]bool{}
	for _, a := range actions {
		if err := a.Key.check(); err != nil {
			return err
		} else if seen[a.Key] {
			return fmt.Errorf("%s can't do two things. Choose another key for one of them.", a.Key.Label())
		}
		seen[a.Key] = true
	}
	return nil
}

// inUse is the one error of a claim that trying again doesn't help.
type inUse struct{ error }

func taken(k Key, by string) error {
	return inUse{fmt.Errorf("Your desktop already uses %s for %s.", k.Label(), by)}
}
