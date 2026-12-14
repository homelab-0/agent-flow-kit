package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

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
	return fmt.Sprintf("%x", sha256.Sum256([]byte(root)))
}

// ValidProof rejects incomplete receipts and multi-author patches.
// Checkout membership is checked separately against the routing context.
func ValidProof(r runrec.Record) bool {
	p := r.Proof
	if p == nil || p.Pairs < 2 || p.Pairs > 5 || (p.Verdict != "improved" && p.Verdict != "regressed") ||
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
