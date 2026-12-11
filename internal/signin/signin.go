// Package signin is AFK's sign-in relay: it runs a CLI's own sign-in on
// this machine with no browser here, passes on the vendor's link (and
// device code) for someone to open on another machine, and, for a CLI
// that asks for it, types the code the vendor's page gave them into the
// CLI. The CLI writes its own login. AFK never reads the login, keeps no
// code once it is typed in, and offers only a link whose host the CLI's
// manifest lists.
package signin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// State is where a sign-in is.
type State string

const (
	// Starting: the CLI is running and AFK waits for its link.
	Starting State = "starting"
	// Waiting: the link (and code) are out; the person signs in on the
	// vendor's page, then for a paste sign-in gives the code.
	Waiting State = "waiting"
	// Checking: the CLI ended; AFK asks it whether it is signed in.
	Checking State = "checking"
	SignedIn State = "signed_in"
	Failed   State = "failed"
	Canceled State = "cancelled"
)

// Done reports whether the sign-in has ended.
func (s State) Done() bool { return s == SignedIn || s == Failed || s == Canceled }

// Flow is what a client is told about a sign-in. Link and Code are the
// vendor's; neither is written anywhere.
type Flow struct {
	ID    string `json:"id"`
	CLI   string `json:"cli"`
	State State  `json:"state"`
	Kind  string `json:"kind"`
	Link  string `json:"link,omitempty"`
	// Code is the device code to type on the vendor's page.
	Code string `json:"code,omitempty"`
	// NeedsCode: the CLI waits for the code the vendor's page shows.
	NeedsCode bool      `json:"needs_code,omitempty"`
	Started   time.Time `json:"started"`
	Deadline  time.Time `json:"deadline"`
	Ended     time.Time `json:"ended,omitzero"`
	// Unconfirmed: the CLI ended well, but its own check gave no answer
	// (or it has none), so AFK can't say it is signed in for sure.
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
	Error       string `json:"error,omitempty"`
}

// LinkWait is how long the CLI has to print a link AFK accepts.
const LinkWait = 60 * time.Second

// keepEnded is how long an ended sign-in can still be read.
const keepEnded = 10 * time.Minute

// scanMax is how much of the CLI's output is kept to look for the link.
const scanMax = 8 << 10

// Errors a client can act on.
var (
	ErrBusy      = errors.New("another sign-in is going on this machine; finish or cancel it first")
	ErrNotFound  = errors.New("no such sign-in")
	ErrNoCode    = errors.New("this sign-in doesn't take a code")
	ErrBadCode   = errors.New("the code is one line of printable text, at most 512 characters")
	ErrPartCode  = errors.New("that isn't the whole code")
	ErrEnded     = errors.New("this sign-in has already ended")
	ErrFinishing = errors.New("the CLI has finished; AFK is checking whether it is signed in")
)

// Start is what a sign-in needs: the CLI, where its program is, how it
// signs in, the environment to run it in, and its own sign-in check
// (signed in, and whether it gave an answer).
type Start struct {
	CLI    string
	Bin    string
	Remote harness.Remote
	Env    []string
	Check  func(ctx context.Context) (signedIn, known bool)
	// Ended is told when the sign-in ends, for the audit log and to
	// drop the sign-in answers AFK had kept.
	Ended func(f Flow)
}

// Relay runs one sign-in at a time on this machine.
type Relay struct {
	mu    sync.Mutex
	flows map[string]*flow
	// command makes the CLI's process; tests stand in for it.
	command func(ctx context.Context, bin string, args []string) *exec.Cmd
	now     func() time.Time
	linkFor time.Duration
}

type flow struct {
	Flow
	cancel context.CancelFunc
	stdin  io.WriteCloser
	sent   bool
	ended  func(Flow)
	rem    harness.Remote
	// life ends with the host: the CLI's own sign-in check after it
	// ended runs under it.
	life     context.Context
	stopLife context.CancelFunc
	// done is closed once the CLI and everything AFK runs for it ended.
	done chan struct{}
}

// New is a relay with nothing going on.
func New() *Relay {
	return &Relay{flows: map[string]*flow{}, command: command, now: time.Now, linkFor: LinkWait}
}

