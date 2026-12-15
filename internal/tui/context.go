package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// ContextText is how full a session's context window is, in a few words,
// from the CLI's own figures: "context 412k of 1M (41%)", "context 38k ·
// window unknown" when the CLI reported no window, and "context unknown"
// when it reported nothing.
func ContextText(c *session.Context) string {
	if c == nil {
		return "context unknown"
	}
	if p, ok := c.Percent(); ok {
		return fmt.Sprintf("context %s of %s (%d%%)", TokenText(c.Used), TokenText(c.Window), p)
	}
	return "context " + TokenText(c.Used) + " · window unknown"
}

// shortContextText is ContextText for the line above the input, where
// room is short: "45% of 1M", "38k context", "context unknown".
func shortContextText(c *session.Context) string {
	if c == nil {
		return "context unknown"
	}
	if p, ok := c.Percent(); ok {
		return fmt.Sprintf("%d%% of %s", p, TokenText(c.Window))
	}
	return TokenText(c.Used) + " context"
}

// TokenText is a token count in a few characters: 950, 38k, 1.2M.
func TokenText(n int) string {
	switch {
	case n >= 1_000_000:
		s := strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64)
		if len(s) > 2 && s[len(s)-2:] == ".0" {
			s = s[:len(s)-2]
		}
		return s + "M"
	case n >= 1000:
		return strconv.Itoa((n+500)/1000) + "k"
	}
	return strconv.Itoa(n)
}

// Local and gateway conversations are distinct from native plan sessions.
func (c *Conversation) endpoint() bool {
	return c != nil && (c.Route.IsLocal() || c.Route.IsGateway())
}

func (c *Conversation) warnOnly() bool {
	return c.endpoint() && !c.Route.CanRestartEndpoint()
}

// contextCmd is /context: how full the open conversation's context window
// is, and where the figures came from.
func (m *Model) contextCmd() string {
	policy := ""
	if m.opt.ContextPolicy != nil {
		policy = " · " + m.opt.ContextPolicy(m.conversation().warnOnly())
	}
	cv := m.conversation()
	if cv == nil {
		return "no conversation open · Context is how much of the conversation the model can hold at once." + policy
	}
	var b strings.Builder
	if cv.Context == nil {
		b.WriteString(cv.Harness + " reported no context figures for this session, so AFK shows none")
	} else {
		b.WriteString(ContextText(cv.Context) + ", from the " + cv.Context.Source)
		if _, ok := cv.Context.Percent(); !ok {
			if cv.Route.IsLocal() && cv.Route.Engine == "ollama" {
				b.WriteString(" · Ollama did not confirm the loaded window")
			} else {
				b.WriteString("; " + cv.Harness + " reports no window size")
			}
		}
	}
	switch {
	case cv.Compactions == 1:
		b.WriteString(" · " + cv.Harness + " compacted it once")
	case cv.Compactions > 1:
		b.WriteString(fmt.Sprintf(" · %s compacted it %d times", cv.Harness, cv.Compactions))
	}
	if h := m.opt.Handoff; h != nil && h.Automatic {
		fmt.Fprintf(&b, " · %s · next turn continues in session %d · note %s", h.Reason, h.Link, h.Path)
	}
	b.WriteString(policy)
	if cv.Route.CanRestartEndpoint() {
		b.WriteString(" · Handoffs use recent turns on the same endpoint. AFK checks the route again before sending.")
	}
	b.WriteString(" · Type a follow-up to keep going. /new starts over.")
	return b.String()
}
