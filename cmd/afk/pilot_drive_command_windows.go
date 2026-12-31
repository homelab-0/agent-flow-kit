package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/windows"
)

// Some terminals that people use on Windows are none for other programs.
const pilotTerminalHint = " Start it in Windows Terminal."

var (
	pilotKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	pilotUser32   = windows.NewLazySystemDLL("user32.dll")
)

// findPilotDesktop refuses where nobody could see what AFK does, and as a user whose
// afk pilot stop would look for the session under another name.
func findPilotDesktop() error {
	const flags, visible = 1, 1 // UOI_FLAGS, WSF_VISIBLE
	var session, size uint32
	var station [3]uint32 // USEROBJECTFLAGS, the flags last
	err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	handle, _, _ := pilotUser32.NewProc("GetProcessWindowStation").Call()
	ok, _, _ := pilotUser32.NewProc("GetUserObjectInformationW").Call(handle, flags, uintptr(unsafe.Pointer(&station)), unsafe.Sizeof(station), uintptr(unsafe.Pointer(&size)))
	if err != nil || session == 0 || ok == 0 || station[2]&visible == 0 {
		return errors.New("there is no desktop here, as over SSH or in a service. Start it on the desktop that AFK is to use")
	}
	me, err := pilotUser(windows.GetCurrentProcessId())
	if err != nil {
		return err
	}
	var shell uint32 // 0 if there is none, and so nobody to compare with
	_, _ = windows.GetWindowThreadProcessId(windows.GetShellWindow(), &shell)
	if owner, err := pilotUser(shell); shell != 0 && (err != nil || !owner.Equals(me)) {
		return errors.New("AFK runs as a different user than this desktop, so afk pilot stop could not reach it. Start it as yourself, without administrator rights")
	}
	return nil
}

// pilotUser is whom a program runs as.
func pilotUser(pid uint32) (*windows.SID, error) {
	var token windows.Token
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err == nil {
		defer windows.CloseHandle(process)
		err = windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token)
	}
	if err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

// pilotNoDumps keeps Windows Error Reporting from being called for a crash, also of the
// programs that AFK starts, and heaps out of what it might still write.
func pilotNoDumps() {
	windows.SetErrorMode(windows.SEM_FAILCRITICALERRORS | windows.SEM_NOGPFAULTERRORBOX | windows.SEM_NOOPENFILEERRORBOX)
	_, _, _ = pilotKernel32.NewProc("WerSetFlags").Call(1 | 32) // WER_FAULT_REPORTING_FLAG_NOHEAP, WER_FAULT_REPORTING_NO_UI
}

// pilotQuit ends AFK while a thread may hang in Windows' sound system. The usual way tells
// each DLL first, and so could wait forever for a lock that this thread has.
func pilotQuit(code int) {
	_ = windows.TerminateProcess(windows.CurrentProcess(), uint32(code))
}

// pilotTidy puts what AFK and its CLIs write for a while, such as pictures, into one
// folder. Nothing else uses it, so the next session can empty it if this one is killed.
func pilotTidy() {
	_, me, err := pilotPipeName()
	if err != nil {
		return
	}
	if dir := pilotOwnFolder(filepath.Join(os.TempDir(), "afk-pilot-drive-"+me.String())); dir != "" {
		_ = os.Setenv("TMP", dir) // Windows looks at this one first
		_ = os.Setenv("TEMP", dir)
	}
}

// The second also comes when the window is closed or the person signs out.
var pilotEndings = []os.Signal{os.Interrupt, syscall.SIGTERM}

