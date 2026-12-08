package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	toml "github.com/pelletier/go-toml/v2"
)

const secretUsage = `afk secret — AFK's own secret store

Keys AFK needs (a gateway's key, a telemetry key) are kept in your
operating system's keychain: the Secret Service on Linux (GNOME Keyring,
KWallet, KeePassXC), the Keychain on macOS, the Credential Manager on
Windows. A machine with no keychain uses AFK's encrypted vault file
instead. config.toml holds only a reference, afk:<name>, and AFK reads
the value when it needs it. Nothing is written to a .env file.

  afk secret [ls] [--json]
      the secrets AFK stored: names, where they are, when they changed.
      Never their values.

  afk secret set <name> [--for <setting>]
      store a value. AFK asks for it without showing what you type, or
      reads it from stdin when you pipe it in. There is no flag that
      takes the value, so it never lands in your shell history.
      --for writes the reference to a setting as well:
        afk secret set gateway.ai-api --for gateway.ai-api.key

  afk secret import [<setting>]
      move each key AFK reads from a variable or a file (env:, file:)
      into the keychain, and point its setting at afk:<name>. The
      variable or file is left as it is; delete it once you're done.
      A setting (gateway.ai-api.key) imports that one only.

  afk secret doctor [--json]
      check every key setting: keys still in a variable or a file,
      files others can read, references that don't resolve. Prints no
      value; exits 1 when a reference doesn't resolve.

  afk secret where [--json]
      where new keys go (the keychain or AFK's vault) and why, and
      whether the vault is made and open.

  afk secret vault init [--seal systemd-creds|passphrase]
      make AFK's encrypted vault, for a machine with no keychain (a
      server over SSH, a container). Its key is sealed by systemd-creds
      (TPM2 or the host's key) when that works here, else by a
      passphrase you choose. With no keychain reachable, new keys go to
      the vault; secrets.backend = "vault" uses it everywhere.

  afk secret unlock [--ttl 8h]    open a passphrase vault for every afk
                                  you run, for a while (Linux)
  afk secret lock                 close it again

  afk secret rotate <name>    replace a value AFK already has
  afk secret rm <name> [--force]
                              delete it from where it is kept; a key a
                              setting still uses needs --force
  afk secret test <name|reference>
      read it the way AFK will and say whether that worked, without
      printing it. Takes any reference: afk:..., op://..., env:...

Names are lower-case words joined by dots, named after what uses them:
gateway.<name>, telemetry.<name>, bench.<id>, and vault and onepassword
for the token AFK signs in to HashiCorp Vault or 1Password with
(afk secret set vault --for secrets.vault.key).

Pasting a key into a key row on the Config tab (afk status) does the
same as afk secret set ... --for: the key goes to the keychain, the row
gets the reference.
`

// isSecretCommand is "afk secret" alone, with an option, or with one of
// its commands: "afk secret santa ideas" is still a prompt.
func isSecretCommand(argv []string) bool {
	if len(argv) == 0 || (argv[0] != "secret" && argv[0] != "secrets") {
		return false
	}
	if len(argv) == 1 || strings.HasPrefix(argv[1], "-") {
		return true
	}
	switch argv[1] {
	case "ls", "set", "rotate", "rm", "test", "import", "doctor", "vault", "unlock", "lock", "where", "help":
		return true
	}
	return false
}

// secretIO is what afk secret reads a value from.
type secretIO struct {
	in     io.Reader
	inTerm func() bool
	// readHidden reads a line from the terminal without echo.
	readHidden func() (string, error)
}

func stdSecretIO() secretIO {
	return secretIO{
		in:     os.Stdin,
		inTerm: func() bool { return term.IsTerminal(os.Stdin.Fd()) },
		readHidden: func() (string, error) {
			b, err := term.ReadPassword(os.Stdin.Fd())
			return string(b), err
		},
	}
}

func secretCmd(argv []string, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir()
	paths := config.PathsFor(home, os.Getenv)
	st := secrets.Open(statedir.Dir(home, os.Getenv))
	return secretRun(argv, st, home, paths, stdSecretIO(), stdout, stderr)
}

