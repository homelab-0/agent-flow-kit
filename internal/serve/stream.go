package serve

import (
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// Usage is the token count a CLI reported for a run: the CLI's own figure,
// never an estimate. What a CLI leaves out of its figure is left out here
// too (Claude Code's doesn't count what its subagents spent).
type Usage = session.Usage

// decoder reads a CLI's output lines as they are printed: the answer's
// text as it is written, and the usage the CLI reports. It is the
// session stream, of which a served answer takes the text and the usage.
type decoder struct {
	format string
	d      *session.Decoder
	usage  *Usage
}

// line reads one output line and returns the answer text it adds ("" for
// none).
func (d *decoder) line(b []byte) string {
	if d.d == nil {
		d.d = session.NewDecoder(d.format).PiecesOnly()
	}
	var text strings.Builder
	for _, ev := range d.d.Line(b) {
		if ev.Kind == session.Text {
			text.WriteString(ev.Text)
		}
	}
	d.usage = d.d.Usage()
	return text.String()
}