func openPilotTerminal(in, out *os.File) (pilotTerminal, error) {
	c := &pilotConsole{in: windows.Handle(in.Fd())}
	screen := windows.Handle(out.Fd())
	var keys, shows uint32
	if err := errors.Join(windows.GetConsoleMode(c.in, &keys), windows.GetConsoleMode(screen, &shows)); err != nil {
		return pilotTerminal{}, err
	}
	restore := func() {
		_ = windows.SetConsoleMode(screen, shows)
		_ = windows.SetConsoleMode(c.in, keys)
	}
	// Extended flags alone turn quick edit off, in which a click into an old console
	// window selects text and so holds up all that AFK writes. Without the others, Ctrl+C
	// is a key like any other, and neither the mouse nor the size comes as input.
	if err := errors.Join(windows.SetConsoleMode(c.in, windows.ENABLE_EXTENDED_FLAGS|windows.ENABLE_VIRTUAL_TERMINAL_INPUT),
		windows.SetConsoleMode(screen, shows|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)); err != nil {
		restore()
		return pilotTerminal{}, errors.New("this console window is too old for it, or in legacy mode. Start it in Windows Terminal")
	}
	return pilotTerminal{keys: c, left: c.left, bulk: 3, restore: restore, resized: func(redraw func()) {
		for w, h, _ := term.GetSize(out.Fd()); ; time.Sleep(200 * time.Millisecond) {
			if nw, nh, _ := term.GetSize(out.Fd()); nw != w || nh != h {
				w, h = nw, nh
				redraw()
			}
		}
	}}, nil
}

// pilotConsole reads the records of a console itself. Go's own reading takes Ctrl+Z for
// the end, and what was typed ahead could only be counted together with mouse and size.
type pilotConsole struct {
	in   windows.Handle
	mu   sync.Mutex // never held while waiting for a key
	keys pilotKeys
	rest []byte // of records already taken
}

func (c *pilotConsole) records(from string, most uint32) ([]pilotRecord, error) {
	all, n := make([]pilotRecord, most), uint32(0)
	ok, _, err := pilotKernel32.NewProc(from).Call(uintptr(c.in), uintptr(unsafe.Pointer(&all[0])), uintptr(most), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return nil, err
	}
	return all[:n], nil
}

func (c *pilotConsole) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		n := copy(p, c.rest)
		c.rest = c.rest[n:]
		c.mu.Unlock()
		if n > 0 || len(p) == 0 {
			return n, nil
		}
		records, err := c.records("ReadConsoleInputW", 256)
		if err != nil {
			return 0, err
		}
		c.mu.Lock()
		c.rest = c.keys.bytes(records)
		c.mu.Unlock()
	}
}

// left counts exactly what Read will still give out for the records that wait now. If
// Windows doesn't say, something waits: that only makes AFK ask again.
func (c *pilotConsole) left() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	var waiting uint32
	unsure := windows.GetNumberOfConsoleInputEvents(c.in, &waiting)
	records, err := c.records("PeekConsoleInputW", waiting+1)
	if errors.Join(unsure, err) != nil {
		return len(c.rest) + int(waiting) + 1
	}
	return len(c.rest) + c.keys.pending(records)
}

// pilotPipe is the beginning of the name of the stop. Tests use another.
var pilotPipe = `\\.\pipe\afk-pilot-drive-`

func pilotPipeName() (name *uint16, me *windows.SID, err error) {
	if me, err = pilotUser(windows.GetCurrentProcessId()); err == nil {
		name, err = windows.UTF16PtrFromString(pilotPipe + me.String())
	}
	return name, me, err
}

// pilotStopPipe is the only instance there can be of this user's pipe. So nobody can add
// one of theirs to a session, and one that was there first keeps a session from starting.
type pilotStopPipe struct {
	pipe, done, quit windows.Handle // done is the event of an operation's end, quit that of Close
	ended            chan struct{}

	over windows.Overlapped // Windows writes to these meanwhile, so they can't be on a stack
	n    uint32
	said [1]byte
}

