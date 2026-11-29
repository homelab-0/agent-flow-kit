package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A gateway speaks in chat messages; an agent CLI takes one prompt. This
// file is the way in: an OpenAI chat request or an Anthropic messages
// request becomes a conversation, and the conversation becomes a prompt.

// turn is one message of the conversation, as text.
type turn struct {
	role string // system, user, assistant or tool
	text string
}

// request is a call, whichever API it came in through.
type request struct {
	Model  string
	Turns  []turn
	Stream bool
	// Effort is low, medium or high when the caller asked for one.
	Effort string
	// IncludeUsage: an OpenAI stream that wants a last chunk with usage.
	IncludeUsage bool
	// Ignored are the fields the caller sent that a CLI run can't honour,
	// reported back in the X-AFK-Ignored header.
	Ignored []string
	// Tools are the caller's own tools, offered to the model; OneCall
	// says the caller takes at most one call per answer.
	Tools   []Tool
	OneCall bool
}

// badRequest is a request AFK can't run, with the field at fault.
type badRequest struct {
	msg   string
	param string
}

func (e *badRequest) Error() string { return e.msg }

func bad(param, format string, a ...any) error {
	return &badRequest{msg: fmt.Sprintf(format, a...), param: param}
}

// Fields of each API that a headless CLI run has no way to apply. They
// are accepted, so an ordinary client works, and named in X-AFK-Ignored.
var (
	openAIIgnored = []string{"temperature", "top_p", "max_tokens", "max_completion_tokens", "stop", "seed",
		"presence_penalty", "frequency_penalty", "logit_bias", "logprobs", "top_logprobs", "response_format",
		"user", "metadata", "store", "service_tier", "modalities", "prediction"}
	anthropicIgnored = []string{"temperature", "top_p", "top_k", "max_tokens", "stop_sequences", "metadata",
		"service_tier", "thinking"}
)

func ignored(raw map[string]json.RawMessage, names []string) []string {
	var out []string
	for _, n := range names {
		if v, ok := raw[n]; ok && string(v) != "null" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// parseOpenAI reads a /v1/chat/completions body.
func parseOpenAI(body []byte) (*request, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, bad("", "the body is not a JSON object: %v", err)
	}
	var in struct {
		Model         string      `json:"model"`
		Messages      []oaMessage `json:"messages"`
		Stream        bool        `json:"stream"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
		N     *int `json:"n"`
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
		Functions         json.RawMessage `json:"functions"`
		ToolChoice        json.RawMessage `json:"tool_choice"`
		FunctionCall      json.RawMessage `json:"function_call"`
		ParallelToolCalls *bool           `json:"parallel_tool_calls"`
		ReasoningEffort   string          `json:"reasoning_effort"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, bad("", "the request doesn't have the shape of a chat completion: %v", err)
	}
	if in.N != nil && *in.N != 1 {
		return nil, bad("n", "AFK gives one answer per request (n must be 1)")
	}
	// The caller's tools are offered to the model, which calls one or
	// answers as it sees fit. A CLI has no way to be made to call one.
	if forcesTool(in.ToolChoice) {
		return nil, bad("tool_choice", errForced)
	}
	if forcesTool(in.FunctionCall) {
		return nil, bad("function_call", errForced)
	}
	if len(in.Messages) == 0 {
		return nil, bad("messages", "messages is empty")
	}
	req := &request{Model: in.Model, Stream: in.Stream, Effort: effort(in.ReasoningEffort), Ignored: ignored(raw, openAIIgnored)}
	req.IncludeUsage = in.StreamOptions != nil && in.StreamOptions.IncludeUsage
	req.OneCall = in.ParallelToolCalls != nil && !*in.ParallelToolCalls
	for i, t := range in.Tools {
		param := fmt.Sprintf("tools[%d]", i)
		if t.Type != "function" {
			return nil, bad(param+".type", "AFK offers function tools only, not %q", t.Type)
		}
		req.Tools = append(req.Tools, Tool{Name: t.Function.Name, Description: t.Function.Description, Schema: t.Function.Parameters})
	}
	if s := strings.TrimSpace(string(in.Functions)); s != "" && s != "null" && s != "[]" {
		// The old functions API answers in function_call, which AFK
		// doesn't write: answering it in tool_calls would be missed.
		return nil, bad("functions", "AFK takes tools, not the older functions field: send them as tools of type function")
	}
	if offersNone(in.ToolChoice) || offersNone(in.FunctionCall) {
		req.Tools = nil
	}
	if err := checkTools(req.Tools, "tools"); err != nil {
		return nil, err
	}
	for i, m := range in.Messages {
		t, err := m.turn(i)
		if err != nil {
			return nil, err
		}
		req.Turns = append(req.Turns, t)
	}
	return req, nil
}

const errForced = "AFK offers your tools to the model, which calls one or answers as it sees fit: an agent CLI can't be made to call one. Send tool_choice auto, or leave it out"

// toolName is the names a tool may have. Both APIs take 64 characters,
// but the CLI offers a tool under its MCP name, mcp__afk-tools__<name>,
// which must fit in those 64 too.
var toolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)

