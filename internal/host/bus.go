// Package host is the plumbing of afk host, the one AFK process that runs
// in the background for a user: the event bus its clients follow, the
// audit log of what they changed, and the HTTP API the unix socket and
// the web UI's listener share. What the API serves is AFK's own code,
// registered by the command that starts the host.
package host

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// Kinds of bus event.
const (
	// RunEvent carries one line of a run's events file (Data is a
	// runevents.Event).
	RunEvent = "run.event"
	// RunsChanged: a background job was queued, started or ended.
	RunsChanged = "runs.changed"
	// PlansChanged: the usage watcher read the plans again.
	PlansChanged = "plans.changed"
	// ConfigChanged: a setting was changed through the API.
	ConfigChanged = "config.changed"
	// AuditEvent: a change was made through the API (Data is an Entry).
	AuditEvent = "audit"
)

// Event is one thing the bus passes on. ID counts from 1 for the life of
// the host, so a client that has seen up to n asks for what came after.
type Event struct {
	ID   uint64          `json:"id"`
	Kind string          `json:"kind"`
	At   string          `json:"at"`
	Run  string          `json:"run,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Bus passes events on to whoever follows them, and keeps the last ones
// so a client that reconnects misses nothing recent.
type Bus struct {
	mu   sync.Mutex
	next uint64
	ring []Event
	keep int
	subs map[chan Event]struct{}
	now  func() time.Time
}

// NewBus keeps the last keep events (1000 when keep is 0).
func NewBus(keep int) *Bus {
	if keep <= 0 {
		keep = 1000
	}
	return &Bus{keep: keep, subs: map[chan Event]struct{}{}, now: time.Now}
}

// Publish numbers an event and passes it on. A follower too slow to take
// it misses it rather than holding up the rest; it can ask again from
// the last ID it saw.
func (b *Bus) Publish(kind, run string, data any) {
	var raw json.RawMessage
	if data != nil {
		if bs, err := json.Marshal(data); err == nil {
			raw = bs
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	e := Event{ID: b.next, Kind: kind, At: b.now().UTC().Format(time.RFC3339Nano), Run: run, Data: raw}
	b.ring = append(b.ring, e)
	if len(b.ring) > b.keep {
		b.ring = append(b.ring[:0:0], b.ring[len(b.ring)-b.keep:]...)
	}
	for c := range b.subs {
		select {
		case c <- e:
		default:
		}
	}
}

// Last is the ID of the newest event (0 before the first).
func (b *Bus) Last() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.next
}

// Follow returns the kept events after after, then a channel of the ones
// that come next. It closes when ctx ends.
func (b *Bus) Follow(ctx context.Context, after uint64) ([]Event, <-chan Event) {
	c := make(chan Event, 256)
	b.mu.Lock()
	var past []Event
	for _, e := range b.ring {
		if e.ID > after {
			past = append(past, e)
		}
	}
	b.subs[c] = struct{}{}
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, c)
		b.mu.Unlock()
		close(c)
	}()
	return past, c
}
