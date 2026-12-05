package harness

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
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
// path, size and time (Grok's too); for another CLI what its login check finds. Two
// marks that differ mean an answer about the one sign-in says nothing
// about the other: another config directory, or a login written since.
func LoginMark(e Env, a Adapter) string {
	var path string
	switch a.Manifest.Name {
	case "claude":
		path = claudeLoginFile(e)
	case "codex":
		path = codexLoginFile(e)
	case "grok":
		// Grok's status command can say its saved login has expired, so
		// a kept answer must not outlive a new login written by grok
		// login: the file's size and time change.
		path = grokLoginFile(e)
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

// copilotAuth: Copilot CLI takes a token from COPILOT_GITHUB_TOKEN,
// GH_TOKEN or GITHUB_TOKEN first, then its own login in the system
// keychain, then the GitHub CLI's login (GitHub's Copilot CLI docs,
// "Authenticating GitHub Copilot CLI"). A set variable is a yes. AFK
// doesn't read the keychain, so without one the answer is unknown here,
// and the manifest's status_via asks gh about the fallback.
func copilotAuth(e Env) (AuthState, string) {
	for _, k := range []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		if e.getenv(k) != "" {
			return AuthOK, k + " is set, which Copilot uses first"
		}
	}
	return AuthUnknown, ""
}

// kimiAuth: Kimi Code keeps every login, the device-code one and each
// provider's key, as credentials/<name>.json in its data folder
// ($KIMI_CODE_HOME, ~/.kimi-code by default; Kimi Code's "Data
// locations" docs). An empty or missing credentials folder is no login.
// Only the folder's names are listed; no file in it is opened.
func kimiAuth(e Env) (AuthState, string) {
	root := e.getenv("KIMI_CODE_HOME")
	if root == "" {
		root = e.home(".kimi-code")
	}
	ents, err := os.ReadDir(filepath.Join(root, "credentials"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return AuthUnknown, "could not read Kimi Code's credentials folder"
	}
	unreadable := false
	for _, en := range ents {
		if en.IsDir() || !strings.HasSuffix(en.Name(), ".json") {
			continue
		}
		// The same size rule as every login file: an empty {} isn't one.
		fi, err := en.Info()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Another file may still be a login; say unknown only if
			// none is.
			unreadable = true
			continue
		}
		if err == nil && fi.Mode().IsRegular() && fi.Size() > MinLoginSize {
			return AuthOK, ""
		}
	}
	if unreadable {
		return AuthUnknown, "could not check a Kimi Code login file"
	}
	// A provider in config.toml can take its key from a variable
	// (api_key_env) and keep nothing in credentials/. Only whether that
	// setting appears is looked at.
	b, err := os.ReadFile(filepath.Join(root, "config.toml"))
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return AuthUnknown, "could not read Kimi Code's config.toml"
	case err == nil && bytes.Contains(b, []byte("api_key_env")):
		return AuthUnknown, "a Kimi Code provider takes its key from a variable"
	}
	return AuthSignedOut, "no Kimi Code login found"
}

