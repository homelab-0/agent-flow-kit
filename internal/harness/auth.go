package harness

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// AuthState is whether a CLI looks signed in, from what it keeps on disk.
// It says nothing about whether the credential still works: only a real
// request proves that.
type AuthState string

const (
	AuthOK           AuthState = "authenticated"
	AuthSignedOut    AuthState = "signed_out"
	AuthUnknown      AuthState = "unknown"
	AuthNotInstalled AuthState = "not_installed"
)

// The checks below only test that a login is there: a credential file
// exists and is not empty, a state directory has something in it, or an
// API key variable is set. AFK never opens a credential file, so no token
// is ever read, printed, logged, stored or sent anywhere. A file AFK can't
// stat (permissions, I/O errors) gives "unknown", not "signed_out".

func claudeAuth(e Env) (AuthState, string) {
	// Claude Code reads its login from CLAUDE_CONFIG_DIR when that is set,
	// and from ~/.claude otherwise. Only the selected directory counts.
	st, why := fileState(claudeLoginFile(e), "Claude ")
	if st == AuthSignedOut && e.OS == "darwin" {
		// On macOS Claude Code keeps its login in the Keychain, which
		// AFK does not read.
		return AuthUnknown, "the login is in the macOS Keychain"
	}
	return st, why
}

func codexAuth(e Env) (AuthState, string) {
	return fileState(codexLoginFile(e), "Codex ")
}

// claudeLoginFile and codexLoginFile are where the two CLIs keep their
// login. AFK looks at the file's size and time, never inside it.
func claudeLoginFile(e Env) string {
	if dir := e.getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".credentials.json")
	}
	return e.home(".claude", ".credentials.json")
}

func codexLoginFile(e Env) string {
	home := e.getenv("CODEX_HOME")
	if home == "" {
		home = e.home(".codex")
	}
	return filepath.Join(home, "auth.json")
}

// LoginMark says which login a CLI is looking at, as far as that shows
// without opening anything: for Claude Code and Codex the login file's
// path, size and time; for another CLI what its login check finds. Two
// marks that differ mean an answer about the one sign-in says nothing
// about the other: another config directory, or a login written since.
func LoginMark(e Env, a Adapter) string {
	var path string
	switch a.Manifest.Name {
	case "claude":
		path = claudeLoginFile(e)
	case "codex":
		path = codexLoginFile(e)
	default:
		if a.auth == nil {
			return ""
		}
		st, _ := a.auth(e)
		return string(st)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return path + "|none"
	}
	return path + "|" + strconv.FormatInt(fi.Size(), 10) + "|" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
}

// fileState: signed in when the login file exists and is bigger than an
// empty JSON object. Only the file's metadata is looked at.
func fileState(path, who string) (AuthState, string) {
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return AuthSignedOut, "no " + who + "login found"
	case err != nil:
		return AuthUnknown, "could not check the " + who + "login file"
	case fi.Mode().IsRegular() && fi.Size() > MinLoginSize:
		return AuthOK, ""
	}
	return AuthSignedOut, "no " + who + "login found"
}

// MinLoginSize is the largest file that can't hold a login: a CLI that
// signed out often leaves "{}" (or "{}\n") behind. Every real login file is
// far bigger. Size is metadata: the file is still never opened.
const MinLoginSize = 4

// nonEmptyDir: signed in when the CLI has written anything to its state
// directory. An install that never logged in leaves it missing or empty.
func nonEmptyDir(parts ...string) func(Env) (AuthState, string) {
	return func(e Env) (AuthState, string) {
		ents, err := os.ReadDir(e.home(parts...))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return AuthSignedOut, "no login found"
		case err != nil:
			return AuthUnknown, "could not read the login directory"
		case len(ents) > 0:
			return AuthOK, ""
		}
		return AuthSignedOut, "no login found"
	}
}

func nonEmptyFile(parts ...string) func(Env) (AuthState, string) {
	return func(e Env) (AuthState, string) { return fileState(e.home(parts...), "") }
}

// fileOrEnv: signed in when the OAuth file exists or one of the API key
// variables is set. Without either the answer is unknown, because these
// CLIs also accept logins AFK cannot see.
func fileOrEnv(file []string, vars ...string) func(Env) (AuthState, string) {
	return func(e Env) (AuthState, string) {
		for _, k := range vars {
			if e.getenv(k) != "" {
				return AuthOK, k + " is set"
			}
		}
		// The same rule as every other login file: larger than an empty
		// JSON object, never opened.
		if fi, err := os.Stat(e.home(file...)); err == nil && fi.Mode().IsRegular() && fi.Size() > MinLoginSize {
			return AuthOK, ""
		}
		return AuthUnknown, "no login file or API key variable found"
	}
}

