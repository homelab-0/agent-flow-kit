// Package benchtrial checks fixed coding questions without executing answers.
package benchtrial

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

const Schema = "afk-bench-eval/1"
const Suite = "coding-trace-v1"
const Timeout = 90 * time.Second

type challenge struct {
	name, task string
	want       []int
}

// Keep the cases and grading stable within a suite version. Each question
// has multiple examples but counts as just one observation.
var cases = []challenge{
	{"boundaries", "For each x in [-3,0,2,3,7,9], return the first index i where a[i] >= x in sorted a=[-2,0,2,2,7]. Use zero-based indices and return len(a) if none.", []int{0, 1, 2, 4, 4, 5}},
	{"cache", "Trace an initially empty LRU cache with capacity 3. Access keys [2,1,2,3,4,1,3,4,2]. Each miss inserts the key, evicting the least recently used key if full. Return 1 per hit and 0 per miss, in access order.", []int{0, 0, 1, 0, 0, 0, 1, 1, 0}},
	{"graph", "In the directed graph with vertices 0..6 and weighted edges (from,to,cost) [(0,1,8),(0,2,2),(2,1,3),(1,3,1),(2,3,8),(3,4,4),(4,2,1),(5,4,1)], return shortest distances from 0 in vertex order. Use -1 if unreachable.", []int{0, 5, 2, 6, 10, -1, -1}},
	{"mutation", "Trace this Python. Return the final value of a.\na=[2,4,6,8,10]\nb=a[1:4]\na[1:3]=b[::-1]\nfor i in range(1,len(a)):\n    a[i] -= a[i-1]", []int{2, 6, 0, 4, 4, 6}},
	{"rollback", "A stack starts empty. Push 4, push 7, save snapshot A, pop, push 3, save snapshot B, push 9, restore A, push 6, restore B, pop, push 8. Snapshots are immutable copies. Return the sums of the stack immediately after each pop and each restore, then the final sum.", []int{4, 11, 7, 4, 12}},
}

func Count() int { return len(cases) }
func Names() []string {
	var names []string
	for _, c := range cases {
		names = append(names, c.name)
	}
	return names
}

type Result struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	MS     int64  `json:"ms"`
}
type Report struct {
	Schema  string    `json:"schema"`
	Suite   string    `json:"suite"`
	Model   string    `json:"model"`
	Cost    string    `json:"cost"`
	At      time.Time `json:"at"`
	Passed  int       `json:"passed"`
	Results []Result  `json:"results"`
}
type Ask func(context.Context, string) (string, error)

func Run(ctx context.Context, model, cost string, ask Ask, progress func(Result)) (Report, error) {
	r := Report{Schema: Schema, Suite: Suite, Model: model, Cost: cost}
	for _, c := range cases {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		one, cancel := context.WithTimeout(ctx, Timeout)
		start := time.Now()
		answer, err := ask(one, "Solve by inspection. Do not use tools. Reply with just one JSON array of integers, no markdown or commentary.\n"+c.task)
		if err == nil {
			err = one.Err()
		}
		cancel()
		if err != nil {
			return r, fmt.Errorf("%s interrupted: %w", c.name, err)
		}
		// A JSON null decoded directly into an int would silently become 0.
		var got []*int
		pass := json.Unmarshal([]byte(answer), &got) == nil && slices.EqualFunc(got, c.want, func(a *int, b int) bool { return a != nil && *a == b })
		res := Result{c.name, pass, time.Since(start).Milliseconds()}
		if pass {
			r.Passed++
		}
		r.Results = append(r.Results, res)
		if progress != nil {
			progress(res)
		}
	}
	r.At = time.Now().UTC()
	return r, ctx.Err()
}

func path(dir, model, cost, endpoint string) string {
	key := sha256.Sum256([]byte(cost + "\x00" + model + "\x00" + endpoint))
	return filepath.Join(dir, "bench", Suite, fmt.Sprintf("%x.json", key))
}

func (r Report) valid() bool {
	if r.Schema != Schema || r.Suite != Suite || len(r.Results) != Count() || r.At.IsZero() {
		return false
	}
	n := 0
	for i, res := range r.Results {
		if res.Name != cases[i].name || res.MS < 0 {
			return false
		}
		if res.Passed {
			n++
		}
	}
	return n == r.Passed
}

func Save(dir, endpoint string, r Report) error {
	if !r.valid() {
		return fmt.Errorf("incomplete evaluation")
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return statefile.WriteJSON(path(dir, r.Model, r.Cost, endpoint), b)
}

func Latest(dir, model, cost, endpoint string) *Report {
	var r Report
	b, err := os.ReadFile(path(dir, model, cost, endpoint))
	if err != nil || json.Unmarshal(b, &r) != nil || r.Model != model || r.Cost != cost || !r.valid() {
		return nil
	}
	return &r
}