func secretRun(argv []string, st *secrets.Store, home string, paths config.Paths, sio secretIO, stdout, stderr io.Writer) int {
	if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help") {
		fmt.Fprint(stdout, secretUsage)
		return 0
	}
	sub := "ls"
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		sub, argv = argv[0], argv[1:]
	}
	var args []string
	asJSON, forKey, seal, force := false, "", "", false
	ttl := defaultUnlock
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "--force":
			force = true
		case a == "--for" && i+1 < len(argv):
			i++
			forKey = argv[i]
		case strings.HasPrefix(a, "--for="):
			forKey = strings.TrimPrefix(a, "--for=")
		case (a == "--seal" || a == "--ttl") && i+1 < len(argv):
			i++
			if !secretOpt(a, argv[i], &seal, &ttl, stderr) {
				return 2
			}
		case strings.HasPrefix(a, "--seal=") || strings.HasPrefix(a, "--ttl="):
			k, v, _ := strings.Cut(a, "=")
			if !secretOpt(k, v, &seal, &ttl, stderr) {
				return 2
			}
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk secret: unknown option %s (afk secret --help)\n", a)
			return 2
		default:
			args = append(args, a)
		}
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "afk secret %s: %v\n", sub, err)
		return 1
	}
	if force && sub != "rm" {
		fmt.Fprintf(stderr, "afk secret %s: --force goes with rm\n", sub)
		return 2
	}
	one := func() (string, bool) {
		if len(args) != 1 {
			fmt.Fprintf(stderr, "afk secret %s: name one secret (afk secret --help)\n", sub)
			return "", false
		}
		return args[0], true
	}
	ctx := context.Background()
	switch sub {
	case "vault", "unlock", "lock", "where":
		return secretVault(ctx, sub, args, filepath.Dir(cmp.Or(st.Index, filepath.Join(secrets.StateDir(), secrets.IndexFile))), seal, ttl, asJSON, sio, stdout, stderr)
	}
	// A locked passphrase vault asks at the terminal while this runs. A
	// change asks before it starts, never while it holds the store's
	// locks.
	defer askPassphraseWith(sio, stderr)()
	if st.Index != "" && (sub == "set" || sub == "rotate" || sub == "import") {
		dir := filepath.Dir(st.Index)
		toVault := secrets.Pick(dir).Kind() == "vault"
		if (sub == "set" || sub == "rotate") && len(args) == 1 {
			toVault = secrets.KindOf(st.B, args[0]) == "vault"
		}
		if toVault {
			if err := secrets.VaultAt(dir).OpenForWrite(ctx, secrets.AskPassphrase); err != nil {
				return fail(err)
			}
		}
	}
	switch sub {
	case "ls":
		if len(args) > 0 {
			fmt.Fprintln(stderr, "afk secret ls: takes no names (a prompt that starts with \"secret ls\" needs afk -- first)")
			return 2
		}
		list, err := st.List()
		if err != nil {
			return fail(err)
		}
		if asJSON {
			return printJSON(stdout, stderr, map[string]any{"schema": "afk-secrets-list/1", "where": st.B.Name(), "secrets": list})
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "AFK hasn't stored any secrets yet. Store one with: afk secret set <name>   (afk secret --help)")
			return 0
		}
		for _, l := range list {
			line := fmt.Sprintf("%-28s %-9s changed %s", l.Name, l.Backend, l.Updated.Local().Format("2006-01-02 15:04"))
			if users := secretUsers(paths, l.Name); len(users) > 0 {
				line += " · used by " + strings.Join(users, ", ")
			} else if k, ok := strings.CutPrefix(l.Name, "serve."); ok {
				line += " · the copy of afk serve key " + k + " (afk keys show " + k + " --reveal)"
			}
			fmt.Fprintln(stdout, line)
		}
		return 0
	case "set", "rotate":
		name, ok := one()
		if !ok {
			return 2
		}
		if err := secrets.ValidName(name); err != nil {
			return fail(err)
		}
		if forKey != "" {
			if !(strings.HasSuffix(forKey, ".key") || forKey == hfTokenKey) || config.KeyType(forKey) != "string" {
				return fail(fmt.Errorf("--for takes a key setting, such as gateway.%s.key", strings.TrimPrefix(name, "gateway.")))
			}
		}
		if sub == "rotate" {
			has, err := st.Has(ctx, name)
			if err != nil {
				return fail(err)
			}
			if !has {
				return fail(fmt.Errorf("AFK has nothing stored as %s; afk secret set %s stores it", name, name))
			}
		}
		v, err := readSecretValue(sio, name, stderr)
		if err != nil {
			return fail(err)
		}
		if err := st.Set(ctx, name, v); err != nil && !errors.Is(err, secrets.ErrUnlisted) {
			if forKey != "" && errors.Is(err, secrets.ErrNoAnswer) {
				fmt.Fprintf(stderr, "%s wasn't changed; once the keychain is unlocked, run afk secret set %s --for %s again\n", forKey, name, forKey)
			}
			return fail(err)
		} else if err != nil {
			fmt.Fprintln(stderr, "afk secret:", err)
		}
		fmt.Fprintf(stdout, "%s stored in %s · reference it as afk:%s\n", name, secrets.NameOf(st.B, name), name)
		if forKey != "" {
			if _, err := config.SetKey(paths, forKey, "afk:"+name, false); err != nil {
				return fail(fmt.Errorf("stored, but %s wasn't written: %v", forKey, err))
			}
			fmt.Fprintf(stdout, "%s = afk:%s · saved\n", forKey, name)
		} else if users := secretUsers(paths, name); len(users) == 0 {
			if g, ok := strings.CutPrefix(name, "gateway."); ok {
				fmt.Fprintf(stdout, "Nothing uses it yet; afk config set gateway.%s.key afk:%s points the gateway at it.\n", g, name)
			}
		}
		return 0
	case "rm":
		name, ok := one()
		if !ok {
			return 2
		}
		// A key a setting still uses isn't deleted by accident: that
		// setting would stop working.
		has, herr := st.Has(ctx, name)
		stored := has || herr != nil // can't tell: guard it
		if users := secretUsers(paths, name); stored && len(users) > 0 && !force {
			return fail(fmt.Errorf("%s still uses %s; point it elsewhere first, or afk secret rm %s --force deletes it anyway", strings.Join(users, ", "), name, name))
		}
		from := secrets.NameOf(st.B, name)
		had, err := st.Delete(ctx, name)
		if err != nil {
			return fail(err)
		}
		if !had {
			fmt.Fprintf(stdout, "AFK has nothing stored as %s\n", name)
			return 0
		}
		fmt.Fprintf(stdout, "%s deleted from %s\n", name, from)
		if users := secretUsers(paths, name); len(users) > 0 {
			fmt.Fprintf(stdout, "Still referenced by %s; those settings now have no key until you set one.\n", strings.Join(users, ", "))
		}
		return 0
	case "test":
		target, ok := one()
		if !ok {
			return 2
		}
		ref, err := config.ParseSecretRef(target)
		if errors.Is(err, config.ErrNotReference) {
			if secrets.ValidName(target) != nil {
				return fail(errors.New("give a stored secret's name or a reference (afk:..., op://..., env:...)"))
			}
			ref = config.SecretRef{Kind: "afk", Arg: target}
		} else if err != nil {
			return fail(err)
		}
		tctx, cancel := context.WithTimeout(ctx, config.SecretTimeout)
		defer cancel()
		if _, err := config.ResolveSecret(tctx, ref, config.SecretEnv{Home: home, Store: st.B}); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "%s · ok, it can be read\n", ref)
		return 0
	case "import":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "afk secret import: takes at most one setting (afk secret --help)")
			return 2
		}
		return secretImport(ctx, st, home, paths, args, stdout, stderr)
	case "doctor":
		if len(args) > 0 {
			fmt.Fprintln(stderr, "afk secret doctor: takes no names")
			return 2
		}
		return secretDoctor(ctx, st, home, paths, asJSON, stdout, stderr)
	}
	fmt.Fprintf(stderr, "afk secret: unknown command %q (afk secret --help)\n", sub)
	return 2
}