// checkTools refuses a tool AFK can't offer: one with no usable name, a
// name given twice, or a schema that isn't an object.
func checkTools(tools []Tool, param string) error {
	seen := map[string]bool{}
	for i, t := range tools {
		p := fmt.Sprintf("%s[%d]", param, i)
		if !toolName.MatchString(t.Name) {
			return bad(p+".name", "%q is not a tool name: use 1 to 48 letters, digits, _ or -", t.Name)
		}
		if seen[t.Name] {
			return bad(p+".name", "the tool %q is given twice", t.Name)
		}
		seen[t.Name] = true
		if s := strings.TrimSpace(string(t.Schema)); s != "" && s != "null" {
			var obj map[string]any
			if json.Unmarshal(t.Schema, &obj) != nil {
				return bad(p, "the tool %q has a schema that is not a JSON object", t.Name)
			}
			if ty, ok := obj["type"]; ok && ty != "object" {
				return bad(p, "the tool %q takes %v arguments; a tool's arguments are an object", t.Name, ty)
			}
		}
	}
	return nil
}

// offersNone reports whether a tool_choice turns the tools off.
func offersNone(v json.RawMessage) bool {
	s := strings.TrimSpace(string(v))
	if s == `"none"` {
		return true
	}
	var obj struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(v, &obj) == nil && obj.Type == "none"
}

// forcesTool reports whether a tool_choice demands a tool call: anything
// but none and auto.
func forcesTool(v json.RawMessage) bool {
	s := strings.TrimSpace(string(v))
	switch s {
	case "", "null", `"none"`, `"auto"`:
		return false
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(v, &obj) == nil && (obj.Type == "auto" || obj.Type == "none") {
		return false
	}
	return true
}

// effort maps a caller's reasoning effort to the three levels every CLI
// that has effort takes. Anything else leaves the CLI's own default.
func effort(s string) string {
	switch strings.ToLower(s) {
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	case "high", "xhigh", "max":
		return "high"
	}
	return ""
}

type oaMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Name         string          `json:"name"`
	ToolCallID   string          `json:"tool_call_id"`
	FunctionCall *struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function_call"`
	ToolCalls []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

func (m oaMessage) turn(i int) (turn, error) {
	param := fmt.Sprintf("messages[%d]", i)
	role := m.Role
	switch role {
	case "developer":
		role = "system"
	case "function":
		role = "tool"
	case "system", "user", "assistant", "tool":
	default:
		return turn{}, bad(param+".role", "%q is not a message role", m.Role)
	}
	text, err := contentText(m.Content, param+".content")
	if err != nil {
		return turn{}, err
	}
	var b strings.Builder
	b.WriteString(text)
	for _, c := range m.ToolCalls {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "(called the tool %s with %s%s)", c.Function.Name, c.Function.Arguments, callID(c.ID))
	}
	if f := m.FunctionCall; f != nil {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "(called the tool %s with %s)", f.Name, f.Arguments)
	}
	text = b.String()
	if role == "tool" && m.ToolCallID != "" {
		text = "(result of call " + m.ToolCallID + ") " + text
	}
	return turn{role: role, text: text}, nil
}

