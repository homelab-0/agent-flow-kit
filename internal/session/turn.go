package session

import (
	"encoding/json"

	"github.com/homelab-0/agent-flow-kit/internal/strictjson"
)

// AnswerTurn accepts one structured answer. A terminal or malformed
// event closes the stream to further text, even if the CLI keeps writing.
type AnswerTurn struct {
	started, done, invalid bool
	answer                 string
}

func (t *AnswerTurn) Accept(harness string, line []byte) bool {
	if t.invalid || t.done || !strictjson.Valid(line) {
		t.invalid = true
		return false
	}
	var m map[string]any
	t.invalid = true
	if json.Unmarshal(line, &m) != nil {
		return false
	}
	kind, _ := m["type"].(string)
	if kind == "" || kind == "error" || kind == "turn.failed" || m["is_error"] != nil && m["is_error"] != false {
		return false
	}
	switch harness {
	case "claude":
		if kind == "result" {
			if m["is_error"] != false || m["subtype"] != nil && m["subtype"] != "success" ||
				m["parent_tool_use_id"] != nil && m["parent_tool_use_id"] != "" {
				return false
			}
			t.answer, _ = m["result"].(string)
			t.done = true
		}
	case "codex":
		switch kind {
		case "turn.started":
			if t.started {
				return false
			}
			t.started = true
		case "item.started", "item.completed":
			// Some CLI versions omit the explicit turn start.
			t.started = true
			item, _ := m["item"].(map[string]any)
			if kind == "item.completed" && item["type"] == "agent_message" {
				if status, ok := item["status"]; ok && status != "completed" {
					return false
				}
				t.answer, _ = item["text"].(string)
			}
		case "turn.completed":
			t.done = true
		}
	default:
		return false
	}
	t.invalid = false
	return true
}

// Final returns the answer and whether a single turn completed successfully.
// Codex can also supply its final answer in a separate output file.
func (t *AnswerTurn) Final() (string, bool) {
	if !t.done || t.invalid {
		return "", false
	}
	return t.answer, true
}
