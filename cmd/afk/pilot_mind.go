package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

type pilotFrame struct {
	PNG           []byte
	Width, Height int
}

type pilotTurn struct {
	Goal    string
	Frame   pilotFrame
	Results []string // what happened to the last turn's lines
}

// pilotSight is who gets a task's pictures.
type pilotSight struct {
	Harness, Model string
	Place          string // "This computer", a gateway's host or the vendor
	Cost           string
	Why            string // why it changed, "" for the first
}

const (
	// Every turn resends the pictures before it, and providers limit how
	// many, and how much, one request holds. Plan limits are also checked
	// only as a process starts. So a new one takes over at these.
	pilotOpenTurns = 40
	pilotOpenBytes = 20 << 20
	pilotOpenTime  = 10 * time.Minute
	pilotMemory    = 8 << 10
	pilotTries     = 4
	pilotEndWait   = 3 * time.Second
)

// pilotMind asks a model for the next lines of a task, a picture at a
// time, on a route the core picks. A CLI that can stay open is one process
// for the task, and any other is started for each turn.
type pilotMind struct {
	parent       *core.Core
	instructions string
	local        bool // the person's Local only setting
	// approve is told who gets the pictures before the first is sent, and
	// before any goes to another. An error refuses it.
	approve func(context.Context, pilotSight) error

	ctx  context.Context // the task's, which ends every process
	stop context.CancelFunc

	mu     sync.Mutex // one turn at a time
	choice *pilotChoice
	shown  pilotSight
	why    string
	failed engine.Route // the last turn's, when it failed
	avoid  []string
	run    *pilotProcess
	memory []string // past lines and results, for a new process
	second bool     // it only checks steps: it remembers nothing, and a turn may have no picture
	starts func()   // told when a process starts, if set
}

type pilotChoice struct {
	c     *core.Core
	flags engine.RouteFlags
	pick  engine.Route
}

func newPilotMind(ctx context.Context, parent *core.Core, instructions string, local bool, approve func(context.Context, pilotSight) error) *pilotMind {
	m := &pilotMind{parent: parent, instructions: instructions, local: local, approve: approve}
	m.ctx, m.stop = context.WithCancel(ctx)
	return m
}

// Close ends the task's process and waits for it. Not for use inside emit
// or approve: cancel the turn there.
func (m *pilotMind) Close() {
	if !m.mu.TryLock() {
		m.stop()
		m.mu.Lock()
	}
	defer m.mu.Unlock()
	if m.run != nil {
		m.run.finish(m.ctx)
		m.stop()
		<-m.run.done
	}
	m.stop()
}