// Start begins a sign-in, unless one is going on already.
func (r *Relay) Start(s Start) (Flow, error) {
	rem := s.Remote
	if !rem.Offered() {
		return Flow{}, fmt.Errorf("%s has no sign-in AFK can relay", s.CLI)
	}
	if err := supported(); err != nil {
		return Flow{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drop()
	for _, f := range r.flows {
		if !f.State.Done() {
			return Flow{}, ErrBusy
		}
	}
	now := r.now()
	f := &flow{Flow: Flow{ID: newID(), CLI: s.CLI, State: Starting, Kind: rem.Kind, Started: now, Deadline: now.Add(rem.RemoteTimeout())}, ended: s.Ended, rem: rem, done: make(chan struct{})}
	f.life, f.stopLife = context.WithCancel(context.Background())
	ctx, cancel := context.WithDeadline(context.Background(), f.Deadline)
	f.cancel = cancel
	cmd := r.command(ctx, s.Bin, rem.Login[1:])
	cmd.Env = s.Env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return Flow{}, err
	}
	// Go copies the CLI's output into this pipe, and Wait returns only
	// once all of it is copied, so no last line is lost.
	out, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		cancel()
		pw.Close()
		return Flow{}, fmt.Errorf("couldn't start %s: %v", strings.Join(rem.Login, " "), err)
	}
	f.stdin = stdin
	r.flows[f.ID] = f
	go r.run(ctx, f, s, cmd, out)
	return f.Flow, nil
}

// run reads the CLI's output for the link, waits for it to end, then
// asks the CLI whether it is signed in.
func (r *Relay) run(ctx context.Context, f *flow, s Start, cmd *exec.Cmd, out *io.PipeReader) {
	defer close(f.done)
	defer f.stopLife()
	rem := s.Remote
	found := make(chan struct{})
	readDone := make(chan struct{})
	tail := &lastLine{mask: func(t string) string { return scrub(t, rem) }}
	go func() {
		defer close(readDone)
		var scanned []byte
		buf := make([]byte, 4096)
		got := false
		for {
			n, err := out.Read(buf)
			if n > 0 {
				tail.Write(buf[:n])
				if !got {
					scanned = append(scanned, buf[:n]...)
					if len(scanned) > scanMax {
						scanned = scanned[len(scanned)-scanMax:]
					}
					if link, code, ok := safeFind(rem, string(scanned)); ok {
						got = true
						clear(scanned)
						scanned = nil
						r.mu.Lock()
						if f.State == Starting {
							f.State, f.Link, f.Code, f.NeedsCode = Waiting, link, code, rem.Kind == "paste"
						}
						r.mu.Unlock()
						close(found)
					}
				}
			}
			if err != nil {
				clear(scanned)
				return
			}
		}
	}()
	timer := time.NewTimer(r.linkFor)
	defer timer.Stop()
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// Anything the CLI left running in its group goes with it.
		killGroup(cmd)
		cmd.Stdout.(*io.PipeWriter).Close()
		<-readDone
		exited <- err
	}()
	var waitErr error
	select {
	case <-found:
		waitErr = <-exited
	case <-timer.C:
		r.end(f, Failed, "the CLI showed no sign-in link AFK accepts within a minute")
		f.cancel()
		<-exited
		return
	case waitErr = <-exited:
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		// The CLI ended well; something it started still held its
		// output. That is stopped with the rest when the sign-in ends.
		waitErr = nil
	}
	r.mu.Lock()
	state := f.State
	if state.Done() {
		r.mu.Unlock()
		return
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		r.mu.Unlock()
		r.end(f, Failed, "the sign-in took too long; start it again")
		return
	case state == Starting:
		r.mu.Unlock()
		r.end(f, Failed, "the CLI ended without a sign-in link AFK accepts: "+tail.String())
		return
	}
	f.State = Checking
	sent := f.sent
	r.mu.Unlock()
	if waitErr != nil {
		// Once a link was out, the CLI's own words may hold its code:
		// they are not repeated.
		msg := fmt.Sprintf("%s ended with an error", strings.Join(rem.Login, " "))
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			msg = fmt.Sprintf("%s exited %d", strings.Join(rem.Login, " "), cmd.ProcessState.ExitCode())
		}
		if rem.Kind == "paste" && sent {
			msg = "the CLI didn't take that code; start the sign-in again"
		}
		r.end(f, Failed, msg)
		return
	}
	known := false
	if s.Check != nil {
		cctx, cancel := context.WithTimeout(f.life, 20*time.Second)
		in, k := s.Check(cctx)
		cancel()
		if k && !in {
			r.end(f, Failed, "the CLI finished, but its own check says it isn't signed in")
			return
		}
		known = k
	}
	r.mu.Lock()
	f.Unconfirmed = !known
	r.mu.Unlock()
	r.end(f, SignedIn, "")
}

