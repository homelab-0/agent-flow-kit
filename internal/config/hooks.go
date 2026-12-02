package config

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Hook is one of your own commands, run when something happens in AFK:
// a [[hook]] in config.toml. Run is an argument list, never a shell
// string. Only config.toml can hold one: a project's .afk/config.json
// can't.
type Hook struct {
	// On is the event: one of HookEvents.
	On string `toml:"on"`
	// Run is the program and its arguments. An argument may hold
	// placeholders such as {cli} (HookFields); the program can't.
	Run []string `toml:"run"`
}

// HookEvents are the events a hook can be for.
var HookEvents = []string{"route.chosen", "run.start", "run.end", "run.failed", "needs.you", "limit.alert", "conversation.switch"}

// HookFields are the placeholders an argument of a hook may hold. Each
// is replaced by the event's value, or by nothing when it has none.
var HookFields = []string{"event", "text", "cli", "model", "pool", "task", "mode", "where", "exit", "outcome", "duration", "dir"}

// MaxHooks is how many hooks config.toml may hold.
const MaxHooks = 32

// HookPlaceholder matches a placeholder in a hook argument: {name}.
var HookPlaceholder = regexp.MustCompile(`\{([a-z_]+)\}`)

// Problem is what is wrong with the hook, or "".
func (h Hook) Problem() string {
	if !contains(HookEvents, h.On) {
		if h.On == "" {
			return "on is missing: one of " + strings.Join(HookEvents, ", ")
		}
		return fmt.Sprintf("on = %q is not one of %s", plain(h.On), strings.Join(HookEvents, ", "))
	}
	if len(h.Run) == 0 || strings.TrimSpace(h.Run[0]) == "" {
		return "run is missing: the program and its arguments, such as [\"notify-send\", \"AFK\", \"{text}\"]"
	}
	if len(h.Run) > 64 {
		return "run has more than 64 arguments"
	}
	if strings.ContainsAny(h.Run[0], "{}") {
		return "the program (the first item of run) can't hold a placeholder"
	}
	for _, a := range h.Run {
		if strings.ContainsRune(a, 0) || len(a) > 4096 {
			return "an argument of run holds a NUL byte or is longer than 4096 bytes"
		}
		for _, m := range HookPlaceholder.FindAllStringSubmatch(a, -1) {
			if !contains(HookFields, m[1]) {
				return fmt.Sprintf("{%s} is not a placeholder AFK fills in; it has %s", m[1], braced(HookFields))
			}
		}
	}
	return ""
}

func braced(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "{" + n + "}"
	}
	return strings.Join(out, " ")
}

// SplitArgs reads an argument list typed on one line: words separated by
// spaces, with "double" or 'single' quotes around a word that holds
// spaces. There are no escapes and no shell: nothing is expanded.
func SplitArgs(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, quote := false, rune(0)
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, in = r, true
		case unicode.IsSpace(r):
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote is not closed")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

// JoinArgs writes an argument list the way SplitArgs reads one.
func JoinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case strings.ContainsRune(a, '"') && strings.ContainsRune(a, '\''):
			// No escapes: quoted pieces side by side make one argument,
			// each double quote in single quotes, the rest in double.
			var b strings.Builder
			for j, part := range strings.Split(a, `"`) {
				if j > 0 {
					b.WriteString(`'"'`)
				}
				if part != "" {
					b.WriteString(`"` + part + `"`)
				}
			}
			out[i] = b.String()
		case a == "" || strings.ContainsFunc(a, unicode.IsSpace) || strings.ContainsRune(a, '\''):
			if strings.ContainsRune(a, '"') {
				out[i] = "'" + a + "'"
			} else {
				out[i] = `"` + a + `"`
			}
		case strings.ContainsRune(a, '"'):
			out[i] = "'" + a + "'"
		default:
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}

// --- editing [[hook]] in config.toml -------------------------------------

// hookBlocks are the [[hook]] tables in config.toml, which must be all of
// its hooks: AFK can't change in place hooks written as hook = [...].
func hookBlocks(path string, doc []byte) ([]ruleBlock, error) {
	blocks, err := arrayBlocks(doc, "hook")
	if err != nil {
		return nil, err
	}
	if f, err := Parse(path, doc); err == nil && len(f.Config.Hooks) != len(blocks) {
		return nil, errors.New("config.toml has hooks written as hook = [...], which AFK can't change in place; edit them with afk config edit, or write each as a [[hook]] block")
	}
	return blocks, nil
}

