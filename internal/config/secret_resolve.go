package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

// SecretTimeout bounds a cmd:, op:// or keychain: lookup, which may wait
// on a prompt (1Password asking to unlock, say).
const SecretTimeout = 60 * time.Second

// SecretEnv is what resolving a reference needs: the home folder (for
// file:~/...) and the environment.
type SecretEnv struct {
	Home   string
	Getenv func(string) string
	// Run runs a command and returns what it printed; nil runs it for
	// real. Tests replace it.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Store is where afk: references are read; nil is AFK's own store
	// (secrets.Default).
	Store secrets.Backend
}

// ResolveSecret reads the secret a reference points at. Errors name the
// reference, never the value; a value that is empty is an error.
//
//	afk:NAME         AFK's own secret store
//	env:NAME         the variable
//	file:/path       the file, which must not be readable by group or others
//	cmd:program args what the command prints (run by sh -c, or cmd /C on Windows)
//	op://vault/item  op read
//	keychain:NAME    security on macOS, secret-tool on Linux
//
// Surrounding white space (the newline a file or command ends with) is
// trimmed.
func ResolveSecret(ctx context.Context, ref SecretRef, e SecretEnv) (string, error) {
	var v string
	switch ref.Kind {
	case "afk":
		b := e.Store
		if b == nil {
			b = secrets.Default()
		}
		ctx, cancel := context.WithTimeout(ctx, SecretTimeout)
		defer cancel()
		got, err := b.Get(ctx, ref.Arg)
		if errors.Is(err, secrets.ErrNotFound) {
			return "", fmt.Errorf("%s isn't in AFK's secret store; afk secret set %s stores it", ref, ref.Arg)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", ref, err)
		}
		v = got
	case "env":
		get := e.Getenv
		if get == nil {
			get = os.Getenv
		}
		if v = get(ref.Arg); v == "" {
			return "", fmt.Errorf("$%s isn't set", ref.Arg)
		}
		return v, nil
	case "file":
		p := ref.Arg
		if strings.HasPrefix(p, "~/") {
			if e.Home == "" {
				return "", errors.New("file:~/ needs a home folder")
			}
			p = filepath.Join(e.Home, p[2:])
		}
		fi, err := os.Stat(p)
		if err != nil {
			return "", fmt.Errorf("file:%s: %w", ref.Arg, errors.Unwrap(err))
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			return "", fmt.Errorf("file:%s can be read by others (mode %v); chmod 600 it", ref.Arg, fi.Mode().Perm())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("file:%s: %w", ref.Arg, errors.Unwrap(err))
		}
		v = string(b)
	case "cmd", "op", "keychain":
		name, args, err := secretCommand(ref)
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(ctx, SecretTimeout)
		defer cancel()
		run := e.Run
		if run == nil {
			run = runSecretCommand
		}
		b, err := run(ctx, name, args...)
		if err != nil {
			return "", fmt.Errorf("%s: %w", ref, err)
		}
		v = string(b)
	default:
		return "", fmt.Errorf("unknown secret reference kind %q", ref.Kind)
	}
	if v = strings.TrimSpace(v); v == "" {
		return "", fmt.Errorf("%s is empty", ref)
	}
	return v, nil
}

func secretCommand(ref SecretRef) (string, []string, error) {
	switch ref.Kind {
	case "cmd":
		if runtime.GOOS == "windows" {
			return "cmd", []string{"/C", ref.Arg}, nil
		}
		return "sh", []string{"-c", ref.Arg}, nil
	case "op":
		return "op", []string{"read", "--no-newline", ref.Arg}, nil
	case "keychain":
		switch runtime.GOOS {
		case "darwin":
			return "security", []string{"find-generic-password", "-s", ref.Arg, "-w"}, nil
		case "linux", "freebsd", "openbsd", "netbsd":
			return "secret-tool", []string{"lookup", "service", ref.Arg}, nil
		}
		return "", nil, fmt.Errorf("keychain: isn't supported on %s yet; use env:, file: or cmd:", runtime.GOOS)
	}
	return "", nil, fmt.Errorf("unknown secret reference kind %q", ref.Kind)
}

// RunSecretQuiet runs a secret lookup with no terminal: no stdin and its
// stderr dropped, for lookups made in the background (the gateway's model
// list) where a prompt would land on a screen AFK is drawing, or read a
// protocol's input. A 1Password app prompt still shows; a terminal one
// fails instead.
func RunSecretQuiet(ctx context.Context, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	secretCmdLine(c, name, args)
	detach(c)
	// Without GPG_TTY, gpg (pass) asks through a graphical pinentry or
	// fails, instead of drawing on the terminal.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GPG_TTY=") {
			c.Env = append(c.Env, kv)
		}
	}
	c.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s didn't finish: %w", name, ctx.Err())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("%s exited with status %d", name, ee.ExitCode())
		}
		return nil, err
	}
	return out.Bytes(), nil
}

// runSecretCommand runs the command with stdin and stderr left to the
// terminal, so a prompt (1Password unlocking) can be answered; only
// stdout is read. Its exit status is reported, never its output.
func runSecretCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, name, args...)
	secretCmdLine(c, name, args)
	// A child the command started can hold stdout open after the
	// command itself is killed; stop waiting for it soon after.
	c.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	c.Stdout = &out
	c.Stdin = os.Stdin
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s didn't finish: %w", name, ctx.Err())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("%s exited with status %d", name, ee.ExitCode())
		}
		return nil, err
	}
	return out.Bytes(), nil
}
