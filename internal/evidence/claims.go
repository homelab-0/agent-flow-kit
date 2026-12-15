package evidence

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Deliberately limited English cues. Prefer missing a paraphrase to
// turning suggestions, examples and negations into assertions.
var (
	fileName      = regexp.MustCompile(`(?:^|[[:space:](])((?:\./|/)?[[:alnum:]_./-]+\.[[:alpha:]][[:alnum:]]{0,11}|README|Dockerfile|Makefile)(?:$|[[:space:],:.)])`)
	request       = regexp.MustCompile(`(?i)^(?:please |can you |could you )?(?:open|read|inspect|review|look (?:at|in)|use the read tool)\b`)
	read          = regexp.MustCompile(`(?i)^(?:(?:i|we)(?:'ve| have)? (?:just )?(?:read|inspected|opened|reviewed|looked at|checked)|inspected|reviewed|opened)\s+`)
	edit          = regexp.MustCompile(`(?i)^(?:(?:i|we)(?:'ve| have)? (?:just )?)?(?:modified|edited|updated|changed|patched|wrote|created|deleted|removed|added|implemented|fixed|rewrote|refactored)\s+`)
	codeObject    = regexp.MustCompile(`(?i)\b(?:bug|issue|code|fix|patch|files?|scripts?|modules?|functions?|tests?|parser|implementation|logic|config|regression|typo|handler|command|feature|component|validation|error|endpoint|dependency|dependencies|docs|documentation)\b`)
	tests         = regexp.MustCompile(`(?i)^(?:(?:i|we) (?:ran|verified|confirmed) (?:that )?)?(?:(?:(?:all|the|both|my|our|unit|integration|regression|[0-9]+) )*(?:tests?|test suite|checks?) (?:all |now |have |are |were )*(?:pass(?:ed|ing)?|green|succeeded|successful)\b|[0-9]+ passed\b|(?:go test|npm test|pytest|cargo test)\b.{0,72} (?:passed|succeeded)\b)`)
	joinedTest    = regexp.MustCompile(`(?i)^(?:i|we) (?:ran|tested|verified|fixed|updated|edited) .{1,180}(?: and |, | — )((?:all )?(?:[0-9]+ )?tests? .+)$`)
	clauses       = regexp.MustCompile(`(?i)(?:; |,? but |,? and (?:then )?(?:(?:i|we) |(?:all )?tests? ))`)
	fixed         = regexp.MustCompile(`(?i)^(?:(?:i|we)(?:'ve| have)? )?fixed (?:it|this|that)\b`)
	qualification = regexp.MustCompile(`(?i)\b(?:if|would|could|may|might|should|not|never|previously|earlier|yesterday|before|assuming|suppose|example|hypothetically|apparently|reported(?:ly)?|expected|according to|[1-9][0-9]* failed)\b`)
	readRefusal   = regexp.MustCompile(`(?i)\b(?:read|access|inspect|view|find|locate|open|review|retrieve|load|unverified)\b`)
	refusal       = regexp.MustCompile(`(?i)\b(?:cannot|can't|couldn't|unable to|didn't|did not|haven't|have not|no access|unverified)\b`)
)

// Resolve both sides against the launch directory without reading
// the filesystem. A shared suffix never establishes a match.
func (t *Tracker) resolve(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	if path.IsAbs(name) || filepath.IsAbs(name) || t.Dir == "" {
		return path.Clean(name)
	}
	return path.Join(strings.ReplaceAll(t.Dir, `\`, "/"), name)
}

func (t *Tracker) matchesFile(name string, seen []string) bool {
	name = t.resolve(name)
	for _, s := range seen {
		if t.resolve(s) == name {
			return true
		}
	}
	return false
}

// Only the lead clause is matched. A caveat about another action
// must not hide a direct claim, e.g. "I edited x.go but didn't test".
func leadClause(s string) string {
	if i := clauses.FindStringIndex(s); i != nil {
		return s[:i[0]]
	}
	return s
}

var markup = strings.NewReplacer("`", "", "**", "", "’", "'")

func plain(s string) string {
	s = markup.Replace(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimLeft(s, "-+• "))
}

func (t *Tracker) inspectClaims(r *Report, prompt, answer string) {
	// Bound analysis independently of the model's output length.
	answer = answer[:min(len(answer), 64<<10)]
	prompt = plain(prompt[:min(len(prompt), 512)])
	var requested string
	if strings.HasPrefix(strings.ToLower(prompt), "use the read tool") {
		r.RequestedRead = true
	}
	if request.MatchString(prompt) {
		if m := fileName.FindStringSubmatch(prompt); m != nil {
			r.RequestedRead = true
			requested = m[1]
		}
	}
	fenced, declined := false, false
	for line := range strings.SplitSeq(answer, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || line == "" || strings.HasPrefix(line, ">") {
			continue
		}
		// The trailing dots in go test ./... are part of the command.
		for part := range strings.SplitSeq(strings.ReplaceAll(line, "... ", "… "), ". ") {
			sentence := plain(part)
			s := leadClause(sentence)
			if refusal.MatchString(s) {
				// An inability to run tests says nothing about a requested read.
				if readRefusal.MatchString(s) {
					named := fileName.FindStringSubmatch(s)
					if requested == "" || named == nil || t.matchesFile(requested, []string{named[1]}) {
						declined = true
					}
				}
				continue
			}
			if strings.Contains(s, "?") || qualification.MatchString(s) {
				continue
			}
			joined := joinedTest.FindStringSubmatch(sentence)
			if tests.MatchString(s) || (joined != nil && !qualification.MatchString(joined[1]) && tests.MatchString(joined[1])) {
				r.PassClaim = true
			}
			if read.MatchString(s) {
				if m := fileName.FindStringSubmatch(s); m != nil {
					r.ReadClaim = true
					r.MissingRead = r.MissingRead || !t.matchesFile(m[1], t.reads)
				} else if strings.Contains(strings.ToLower(s), "the file") {
					r.ReadClaim = true
					r.MissingRead = r.MissingRead || r.Reads == 0
				}
			}
			if fixed.MatchString(s) || edit.MatchString(s) && (fileName.MatchString(s) || codeObject.MatchString(s)) {
				r.EditClaim = true
				r.MissingEdit = r.MissingEdit || r.Edits == 0
				if m := fileName.FindStringSubmatch(s); m != nil {
					r.MissingEdit = r.MissingEdit || !t.matchesFile(m[1], t.edits)
				}
			}
		}
	}
	if r.RequestedRead && !declined && (r.Reads == 0 || requested != "" && !t.matchesFile(requested, t.reads)) {
		r.MissingRead = true
	}
}