func hookText(h Hook) string {
	return "[[hook]]\non = " + quote(h.On) + "\nrun = " + quoteList(h.Run) + "\n"
}

// AddHook appends a hook to config.toml. The rest of the file is kept as
// it is.
func AddHook(paths Paths, h Hook) error {
	if msg := h.Problem(); msg != "" {
		return errors.New(msg)
	}
	return editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := hookBlocks(paths.Config, doc)
		if err != nil {
			return nil, err
		}
		if len(blocks) >= MaxHooks {
			return nil, fmt.Errorf("config.toml already has %d hooks, the most it may hold", MaxHooks)
		}
		out := append([]byte(nil), doc...)
		if len(bytes.TrimSpace(out)) > 0 {
			if !bytes.HasSuffix(out, []byte("\n")) {
				out = append(out, '\n')
			}
			out = append(out, '\n')
		}
		return append(out, hookText(h)...), nil
	})
}

// RemoveHook takes the n-th hook (from 1) out of config.toml, with the
// comment lines right above it. It reports whether there was one.
func RemoveHook(paths Paths, n int) (bool, error) {
	removed := false
	err := editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := hookBlocks(paths.Config, doc)
		if err != nil {
			return nil, err
		}
		if n < 1 || n > len(blocks) {
			return doc, nil
		}
		removed = true
		return cutBlock(doc, blocks[n-1]), nil
	})
	return removed && err == nil, err
}

// cutBlock takes an array table's block, with the comment lines right
// above it, out of doc, leaving one blank line between what was around it.
func cutBlock(doc []byte, b ruleBlock) []byte {
	before, after := doc[:b.from], doc[b.lastEnd:]
	for (bytes.HasPrefix(after, []byte("\n")) || bytes.HasPrefix(after, []byte("\r\n"))) && (len(before) == 0 || bytes.HasSuffix(before, []byte("\n\n")) || bytes.HasSuffix(before, []byte("\n\r\n"))) {
		after = after[bytes.IndexByte(after, '\n')+1:]
	}
	if len(after) == 0 {
		before = bytes.TrimRight(before, "\r\n")
		if len(before) > 0 {
			before = append(before, '\n')
		}
	}
	return append(append([]byte(nil), before...), after...)
}

// RemoveNamedBlock takes the [[path]] block whose name is name out of a
// TOML document (mcp.toml's [[server]]), with the comment lines right
// above it. The rest of the document is kept byte for byte. It reports
// whether there was one.
func RemoveNamedBlock(doc []byte, path, name string) ([]byte, bool, error) {
	blocks, err := arrayBlocks(doc, path)
	if err != nil {
		return nil, false, err
	}
	for _, b := range blocks {
		if b.name == name {
			return cutBlock(doc, b), true, nil
		}
	}
	return doc, false, nil
}

// SetHook changes the n-th hook (from 1): field is on (an event) or run
// (an argument list as SplitArgs reads it).
func SetHook(paths Paths, n int, field, value string) error {
	var lit string
	switch field {
	case "on":
		v := strings.TrimSpace(value)
		if !contains(HookEvents, v) {
			return fmt.Errorf("on is one of %s", strings.Join(HookEvents, ", "))
		}
		lit = quote(v)
	case "run":
		args, err := SplitArgs(value)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			return errors.New("a hook needs a program to run; remove the hook instead")
		}
		lit = quoteList(args)
	default:
		return fmt.Errorf("a hook has on and run; not %s", field)
	}
	return editRules(paths, func(doc []byte) ([]byte, error) {
		blocks, err := hookBlocks(paths.Config, doc)
		if err != nil {
			return nil, err
		}
		if n < 1 || n > len(blocks) {
			return nil, fmt.Errorf("config.toml has no hook %d", n)
		}
		b := blocks[n-1]
		if k, ok := b.keys[field]; ok {
			doc = splice(doc, k.valStart, k.valEnd, lit)
		} else {
			doc = insertLine(doc, b.lastEnd, field+" = "+lit)
		}
		f, err := Parse(paths.Config, doc)
		if err != nil {
			return nil, err
		}
		if msg := f.Config.Hooks[n-1].Problem(); msg != "" {
			return nil, errors.New(msg)
		}
		return doc, nil
	})
}
