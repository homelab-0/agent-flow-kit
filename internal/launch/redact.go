package launch

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

// Redacted is what a secret's value becomes in a run's output.
const Redacted = "[afk: secret hidden]"

// minSecret is the shortest value hidden: a shorter one would hide
// ordinary words and numbers in the output.
const minSecret = 8

// Redactor hides the secrets AFK handed a CLI (env_ref and env_from
// targets: gateway keys, MCP tokens) wherever they turn up in what the
// CLI printed, so a CLI that echoes its environment can't put a key into
// AFK's run records, a served answer, a background log or a trace. A nil
// Redactor hides nothing.
type Redactor struct{ olds [][]byte }

// RedactorFor hides the values that the plan's env_ref and env_from
// targets have in env.
func RedactorFor(env []string, ref, from map[string]string) *Redactor {
	names := map[string]bool{}
	for k := range ref {
		names[k] = true
	}
	for k := range from {
		names[k] = true
	}
	var vals []string
	for _, kv := range env {
		if n, v, ok := strings.Cut(kv, "="); ok && names[n] {
			vals = append(vals, v)
		}
	}
	return NewRedactor(vals)
}

// NewRedactor hides each of values (and its JSON-escaped spelling) that
// is at least minSecret bytes long.
func NewRedactor(values []string) *Redactor {
	seen := map[string]bool{}
	var olds []string
	add := func(s string) {
		if len(s) >= minSecret && !seen[s] {
			seen[s] = true
			olds = append(olds, s)
		}
	}
	for _, v := range values {
		add(v)
		if b, err := json.Marshal(v); err == nil {
			add(string(b[1 : len(b)-1]))
		}
	}
	if len(olds) == 0 {
		return nil
	}
	// The longest first, so a value that holds another is hidden whole.
	sort.Slice(olds, func(i, j int) bool { return len(olds[i]) > len(olds[j]) })
	r := &Redactor{}
	for _, o := range olds {
		r.olds = append(r.olds, []byte(o))
	}
	return r
}

// Bytes is b with every secret hidden. b itself is never changed.
func (r *Redactor) Bytes(b []byte) []byte {
	if r == nil {
		return b
	}
	for _, o := range r.olds {
		if bytes.Contains(b, o) {
			b = bytes.ReplaceAll(b, o, []byte(Redacted))
		}
	}
	return b
}

// String is s with every secret hidden.
func (r *Redactor) String(s string) string {
	if r == nil {
		return s
	}
	return string(r.Bytes([]byte(s)))
}
