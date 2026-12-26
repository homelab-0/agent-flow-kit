package companion

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode"
)

// pair is a private connection that has no path and no other process.
func pair(t *testing.T) (ours, panel *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ends [2]*net.UnixConn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "panel")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		ends[i] = c.(*net.UnixConn)
	}
	return ends[0], ends[1]
}

// wire joins the real writer and reader to a panel played by the test. The
// test is also their caller, so it decides when a view is handed over.
type wire struct {
	asked   question
	out     chan message
	actions chan string
	shown   chan struct{}
	wrote   chan error // the writer's result
	read    chan error // the reader's result
	cancel  context.CancelFunc
	ours    *net.UnixConn
	panel   *net.UnixConn
	lines   *bufio.Reader
}

func connect(t *testing.T) *wire {
	t.Helper()
	w := &wire{out: make(chan message), actions: make(chan string, 100), shown: make(chan struct{}),
		wrote: make(chan error, 1), read: make(chan error, 1)}
	w.ours, w.panel = pair(t)
	w.lines = bufio.NewReader(w.panel)
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	var workers sync.WaitGroup
	workers.Go(func() {
		w.wrote <- writeViews(ctx, w.ours, map[string]frame{"rest": {Src: "x", Z: 1, BangX: -1}}, w.out)
	})
	workers.Go(func() { w.read <- readActions(ctx, w.ours, w.shown, &w.asked, func(a string) { w.actions <- a }) })
	t.Cleanup(func() {
		cancel()
		w.ours.Close()
		w.panel.Close()
		workers.Wait()
	})
	if got := w.receive(t); got != `{"frames":{"rest":{"src":"x","z":1,"bang":-1}}}`+"\n" {
		t.Fatalf("sprites sent as %q", got)
	}
	return w
}

// receive waits until the panel has the next whole message.
func (w *wire) receive(t *testing.T) string {
	t.Helper()
	_ = w.panel.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := w.lines.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return line
}

func (w *wire) hand(t *testing.T, m message) {
	t.Helper()
	select {
	case w.out <- m:
	case <-time.After(5 * time.Second):
		t.Fatal("the writer takes no views")
	}
}

func (w *wire) deliver(t *testing.T, v View) (line string, m message) {
	t.Helper()
	w.asked.set(v)
	w.hand(t, w.asked.message(v))
	line = w.receive(t)
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatal(err)
	}
	return line, m
}

// press sends words and then Stop, which shows that they arrived. Only the
// wanted ones may come before it.
func (w *wire) press(t *testing.T, words string, want ...string) {
	t.Helper()
	if _, err := fmt.Fprint(w.panel, strings.ReplaceAll(words, ",", "\n")+"\nstop\n"); err != nil {
		t.Fatal(err)
	}
	for _, next := range append(want, "stop") {
		select {
		case got := <-w.actions:
			if got != next {
				t.Fatalf("action %q, want %q", got, next)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q action", next)
		}
	}
}

// result waits for the writer or the reader to return.
func result(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("did not return")
		return nil
	}
}

func TestOnlyKnownWordsAreActions(t *testing.T) {
	w := connect(t)
	w.press(t, "start,rm -rf,START,mute,unmute,quit now,stop now,,allow,decline,allow 1,end,quit", "mute", "unmute", "end", "quit")
}

func TestShownIsReportedOnce(t *testing.T) {
	w := connect(t)
	select {
	case <-w.shown:
		t.Fatal("shown before the panel said so")
	default:
	}
	w.press(t, "SHOWN,shown now")
	w.press(t, "shown,shown", "shown")
	select {
	case <-w.shown:
	default:
		t.Fatal("the channel is still open")
	}

	// It still counts once ctx has ended, so nobody is left waiting for it.
	ours, panel := pair(t)
	fmt.Fprint(panel, "stop\nshown\nstop\n")
	panel.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	shown := make(chan struct{})
	var late []string
	_ = readActions(ctx, ours, shown, new(question), func(a string) { late = append(late, a) })
	if !slices.Equal(late, []string{"shown"}) {
		t.Fatalf("%q after ctx ended", late)
	}
	<-shown

	// Without a channel nobody is waiting for it.
	ours, panel = pair(t)
	fmt.Fprint(panel, "shown\nstop\n")
	panel.Close()
	var got []string
	err := readActions(context.Background(), ours, nil, new(question), func(a string) { got = append(got, a) })
	if err == nil || !slices.Equal(got, []string{"stop"}) {
		t.Fatalf("%q, %v", got, err)
	}
}

