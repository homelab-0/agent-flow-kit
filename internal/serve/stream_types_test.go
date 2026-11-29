package serve

import "testing"

// Lines the decoder afk serve had of its own read, and the shared one must:
// a field that arrives with another JSON type than the decoder declares
// must not lose the line, and with it the text or the usage it carries.
func TestALineWithAFieldOfAnotherTypeIsStillServed(t *testing.T) {
	for name, s := range map[string][2]string{
		"claude result, error as an object":   {"claude-events", `{"type":"result","is_error":true,"error":{"type":"overloaded_error"},"usage":{"input_tokens":3,"output_tokens":4}}`},
		"claude result, result as an object":  {"claude-events", `{"type":"result","result":{"ok":true},"usage":{"input_tokens":3,"output_tokens":4}}`},
		"claude delta, message as a string":   {"claude-events", `{"type":"stream_event","message":"x","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}}`},
		"codex message, numeric item id":      {"codex-items", `{"type":"item.completed","item":{"id":7,"type":"agent_message","text":"hello"}}`},
		"codex message, command as an array":  {"codex-items", `{"type":"item.completed","item":{"id":"i","type":"agent_message","text":"hello","command":["a"]}}`},
		"codex turn.completed, error as text": {"codex-items", `{"type":"turn.completed","error":"x","usage":{"input_tokens":3,"output_tokens":4}}`},
	} {
		old, now := &oldDecoder{format: s[0]}, &decoder{format: s[0]}
		a, b := old.line([]byte(s[1])), now.line([]byte(s[1]))
		if a != b {
			t.Errorf("%s: text was %q, is now %q", name, a, b)
		}
		switch {
		case (old.usage == nil) != (now.usage == nil):
			t.Errorf("%s: usage was %+v, is now %+v", name, old.usage, now.usage)
		case old.usage != nil && *old.usage != *now.usage:
			t.Errorf("%s: usage was %+v, is now %+v", name, *old.usage, *now.usage)
		}
	}
}
