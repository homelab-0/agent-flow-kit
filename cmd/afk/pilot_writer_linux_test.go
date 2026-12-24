package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/router"
	"golang.org/x/sys/unix"
)

func TestPilotWriterArgs(t *testing.T) {
	for _, arg := range []string{"--print", "--yes", "--file", "note"} {
		if got := pilotCmd([]string{"writer", arg}, io.Discard, io.Discard); got != 2 {
			t.Fatal(arg, got)
		}
	}
	for _, arg := range []string{"--compose", "--yes", "--file", "note"} {
		if got := pilotCmd([]string{"writer", "--compose", arg}, io.Discard, io.Discard); got != 2 {
			t.Fatal(arg, got)
		}
	}
}

// Two stub sign-ins, no live probes or Ollama. The same review function
// the terminal uses must bind the chosen route even if the rankings change.
func TestWriterBenchmarkReview(t *testing.T) {
	rig, c := newStubCore(t)
	c.NoTerminal = true
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	c.Installed = func(h string) bool { return h == "claude" || h == "codex" }
	path := filepath.Join(c.Home, "benchmarks.json")
	env := c.Getenv
	c.Getenv = func(k string) string {
		if k == "AFK_ROUTER_BENCHMARKS_FILE" {
			return path
		}
		return env(k)
	}
	update := func(claude, codex float64) {
		t.Helper()
		cat := router.DefaultCatalog()
		cat.Candidates = nil
		for h, pool := range map[string]string{"claude": "anthropic-max", "codex": "openai-plus"} {
			score := map[string]float64{"claude": claude, "codex": codex}[h]
			cat.Candidates = append(cat.Candidates, router.Candidate{
				ID: h, Harness: h, LaunchClass: h + "-native", Model: h + "-draft", EntitlementPool: pool,
				Benchmarks: map[string]router.Benchmark{"coding_standard": {Score: &score}},
			})
		}
		data, err := json.Marshal(cat)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const prompt = "Draft a short note.\nRequest: Thank the security team for the design review."
	review := pilotTaskReview(c, "quick")
	update(95, 60)
	first, err := review(t.Context(), prompt, false)
	if err != nil || first.Harness != "claude" || first.Model != "claude-draft" || first.Cost != "Plan" || first.Effort == "high" {
		t.Fatal(first, err)
	}
	update(60, 95)
	if _, err := first.Run(t.Context()); err == nil || len(rig.ran) != 0 {
		t.Fatal("silently switched the approved route", err)
	}
	second, err := review(t.Context(), prompt, false)
	if err != nil || second.Harness != "codex" || second.Model != "codex-draft" || len(rig.ran) != 0 {
		t.Fatal(second, err)
	}
	if err := router.MarkPoolDegraded(c.Getenv("AFK_ROUTER_SIGNALS_FILE"), "openai-plus", "quota exhausted", c.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Run(t.Context()); err == nil || len(rig.ran) != 0 {
		t.Fatal("used exhausted quota or switched route", err)
	}
	third, err := review(t.Context(), prompt, false)
	if err != nil || third.Harness != "claude" || len(rig.ran) != 0 {
		t.Fatal(third, err)
	}
	if answer, err := third.Run(t.Context()); err != nil || answer != "hello there" || len(rig.ran) != 1 || !slices.Contains(rig.ran[0], prompt) {
		t.Fatal(answer, err, rig.ran)
	}
}

func TestPilotCancelProviderGroup(t *testing.T) {
	for _, trap := range []string{"exit 0", ""} {
		t.Run("interrupt-"+trap, func(t *testing.T) {
			_, c := newStubCore(t)
			c.NoTerminal, c.Headless = true, nil
			c.Installed = func(h string) bool { return h == "claude" }
			path := filepath.Join(c.Home, "bin", "claude")
			version, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// The provider may wrap a worker ignoring INT with no shared
			// pipes. Neither a quick wrapper exit nor a stuck one may orphan it.
			body := "#!/bin/sh\nif [ \"$1\" = --version ]; then\n" + string(version) + "\nexit 0\nfi\n" +
				"trap '" + trap + "' INT\n" +
				`(trap '' INT; sleep 1; echo late > "$0.late") </dev/null >/dev/null 2>&1 &
echo ready > "$0.ready"
wait
`
			if err := os.WriteFile(path, []byte(body), 0755); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			offer, err := pilotTaskReview(c, "quick")(ctx, "Draft a short note", false)
			if err != nil || offer.Harness != "claude" {
				t.Fatal(offer, err)
			}
			done := make(chan error, 1)
			go func() { _, err := offer.Run(ctx); done <- err }()
			for {
				if _, err := os.Stat(path + ".ready"); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatal("provider did not start", err)
				case <-ctx.Done():
					t.Fatal("provider timed out")
				case <-time.After(10 * time.Millisecond):
				}
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled offer succeeded")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("provider did not stop")
			}
			time.Sleep(1100 * time.Millisecond)
			if _, err := os.Stat(path + ".late"); !os.IsNotExist(err) {
				t.Fatal("provider child kept working after Stop")
			}
		})
	}
}

func writerPTY(t *testing.T) (int, int) {
	t.Helper()
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { unix.Close(master) })
	n, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(fmt.Sprintf("/dev/pts/%d", n), unix.O_RDWR|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	return master, fd
}

func TestWriterJobControl(t *testing.T) {
	if mode := os.Getenv("AFK_PRIVATE_WRITER_TTY"); mode == "exact" || mode == "compose" {
		// The parent sends Ctrl+Z at the model prompt. Do not supply
		// any answers or connect to a desktop, portal or model.
		args := []string{"writer"}
		if mode == "compose" {
			args = append(args, "--compose")
		}
		if pilotCmd(args, os.Stdout, os.Stderr) != 1 {
			os.Exit(2)
		}
		os.Exit(0)
	}
	for _, mode := range []string{"exact", "compose"} {
		t.Run(mode, func(t *testing.T) { testWriterJobControl(t, mode) })
	}
}

// The Go runtime can interrupt poll while preempting a test goroutine.
// Keep the same overall deadline across interruptions and partial reads.
func readPilotPTY(t *testing.T, fd int, text, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var buf [4096]byte
	for !strings.Contains(text, want) {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("missing %q in %q", want, text)
		}
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int(left.Milliseconds())+1)
		if err == unix.EINTR {
			continue
		}
		if n != 1 || err != nil {
			t.Fatalf("missing %q in %q (poll %d, %v)", want, text, n, err)
		}
		n, err = unix.Read(fd, buf[:])
		if err == unix.EINTR {
			continue
		}
		if err != nil || n == 0 {
			t.Fatalf("reading %q after %q (read %d, %v)", want, text, n, err)
		}
		text += string(buf[:n])
	}
	return text
}