// Next sends one turn and gives emit each whole line as it is written.
// emit runs only inside Next, so nothing arrives once it has returned. It
// must return quickly: the CLI's output isn't read meanwhile, and one that
// has ended is given a second.
//
// A turn that failed is sent again only if it gave out no line. An error
// can so follow lines the caller has acted on, which may be the start of an
// answer that was never finished, and the next turn's answer may hold them
// again. The caller looks at the screen before it goes on.
func (m *pilotMind) Next(ctx context.Context, t pilotTurn, emit func(line string)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	if m.ctx.Err() != nil {
		return m.ctx.Err()
	}
	if http.DetectContentType(t.Frame.PNG) != "image/png" && !(m.second && t.Frame.PNG == nil) {
		return errors.New("Pilot has no picture of the screen to send.")
	}
	past := slices.Clone(m.memory)
	for _, r := range t.Results {
		m.remember("result: " + r)
	}
	said := false
	say := func(line string) {
		said = true
		m.remember("you: " + line)
		emit(line)
	}
	var last error
	for range pilotTries {
		again, err := m.try(ctx, past, t, say)
		if err == nil {
			m.failed = engine.Route{}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !again || said {
			return errors.Join(last, err)
		}
		last = err
	}
	return last
}

// try is one attempt at a turn. again is whether another may help.
func (m *pilotMind) try(ctx context.Context, past []string, t pilotTurn, say func(string)) (again bool, err error) {
	if r := m.run; r != nil && (r.over || r.ended() || r.full(len(t.Frame.PNG))) {
		if r.finish(ctx); !r.ended() { // two processes never overlap
			return false, ctx.Err()
		}
		m.run = nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if m.choice == nil {
		if err := m.choose(ctx); err != nil {
			return false, err
		}
	}
	pick := m.choice.pick
	man, _ := harness.ManifestFor(pick.Harness)
	a := &pilotAnswer{ctx: ctx, harness: pick.Harness, dec: session.NewDecoder(man.Stream.Format).PiecesOnly(), got: make(chan pilotPiece)}
	var pictures [][]byte
	if t.Frame.PNG != nil {
		pictures = [][]byte{t.Frame.PNG}
	}
	if m.run == nil {
		if m.starts != nil {
			m.starts()
		}
		m.run = m.start(a, m.instructions+"\n\n"+pilotTurnText(past, t), pictures)
	} else {
		if last := m.run.answer.Swap(a); last != nil {
			a.await = last.began
		}
		select {
		case m.run.turns <- core.Turn{Text: pilotTurnText(nil, t), Pictures: pictures}:
		case <-m.run.done:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	m.run.count++
	m.run.size += len(t.Frame.PNG)
	err = m.run.wait(ctx, a, say)
	if err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		// Stop it now. The next turn waits for it to be gone.
		m.run.over = true
		m.run.stop()
		return false, err
	}
	// Closing its input lets the core read why it failed and mark the plan
	// or model, so the next pick leaves it out. A CLI that is trying again
	// by itself is stopped.
	restarted := errors.Is(err, errPilotRestarted)
	if restarted {
		m.run.stop()
	}
	if m.run.finish(ctx) && !restarted && m.run.err != nil {
		err = m.run.err
	}
	if m.failed.SameAs(pick) && pick.EntitlementPool != "" {
		m.avoid = append(m.avoid, pick.EntitlementPool)
	}
	m.failed, m.choice, m.why = pick, nil, err.Error()
	return true, err
}

// choose asks the router for a route that takes pictures, and shows it
// when it isn't the one already shown.
func (m *pilotMind) choose(ctx context.Context) error {
	var ch pilotChoice
	flags := engine.RouteFlags{Pictures: true, Pools: &engine.PoolLimits{Avoid: m.avoid}}
	// The goal's words say what is on the screen, not what kind of work
	// each step is: "review my calendar" would leave out local models. So
	// the router isn't given them, and ranks as for an empty prompt.
	offer, err := pilotReviewFlags(m.parent, flags, func(_ context.Context, c *core.Core, flags engine.RouteFlags, _ string, pick engine.Route) (string, error) {
		ch = pilotChoice{c, flags, pick}
		return "", nil
	})(ctx, "", m.local)
	if err != nil {
		m.avoid = nil // the next turn may find them well again
		return err
	}
	if _, err := offer.Run(ctx); err != nil { // only hands over the choice
		return err
	}
	// Each step is a small decision, and the person is waiting.
	if slices.Contains(ch.pick.SupportedEfforts, "low") {
		ch.flags.Effort, ch.pick = "low", ch.pick.WithEffort("low")
	}
	sight := pilotSight{Harness: offer.Harness, Model: offer.Model, Place: pilotPlace(ch.pick), Cost: offer.Cost}
	if sight != m.shown {
		told := sight
		if m.shown != (pilotSight{}) {
			told.Why = m.why
		}
		if err := m.approve(ctx, told); err != nil {
			return err
		}
		m.shown = sight
	}
	m.choice = &ch
	return nil
}

func pilotPlace(r engine.Route) string {
	if r.IsLocal() {
		return "This computer"
	}
	if r.IsGateway() {
		if u, err := url.Parse(r.GatewayURL); err == nil {
			return u.Host
		}
	}
	if man, _ := harness.ManifestFor(r.Harness); man.Vendor != "" {
		return man.Vendor
	}
	return r.Harness + " provider"
}

func (m *pilotMind) remember(s string) {
	if m.second {
		return
	}
	if len(s) > 500 {
		s = strings.ToValidUTF8(s[:500], "") + "…"
	}
	m.memory = append(m.memory, strings.Join(strings.Fields(s), " "))
	size := 0
	for i, s := range slices.Backward(m.memory) {
		if size += len(s); size > pilotMemory {
			m.memory = slices.Clone(m.memory[i+1:])
			break
		}
	}
}

func pilotTurnText(past []string, t pilotTurn) string {
	var b strings.Builder
	if len(past) > 0 {
		fmt.Fprintf(&b, "Earlier in this task, oldest first:\n%s\n\n", strings.Join(past, "\n"))
	}
	fmt.Fprintf(&b, "Goal: %s", t.Goal)
	if t.Frame.PNG != nil {
		fmt.Fprintf(&b, "\nThe picture is %d by %d pixels.", t.Frame.Width, t.Frame.Height)
	}
	if len(t.Results) > 0 {
		b.WriteString("\nWhat happened to your last lines:")
		for _, r := range t.Results {
			b.WriteString("\n- " + strings.Join(strings.Fields(r), " "))
		}
	}
	return b.String()
}

// pilotProcess is one process. turns is nil when it takes only one turn.
type pilotProcess struct {
	turns  chan core.Turn
	stop   context.CancelFunc
	answer atomic.Pointer[pilotAnswer] // the turn its output belongs to
	over   bool                        // takes no more turns
	began  time.Time
	count  int
	size   int
	done   chan struct{} // closed when it has ended, with what is below
	out    string
	err    error
	// messages is how many held text, of a CLI that takes one turn. out is
	// only the last.
	messages int
}

func (m *pilotMind) start(a *pilotAnswer, text string, pictures [][]byte) *pilotProcess {
	ch, task := m.choice, ""
	ctx, stop := context.WithCancel(m.ctx)
	r := &pilotProcess{stop: stop, began: time.Now(), done: make(chan struct{})}
	r.answer.Store(a)
	req := core.PrintRequest{Flags: ch.flags, Prompt: text, CurrentTask: &task, Pictures: pictures, Line: func(_ engine.Route, line []byte) {
		// A CLI that takes one turn is read when it has ended: Codex prints
		// a message that was cut, reconnects, and prints another.
		a := r.answer.Load()
		if a != nil && r.turns != nil {
			a.read(line)
		} else if a != nil && slices.ContainsFunc(a.dec.Line(line), func(e session.Event) bool {
			return e.Kind == session.Text && strings.TrimSpace(e.Text) != ""
		}) {
			r.messages++
		}
	}}
	if core.CanStayOpen(ch.pick.Harness) {
		r.turns = make(chan core.Turn)
		req.Turns = r.turns
	}
	go func() {
		defer close(r.done)
		defer stop()
		r.out, r.err = pilotPrint(ctx, ch.c, ch.pick, req)
	}()
	return r
}

// full reports whether it takes no turn with a picture of size bytes more.
func (r *pilotProcess) full(size int) bool {
	return r.count >= pilotOpenTurns || time.Since(r.began) > pilotOpenTime || r.size+size > pilotOpenBytes
}

func (r *pilotProcess) ended() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// finish lets the process end by itself for a moment, which it reports,
// then stops it. It returns early when ctx ends.
func (r *pilotProcess) finish(ctx context.Context) bool {
	r.answer.Store(nil)
	if !r.over && r.turns != nil {
		close(r.turns)
	}
	r.over = true
	select {
	case <-r.done:
		return true
	case <-ctx.Done():
	case <-time.After(pilotEndWait):
	}
	r.stop()
	select {
	case <-r.done:
	case <-ctx.Done():
	}
	return false
}

// wait passes on a turn's lines until it ends.
func (r *pilotProcess) wait(ctx context.Context, a *pilotAnswer, say func(string)) error {
	said := false
	tell := func(line string) {
		if ctx.Err() == nil {
			said = true
			say(line)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p := <-a.got:
			switch {
			case !p.end:
				tell(p.line)
			case p.err != nil:
				return p.err
			case !said && ctx.Err() == nil:
				return errors.New("The model gave no answer.")
			default:
				return ctx.Err()
			}
		case <-r.done:
			if r.err != nil {
				return r.err
			}
			if r.turns != nil {
				return errors.New("The model stopped before it answered.")
			}
			if r.messages > 1 {
				return errors.New("The model answered in more than one message.")
			}
			for _, line := range pilotLines(r.out) {
				tell(line)
			}
			return ctx.Err()
		}
	}
}

var (
	errPilotRestarted = errors.New("The model's answer broke off and it started again.")
	errPilotCut       = errors.New("The model's answer was cut off.")
)

type pilotPiece struct {
	line string
	end  bool
	err  error
}

// pilotAnswer reads one turn of a CLI that stays open. Each piece waits for
// Next to take it, or for the turn to be cancelled.
//
// A cut line can still be a command, for another place: "click 640 48" of
// "click 640 480". So a line is given out once its newline is there, and
// the last one, which may have none, only when the CLI says that the model
// ended its answer itself and that the answer is the text that was read.
type pilotAnswer struct {
	ctx     context.Context
	harness string
	turn    session.AnswerTurn
	dec     *session.Decoder
	all     string // the answer so far
	text    string // its unfinished line
	began   bool   // the CLI said the turn began
	await   bool   // it will, so what comes before is the last turn's
	over    bool
	got     chan pilotPiece
}

func (a *pilotAnswer) read(line []byte) {
	if a.over || a.ctx.Err() != nil {
		return
	}
	var ev struct {
		Type, Subtype string
		Parent        string          `json:"parent_tool_use_id"`
		Stop          json.RawMessage `json:"stop_reason"`
		Abandoned     any             `json:"abandoned_blocks"`
		Event         struct {
			Type  string
			Block struct{ Type string } `json:"content_block"`
		}
	}
	_ = json.Unmarshal(line, &ev) // Accept refuses what isn't JSON
	if ev.Type == "system" && ev.Subtype == "init" {
		a.began, a.await = true, false
	}
	if a.await && (ev.Type == "stream_event" || ev.Type == "assistant") {
		return
	}
	// The CLI answers again by itself after a broken stream, a token limit
	// or a safety stop: from the start, or going on where it was cut.
	if a.all != "" && ev.Type == "stream_event" && ev.Parent == "" && (ev.Event.Type == "message_start" || ev.Abandoned != nil) {
		a.end(errPilotRestarted)
		return
	}
	// Thinking inside a line leaves open whether what follows goes on with it.
	if block := ev.Event.Block.Type; block != "" && block != "text" && ev.Parent == "" && strings.TrimSpace(a.text) != "" {
		a.end(errPilotCut)
		return
	}
	if !a.turn.Accept(a.harness, line) || a.await && ev.Type == "result" {
		a.end(errors.New("The model reported an error."))
		return
	}
	for _, e := range a.dec.Line(line) {
		if e.Kind == session.Text {
			a.all += e.Text
			a.text += e.Text
		}
	}
	if i := strings.LastIndexByte(a.text, '\n'); i >= 0 {
		a.send(a.text[:i])
		a.text = a.text[i+1:]
	}
	answer, done := a.turn.Final()
	if !done {
		return
	}
	if a.all == "" { // it was not streamed
		a.all, a.text = answer, answer
	}
	// A stream that ends early without an error is a success to the CLI,
	// with no reason why the model stopped. The result has a newline more
	// where the model thought between two texts.
	switch string(ev.Stop) {
	case "", `"end_turn"`, `"stop_sequence"`:
		bare := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if bare(answer) == bare(a.all) && strings.HasSuffix(strings.TrimSpace(answer), strings.TrimSpace(a.text)) {
			a.send(a.text)
			a.end(nil)
			return
		}
	}
	a.end(errPilotCut)
}

func (a *pilotAnswer) end(err error) {
	a.over = true
	a.give(pilotPiece{end: true, err: err})
}

func (a *pilotAnswer) send(text string) {
	for _, line := range pilotLines(text) {
		a.give(pilotPiece{line: line})
	}
}

func (a *pilotAnswer) give(p pilotPiece) {
	select {
	case a.got <- p:
	case <-a.ctx.Done():
	}
}

func pilotLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}
