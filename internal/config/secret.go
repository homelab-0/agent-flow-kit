package config

import (
	"errors"
	"regexp"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

// SecretRef is where a secret lives, never the secret itself:
//
//	afk:NAME          AFK's own secret store (the OS keychain)
//	env:NAME          an environment variable
//	file:/abs/path    a file only you can read
//	cmd:program args  a command that prints it
//	op://vault/item   a 1Password reference
//	keychain:NAME     the OS keychain
//
// Config holds only the reference. It is resolved at the moment the
// secret is used, by the code that uses it, and the value is never
// written to disk or printed.
type SecretRef struct {
	Kind string // afk, env, file, cmd, op, keychain
	Arg  string // the name, path, command line or op:// address
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ErrNotReference is a config value that looks like a secret itself.
var ErrNotReference = errors.New(`must be a reference (afk:NAME, op://..., keychain:NAME, cmd:..., env:NAME or file:/path), never the secret itself; afk secret set NAME stores a key in AFK's secret store`)

// ParseSecretRef reads a reference. The error never repeats the value, in
// case it is a pasted key.
func ParseSecretRef(s string) (SecretRef, error) {
	switch {
	case strings.HasPrefix(s, "afk:"):
		n := strings.TrimPrefix(s, "afk:")
		if secrets.ValidName(n) != nil {
			return SecretRef{}, errors.New("afk: needs a secret's name: lower-case letters, digits, - and _, in parts joined by dots (afk:gateway.ai-api)")
		}
		return SecretRef{Kind: "afk", Arg: n}, nil
	case strings.HasPrefix(s, "env:"):
		n := strings.TrimPrefix(s, "env:")
		if !envNameRE.MatchString(n) {
			return SecretRef{}, errors.New("env: needs a variable name")
		}
		return SecretRef{Kind: "env", Arg: n}, nil
	case strings.HasPrefix(s, "file:"):
		p := strings.TrimPrefix(s, "file:")
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
			return SecretRef{}, errors.New("file: needs an absolute path")
		}
		return SecretRef{Kind: "file", Arg: p}, nil
	case strings.HasPrefix(s, "cmd:"):
		c := strings.TrimSpace(strings.TrimPrefix(s, "cmd:"))
		if c == "" {
			return SecretRef{}, errors.New("cmd: needs a command")
		}
		return SecretRef{Kind: "cmd", Arg: c}, nil
	case strings.HasPrefix(s, "op://"):
		if len(strings.Split(strings.TrimPrefix(s, "op://"), "/")) < 2 {
			return SecretRef{}, errors.New("op:// needs a vault and an item")
		}
		return SecretRef{Kind: "op", Arg: s}, nil
	case strings.HasPrefix(s, "vault://"):
		if _, _, _, err := ParseVaultRef(s); err != nil {
			return SecretRef{}, err
		}
		return SecretRef{Kind: "vault", Arg: s}, nil
	case strings.HasPrefix(s, "keychain:"):
		if strings.TrimPrefix(s, "keychain:") == "" {
			return SecretRef{}, errors.New("keychain: needs a name")
		}
		return SecretRef{Kind: "keychain", Arg: strings.TrimPrefix(s, "keychain:")}, nil
	}
	return SecretRef{}, ErrNotReference
}

// refPrefixes are the starts of the reference kinds.
var refPrefixes = []string{"afk:", "env:", "file:", "cmd:", "op://", "vault://", "keychain:"}

// HasRefPrefix reports whether s starts as a reference does. A screen
// that hides what is typed into a key field shows it once it does: a
// reference is not a secret.
func HasRefPrefix(s string) bool {
	for _, p := range refPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func (r SecretRef) String() string {
	if r.Kind == "op" || r.Kind == "vault" {
		return r.Arg
	}
	return r.Kind + ":" + r.Arg
}
