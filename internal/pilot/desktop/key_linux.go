package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// On compositors that leave the portal shortcut unassigned, a user-defined
// global key can launch "afk pilot stop". The listener has one operation:
// connecting triggers Stop. It receives no words, paths or commands.
func stopAddress() (*net.UnixAddr, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("Pilot Stop needs a private desktop runtime directory")
	}
	return &net.UnixAddr{Net: "unix", Name: filepath.Join(dir, "afk-pilot-stop.sock")}, nil
}

func PressStop() error {
	addr, err := stopAddress()
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", addr.Name, time.Second)
	if err != nil {
		return errors.New("no native Pilot session waiting for Stop")
	}
	return c.Close()
}

// KeyGuard tests and then watches the same private socket. Keep its reader
// independent from all task work. A second connection revokes the session,
// even while the browser is starting or the model is stalled.
func KeyGuard(parent context.Context, prompt func(string), run func(context.Context) error) error {
	addr, err := stopAddress()
	if err != nil {
		return err
	}
	// A crash releases the lock even though the socket pathname survives.
	// Never probe a live socket: a connection is itself the Stop command.
	lock, err := os.OpenFile(addr.Name+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return errors.New("cannot secure the Pilot Stop shortcut in the runtime directory")
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("Pilot Stop is busy. Close the other session first.")
	}
	if info, err := os.Lstat(addr.Name); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(addr.Name); err != nil {
			return errors.New("could not clear the previous Pilot Stop socket")
		}
	}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		return errors.New("Pilot Stop is busy. Close the other session or check your runtime directory.")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	tested, done := make(chan struct{}), make(chan struct{})
	prompt("Press the key you bound to “afk pilot stop” to test it. Press it again to end the session. No key yet? Add this command to your desktop shortcuts first.")
	go func() {
		defer close(done)
		defer cancel()
		for n := 0; n < 2; n++ {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			c.Close()
			if n == 0 {
				close(tested)
			}
		}
	}()
	defer func() { l.Close(); <-done }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(90 * time.Second):
		return errors.New("Stop key not tested. Set a global shortcut for “afk pilot stop”, then retry.")
	case <-tested:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := run(ctx); err != nil {
			return err
		}
		// A task may finish its cleanup successfully after the Stop press.
		return ctx.Err()
	}
}