// StatusSignIn asks a CLI's own sign-in status command (auth.status in
// its manifest) whether it is signed in. Only the exit code counts: 0 is
// signed in, anything else signed out. The output is dropped unread, so
// no account detail is kept. known is false when the CLI has no status
// command, isn't installed, or didn't answer in time: the caller then
// falls back to what it can tell from the login on disk.
func StatusSignIn(ctx context.Context, e Env, a Adapter, limit time.Duration) (state AuthState, known bool) {
	argv := a.Manifest.Auth.Status
	if len(argv) < 2 {
		return AuthUnknown, false
	}
	bin := Locate(e, a)
	if bin == "" {
		return AuthNotInstalled, false
	}
	if limit <= 0 {
		limit = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	cmd.Env = QuietEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	// Node CLIs can leave children holding the pipe; don't wait on them.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return AuthUnknown, false
	case err == nil:
		return AuthOK, true
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return AuthSignedOut, true
	}
	return AuthUnknown, false
}

// APIKeyVar names the variable that puts a run of the harness on an API
// key in place of its plan, "" when none does. Only whether a variable is
// set is looked at; its value is never read further, kept or printed.
// savedLogin is whether the harness has a sign-in of its own saved: some
// CLIs use the key only without one.
func APIKeyVar(name string, getenv func(string) string, savedLogin bool) string {
	man, ok := ManifestFor(name)
	if !ok || getenv == nil {
		return ""
	}
	if man.Auth.APIKeyWhen == "signed-out" && savedLogin {
		return ""
	}
	for _, v := range man.Auth.APIKeyEnv {
		if strings.TrimSpace(getenv(v)) != "" {
			return v
		}
	}
	return ""
}

// APIKeyReason says, in words for the person, why a run of the harness
// is billed to an API key ("CODEX_API_KEY is set, which codex exec
// reads"), or "" when no variable puts it on one. It is APIKeyVar with
// the command that reads the key, when not every run does.
func APIKeyReason(name string, getenv func(string) string, savedLogin bool) string {
	v := APIKeyVar(name, getenv, savedLogin)
	if v == "" {
		return ""
	}
	why := v + " is set"
	if runs := APIKeyRuns(name); runs != "" {
		why += ", which " + runs + " reads"
	}
	return why
}

// GrokLoginSaved is whether Grok has a sign-in of its own saved
// (AFK_GROK_AUTH_FILE, else ~/.grok/auth.json, bigger than an empty JSON
// object). Grok's saved sign-in wins over XAI_API_KEY. The file is never
// opened.
func GrokLoginSaved(e Env) bool {
	p := e.getenv("AFK_GROK_AUTH_FILE")
	if p == "" {
		p = e.home(".grok", "auth.json")
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > MinLoginSize
}

// APIKeyRuns names the command of the harness that reads its API key
// variable, when not every run of it does ("codex exec"), else "".
func APIKeyRuns(name string) string {
	man, _ := ManifestFor(name)
	return man.Auth.APIKeyRuns
}

// CodexLoginMode asks Codex how it is signed in (`codex login status`):
// "chatgpt" for the ChatGPT plan, "apikey" for an API key, "" when it can't
// tell. Only those words are looked for; the rest of the answer is dropped
// without being kept or printed.
func CodexLoginMode(ctx context.Context, e Env) string {
	mode, _ := CodexLogin(ctx, e)
	return mode
}

// CodexLogin is CodexLoginMode, and whether Codex answered: the command
// started, came back by itself in time, and said something AFK can read.
// "Not logged in" names neither kind of sign-in and is still an answer.
func CodexLogin(ctx context.Context, e Env) (mode string, answered bool) {
	a, ok := Lookup("codex")
	if !ok {
		return "", false
	}
	bin := Locate(e, a)
	if bin == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "login", "status")
	cmd.Env = QuietEnv()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	mode, known := classifyCodexLogin(out.String())
	out.Reset()
	// Codex exits non-zero when it is signed out, which is an answer. A
	// command that couldn't start, was stopped by a signal (its exit code
	// is -1 then) or ran out of time gave none, and neither did one that
	// printed something AFK can't read as any of the three.
	var exit *exec.ExitError
	exited := err == nil || (errors.As(err, &exit) && exit.ExitCode() > 0)
	answered = ctx.Err() == nil && exited && known
	return mode, answered
}

// ClassifyCodexLogin reads `codex login status` output.
func ClassifyCodexLogin(s string) string {
	mode, _ := classifyCodexLogin(s)
	return mode
}

// classifyCodexLogin is ClassifyCodexLogin, and whether the output said
// one of the things Codex is known to say: signed out, an API key, or
// ChatGPT.
func classifyCodexLogin(s string) (mode string, known bool) {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "not logged in"):
		return "", true
	case strings.Contains(l, "api key"):
		return "apikey", true
	case strings.Contains(l, "chatgpt"):
		return "chatgpt", true
	}
	return "", false
}
