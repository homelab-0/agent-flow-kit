package host

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditFile is the audit log's name in the state folder.
const AuditFile = "audit.ndjson"

// auditMax is the size at which the log starts again (its older half is
// kept as audit.ndjson.1).
const auditMax = 4 << 20

// Entry is one change made through the API: who made it, what, to what,
// and whether it worked. It never holds a secret or a prompt.
type Entry struct {
	At     string `json:"at"`
	Who    string `json:"who"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

// Audit appends entries to the log.
type Audit struct {
	Path string
	mu   sync.Mutex
}

// Add writes one entry. Errors are dropped: the log is a record, never a
// reason for a change to fail.
func (a *Audit) Add(e Entry) {
	if a == nil || a.Path == "" {
		return
	}
	if e.At == "" {
		e.At = time.Now().UTC().Format(time.RFC3339)
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		return
	}
	if fi, err := os.Stat(a.Path); err == nil && fi.Size() > auditMax {
		_ = os.Rename(a.Path, a.Path+".1")
	}
	f, err := os.OpenFile(a.Path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Last returns up to n of the newest entries, newest first.
func (a *Audit) Last(n int) []Entry {
	if a == nil || a.Path == "" {
		return nil
	}
	f, err := os.Open(a.Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Action != "" {
			all = append(all, e)
		}
	}
	out := make([]Entry, 0, min(n, len(all)))
	for i := len(all) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, all[i])
	}
	return out
}
