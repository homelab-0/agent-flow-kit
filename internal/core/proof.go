package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// CheckoutID deliberately keeps independent checkouts separate.
func CheckoutID(dir string) string {
	if dir == "" {
		return ""
	}
	root := config.GitRoot(dir)
	if root == "" {
		return ""
	}
	// The requested subdirectory may not exist. In that case GitRoot
	// can find .git but cannot resolve aliases in the original path
	// (for example /var and /private/var on macOS).
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(root)))
}

// ValidProof rejects incomplete receipts and multi-author patches.
// Checkout membership is checked separately against the routing context.
func ValidProof(r runrec.Record) bool {
	p := r.Proof
	return p != nil && (p.Verdict == "improved" || p.Verdict == "regressed") && validReceipt(r, p)
}

// ValidTrial accepts stable unchanged outcomes for paired comparisons
// without counting them as individual wins or regressions.
func ValidTrial(r runrec.Record) bool {
	if r.Where != "race" || r.Race == nil || !r.Race.Blind || r.Race.Trial == nil || r.Race.Trial.Verdict != r.Race.Verdict {
		return false
	}
	switch r.Race.Verdict {
	case "improved", "regressed", "already-passing", "still-failing":
		return validReceipt(r, r.Race.Trial)
	}
	return false
}

func validReceipt(r runrec.Record, p *runrec.Proof) bool {
	if p.Pairs < 2 || p.Pairs > 5 ||
		(r.Where != "bg" && r.Where != "race") || r.Exit != 0 || r.RecoveryDigest != "" || r.ID == "" ||
		r.Route.Harness == "" || r.Route.Model == "" || r.Route.TaskClass == "" ||
		p.Patch != r.Patch || p.Base != r.Base || (len(p.Base) != 40 && len(p.Base) != 64) {
		return false
	}
	if _, err := hex.DecodeString(p.Base); err != nil {
		return false
	}
	for _, s := range []string{p.Check, p.Patch, p.Checkout} {
		if len(s) != 64 {
			return false
		}
		if _, err := hex.DecodeString(s); err != nil {
			return false
		}
	}
	return true
}