// secretOpt reads --seal or --ttl.
func secretOpt(k, v string, seal *string, ttl *time.Duration, stderr io.Writer) bool {
	if k == "--seal" {
		if v != secrets.SealSystemd && v != secrets.SealPassphrase {
			fmt.Fprintf(stderr, "afk secret: --seal is %s or %s\n", secrets.SealSystemd, secrets.SealPassphrase)
			return false
		}
		*seal = v
		return true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute || d > 30*24*time.Hour {
		fmt.Fprintln(stderr, "afk secret: --ttl is a time from 1m to 720h, such as 8h")
		return false
	}
	*ttl = d
	return true
}

// keySetting is one setting in config.toml that holds a secret reference,
// and the name its key gets in AFK's store.
type keySetting struct {
	Setting string `json:"setting"`
	Ref     string `json:"reference"`
	Name    string `json:"-"`
}

// keySettings is every key setting config.toml has a reference in.
func keySettings(paths config.Paths) ([]keySetting, error) {
	cf, err := config.Load(paths.Config)
	if err != nil {
		return nil, err
	}
	if !cf.Exists {
		return nil, nil
	}
	var out []keySetting
	for _, n := range sortedNames(cf.Config.Gateway) {
		if k := cf.Config.Gateway[n].Key; k != "" {
			out = append(out, keySetting{"gateway." + n + ".key", k, "gateway." + n})
		}
	}
	for _, n := range sortedNames(cf.Config.Telemetry) {
		if k := cf.Config.Telemetry[n].Key; k != "" {
			out = append(out, keySetting{"telemetry." + n + ".key", k, "telemetry." + n})
		}
	}
	for _, n := range sortedNames(cf.Config.Bench.Custom) {
		if k := cf.Config.Bench.Custom[n].Key; k != "" {
			out = append(out, keySetting{"bench.custom." + n + ".key", k, "bench." + n})
		}
	}
	if k := cf.Config.Local.Sources.HuggingFaceToken; k != "" {
		out = append(out, keySetting{hfTokenKey, k, hfTokenName})
	}
	if k := cf.Config.Secrets.Vault.Key; k != "" {
		out = append(out, keySetting{"secrets.vault.key", k, "vault"})
	}
	if k := cf.Config.Secrets.OnePassword.Key; k != "" {
		out = append(out, keySetting{"secrets.onepassword.key", k, "onepassword"})
	}
	return out, nil
}

// secretImport moves keys kept in a variable or a file into the store.
// A setting is changed only once its key is stored; nothing is deleted.
func secretImport(ctx context.Context, st *secrets.Store, home string, paths config.Paths, only []string, stdout, stderr io.Writer) int {
	list, err := keySettings(paths)
	if err != nil {
		fmt.Fprintln(stderr, "afk secret import:", err)
		return 1
	}
	env := config.SecretEnv{Home: home, Getenv: os.Getenv, Store: st.B}
	moved, failed, seen := 0, 0, false
	for _, k := range list {
		if len(only) == 1 && k.Setting != only[0] {
			continue
		}
		seen = true
		ref, err := config.ParseSecretRef(k.Ref)
		if err != nil || (ref.Kind != "env" && ref.Kind != "file") {
			if len(only) == 1 {
				fmt.Fprintf(stdout, "%s is %s already; only env: and file: keys are imported\n", k.Setting, k.Ref)
			}
			continue
		}
		if secrets.ValidName(k.Name) != nil {
			fmt.Fprintf(stderr, "%s: %s isn't a name AFK can store under; use afk secret set and afk config set\n", k.Setting, k.Name)
			failed++
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, config.SecretTimeout)
		v, err := config.ResolveSecret(rctx, ref, env)
		cancel()
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v; nothing changed\n", k.Setting, err)
			failed++
			continue
		}
		if has, err := st.Has(ctx, k.Name); err != nil {
			fmt.Fprintf(stderr, "%s: %v; nothing changed\n", k.Setting, err)
			failed++
			continue
		} else if has {
			if cur, err := st.Get(ctx, k.Name); err != nil {
				fmt.Fprintf(stderr, "%s: %v; nothing changed\n", k.Setting, err)
				failed++
				continue
			} else if cur != v {
				fmt.Fprintf(stderr, "%s: AFK already has a different key stored as %s; afk secret rm %s first, or afk secret rotate %s\n", k.Setting, k.Name, k.Name, k.Name)
				failed++
				continue
			}
		} else if err := st.Set(ctx, k.Name, v); err != nil && !errors.Is(err, secrets.ErrUnlisted) {
			fmt.Fprintf(stderr, "%s: %v; nothing changed\n", k.Setting, err)
			failed++
			continue
		}
		if _, err := config.SetKey(paths, k.Setting, "afk:"+k.Name, false); err != nil {
			fmt.Fprintf(stderr, "%s: stored as %s, but the setting wasn't changed: %v\n", k.Setting, k.Name, err)
			failed++
			continue
		}
		where := "$" + ref.Arg
		if ref.Kind == "file" {
			where = ref.Arg
		}
		fmt.Fprintf(stdout, "%s: %s -> afk:%s (stored in %s). %s can go now.\n", k.Setting, k.Ref, k.Name, secrets.NameOf(st.B, k.Name), where)
		moved++
	}
	switch {
	case len(only) == 1 && !seen:
		fmt.Fprintf(stderr, "afk secret import: config.toml has no key at %s\n", only[0])
		return 1
	case moved == 0 && failed == 0 && len(only) == 0:
		fmt.Fprintln(stdout, "No key in config.toml is kept in a variable or a file; nothing to import.")
	}
	if failed > 0 {
		return 1
	}
	return 0
}

