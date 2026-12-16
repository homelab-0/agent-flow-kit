package evidence

import (
	"fmt"
	"strings"
)

// Summary describes what the CLI reported. Keep Git's observation
// independent: other processes can edit the same working tree.
func (r Report) Summary(files *int) string {
	parts := []string{}
	if check := r.CheckSummary(); check != "" {
		if r.Verdict == "incomplete" {
			return check
		}
		parts = append(parts, check)
	}
	gaps := r.Gaps(files)
	if len(gaps) > 0 {
		parts = append(parts, "Check again · "+strings.Join(gaps, ", "))
	}
	if !r.Complete {
		parts = append(parts, "Incomplete or unavailable tool stream")
	}
	parts = append(parts, fmt.Sprintf("Reads %d · file edits %d · test commands %d completed, %d failed", r.Reads, r.Edits, r.Checks, r.Failures))
	if files != nil {
		parts = append(parts, fmt.Sprintf("Files changed in Git %d", *files))
	} else {
		parts = append(parts, "Git changes unknown")
	}
	if len(gaps) == 0 && r.Checks > 0 {
		parts = append(parts, "A command exit alone cannot confirm test coverage")
	}
	return strings.Join(parts, " · ")
}

// FollowUp is always a draft, contains no model text and never supplies
// an executable command. Keep permission choice with the user.
func (r Report) FollowUp() string {
	switch {
	case r.PassClaim:
		return "Which tests actually ran? Cite results or say unknown. No edits."
	case r.EditClaim:
		return "Inspect the diff and cite the changes. Correct any errors. No edits."
	case r.RequestedRead || r.ReadClaim:
		return "Use the Read tool. Quote the exact lines and correct errors. No edits."
	default:
		return "Recheck the last answer. Cite evidence and flag uncertainty. No edits."
	}
}
