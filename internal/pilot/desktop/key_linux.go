package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const keyCheck = 100 * time.Millisecond

// On compositors that leave the portal shortcut unassigned, a user-defined
// global key can launch "afk pilot stop". The listener has one operation:
// connecting triggers Stop. It receives no words, paths or commands.
func stopAddress() (*net.UnixAddr, error) {
	// Clean first: a trailing slash makes Lstat follow a linked directory. The
	// cleaned path must still open the directory that was named, since ".."
	// after a link leads elsewhere.
	named := os.Getenv("XDG_RUNTIME_DIR")
	dir := filepath.Clean(named)
	opened, err := os.Stat(named)
	if err != nil || !privateDir(dir) || !names(dir, opened) {
		return nil, errors.New("Pilot Stop needs a private desktop runtime directory")
	}
	return &net.UnixAddr{Net: "unix", Name: filepath.Join(dir, "afk-pilot-stop.sock")}, nil
}

func privateDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && filepath.IsAbs(dir) && info.IsDir() && info.Mode().Perm()&0077 == 0 && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

// names reports whether path still leads to node with unchanged access. The
// caller keeps node open, so its inode number cannot be reused meanwhile.
func names(path string, node os.FileInfo) bool {
	info, err := os.Lstat(path)
	return err == nil && os.SameFile(info, node) && info.Mode() == node.Mode()
}

// quiet reports whether no press is queued on l. It never waits, and treats
// a listener it cannot read as pressed.
func quiet(l *net.UnixListener) bool {
	raw, err := l.SyscallConn()
	if err != nil {
		return false
	}
	var fd int
	var pending error
	if raw.Control(func(s uintptr) { fd, _, pending = syscall.Accept4(int(s), syscall.SOCK_CLOEXEC) }) != nil {
		return false
	}
	if pending == nil {
		syscall.Close(fd)
	}
	return pending == syscall.EAGAIN
}

// PressStop delivers one press. It returns once the session has hung up, or
// after a second if that is still busy. The press then stays queued.
func PressStop() error {
	addr, err := stopAddress()
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", addr.Name, time.Second)
	if err != nil {
		return errors.New("no native Pilot session waiting for Stop")
	}
	// The session must see when this process started, which it cannot once the
	// process is gone. Only the end of the connection is awaited, not a reply.
	c.SetReadDeadline(time.Now().Add(time.Second))
	c.Read(make([]byte, 1))
	return c.Close()
}

// KeyGuard tests and then watches the same private socket. Keep its reader
// independent from all task work. A second connection revokes the session,
// even while the browser is starting or the model is stalled. So does losing
// the socket, its lock or the private directory, since a press could then no
// longer arrive. Paths are polled: a replacement can go unnoticed for about
// keyCheck and receive a press meant for this session. One that is undone
// between polls is never noticed. A second session can overlap this one if the
// lock is deleted.
//
// prompt must return once its text is visible. A connection queued by then is
// refused, and so is a test press from a process that started before then or
// cannot be identified. Either ends the session before run. If the desktop is
// slow to launch the process for an earlier key press, that delay is not
// visible here and the press counts as the test. Once tested, any connection
// ends the session, however old.
func KeyGuard(parent context.Context, prompt func(string), run func(context.Context) error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	addr, err := stopAddress()
	if err != nil {
		return err
	}
	// Hold the directory open too, so that intact can tell it from another
	// private directory at the same path.
	root, err := os.OpenFile(filepath.Dir(addr.Name), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errors.New("cannot secure the Pilot Stop shortcut in the runtime directory")
	}
	defer root.Close()
	dir, err := root.Stat()
	if err != nil {
		return errors.New("cannot secure the Pilot Stop shortcut in the runtime directory")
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
	// Another session may own a newer lock file. Check before removing its socket.
	held, err := lock.Stat()
	if err != nil || !held.Mode().IsRegular() || !names(lock.Name(), held) {
		return errors.New("cannot secure the Pilot Stop shortcut in the runtime directory")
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
	defer l.Close()
	// Close would unlink whatever has this name by then, even a successor.
	l.SetUnlinkOnClose(false)
	// The descriptor does not expose its path's inode. If the path changed
	// since bind, the test press goes elsewhere and work never starts.
	bound, err := os.Lstat(addr.Name)
	if err != nil || bound.Mode()&os.ModeSocket == 0 {
		return errLost
	}
	intact := func() bool {
		return privateDir(root.Name()) && names(root.Name(), dir) && names(lock.Name(), held) && names(addr.Name, bound)
	}
	ctx, cancel := context.WithCancelCause(parent)
	var watchers sync.WaitGroup
	defer func() {
		cancel(nil)
		// Without the lock this name may belong to a successor. Leave it.
		// The check and removal are not atomic. If the lock file is deleted
		// in between, a successor can bind and lose its socket here. Its own
		// checks then cancel it within about keyCheck.
		if intact() {
			os.Remove(addr.Name)
		}
		l.Close()
		watchers.Wait()
	}()
	prompt("Press the key you bound to “afk pilot stop” to test it. Press it again to end the session. No key yet? Add this command to your desktop shortcuts first.")
	armed, err := bootTime()
	if err != nil {
		return errUnproven
	}
	if !quiet(l) {
		return errEarly
	}
	tested := make(chan struct{})
	watchers.Go(func() {
		for n := 0; n < 2; n++ {
			c, err := l.AcceptUnix()
			if err != nil {
				cancel(errLost)
				return
			}
			if n == 0 {
				err = startedSince(c, armed)
			}
			c.Close()
			if err != nil {
				cancel(err)
				return
			}
			if n == 0 {
				close(tested)
			}
		}
		cancel(nil)
	})
	watchers.Go(func() {
		tick := time.NewTicker(keyCheck)
		defer tick.Stop()
		for intact() {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
		cancel(errLost)
	})
	var task error
	select {
	case <-ctx.Done():
	case <-time.After(90 * time.Second):
		return errors.New("Stop key not tested. Set a global shortcut for “afk pilot stop”, then retry.")
	case <-tested:
		if !intact() {
			cancel(errLost)
		}
		if ctx.Err() == nil {
			task = run(ctx)
		}
	}
	// A task may finish its cleanup successfully after the Stop press.
	if parent.Err() != nil {
		return sessionError(parent.Err(), task)
	}
	return sessionError(context.Cause(ctx), task)
}