func testWriterJobControl(t *testing.T, mode string) {
	master, fd := writerPTY(t)
	slave := os.NewFile(uintptr(fd), "private-tty")
	defer slave.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWriterJobControl$")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.Env = []string{"AFK_PRIVATE_WRITER_TTY=" + mode, "HOME=" + t.TempDir(), "GORACE=atexit_sleep_ms=0"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	text := readPilotPTY(t, master, "", " › ", 3*time.Second)
	if !strings.Contains(text, "installed Ollama tag") ||
		strings.Contains(text, "never in a model prompt") != (mode == "exact") ||
		strings.Contains(text, "Enter for no model or quota") != (mode == "exact") ||
		strings.Contains(text, "auto for one AFK draft") != (mode == "compose") ||
		strings.Contains(text, "remote provider, gateway or plan allowance") != (mode == "compose") {
		t.Fatal("wrong disclosure", mode, text)
	}
	if _, err := unix.Write(master, []byte{26}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || ctx.Err() != nil {
		t.Fatal("Ctrl+Z failed to cancel", err)
	}
}

func TestWriterStalledMarker(t *testing.T) {
	master, fd := writerPTY(t)
	tty := writerTerminal{fd: fd}
	defer tty.close()
	if err := unix.IoctlSetInt(fd, unix.TCXONC, unix.TCOOFF); err != nil {
		t.Fatal(err)
	}
	// Packet mode lets us observe input flushes without guessing when
	// the goroutine reached the blocked marker write.
	if err := unix.IoctlSetPointerInt(master, unix.TIOCPKT, 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	answer := make(chan string, 1)
	go func() {
		// Only the marker needs to be written for an empty prompt.
		line, _ := tty.line(ctx, "")
		answer <- line
	}()
	waitFlush := func() {
		t.Helper()
		for ctx.Err() == nil {
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(master), Events: unix.POLLPRI}}, 100)
			if err == unix.EINTR || err == nil && n == 0 {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			var flag [1]byte
			if _, err := unix.Read(master, flag[:]); err != nil {
				t.Fatal(err)
			}
			if flag[0]&unix.TIOCPKT_FLUSHREAD != 0 {
				return
			}
		}
		t.Fatal("missing input flush while marker stalled")
	}
	waitFlush() // initial terminal setup
	waitFlush() // marker attempt
	if _, err := unix.Write(master, []byte("queued\n")); err != nil {
		t.Fatal(err)
	}
	waitFlush() // retry must discard the queued line
	if err := unix.IoctlSetInt(fd, unix.TCXONC, unix.TCOON); err != nil {
		t.Fatal(err)
	}
	readPilotPTY(t, master, "", " › ", time.Second)
	// At this point the reader is waiting for our answer. No further
	// control packet (in particular FLUSHREAD) should follow the marker.
	for {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(master), Events: unix.POLLPRI}}, 20)
		if err == unix.EINTR {
			continue
		}
		if err != nil || n != 0 {
			t.Fatalf("unexpected terminal event after readiness (poll %d, %v)", n, err)
		}
		break
	}
	if _, err := unix.Write(master, []byte("fresh\n")); err != nil {
		t.Fatal(err)
	}
	if got := <-answer; got != "fresh" {
		t.Fatalf("got %q after terminal resumed", got)
	}
}