// secretCheck is what afk secret doctor says about one setting.
type secretCheck struct {
	keySetting
	OK   bool   `json:"ok"`
	Note string `json:"note,omitempty"`
}

// secretDoctor checks every key setting, and mcp.toml's bearers, without
// printing a value.
func secretDoctor(ctx context.Context, st *secrets.Store, home string, paths config.Paths, asJSON bool, stdout, stderr io.Writer) int {
	list, err := keySettings(paths)
	if err != nil {
		fmt.Fprintln(stderr, "afk secret doctor:", err)
		return 1
	}
	// A server reached through a gateway needs config.toml's gateways to
	// load.
	// AFK_CONFIG is pinned to the config.toml this command reads.
	getenv := func(k string) string {
		if k == "AFK_CONFIG" {
			return paths.Config
		}
		return os.Getenv(k)
	}
	settings, resolveErr := config.Resolve(config.Env{Home: home, Getenv: getenv})
	servers, mcpErr := mcp.Load(filepath.Join(paths.Dir, "mcp.toml"), mcp.Gateways(settings))
	if mcpErr != nil {
		list = append(list, keySetting{Setting: "mcp.toml"})
	} else {
		for _, s := range servers {
			switch {
			case s.BearerRef != "":
				list = append(list, keySetting{Setting: "mcp " + s.Name + " bearer", Ref: s.BearerRef})
			case s.BearerEnv != "":
				list = append(list, keySetting{Setting: "mcp " + s.Name + " bearer", Ref: "env:" + s.BearerEnv})
			}
		}
	}
	env := config.SecretEnv{Home: home, Getenv: os.Getenv, Store: st.B}
	var rows []secretCheck
	bad := 0
	for _, k := range list {
		r := secretCheck{keySetting: k, OK: true}
		ref, err := config.ParseSecretRef(k.Ref)
		if k.Setting == "mcp.toml" && k.Ref == "" {
			r.OK, r.Note = false, "can't be read, so its bearers weren't checked: "+mcpErr.Error()
			if resolveErr != nil {
				r.Note += " (config.toml: " + resolveErr.Error() + ")"
			}
		} else if err != nil {
			r.OK, r.Note = false, err.Error()
		} else {
			rctx, cancel := context.WithTimeout(ctx, config.SecretTimeout)
			_, err := config.ResolveSecret(rctx, ref, env)
			cancel()
			switch {
			case err != nil:
				r.OK, r.Note = false, err.Error()
			case (ref.Kind == "env" || ref.Kind == "file") && k.Name != "":
				r.Note = "kept in a plain " + map[bool]string{true: "variable", false: "file"}[ref.Kind == "env"] + "; afk secret import " + k.Setting + " moves it to the keychain"
			case ref.Kind == "env":
				r.Note = "kept in a plain variable"
			}
		}
		if !r.OK {
			bad++
		}
		rows = append(rows, r)
	}
	if asJSON {
		code := printJSON(stdout, stderr, map[string]any{"schema": "afk-secret-doctor/1", "settings": rows})
		if bad > 0 && code == 0 {
			return 1
		}
		return code
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "No key settings in config.toml or mcp.toml.")
		return 0
	}
	for _, r := range rows {
		mark := "ok  "
		if !r.OK {
			mark = "FAIL"
		} else if r.Note != "" {
			mark = "note"
		}
		line := fmt.Sprintf("%s %-30s %s", mark, r.Setting, r.Ref)
		if r.Note != "" {
			line += " · " + r.Note
		}
		fmt.Fprintln(stdout, line)
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// readSecretValue reads one value: from the terminal without echo, or
// all of stdin when it is piped. It is never printed.
func readSecretValue(sio secretIO, name string, stderr io.Writer) (string, error) {
	if sio.inTerm() {
		fmt.Fprintf(stderr, "Paste the value for %s (it isn't shown), then press enter: ", name)
		v, err := sio.readHidden()
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		return secrets.Clean(v)
	}
	// The value, a CRLF and one byte more, to tell a value that is too
	// long from one that ends a line.
	b, err := io.ReadAll(io.LimitReader(sio.in, secrets.MaxValue+3))
	if err != nil {
		return "", err
	}
	if len(b) > secrets.MaxValue+2 {
		return "", fmt.Errorf("the value is longer than %d bytes", secrets.MaxValue)
	}
	return secrets.Clean(string(b))
}

// secretUsers is the settings in config.toml that reference afk:<name>.
func secretUsers(paths config.Paths, name string) []string {
	ref := "afk:" + name
	var out []string
	// mcp.toml's bearers, read as written (no gateway needed to see them).
	if b, err := os.ReadFile(filepath.Join(paths.Dir, "mcp.toml")); err == nil {
		var f mcp.File
		if toml.Unmarshal(b, &f) == nil {
			for _, s := range f.Servers {
				if s.Bearer == ref {
					out = append(out, "mcp server "+s.Name+" (bearer)")
				}
			}
		}
	}
	cf, err := config.Load(paths.Config)
	if err != nil || !cf.Exists {
		return out
	}
	for _, n := range sortedNames(cf.Config.Gateway) {
		if cf.Config.Gateway[n].Key == ref {
			out = append(out, "gateway."+n+".key")
		}
	}
	for _, n := range sortedNames(cf.Config.Telemetry) {
		if cf.Config.Telemetry[n].Key == ref {
			out = append(out, "telemetry."+n+".key")
		}
	}
	for _, n := range sortedNames(cf.Config.Bench.Custom) {
		if cf.Config.Bench.Custom[n].Key == ref {
			out = append(out, "bench.custom."+n+".key")
		}
	}
	if cf.Config.Local.Sources.HuggingFaceToken == ref {
		out = append(out, hfTokenKey)
	}
	if cf.Config.Secrets.Vault.Key == ref {
		out = append(out, "secrets.vault.key")
	}
	if cf.Config.Secrets.OnePassword.Key == ref {
		out = append(out, "secrets.onepassword.key")
	}
	return out
}