func (r *Relay) end(f *flow, st State, msg string) {
	r.mu.Lock()
	if f.State.Done() {
		r.mu.Unlock()
		return
	}
	f.State, f.Error, f.Ended = st, msg, r.now()
	f.Link, f.Code, f.NeedsCode = "", "", false
	if f.stdin != nil {
		f.stdin.Close()
	}
	out := f.Flow
	r.mu.Unlock()
	f.cancel()
	if f.ended != nil {
		f.ended(out)
	}
}

// Get is a sign-in as it stands.
func (r *Relay) Get(id string) (Flow, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drop()
	f, ok := r.flows[id]
	if !ok {
		return Flow{}, false
	}
	return f.Flow, true
}

// Current is the sign-in going on, if any.
func (r *Relay) Current() (Flow, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range r.flows {
		if !f.State.Done() {
			return f.Flow, true
		}
	}
	return Flow{}, false
}

// Code types the code from the vendor's page into a paste sign-in. It
// is taken once, and not kept.
func (r *Relay) Code(id, code string) error {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 512 || strings.ContainsFunc(code, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return ErrBadCode
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.flows[id]
	if !ok {
		return ErrNotFound
	}
	if f.Kind != "paste" {
		return ErrNoCode
	}
	if f.State != Waiting || f.sent {
		return errors.New("this sign-in isn't waiting for a code")
	}
	if !f.rem.PasteOK(code) {
		hint := f.rem.PasteHint
		if hint == "" {
			hint = "that doesn't look like the whole code"
		}
		return fmt.Errorf("%w: %s", ErrPartCode, hint)
	}
	if _, err := io.WriteString(f.stdin, code+"\n"); err != nil {
		return fmt.Errorf("couldn't give the code to the CLI: %v", err)
	}
	f.sent, f.NeedsCode = true, false
	return nil
}

// Cancel stops a sign-in.
func (r *Relay) Cancel(id string) error {
	r.mu.Lock()
	f, ok := r.flows[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if f.State.Done() {
		r.mu.Unlock()
		return ErrEnded
	}
	if f.State == Checking {
		// The CLI has ended and may have saved its login: let the check
		// say how it went.
		r.mu.Unlock()
		return ErrFinishing
	}
	r.mu.Unlock()
	r.end(f, Canceled, "")
	return nil
}

// Stop cancels whatever is going on, for when the host stops, and waits
// (up to ten seconds) for the CLI to be gone.
func (r *Relay) Stop() {
	r.mu.Lock()
	var live *flow
	for _, f := range r.flows {
		if !f.State.Done() {
			live = f
		}
	}
	r.mu.Unlock()
	if live == nil {
		return
	}
	live.stopLife()
	r.end(live, Canceled, "")
	select {
	case <-live.done:
	case <-time.After(10 * time.Second):
	}
}

// drop forgets sign-ins that ended a while ago. r.mu is held.
func (r *Relay) drop() {
	for id, f := range r.flows {
		if f.State.Done() && r.now().Sub(f.Ended) > keepEnded {
			delete(r.flows, id)
		}
	}
}

func newID() string {
	var b [6]byte
	rand.Read(b[:])
	return "si-" + hex.EncodeToString(b[:])
}

var (
	escRE  = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)
	linkRE = regexp.MustCompile(`https://[^\s"'<>]+`)
)

// Plain is s without terminal escapes.
func Plain(s string) string { return escRE.ReplaceAllString(s, "") }

// Find reads a CLI's output for its sign-in link, and for a device
// sign-in the code. A link counts only once whitespace follows it (so a
// link cut between two reads is never offered), only after LinkAfter
// when that is set, and only when its host is one of LinkHosts (and its
// path one of LinkPaths, when set).
func Find(rem harness.Remote, out string) (link, code string, ok bool) {
	plain := Plain(out)
	start := 0
	if rem.LinkAfter != "" {
		end, found := after(plain, rem.LinkAfter)
		if !found {
			return "", "", false
		}
		start = end
	}
	linkEnd := 0
	for _, loc := range linkRE.FindAllStringIndex(plain[start:], -1) {
		if start+loc[1] >= len(plain) {
			break // not yet followed by anything: maybe cut
		}
		raw := strings.TrimRight(plain[start+loc[0]:start+loc[1]], ".,;:)]")
		if l, good := allowed(rem, raw); good {
			link, linkEnd = l, start+loc[1]
			break
		}
	}
	if link == "" {
		return "", "", false
	}
	if rem.Kind != "device" {
		return link, "", true
	}
	// The code comes after its marker, or else after the link: never
	// from a banner or notice before it.
	from := linkEnd
	if rem.CodeAfter != "" {
		end, found := after(plain, rem.CodeAfter)
		if !found {
			return "", "", false
		}
		from = end
	}
	rest := plain[from:]
	for _, loc := range rem.CodeRE().FindAllStringIndex(rest, -1) {
		// Whole word, and followed by something: not cut.
		if loc[1] >= len(rest) {
			break
		}
		if (loc[0] > 0 && isWord(rest[loc[0]-1])) || isWord(rest[loc[1]]) {
			continue
		}
		return link, rest[loc[0]:loc[1]], true
	}
	return "", "", false
}

// safeFind is Find, where a fault in it can't stop the host.
func safeFind(rem harness.Remote, out string) (link, code string, ok bool) {
	defer func() {
		if recover() != nil {
			link, code, ok = "", "", false
		}
	}()
	return Find(rem, out)
}

// scrub takes out of s anything that looks like a device code.
func scrub(s string, rem harness.Remote) string {
	return rem.CodeRE().ReplaceAllString(s, "…")
}

// after is where the first marker in s ends, matched ignoring case. A
// regular expression keeps the offsets right for any text, where
// lowercasing s could change its length.
func after(s, marker string) (int, bool) {
	loc := regexp.MustCompile("(?i)" + regexp.QuoteMeta(marker)).FindStringIndex(s)
	if loc == nil {
		return 0, false
	}
	return loc[1], true
}

func isWord(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func allowed(rem harness.Remote, raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	ok := false
	for _, h := range rem.LinkHosts {
		if host == h {
			ok = true
		}
	}
	if !ok {
		return "", false
	}
	if len(rem.LinkPaths) > 0 {
		ok = false
		for _, p := range rem.LinkPaths {
			if u.Path == p {
				ok = true
			}
		}
		if !ok {
			return "", false
		}
	}
	// A link back to this machine is the CLI's own browser callback, no
	// use elsewhere.
	if rd, err := url.Parse(u.Query().Get("redirect_uri")); err == nil {
		h := strings.ToLower(strings.TrimSuffix(rd.Hostname(), "."))
		// A host of digits and dots only (127.1, 2130706433) is an
		// address a browser may take as this machine too.
		numeric := h != "" && strings.Trim(h, "0123456789.") == ""
		if ip := net.ParseIP(h); h == "localhost" || strings.HasSuffix(h, ".localhost") || numeric || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified())) {
			return "", false
		}
	}
	return u.String(), true
}

// lastLine keeps the last line of the CLI's output with something on it,
// for the error a failed sign-in shows. Links lose their query, which
// can hold the sign-in's state.
type lastLine struct {
	mu   sync.Mutex
	tail []byte
	// mask, when set, takes codes out of the line before it is cut.
	mask func(string) string
}

func (l *lastLine) Write(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail = append(l.tail, p...)
	if len(l.tail) > 2048 {
		l.tail = l.tail[len(l.tail)-2048:]
	}
}

func (l *lastLine) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := strings.Split(Plain(string(l.tail)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(strings.ReplaceAll(lines[i], "\r", "")); t != "" {
			t = queryRE.ReplaceAllString(t, "$1?…")
			if l.mask != nil {
				t = l.mask(t)
			}
			if len(t) > 200 {
				t = t[:200] + "…"
			}
			return t
		}
	}
	return "no output"
}

var queryRE = regexp.MustCompile(`(https?://[^\s?]+)\?\S*`)