func TestWriterTerminal(t *testing.T) {
	// A private PTY only. Queued text must never authorize another step.
	master, fd := writerPTY(t)
	defer unix.Close(fd)
	tty := writerTerminal{fd: fd}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	send := func(line string) {
		if n, err := unix.Write(master, []byte(line)); err != nil || n != len(line) {
			t.Fatal(n, err)
		}
	}
	flushCheck := func() {
		var buf [1024]byte
		n, err := unix.Read(fd, buf[:])
		if err != unix.EAGAIN || n > 0 {
			t.Fatal("text remained available to the shell", n, err)
		}
	}
	prompt := func() string {
		// Reply as soon as the prompt reports readiness, just like Ctrl+Z
		// in TestWriterJobControl. No post-prompt grace period is required.
		return readPilotPTY(t, master, "", " › ", time.Second)
	}
	flow := func(value int) {
		if err := unix.IoctlSetInt(fd, unix.TCXONC, value); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(ctx context.Context, word string) <-chan bool {
		done := make(chan bool, 1)
		code := ""
		if word == "insert" {
			code = "9317"
		} else if word == "preview" {
			code = "2845"
		}
		go func() { done <- tty.confirm(ctx, "Review", word, code) }()
		return done
	}
	// While output is suspended even a valid fixed answer sent before
	// the prompt should be discarded. Use a plain line to isolate flushing.
	flow(unix.TCOOFF)
	answer := make(chan string, 1)
	go func() { line, _ := tty.line(ctx, "Note"); answer <- line }()
	time.Sleep(20 * time.Millisecond)
	send("queued\n")
	flow(unix.TCOON)
	prompt()
	send("fresh\n")
	if got := <-answer; got != "fresh" {
		t.Fatalf("accepted early input %q", got)
	}
	first := ask(ctx, "test")
	text := prompt()
	_, after, ok := strings.Cut(text, "Type ")
	if !ok || len(after) < 4 {
		t.Fatal("missing approval challenge", text)
	}
	send(after[:4] + "\npreview\n")
	if !<-first {
		t.Fatal("missing first approval")
	}
	flushCheck()
	sendApproval := ask(ctx, "send")
	_, challenge, ok := strings.Cut(prompt(), "Type ")
	if !ok || len(challenge) < 4 || challenge[:4] == after[:4] {
		t.Fatal("missing fresh send challenge")
	}
	send(after[:4] + "\n")
	if <-sendApproval {
		t.Fatal("replayed the shortcut approval to send")
	}
	flushCheck()
	// Even if an already-visible window code survives the last flush,
	// it cannot authorize anything without the fresh terminal prefix.
	var previous string
	for _, tc := range []struct{ word, window string }{{"insert", "9317"}, {"preview", "2845"}} {
		for _, kind := range []string{"window only", "terminal only", "stale prefix", "both"} {
			reply := ask(ctx, tc.word)
			// Exclude PTY echoes of earlier answers.
			_, text, ok := strings.Cut(prompt(), "Review")
			_, suffix, found := strings.Cut(text, "Type ")
			if !ok || !found || len(suffix) < 4 || strings.Contains(text, tc.window) || !strings.Contains(text, "shown in Writer") {
				t.Fatal("missing visual challenge or leaked code", text)
			}
			prefix := suffix[:4]
			switch kind {
			case "window only":
				send(tc.window + "\n")
			case "terminal only":
				send(prefix + "\n")
			case "stale prefix":
				send(previous + tc.window + "\nREMAINDER\n")
			case "both":
				send(prefix + tc.window + "\n")
			}
			if <-reply != (kind == "both") {
				t.Fatal(tc.word, kind)
			}
			previous = prefix
			flushCheck()
		}
	}
	long := ask(ctx, "preview")
	prompt()
	send(strings.Repeat("x", 1024) + "REMAINDER\n")
	if <-long {
		t.Fatal("accepted long input")
	}
	flushCheck()
	last := ask(ctx, "insert")
	prompt()
	send("unfinished")
	cancel()
	if <-last {
		t.Fatal("accepted after cancellation")
	}
	flushCheck()
	flow(unix.TCOOFF)
	short, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	select {
	case ok := <-ask(short, "insert"):
		if ok {
			t.Fatal("approved with output held")
		}
	case <-time.After(500 * time.Millisecond):
		flow(unix.TCOON)
		t.Fatal("terminal write hung after cancellation")
	}
	flow(unix.TCOON)
}
