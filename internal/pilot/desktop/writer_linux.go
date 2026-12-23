package desktop

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed writer.py
var writerBridge string

var errWriter = errors.New("could not open isolated Writer. Check Bubblewrap, LibreOffice Writer with GTK 3 and Python UNO, and Wayland")

// One socketpair, namespace and Writer document per task. No host file
// paths, credentials, desktop bus or network enter the helper. Like any
// visible Wayland application it requires access to the compositor.
type writer struct {
	insertCode, previewCode string
	fd                      int
	live                    context.Context
	target                  Target
	last                    Snapshot
}

func writerDisplay() (*os.File, error) {
	dir, name := os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("WAYLAND_DISPLAY")
	if !filepath.IsAbs(dir) || name == "" || filepath.Base(name) != name || !strings.HasPrefix(name, "wayland-") {
		return nil, errors.New("Pilot Writer requires a local Wayland session")
	}
	// Pin the socket before consent. Do not resolve an environment path
	// again at launch, after a potentially long wait for the user.
	base, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errWriter
	}
	defer unix.Close(base)
	var st unix.Stat_t
	if unix.Fstat(base, &st) != nil || st.Mode&0077 != 0 || st.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("no private Wayland runtime directory available")
	}
	fd, err := unix.Openat(base, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("no Wayland display available")
	}
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != uint32(os.Geteuid()) {
		unix.Close(fd)
		return nil, errors.New("invalid Wayland display socket")
	}
	return os.NewFile(uintptr(fd), "wayland"), nil
}

func openWriter(ctx context.Context, wayland *os.File) (*writer, func(), error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, errWriter
	}
	child := os.NewFile(uintptr(fds[1]), "writer")
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap",
		"--unshare-all", "--die-with-parent", "--new-session",
		"--ro-bind", "/usr", "/usr", "--ro-bind", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64", "--symlink", "usr/bin", "/bin",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/tmp/home",
		"--ro-bind", "/etc/fonts", "/etc/fonts", "--ro-bind", "/etc/passwd", "/etc/passwd", "--ro-bind", "/etc/group", "/etc/group",
		"--ro-bind-try", "/etc/libreoffice", "/etc/libreoffice",
		"--perms", "0700", "--dir", "/tmp/rt", "--ro-bind-fd", "4", "/tmp/rt/wayland-0",
		"--chdir", "/tmp", "/usr/bin/python3", "-I", "-c", writerBridge)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin", "HOME=/tmp/home", "LANG=C.UTF-8", "XDG_RUNTIME_DIR=/tmp/rt",
		"WAYLAND_DISPLAY=wayland-0", "XDG_SESSION_TYPE=wayland", "GDK_BACKEND=wayland",
		"SAL_USE_VCLPLUGIN=gtk3", "GIO_USE_VFS=local", "NO_AT_BRIDGE=1", "GTK_USE_PORTAL=0", "DBUS_SESSION_BUS_ADDRESS=disabled:"}
	cmd.ExtraFiles = []*os.File{child, wayland}
	err = cmd.Start()
	child.Close()
	if err != nil {
		cancel()
		unix.Close(fds[0])
		return nil, nil, errWriter
	}
	live, exited := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		exited(ErrTarget)
		close(done)
	}()
	closeApp := func() {
		cancel()
		unix.Close(fds[0])
		<-done
	}
	w := &writer{fd: fds[0], live: live, target: Target{Process: rand.Text(), Window: "writer", Field: "body", Button: "print-preview"}}
	w.last = Snapshot{Target: w.target, Eligible: true, Revision: 1}
	// Separate one-use codes. Neither the terminal prompt nor the model
	// supplies the answer. The user must find it inside Writer.
	for w.insertCode == w.previewCode {
		n, err := rand.Int(rand.Reader, big.NewInt(100000000))
		if err != nil {
			closeApp()
			return nil, nil, errWriter
		}
		codes := fmt.Sprintf("%08d", n.Int64())
		w.insertCode, w.previewCode = codes[:4], codes[4:]
	}
	if unix.Send(w.fd, []byte(w.insertCode+w.previewCode), unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL) != nil {
		closeApp()
		return nil, nil, errWriter
	}
	start, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if _, err := w.Observe(start); err != nil {
		closeApp()
		return nil, nil, errWriter
	}
	return w, closeApp, nil
}

func (w *writer) Observe(ctx context.Context) (Snapshot, error) {
	if ctx.Err() != nil || unix.Send(w.fd, []byte("observe"), unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL) != nil {
		return Snapshot{}, ErrTarget
	}
	want := "empty\nDefault\n"
	if w.last.Preview != "" {
		want = string(Preview) + " " + w.last.AppliedID + "\nPrintPreview\n" + w.last.Preview
	} else if w.last.Draft != "" {
		want = string(SetDraft) + " " + w.last.AppliedID + "\nDefault\n" + w.last.Draft
	}
	buf := make([]byte, len(want)+1)
	for ctx.Err() == nil {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}}, 40)
		if err == unix.EINTR || err == nil && n == 0 {
			continue
		}
		if err != nil {
			break
		}
		n, _, err = unix.Recvfrom(w.fd, buf, unix.MSG_DONTWAIT)
		if err == nil && string(buf[:n]) == want {
			return w.last, nil
		}
		break
	}
	return Snapshot{}, ErrTarget
}

// The helper serializes checks and UNO actions against its bound window.
// The controller only credits the effect after a matching readback.
func (w *writer) TryPost(ctx context.Context, s Step) error {
	next := w.last
	if s.Before != next || s.ID == "" || s.ID == next.AppliedID || !validDraft(s.Draft) {
		return ErrTarget
	}
	msg := map[string]string{"action": string(s.Action), "id": s.ID}
	switch {
	case s.Action == SetDraft && next.Draft == "":
		msg["text"] = s.Draft
		next.Draft = s.Draft
	case s.Action == Preview && next.Draft == s.Draft && next.Preview == "":
		next.Preview = s.Draft
	default:
		return ErrTarget
	}
	data, err := json.Marshal(msg)
	if err != nil || len(data) >= 4096 || ctx.Err() != nil || unix.Send(w.fd, data, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL) != nil {
		return ErrUnverified
	}
	next.AppliedID = s.ID
	next.Revision++
	w.last = next
	return nil
}