// listenPilot passes on what each afk pilot stop or mute asks for, whatever else hangs.
func listenPilot(asked func(byte) byte) (io.Closer, error) {
	name, me, err := pilotPipeName()
	if err != nil {
		return nil, err
	}
	// Only this user may use it. AFK as administrator would make it one that programs
	// without those rights can't write to, so it says that a medium level is enough.
	sd, err := windows.SecurityDescriptorFromString("O:" + me.String() + "D:P(A;;GA;;;" + me.String() + ")S:(ML;;NW;;;ME)")
	if err != nil {
		return nil, err
	}
	rights := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	l := &pilotStopPipe{ended: make(chan struct{})}
	for _, event := range []*windows.Handle{&l.done, &l.quit} {
		if *event, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
			return nil, err
		}
	}
	l.pipe, err = windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 64, 64, 0, &rights)
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED), errors.Is(err, windows.ERROR_PIPE_BUSY):
		return nil, errors.New("another afk pilot drive is running, or a program that took the name of its stop. End it first")
	case err != nil:
		return nil, errors.New("afk pilot stop could not reach this session: " + err.Error())
	}
	go l.serve(asked)
	return l, nil
}

func (l *pilotStopPipe) serve(asked func(byte) byte) {
	defer close(l.ended)
	defer windows.CloseHandle(l.pipe)
	const patience = 500 // milliseconds, less than afk pilot stop waits for its turn
	read := func() error { return windows.ReadFile(l.pipe, l.said[:], &l.n, &l.over) }
	for {
		err := l.do(windows.INFINITE, func() error { return windows.ConnectNamedPipe(l.pipe, &l.over) })
		if closed, _ := windows.WaitForSingleObject(l.quit, 0); closed == windows.WAIT_OBJECT_0 {
			return
		}
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			time.Sleep(10 * time.Millisecond) // it left at once, or this would go round and round
		} else if l.do(patience, read) == nil && l.n == 1 {
			l.said[0] = asked(l.said[0])
			if l.said[0] != 0 && l.do(patience, func() error { return windows.WriteFile(l.pipe, l.said[:], &l.n, &l.over) }) == nil {
				_ = l.do(patience, read) // until it has gone, as what is unread would be lost
			}
		}
		_ = windows.DisconnectNamedPipe(l.pipe)
	}
}

// do begins an operation and waits for its end. One without a limit also ends with Close.
func (l *pilotStopPipe) do(milliseconds uint32, begin func() error) error {
	l.over = windows.Overlapped{HEvent: l.done}
	if err := begin(); err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	until := []windows.Handle{l.done, l.quit}
	if milliseconds != windows.INFINITE {
		until = until[:1]
	}
	if first, err := windows.WaitForMultipleObjects(until, false, milliseconds); err != nil || first != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(l.pipe, &l.over)
	}
	return windows.GetOverlappedResult(l.pipe, &l.over, &l.n, true)
}

// Close lets a stop that is being answered have its answer.
func (l *pilotStopPipe) Close() error {
	_ = windows.SetEvent(l.quit)
	select {
	case <-l.ended:
	case <-time.After(time.Second):
	}
	return nil
}

// stopPilot stops an afk pilot drive.
func stopPilot() error {
	_, err := askPilot(pilotStops)
	return err
}

// askPilot sends b to the session and waits for the answer.
func askPilot(b byte) (byte, error) {
	name, me, err := pilotPipeName()
	if err != nil {
		return 0, err
	}
	// Whoever made the pipe learns who asks, but can't act as them.
	const flags = windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_IDENTIFICATION
	var pipe windows.Handle
	for end := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		pipe, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, flags, 0)
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(end) {
			break
		}
	}
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, errPilotNone
	} else if err != nil {
		return 0, errPilotUnsure
	}
	c := os.NewFile(uintptr(pipe), "afk pilot stop")
	defer c.Close()
	sd, err := windows.GetSecurityInfo(pipe, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err == nil && c.SetDeadline(time.Now().Add(2*time.Second)) == nil {
		if owner, _, err := sd.Owner(); err == nil && owner.Equals(me) {
			said := []byte{b}
			_, _ = c.Write(said)
			if n, _ := c.Read(said); n == 1 {
				return said[0], nil
			}
		}
	}
	return 0, errPilotUnsure
}