// The panel presses Allow whatever it was told, as a broken one might.
func TestUnusableQuestionsAreNeverAllowed(t *testing.T) {
	w := connect(t)
	id := 0
	for name, text := range map[string]string{
		"spaces":     "  \n ",
		"hidden":     "\u200b\t\u3164",
		"blank":      "\U0001d159",
		"invalid":    "rm a\xffb",
		"cut":        strings.Repeat("a", maxAsk+1),
		"cut escape": strings.Repeat("a", maxAsk-1) + `\`,
	} {
		id++
		t.Log(name)
		if _, m := w.deliver(t, View{ApprovalID: id, Approval: text}); m.Whole {
			t.Error("the panel was told that it can be allowed")
		}
		w.press(t, fmt.Sprintf("allow %d,decline %[1]d,allow %[1]d,decline %[1]d", id), "decline "+strconv.Itoa(id))
	}
	// No question, with and without an ID, and IDs that are not positive.
	for _, v := range []View{{ApprovalID: 50}, {}, {ApprovalID: -1, Approval: "send"}, {Approval: "send"}} {
		if _, m := w.deliver(t, v); m.Whole {
			t.Errorf("%+v can be allowed", v)
		}
		w.press(t, fmt.Sprintf("allow %d,decline %[1]d", v.ApprovalID))
	}
	// None of it stands in the way of a good one.
	w.deliver(t, View{ApprovalID: 51, Approval: "send"})
	w.press(t, "allow 51", "allow 51")
}

// A line cut off by the end of the connection could be the start of another:
// "allow 7" of "allow 7x". Lines that did end still count.
func TestUnfinishedLastLineIsIgnored(t *testing.T) {
	for name, end := range map[string]func(ours, panel *net.UnixConn){
		"panel closes": func(_, panel *net.UnixConn) { panel.Close() },
		"host closes":  func(ours, _ *net.UnixConn) { ours.Close() },
		"read fails":   func(ours, _ *net.UnixConn) { _ = ours.SetReadDeadline(time.Unix(1, 0)) },
	} {
		for _, last := range []string{"allow 7", "allow 7\r", "decline 7", "quit", "shown"} {
			t.Run(fmt.Sprintf("%s/%q", name, last), func(t *testing.T) {
				ours, panel := pair(t)
				var q question
				v := View{ApprovalID: 7, Approval: "send"}
				q.set(v)
				q.message(v).sending()
				// One write is read at once, so the last line is already here
				// when "stop" ends the connection.
				fmt.Fprint(panel, "stop\n"+last)
				var got []string
				err := readActions(context.Background(), ours, make(chan struct{}), &q, func(a string) {
					got = append(got, a)
					end(ours, panel)
				})
				if err == nil || !slices.Equal(got, []string{"stop"}) {
					t.Errorf("%q, %v", got, err)
				}
				if !q.answer("allow", "7") {
					t.Error("the unfinished line used up the question")
				}
			})
		}
	}
}

func TestLinesCanEndInCRLF(t *testing.T) {
	w := connect(t)
	w.deliver(t, View{ApprovalID: 7, Approval: "send"})
	w.press(t, "mute\r,allow 7\r\r,allow\r 7,allow 7\r", "mute", "allow 7")
}

func TestDamagedAnswersAreRefused(t *testing.T) {
	w := connect(t)
	w.deliver(t, View{ApprovalID: 7, Approval: "send"})
	w.press(t, "allow 07,allow +7,allow  7,allow 7 7,allow 7 ,allow -7,allow 0,allow 6,allow 8,allow 7x,allow \u0667,ALLOW 7,Allow 7,"+
		"allow7, allow 7,allow 18446744073709551623,stop 7,decline 07,allow,allow ,allow\t7,allow 7\x00,al\x00low 7")
	w.press(t, "allow 7", "allow 7")

	// A line that is too long ends the reader, whatever follows it.
	fmt.Fprint(w.panel, strings.Repeat("a", 64)+"\nstop\n")
	if err := result(t, w.read); err == nil || len(w.actions) != 0 {
		t.Fatalf("%v, %d actions", err, len(w.actions))
	}
}

// An answer is for the words that were there when its ID was new, whether or
// not the views before were drawn.
func TestAnswerIsForTheFirstText(t *testing.T) {
	a, b := View{ApprovalID: 1, Approval: "send A"}, View{ApprovalID: 1, Approval: "send B"}
	for name, views := range map[string][]View{
		"changed":    {a, b},
		"back again": {a, b, a},
		"look-alike": {{ApprovalID: 1, Approval: "a\xffb"}, {ApprovalID: 1, Approval: "a\ufffdb"}},
		"used again": {a, {}, b},
		"repeated":   {a, {}, a},
		"older":      {{ApprovalID: 2, Approval: "send A"}, b},
	} {
		for _, draw := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%v", name, draw), func(t *testing.T) {
				w := connect(t)
				last := len(views) - 1
				for _, v := range views[:last] {
					if draw {
						w.deliver(t, v)
					} else {
						w.asked.set(v)
					}
				}
				if _, m := w.deliver(t, views[last]); m.Whole {
					t.Error("the panel was told that it can be allowed")
				}
				w.press(t, "allow 1,decline 1,allow 1", "decline 1")
				w.deliver(t, View{ApprovalID: 3, Approval: "send B"})
				w.press(t, "allow 3", "allow 3")
			})
		}
	}
}

// The text is made displayable once on its way, however often it is sent.
func TestDeliverySpellsOutTheApprovalOnce(t *testing.T) {
	w := connect(t)
	for _, level := range []float64{.1, .2} {
		line, m := w.deliver(t, View{ApprovalID: 1, Approval: ` rm a\ b` + "\t\u05d0 ", Active: true, Level: level})
		if want := ` rm a\\ b\t` + "\u05d0 "; m.View.Approval != want || m.View.Level != level {
			t.Errorf("%+v, want %q", m, want)
		}
		if !strings.HasPrefix(line, `{"view":{"state":"Ready",`) ||
			!strings.HasSuffix(line, `},"ask":1,"whole":true,"order":"\\x20rm a\\\\ b\\t\\u05d0\\x20"}`+"\n") {
			t.Errorf("sent as %s", line)
		}
	}
	w.press(t, "allow 1", "allow 1")
}

// step passes on one view and then presses words, of which only want counts.
type step struct {
	draw        bool // hand the view to the writer too
	view        View
	words, want string
}

func TestAnswersFollowDelivery(t *testing.T) {
	one, two, three := View{ApprovalID: 1, Approval: "send A"}, View{ApprovalID: 2, Approval: "send B"}, View{ApprovalID: 3, Approval: "send B"}
	none, first, other := View{ApprovalID: 5}, View{ApprovalID: 5, Approval: "send A"}, View{ApprovalID: 5, Approval: "send B"}
	const every = "allow 1,decline 1,allow 2,decline 2,allow 3,decline 3"
	const both = "allow 5,decline 5"
	for name, steps := range map[string][]step{
		"first":         {{false, one, every, ""}, {true, one, "allow 1", "allow 1"}},
		"next allowed":  {{true, one, "", ""}, {false, two, every, ""}, {true, two, "allow 1,decline 1,allow 2", "allow 2"}},
		"next declined": {{true, one, "", ""}, {false, two, every, ""}, {true, two, "allow 1,decline 1,decline 2", "decline 2"}},
		"never drawn": {{true, one, "", ""}, {false, two, "", ""}, {false, View{}, "", ""}, {false, three, every, ""},
			{true, three, "allow 1,allow 2,allow 3", "allow 3"}},
		"one answer each": {{true, one, "allow 0,allow 1,allow 1,decline 1", "allow 1"}, {true, two, "allow 1,decline 1,decline 2,allow 2,decline 2", "decline 2"},
			{true, three, "allow 2,allow 3", "allow 3"}}, // the same words are a new question under a new ID
		"answered, then a new level": {{true, one, "allow 1", "allow 1"}, {true, one, every, ""}},

		// A changed question can be declined, but only while there is one to see.
		"text after empty": {{true, none, both, ""}, {false, first, both, ""}, {true, first, both, "decline 5"}},
		"new text":         {{true, first, "", ""}, {false, other, "allow 5", ""}, {true, other, both, "decline 5"}},
		"taken away": {{true, first, "", ""}, {false, none, both, ""}, {true, none, "", ""}, {false, first, both, ""},
			{true, first, both, "decline 5"}},
		"used again": {{true, first, "", ""}, {false, View{}, "", ""}, {false, other, both, ""}, {true, other, both, "decline 5"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := connect(t)
			for _, s := range steps {
				if s.draw {
					w.deliver(t, s.view)
				} else {
					w.asked.set(s.view)
				}
				if s.want == "" {
					w.press(t, s.words)
				} else {
					w.press(t, s.words, s.want)
				}
			}
		})
	}
	t.Run("overtaken", func(t *testing.T) {
		w := connect(t)
		w.asked.set(one)
		late := w.asked.message(one)
		w.asked.set(two)
		w.hand(t, late)
		w.receive(t)
		w.press(t, every)
		w.deliver(t, two)
		w.press(t, "allow 2", "allow 2")
	})
}

// A view that is not the current one keeps its own ID and answers nothing.
func TestOlderViewIsNeverPairedWithTheCurrentQuestion(t *testing.T) {
	a := View{ApprovalID: 1, Approval: "send A", Detail: "about A"}
	for name, now := range map[string]View{
		"new question":    {ApprovalID: 2, Approval: "delete B"},
		"same words":      {ApprovalID: 2, Approval: "send A"},
		"new text":        {ApprovalID: 1, Approval: "delete B"},
		"taken away":      {},
		"text taken away": {ApprovalID: 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := connect(t)
			w.deliver(t, a)
			w.deliver(t, now)
			// This is drawn over the current question.
			w.hand(t, w.asked.message(a))
			var m message
			if err := json.Unmarshal([]byte(w.receive(t)), &m); err != nil {
				t.Fatal(err)
			}
			if m.Ask != 1 || m.Whole || m.View.Approval != "send A" || m.View.Detail != "about A" {
				t.Errorf("sent as %+v", m)
			}
			w.press(t, "allow 1,decline 1,allow 2,decline 2")
			w.deliver(t, View{ApprovalID: 3, Approval: "send C"})
			w.press(t, "allow 3", "allow 3")
		})
	}
	t.Run("never set", func(t *testing.T) {
		w := connect(t)
		w.asked.set(a)
		w.hand(t, w.asked.message(View{ApprovalID: 2, Approval: "delete B"}))
		w.receive(t)
		w.press(t, "allow 1,decline 1,allow 2,decline 2")
	})
}

// The panel stops reading but can still send.
func TestFailedDeliveryCannotBeAnswered(t *testing.T) {
	one, two := View{ApprovalID: 1, Approval: "send A"}, View{ApprovalID: 2, Approval: "send B"}
	const every = "allow 1,decline 1,allow 2,decline 2"
	fail := func(t *testing.T, w *wire) {
		t.Helper()
		if err := result(t, w.wrote); err == nil {
			t.Fatal("the view was delivered")
		}
		w.press(t, every)
	}
	t.Run("none of it", func(t *testing.T) {
		w := connect(t)
		w.panel.CloseRead()
		w.asked.set(one)
		w.hand(t, w.asked.message(one))
		fail(t, w)
	})
	t.Run("part of it", func(t *testing.T) {
		w := connect(t)
		w.stick(t, one)
		w.panel.CloseRead()
		_, _ = io.Copy(io.Discard, w.lines) // makes room, so the writer tries again
		fail(t, w)
	})
	t.Run("sent again", func(t *testing.T) {
		w := connect(t)
		w.deliver(t, one)
		w.panel.CloseRead()
		w.hand(t, w.asked.message(one))
		fail(t, w)
	})
	t.Run("overtaken", func(t *testing.T) {
		w := connect(t)
		w.stick(t, one)
		w.asked.set(two)
		w.panel.CloseRead()
		_, _ = io.Copy(io.Discard, w.lines)
		fail(t, w)
	})
}

func TestOldFailureKeepsTheNewQuestion(t *testing.T) {
	var q question
	send := func(v View) message {
		q.set(v)
		m := q.message(v)
		m.sending()
		return m
	}
	old := send(View{ApprovalID: 1, Approval: "send A"})
	now := send(View{ApprovalID: 2, Approval: "send B"})
	old.failed()
	if !q.answer("allow", "2") {
		t.Error("the old failure took back the new question")
	}
	now = send(View{ApprovalID: 3, Approval: "send C"})
	now.failed()
	old.failed()
	if q.answer("allow", "3") || q.answer("decline", "3") {
		t.Error("a question that failed can be answered")
	}
}

// stick hands over a view that is more than the socket holds, and returns
// once the writer is in the middle of it.
func (w *wire) stick(t *testing.T, v View) {
	t.Helper()
	w.asked.set(v)
	m := w.asked.message(v)
	m.View.Detail = strings.Repeat("x", 4<<20)
	w.hand(t, m)
	if _, err := w.lines.Peek(1); err != nil {
		t.Fatal(err)
	}
}

// A panel that stops reading holds up the writer, never the buttons.
func TestStuckDeliveryNeverHoldsUpActions(t *testing.T) {
	w := connect(t)
	two := View{ApprovalID: 2, Approval: "send B"}
	w.stick(t, View{ApprovalID: 1, Approval: "send A"})
	// A quick panel can answer before the writer is back from its write.
	w.press(t, "allow 1", "allow 1")
	w.asked.set(two)
	w.press(t, "allow 2,decline 2")
	select {
	case err := <-w.wrote:
		t.Fatalf("the writer was not stuck: %v", err)
	default:
	}
	w.receive(t)
	w.deliver(t, two)
	w.press(t, "allow 2", "allow 2")
}

func TestClosingFreesAStuckWriter(t *testing.T) {
	w := connect(t)
	began := time.Now()
	w.stick(t, View{})
	w.cancel()
	w.ours.Close()
	if err := result(t, w.wrote); err == nil {
		t.Error("the view was cut off without an error")
	}
	if err := result(t, w.read); err == nil {
		t.Error("the reader ended without an error")
	}
	if d := time.Since(began); d >= writeTimeout {
		t.Errorf("took %v", d)
	}
}

func TestUnresponsivePanelIsAnError(t *testing.T) {
	w := connect(t) // reads nothing more
	w.stick(t, View{})
	if err := result(t, w.wrote); err == nil || err.Error() != "the Pilot companion stopped responding" {
		t.Fatalf("got %v", err)
	}
}

// lateCancel ends just after the writer first waits for a view or for ctx.
type lateCancel struct {
	context.Context // has already ended
	waited          bool
}

func (c *lateCancel) Done() <-chan struct{} {
	if !c.waited {
		c.waited = true
		return nil
	}
	return c.Context.Done()
}

func TestViewPickedAsCtxEndsIsNotSent(t *testing.T) {
	ours, panel := pair(t)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	var q question
	v := View{ApprovalID: 1, Approval: "send"}
	q.set(v)
	views := make(chan message, 1)
	views <- q.message(v)
	if err := writeViews(&lateCancel{Context: ended}, ours, nil, views); err != nil || len(views) != 0 {
		t.Errorf("%v, %d views left", err, len(views))
	}
	if q.answer("decline", "1") {
		t.Error("the question can be answered")
	}
	ours.Close()
	if got, err := io.ReadAll(panel); err != nil || string(got) != `{"frames":null}`+"\n" {
		t.Errorf("sent %q, %v", got, err)
	}
}

func TestNothingPassesAfterCancel(t *testing.T) {
	w := connect(t)
	w.deliver(t, View{ApprovalID: 1, Approval: "send"})
	w.cancel()
	if err := result(t, w.wrote); err != nil {
		t.Errorf("the writer returned %v", err)
	}
	fmt.Fprint(w.panel, "allow 1\ndecline 1\nmute\nstop\n")
	w.panel.Close()
	if err := result(t, w.read); err == nil || len(w.actions) != 0 {
		t.Errorf("%v, %d actions", err, len(w.actions))
	}

	// An action can cancel too. What was already sent behind it is dropped.
	ours, panel := pair(t)
	fmt.Fprint(panel, "quit\nmute\nstop\n")
	panel.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got []string
	_ = readActions(ctx, ours, nil, new(question), func(a string) { got = append(got, a); cancel() })
	if !slices.Equal(got, []string{"quit"}) {
		t.Errorf("got %q", got)
	}
}

func TestViewsArePaced(t *testing.T) {
	w := connect(t)
	began := time.Now()
	for range 4 {
		w.deliver(t, View{})
	}
	if d := time.Since(began); d < 3*frameGap {
		t.Errorf("4 views in %v", d)
	}
}

// drawn is what the panel gets for a new question.
func drawn(t *testing.T, text string) (approval, order string, whole bool) {
	t.Helper()
	var q question
	v := View{ApprovalID: 1, Approval: text}
	q.set(v)
	b, err := json.Marshal(q.message(v))
	if err != nil {
		t.Fatal(err)
	}
	var m message
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m.View.Approval, m.Order, m.Whole
}

// stored checks the second version of a question that can be allowed.
func stored(t *testing.T, in, want string) {
	t.Helper()
	approval, order, whole := drawn(t, in)
	if order != want || !whole {
		t.Errorf("%+q stored as %q, want %q (whole %v)", in, order, want, whole)
	}
	if normal := (View{Approval: in}).clean().Approval; approval != normal {
		t.Errorf("%+q reads %+q, want %+q", in, approval, normal)
	}
	// Nothing is lost: the original can be read back.
	back, err := strconv.Unquote(`"` + strings.NewReplacer(`"`, `\"`, "\\n\n", `\n`).Replace(order) + `"`)
	if err != nil || back != in {
		t.Errorf("%q reads back as %+q, want %+q (%v)", order, back, in, err)
	}
}

// Each pair looks the same in its normal layout.
func TestMixedDirectionTextIsAlsoShownAsStored(t *testing.T) {
	for in, want := range map[string]string{
		"1 \u05d0":           `1 \u05d0`,
		"\u05d0 1":           `\u05d0 1`,
		"Pay 100 \u05d0 now": `Pay 100 \u05d0 now`,
		"Pay \u05d0 100 now": `Pay \u05d0 100 now`,

		"\u05d0 " + `\u05d0`:      `\u05d0 \\u05d0`, // a letter, then its code typed out
		`\u05d0 ` + "\u05d0":      `\\u05d0 \u05d0`,
		"\u05d0\nb":               `\u05d0\n` + "\nb",
		"\u05d0" + `\nb`:          `\u05d0\\nb`,
		"\u05d0\r\nb":             `\u05d0\r\n` + "\nb",
		"\u05d0\u200f\u202e1":     `\u05d0\u200f\u202e1`,
		"\u0663 < 5":              `\u0663 < 5`,
		" \u0633 \u00e9 \u201c5 ": `\x20\u0633 \u00e9 \u201c5\x20`,
		"\u05d0   b":              `\u05d0\x20\x20\x20b`,
		"\u05d0 " + `\x20b`:       `\u05d0 \\x20b`, // a space, then its code typed out
		"  \u05d0 \n  b  ":        `\x20\x20\u05d0\x20\n` + "\n" + `\x20\x20b\x20\x20`,
		"\u05d0  \n\nb":           `\u05d0\x20\x20\n` + "\n\\n\nb",
		"\U0001e922 \U0001f600":   `\U0001e922 \U0001f600`,
	} {
		stored(t, in, want)
	}
}

// Text in one direction needs it too when it has blanks that can go unnoticed.
func TestUnseenBlanksAreAlsoShownAsStored(t *testing.T) {
	word := strings.Repeat("w", 200)
	for in, want := range map[string]string{
		"Send to a ":                             `Send to a\x20`,
		"Send to a  ":                            `Send to a\x20\x20`,
		"Send to a" + strings.Repeat(" ", 300):   "Send to a" + strings.Repeat(`\x20`, 300),
		" Send to a":                             `\x20Send to a`,
		"Send  to a":                             `Send\x20\x20to a`,
		"Send " + word:                           "", // one space, wrapped or not
		"Send  " + word + " a":                   `Send\x20\x20` + word + " a",
		"Send" + strings.Repeat(" ", 300) + word: "Send" + strings.Repeat(`\x20`, 300) + word,

		"a\nb":     "",
		"a\n\nb":   `a\n` + "\n\\n\nb",
		"a \nb":    `a\x20\n` + "\nb",
		"a  \nb":   `a\x20\x20\n` + "\nb", // every one: a line can be full at a
		"a\n b":    `a\n` + "\n" + `\x20b`,
		"a\n \nb":  `a\n` + "\n" + `\x20\n` + "\nb",
		"\na":      `\n` + "\na",
		"a\n":      `a\n` + "\n",
		"a\r\n":    `a\r\n` + "\n",
		"a \n\n ":  `a\x20\n` + "\n\\n\n" + `\x20`,
		"\n \n a ": `\n` + "\n" + `\x20\n` + "\n" + `\x20a\x20`,

		// Codes typed out keep their doubled backslash.
		`a\x20`:                             "",
		`a\x20 `:                            `a\\x20\x20`,
		`a \x20`:                            "",
		`a  \x20`:                           `a\x20\x20\\x20`,
		`a\  b`:                             `a\\\x20\x20b`,
		`a\n` + "\n":                        `a\\n\n` + "\n",
		"\"a\" <b>\t ":                      `"a" <b>\t\x20`,
		"caf\u00e9 \U0001f600\u200b\u00a0 ": `caf\u00e9 \U0001f600\u200b\u00a0\x20`,
	} {
		if want != "" {
			stored(t, in, want)
		} else if _, order, whole := drawn(t, in); order != "" || !whole {
			t.Errorf("%+q also shown as %q (whole %v)", in, order, whole)
		}
	}
	// There is nothing to ask, so nothing to show.
	for _, in := range []string{" ", "  ", "\n", " \n ", strings.Repeat(" ", maxAsk)} {
		if approval, order, whole := drawn(t, in); approval != "" || order != "" || whole {
			t.Errorf("%+q reads %q and %q (whole %v)", in, approval, order, whole)
		}
	}
}

// joined leaves out each single space between words. A full line may hide
// those, but no others.
func joined(s string) string {
	var out strings.Builder
	for i, r := range s {
		if r != ' ' || i == 0 || i == len(s)-1 || strings.ContainsAny(s[i-1:i]+s[i+1:i+2], " \n") {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// A word can fill its line, which then breaks right after it. A space written
// there is not drawn, whether a letter or a code comes next.
func TestFullLinesHideNoSpacesOfARun(t *testing.T) {
	word := strings.Repeat("w", 200)
	for _, around := range [][2]string{
		{word, ""}, {"", word}, {word, "b"}, {word, "\nb"}, {"b\n", word}, {"b\n", "\n" + word}, {word + "\n", ""},
		{"\u05d0", ""}, {"", "\u05d0"}, {"\u05d0", "b"}, {"1", "\u05d0"}, {"\u05d0", "\nb"}, {"b\n", "\u05d0"},
		{word, `\x20`}, {`\x20`, word}, {`\x20`, ""}, {"", `\x20`}, {`\`, ""}, {word, "\t"}, {"\u05d0", `\x20`},
	} {
		seen := map[string]string{}
		for _, n := range []int{0, 1, 2, 3, 4, 300, 301, maxAsk - 250} {
			in := around[0] + strings.Repeat(" ", n) + around[1]
			_, order, whole := drawn(t, in)
			if !whole {
				t.Errorf("%d spaces between %+q cannot be allowed", n, around)
			}
			if n > 1 && strings.Count(strings.ReplaceAll(order, `\\`, ""), `\x20`) != n {
				t.Errorf("%d spaces between %+q stored as %.300q", n, around, order)
			}
			picture := strings.NewReplacer(" ", "", "\n", "").Replace(order)
			if order == "" {
				picture = "shown once"
			}
			if other, ok := seen[picture]; ok && other != joined(in) {
				t.Errorf("%d and fewer spaces between %+q can both look like %.300q", n, around, picture)
			}
			seen[picture] = joined(in)
		}
	}
	// The same line by line, as wide as the word.
	lines := func(text string) string {
		_, order, _ := drawn(t, text)
		rest, ok := strings.CutPrefix(order, word)
		if !ok {
			t.Fatalf("stored as %q", order)
		}
		return word + "\n" + strings.TrimLeft(rest, " ")
	}
	if one, two := lines(word+" "), lines(word+"  "); one == two {
		t.Errorf("one and two spaces at the end are both drawn as %q", one)
	}
}

// Every short text looks different from all others, even if a wrap hides the
// spaces around it. Only then is the second version left out. If a line can
// also break inside a word, only a single space between words can be missed.
func TestNoTwoShortQuestionsLookTheSame(t *testing.T) {
	unseen := regexp.MustCompile(`^[ \n]|[ \n]$|  | \n|\n |\n\n|` + "\u05d0")
	seen := map[string]string{}
	full := map[string]string{}
	var try func(in string, parts int)
	try = func(in string, parts int) {
		approval, order, whole := drawn(t, in)
		switch {
		case strings.Trim(in, " \n") == "":
			if order != "" || whole {
				t.Errorf("%+q stored as %q (whole %v)", in, order, whole)
			}
		case !whole || (order != "") != unseen.MatchString(in):
			t.Errorf("%+q stored as %q (whole %v)", in, order, whole)
		default:
			picture := "stored: " + strings.Join(strings.Fields(order), " ")
			if order == "" { // its line breaks are where they seem to be
				picture = strings.Join(strings.Fields(strings.ReplaceAll(approval, "\n", " \u21b5 ")), " ")
			} else {
				stored(t, in, order)
			}
			if other, ok := seen[picture]; ok {
				t.Errorf("%+q and %+q can both look like %q", other, in, picture)
			}
			seen[picture] = in

			picture = "stored: " + strings.NewReplacer(" ", "", "\n", "").Replace(order)
			if order == "" {
				picture = strings.ReplaceAll(approval, " ", "")
			}
			if other, ok := full[picture]; ok && other != joined(in) {
				t.Errorf("%+q and %+q can both look like %q on full lines", other, in, picture)
			}
			full[picture] = joined(in)
		}
		if parts > 0 {
			for _, part := range []string{"a", " ", "\n", "\u05d0", `\x20`, `\n`} {
				try(in+part, parts-1)
			}
		}
	}
	try("", 5)
}

func TestLongRunsOfBlanks(t *testing.T) {
	const code = `\x20`
	for _, tc := range []struct {
		in, order string
		whole     bool
	}{
		{"a" + strings.Repeat(" ", maxAsk-1), "a" + strings.Repeat(code, maxAsk-1), true},
		{"a" + strings.Repeat(" ", maxAsk), "a" + strings.Repeat(code, maxAsk-1) + `\u2026`, false},
		{strings.Repeat(" ", maxAsk-1) + "a", strings.Repeat(code, maxAsk-1) + "a", true},
		{strings.Repeat(" ", maxAsk) + "a", strings.Repeat(code, maxAsk) + `\u2026`, false},
		{"a" + strings.Repeat(" ", maxAsk-2) + "b", "a" + strings.Repeat(code, maxAsk-2) + "b", true},
		{"a" + strings.Repeat(" ", maxAsk-1) + "b", "a" + strings.Repeat(code, maxAsk-1) + `\u2026`, false},
		{"a" + strings.Repeat(" ", maxAsk-3) + "\nb", "a" + strings.Repeat(code, maxAsk-3) + "\\n\nb", true},
		{"a" + strings.Repeat("\n", maxAsk-1), "a" + strings.Repeat("\\n\n", maxAsk-1), true},
		// Cut, so these end in an ellipsis and not in blanks.
		{"a" + strings.Repeat("\n", maxAsk), "a" + strings.Repeat("\\n\n", maxAsk-1) + `\u2026`, false},
		{strings.Repeat(" ", maxAsk+1), strings.Repeat(code, maxAsk) + `\u2026`, false},
	} {
		if _, order, whole := drawn(t, tc.in); order != tc.order || whole != tc.whole {
			t.Errorf("%d characters from %+q: whole %v and %d characters stored, want %v and %d",
				len(tc.in), tc.in[:2], whole, len(order), tc.whole, len(tc.order))
		}
	}
}

// Blanks can't make a message longer than right-to-left letters already could.
func TestBlanksKeepTheLargestMessage(t *testing.T) {
	size := func(text string) int {
		var q question
		v := View{ApprovalID: 1, Approval: text}
		q.set(v)
		b, err := json.Marshal(q.message(v))
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	empty, largest := size(""), size(strings.Repeat("\U0001e922", maxAsk+1))
	// 4 bytes and an 11 byte code for each letter, then the ellipsis.
	if want := empty + 15*maxAsk + len("\u2026"+`\\u2026`); largest > want {
		t.Errorf("%d bytes, want at most %d", largest, want)
	}
	for _, part := range []string{" ", "\n", " \n", "<", `\`, "\u00e9", "\u200b", "\U0001f600", "\U000e0001"} {
		for _, n := range []int{maxAsk / 10, maxAsk - 1, maxAsk + 1} {
			for _, text := range []string{" a" + strings.Repeat(part, n), "a" + strings.Repeat(part, n) + " "} {
				if got := size(text); got > largest {
					t.Errorf("%d times %+q: %d bytes, want at most %d", n, part, got, largest)
				}
			}
		}
	}
}

// The second version never changes what counts as an answer.
func TestBlanksAreStillPartOfTheQuestion(t *testing.T) {
	w := connect(t)
	line, m := w.deliver(t, View{ApprovalID: 1, Approval: "Send to a "})
	if !m.Whole || m.View.Approval != "Send to a " || !strings.HasSuffix(line, `},"ask":1,"whole":true,"order":"Send to a\\x20"}`+"\n") {
		t.Errorf("sent as %s", line)
	}
	w.press(t, "allow 1,allow 1", "allow 1")

	if _, m = w.deliver(t, View{ApprovalID: 2, Approval: "Send to a"}); !m.Whole || m.Order != "" {
		t.Errorf("%+v", m)
	}
	// One more space is another question, so it can't be allowed under this ID.
	if _, m = w.deliver(t, View{ApprovalID: 2, Approval: "Send to a "}); m.Whole || m.Order != `Send to a\x20` {
		t.Errorf("%+v", m)
	}
	w.press(t, "allow 2,decline 2", "decline 2")

	long := "Send to a" + strings.Repeat(" ", maxAsk)
	if _, m = w.deliver(t, View{ApprovalID: 3, Approval: long}); m.Whole || !strings.HasSuffix(m.Order, `\x20\u2026`) {
		t.Errorf("too long: whole %v, %d characters", m.Whole, len(m.Order))
	}
	w.press(t, "allow 3,decline 3", "decline 3")
}

// Spaces where a line wraps are not drawn, so their number can't be seen.
func TestStoredOrderShowsHowManySpaces(t *testing.T) {
	seen := map[string]string{}
	for _, in := range []string{
		"\u05d0" + strings.Repeat(" ", 100) + "b",
		"\u05d0" + strings.Repeat(" ", 101) + "b",
		"\u05d0b", "\u05d0 b", "\u05d0  b", "\u05d0" + `\x20b`, "\u05d0 " + `\x20b`, "\u05d0" + `\\x20b`,
		" \u05d0b", "  \u05d0b", "\u05d0b ", "\u05d0b  ", " \u05d0b ", `\x20` + "\u05d0b", "\u05d0b" + `\x20`,
		"\u05d0\nb", "\u05d0\n b", "\u05d0\n  b", "\u05d0 \nb", "\u05d0 \n b", "\u05d0\n\nb", "\u05d0\n \nb", "\u05d0\n" + `\x20b`,
	} {
		approval, order, whole := drawn(t, in)
		if !whole {
			t.Errorf("%+q cannot be allowed", in)
		}
		if want := strings.ReplaceAll(in, `\`, `\\`); approval != want {
			t.Errorf("%+q reads %+q, want %+q", in, approval, want)
		}
		picture := strings.Join(strings.Fields(order), " ") // whatever a wrap hides
		if other, ok := seen[picture]; ok {
			t.Errorf("%+q and %+q can both look like %q", other, in, picture)
		}
		seen[picture] = in
	}
	// A space counts once towards the limit, however it is written.
	for n, fits := range map[int]bool{maxAsk - 2: true, maxAsk - 1: false} {
		if _, order, whole := drawn(t, "\u05d0"+strings.Repeat(" ", n)+"b"); whole != fits || strings.Count(order, `\x20`) != maxAsk-2 && fits {
			t.Errorf("%d spaces: whole %v, %d codes", n, whole, strings.Count(order, `\x20`))
		}
	}
}

func TestOneDirectionNeedsNoSecondVersion(t *testing.T) {
	for _, in := range []string{"", " ", "Send 100?\nYes", "caf\u00e9 \u20ac5 \u201cok\u201d", "\u65e5\u672c\u8a9e", "\u0416 \u03a9 \u0915\u093f",
		"\U0001f469\u200d\U0001f4bb", `\u05d0 1`, "a\u202eb\u200f"} {
		if _, order, _ := drawn(t, in); order != "" {
			t.Errorf("%+q also shown as %q", in, order)
		}
	}
}

func TestRightToLeftScriptsAreKnown(t *testing.T) {
	for _, name := range []string{"Adlam", "Arabic", "Hebrew", "Hanifi_Rohingya", "Mandaic", "Mende_Kikakui", "Nko",
		"Phoenician", "Samaritan", "Sogdian", "Syriac", "Thaana", "Yezidi"} {
		found := 0
		for r := range rune(unicode.MaxRune + 1) {
			if !unicode.Is(unicode.Scripts[name], r) || hidden(r) {
				continue
			}
			found++
			if _, order, _ := drawn(t, string(r)); order == "" {
				t.Errorf("%s: %U has no second version", name, r)
			}
		}
		if found == 0 {
			t.Error("no", name)
		}
	}
}

// The limit counts the question itself, not the codes in its second version.
func TestLongRightToLeftQuestion(t *testing.T) {
	text := strings.Repeat("\u05d0", maxAsk-3) + "END"
	w := connect(t)
	if _, m := w.deliver(t, View{ApprovalID: 1, Approval: text}); !m.Whole || m.Order != strings.Repeat(`\u05d0`, maxAsk-3)+"END" {
		t.Errorf("whole %v, %d characters", m.Whole, len(m.Order))
	}
	w.press(t, "allow 1", "allow 1")
	if _, m := w.deliver(t, View{ApprovalID: 2, Approval: text + "."}); m.Whole || m.Order != strings.Repeat(`\u05d0`, maxAsk-3)+`END\u2026` {
		t.Errorf("too long: whole %v, %d characters", m.Whole, len(m.Order))
	}
	w.press(t, "allow 2,decline 2", "decline 2")
}