// contentText reads a message's content: a string, or a list of parts.
// Only text can go into a prompt; an image or a file is refused, rather
// than dropped and answered as if it had been seen.
func contentText(raw json.RawMessage, param string) (string, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "", nil
	}
	if s[0] == '"' {
		var out string
		if err := json.Unmarshal(raw, &out); err != nil {
			return "", bad(param, "the content is not a string: %v", err)
		}
		return out, nil
	}
	var parts []struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Refusal   string          `json:"refusal"`
		Name      string          `json:"name"`
		ID        string          `json:"id"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Input     json.RawMessage `json:"input"`
		Content   json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", bad(param, "the content is neither a string nor a list of parts")
	}
	var out []string
	for j, p := range parts {
		switch p.Type {
		case "text", "input_text", "output_text":
			out = append(out, p.Text)
		case "refusal":
			out = append(out, p.Refusal)
		case "thinking", "redacted_thinking":
			// The model's earlier reasoning is not part of what was said.
		case "tool_use":
			out = append(out, fmt.Sprintf("(called the tool %s with %s%s)", p.Name, string(p.Input), callID(p.ID)))
		case "tool_result":
			inner, err := contentText(p.Content, fmt.Sprintf("%s[%d].content", param, j))
			if err != nil {
				return "", err
			}
			head := "(tool result"
			if p.ToolUseID != "" {
				head += " of call " + p.ToolUseID
			}
			if p.IsError {
				head += ", an error"
			}
			out = append(out, head+") "+inner)
		default:
			return "", bad(fmt.Sprintf("%s[%d].type", param, j), "AFK takes text only: a %q part can't be passed to an agent CLI", p.Type)
		}
	}
	return strings.Join(out, "\n"), nil
}

// callID names a call in the conversation, so its result can be matched
// to it.
func callID(id string) string {
	if id == "" {
		return ""
	}
	return ", call " + id
}

// parseAnthropic reads a /v1/messages body.
func parseAnthropic(body []byte) (*request, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, bad("", "the body is not a JSON object: %v", err)
	}
	var in struct {
		Model    string          `json:"model"`
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Stream bool `json:"stream"`
		Tools  []struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
		ToolChoice   json.RawMessage `json:"tool_choice"`
		OutputConfig *struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, bad("", "the request doesn't have the shape of a messages request: %v", err)
	}
	if forcesTool(in.ToolChoice) {
		return nil, bad("tool_choice", errForced)
	}
	if len(in.Messages) == 0 {
		return nil, bad("messages", "messages is empty")
	}
	req := &request{Model: in.Model, Stream: in.Stream, Ignored: ignored(raw, anthropicIgnored)}
	for i, t := range in.Tools {
		if t.Type != "" && t.Type != "custom" {
			// A server tool (web search, code execution...) runs at
			// Anthropic; a CLI has nothing to run it with.
			return nil, bad(fmt.Sprintf("tools[%d].type", i), "AFK offers your own tools only; %q is a tool Anthropic's API runs, which an agent CLI can't", t.Type)
		}
		req.Tools = append(req.Tools, Tool{Name: t.Name, Description: t.Description, Schema: t.InputSchema})
	}
	var choice struct {
		DisableParallel bool `json:"disable_parallel_tool_use"`
	}
	_ = json.Unmarshal(in.ToolChoice, &choice)
	req.OneCall = choice.DisableParallel
	if offersNone(in.ToolChoice) {
		req.Tools = nil
	}
	if err := checkTools(req.Tools, "tools"); err != nil {
		return nil, err
	}
	if in.OutputConfig != nil {
		req.Effort = effort(in.OutputConfig.Effort)
	}
	sys, err := contentText(in.System, "system")
	if err != nil {
		return nil, err
	}
	if sys != "" {
		req.Turns = append(req.Turns, turn{role: "system", text: sys})
	}
	for i, m := range in.Messages {
		param := fmt.Sprintf("messages[%d]", i)
		if m.Role != "user" && m.Role != "assistant" {
			return nil, bad(param+".role", "%q is not a message role", m.Role)
		}
		text, err := contentText(m.Content, param+".content")
		if err != nil {
			return nil, err
		}
		req.Turns = append(req.Turns, turn{role: m.Role, text: text})
	}
	return req, nil
}

// errNoPrompt is a conversation with nothing in it to answer.
var errNoPrompt = errors.New("the messages carry no text to answer")

// prompt writes the conversation as the one prompt a CLI takes.
//
// A single user message is passed as it is. Anything more is laid out so
// the model can tell the caller's instructions, the earlier turns and the
// message to answer apart. Each call is a new CLI session: the caller
// sends the whole conversation every time, as the chat APIs expect, and
// AFK keeps none of it.
func prompt(turns []turn) (string, error) {
	var system []string
	var talk []turn
	for _, t := range turns {
		if strings.TrimSpace(t.text) == "" {
			continue
		}
		if t.role == "system" {
			system = append(system, strings.TrimSpace(t.text))
			continue
		}
		talk = append(talk, turn{t.role, strings.TrimSpace(t.text)})
	}
	if len(talk) == 0 {
		return "", errNoPrompt
	}
	last := talk[len(talk)-1]
	if len(system) == 0 && len(talk) == 1 && last.role == "user" {
		return last.text, nil
	}
	var b strings.Builder
	if len(system) > 0 {
		b.WriteString("Instructions for this conversation:\n\n")
		b.WriteString(strings.Join(system, "\n\n"))
		b.WriteString("\n\n")
	}
	earlier := talk
	if last.role == "user" {
		earlier = talk[:len(talk)-1]
	}
	if len(earlier) > 0 {
		b.WriteString("The conversation so far, oldest first:\n")
		for _, t := range earlier {
			b.WriteString("\n[" + speaker(t.role) + "]\n" + t.text + "\n")
		}
		b.WriteString("\n")
	}
	if last.role == "user" {
		if len(earlier) > 0 {
			b.WriteString("Answer this next message from the user:\n\n")
		} else {
			b.WriteString("The user's message:\n\n")
		}
		b.WriteString(last.text)
	} else {
		b.WriteString("Carry on from there with the assistant's next reply.")
	}
	return b.String(), nil
}

func speaker(role string) string {
	switch role {
	case "assistant":
		return "Assistant"
	case "tool":
		return "Tool result"
	}
	return "User"
}
