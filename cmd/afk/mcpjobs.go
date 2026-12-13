package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
)

// mcpMaxWait is the longest run_result waits in one call: under the
// shortest tool timeout an MCP client commonly has (Hermes's is 300 s).
const mcpMaxWait = 240

// mcpKeepJobs is how many ended runs afk mcp serve keeps answers for.
const mcpKeepJobs = 50

// mcpJobs are the runs afk mcp serve started with wait false. They live
// in the server's memory: an agent whose tool calls can't wait as long
// as a run takes starts one, then asks for its answer.
type mcpJobs struct {
	mu    sync.Mutex
	byID  map[string]*mcpJob
	ended []string // ids of ended jobs, oldest first
	wg    sync.WaitGroup
}

type mcpJob struct {
	id, asker, client string
	begun             time.Time
	done              chan struct{}

	mu      sync.Mutex
	route   engine.Route
	routed  bool
	out     serve.Outcome
	endedAt time.Time
}

func newMCPJobs() *mcpJobs { return &mcpJobs{byID: map[string]*mcpJob{}} }

// start runs fn in the background under life and gives back the job's
// id. release is the limit's slot the run holds, given back (refunded
// when no CLI ran) once it ends.
func (js *mcpJobs) start(life context.Context, fn func(context.Context, *mcpJob) (serve.Outcome, bool), release func(refund bool), asker, client string) string {
	var b [4]byte
	rand.Read(b[:])
	j := &mcpJob{id: "mcp-" + hex.EncodeToString(b[:]), asker: asker, client: client, begun: time.Now(), done: make(chan struct{})}
	js.mu.Lock()
	js.byID[j.id] = j
	js.mu.Unlock()
	js.wg.Add(1)
	go func() {
		defer js.wg.Done()
		o, reached := fn(life, j)
		release(!reached)
		j.mu.Lock()
		j.out, j.endedAt = o, time.Now()
		j.mu.Unlock()
		js.finish(j)
	}()
	return j.id
}

// wait waits up to max for every started run to end, and says whether
// they all did. The server calls it after cancelling their life, so each
// CLI is stopped and its worktree put away before the process ends.
func (js *mcpJobs) wait(max time.Duration) bool {
	done := make(chan struct{})
	go func() { js.wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(max):
		return false
	}
}

// Publish completion under the retention lock. A waiter observing done
// must see the updated history, even when it was already at capacity.
func (js *mcpJobs) finish(j *mcpJob) {
	js.mu.Lock()
	defer js.mu.Unlock()
	js.ended = append(js.ended, j.id)
	for len(js.ended) > mcpKeepJobs {
		delete(js.byID, js.ended[0])
		js.ended = js.ended[1:]
	}
	close(j.done)
}

func (js *mcpJobs) get(id string) (*mcpJob, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()
	j, ok := js.byID[id]
	return j, ok
}

// started is serve.Call.Started: the route of each attempt.
func (j *mcpJob) started(r engine.Route) {
	j.mu.Lock()
	j.route, j.routed = r, true
	j.mu.Unlock()
}

func (j *mcpJob) isDone() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func (j *mcpJob) failed() bool {
	if !j.isDone() {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.out.OK
}

// text is what run_result says: still going, or the answer as run would
// have given it.
func (j *mcpJob) text(now time.Time) string {
	if j.isDone() {
		j.mu.Lock()
		o := j.out
		j.mu.Unlock()
		return outcomeText(o, j.asker, j.client)
	}
	j.mu.Lock()
	r, routed := j.route, j.routed
	j.mu.Unlock()
	var b strings.Builder
	b.WriteString("Run " + j.id + " is still going")
	if routed {
		b.WriteString(" on " + routeName(r))
	}
	fmt.Fprintf(&b, ", for %s. Call run_result again (wait_s waits up to %d seconds a call).\n", now.Sub(j.begun).Round(time.Second), mcpMaxWait)
	return b.String()
}