// qwenAuth: Qwen Code has no status command (qwen auth was removed in
// 0.29). It is signed in with Qwen OAuth when ~/.qwen/oauth_creds.json
// is there, or set up for another provider when its settings name an
// auth type (security.auth.selectedType) or DASHSCOPE_API_KEY is set.
// With none of those it can't run at all. Only that one settings field
// is read; the credentials file is never opened.
func qwenAuth(e Env) (AuthState, string) {
	if e.getenv("DASHSCOPE_API_KEY") != "" {
		return AuthOK, "DASHSCOPE_API_KEY is set"
	}
	if fi, err := os.Stat(e.home(".qwen", "oauth_creds.json")); err == nil && fi.Mode().IsRegular() && fi.Size() > MinLoginSize {
		return AuthOK, ""
	}
	b, err := os.ReadFile(e.home(".qwen", "settings.json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return AuthSignedOut, "Qwen Code has no sign-in or provider set up"
	case err != nil:
		return AuthUnknown, "could not read Qwen Code's settings"
	}
	var st struct {
		Security struct {
			Auth struct {
				SelectedType string `json:"selectedType"`
			} `json:"auth"`
		} `json:"security"`
		// Older Qwen Code settings kept it at the top level.
		SelectedAuthType string `json:"selectedAuthType"`
	}
	err = json.Unmarshal(b, &st)
	clear(b)
	if err != nil {
		return AuthUnknown, "could not read Qwen Code's settings"
	}
	if t := strings.TrimSpace(cmp.Or(st.Security.Auth.SelectedType, st.SelectedAuthType)); t != "" {
		if t == "qwen-oauth" {
			// Qwen OAuth chosen, but its login file isn't there.
			return AuthSignedOut, "Qwen OAuth is chosen but no Qwen login was found"
		}
		return AuthOK, "set up for " + t + " in Qwen Code's settings"
	}
	if e.getenv("OPENAI_API_KEY") != "" {
		// Qwen Code can also be set up from the environment alone
		// (OPENAI_API_KEY with a base URL and model), and that key may
		// just as well be for something else.
		return AuthUnknown, "OPENAI_API_KEY is set, which Qwen Code may be using"
	}
	return AuthSignedOut, "Qwen Code has no sign-in or provider set up"
}

// StatusSignIn asks a CLI's own sign-in status command (auth.status in
// its manifest) whether it is signed in. known is false when the CLI has
// no status command, isn't installed, didn't answer in time, or said
// something AFK can't read: the caller then falls back to what it can
// tell from the login on disk.
func StatusSignIn(ctx context.Context, e Env, a Adapter, limit time.Duration) (state AuthState, known bool) {
	st := StatusCheck(ctx, e, a, limit)
	return st.State, st.Known
}

// SignInAnswer is what a CLI's sign-in check said.
type SignInAnswer struct {
	State AuthState
	Known bool
	// Via names the other program whose login the CLI falls back to and
	// that answered ("gh"), "" when the CLI answered for itself.
	Via string
}

// statusOutputCap is the most output of a status command that is read.
const statusOutputCap = 64 << 10

// StatusCheck runs a CLI's sign-in check (auth.status) and reads its
// answer the way the manifest says: the exit code, a true/false JSON
// field, or the words that mean each answer. What the command prints is
// only matched against those words, then dropped: no account detail is
// kept, logged or shown.
func StatusCheck(ctx context.Context, e Env, a Adapter, limit time.Duration) SignInAnswer {
	au := a.Manifest.Auth
	argv := au.Status
	if len(argv) < 2 {
		return SignInAnswer{State: AuthUnknown}
	}
	bin := Locate(e, a)
	if bin == "" {
		return SignInAnswer{State: AuthNotInstalled}
	}
	if au.StatusVia != "" {
		// Another program's check: find that program, not the CLI.
		bin = Locate(e, Adapter{Bins: []string{argv[0]}})
		if bin == "" {
			return SignInAnswer{State: AuthUnknown}
		}
	}
	if limit <= 0 {
		limit = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	cmd.Env = QuietEnv()
	cmd.Stdin = nil
	reads := au.StatusJSON != "" || len(au.SignedIn)+len(au.SignedOut) > 0
	out := &capWriter{}
	if reads {
		out.max = statusOutputCap
		cmd.Stdout, cmd.Stderr = out, out
		if au.StatusJSON != "" {
			// Only stdout holds the JSON.
			cmd.Stderr = nil
		}
	}
	// Node CLIs can leave children holding the pipe; don't wait on them.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	code, ok := exitCode(err, cmd)
	if ctx.Err() != nil || !ok {
		return SignInAnswer{State: AuthUnknown}
	}
	state, known := ReadStatus(au, code, out.buf.Bytes())
	out.buf.Reset()
	if au.StatusVia != "" {
		// A no from the fallback's own check says nothing about the
		// CLI's own login, which AFK may not see.
		if state != AuthOK {
			return SignInAnswer{State: AuthUnknown}
		}
		return SignInAnswer{State: AuthOK, Known: true, Via: au.StatusVia}
	}
	return SignInAnswer{State: state, Known: known}
}

// exitCode is how a status command ended: its exit code, and whether it
// ended by itself. A command that couldn't start or was stopped by a
// signal gave no answer. One that exited but left a child holding its
// output (exec.ErrWaitDelay) still answered.
func exitCode(err error, cmd *exec.Cmd) (int, bool) {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, true
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return exit.ExitCode(), true
	case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Exited():
		return cmd.ProcessState.ExitCode(), true
	}
	return 0, false
}

// ReadStatus reads a status command's answer the way its manifest says:
// with no JSON field or words, exit 0 is signed in and anything else
// signed out; otherwise the field or words decide. A yes read from the
// output also needs exit 0, since a command that failed partway can have
// printed it first; a no counts from any exit. known is false when the
// output said nothing AFK can read. out is only matched, never kept.
func ReadStatus(au Auth, exit int, out []byte) (AuthState, bool) {
	var st AuthState
	var known bool
	switch {
	case au.StatusJSON != "":
		st, known = jsonSignIn(out, au.StatusJSON)
	case len(au.SignedIn)+len(au.SignedOut) > 0:
		st, known = wordsSignIn(string(out), au.SignedIn, au.SignedOut)
	case exit == 0:
		return AuthOK, true
	default:
		return AuthSignedOut, true
	}
	if st == AuthOK && exit != 0 {
		return AuthUnknown, false
	}
	return st, known
}

// CanSayNo is whether the CLI's status check can ever answer "signed
// out": a plain exit-code check, a JSON field, or signed-out words. A
// check that only reads a yes (signed_in words alone), or asks about a
// fallback login (status_via), can't.
func (a Adapter) CanSayNo() bool {
	au := a.Manifest.Auth
	switch {
	case len(au.Status) < 2 || au.StatusVia != "":
		return false
	case au.StatusJSON != "" || len(au.SignedOut) > 0:
		return true
	}
	return len(au.SignedIn) == 0
}

// OwnLogin is what AFK can tell of the CLI's own login without running
// it (its login file, a variable it reads), unknown when it has no such
// check.
func (a Adapter) OwnLogin(e Env) AuthState {
	if a.auth == nil {
		return AuthUnknown
	}
	st, _ := a.auth(e)
	return st
}

// jsonSignIn reads a true/false field from a status command's JSON. Any
// other shape is no answer.
func jsonSignIn(b []byte, field string) (AuthState, bool) {
	// The whole output first, then each line, so warning lines (or a
	// second JSON object on stderr) around the answer don't hide it.
	cands := [][]byte{bytes.TrimSpace(b)}
	for _, l := range bytes.Split(b, []byte("\n")) {
		cands = append(cands, bytes.TrimSpace(l))
	}
	// And the span from the first { to the last }: JSON printed over
	// several lines, with a warning line before or after it.
	if i, j := bytes.IndexByte(b, '{'), bytes.LastIndexByte(b, '}'); i >= 0 && j > i {
		cands = append(cands, b[i:j+1])
	}
	for _, c := range cands {
		var m map[string]any
		if len(c) == 0 || c[0] != '{' || json.Unmarshal(c, &m) != nil {
			continue
		}
		if v, ok := m[field].(bool); ok {
			if v {
				return AuthOK, true
			}
			return AuthSignedOut, true
		}
	}
	return AuthUnknown, false
}

// wordsSignIn reads a status command's words: the signed-out words first,
// since "Not logged in" holds "logged in". Case is ignored.
func wordsSignIn(s string, in, out []string) (AuthState, bool) {
	l := strings.ToLower(s)
	for _, w := range out {
		if strings.Contains(l, strings.ToLower(w)) {
			return AuthSignedOut, true
		}
	}
	for _, w := range in {
		if strings.Contains(l, strings.ToLower(w)) {
			return AuthOK, true
		}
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
	fi, err := os.Stat(grokLoginFile(e))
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

// grokLoginFile is where Grok's saved sign-in is: AFK_GROK_AUTH_FILE, else
// ~/.grok/auth.json.
func grokLoginFile(e Env) string {
	if p := e.getenv("AFK_GROK_AUTH_FILE"); p != "" {
		return p
	}
	// Grok keeps its files in GROK_HOME when that is set.
	if d := e.getenv("GROK_HOME"); d != "" {
		return filepath.Join(d, "auth.json")
	}
	return e.home(".grok", "auth.json")
}
