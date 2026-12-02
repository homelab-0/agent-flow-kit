package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

const secretUsage = `afk secret — AFK's own secret store

Keys AFK needs (a gateway's key, a telemetry key) are kept in your
operating system's keychain: the Secret Service on Linux (GNOME Keyring,
KWallet, KeePassXC), the Keychain on macOS, the Credential Manager on
Windows. config.toml holds only a reference, afk:<name>, and AFK reads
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

  afk secret rotate <name>    replace a value AFK already has
  afk secret rm <name>        delete it from the keychain
  afk secret test <name|reference>
      read it the way AFK will and say whether that worked, without
      printing it. Takes any reference: afk:..., op://..., env:...

Names are lower-case words joined by dots, named after what uses them:
gateway.<name>, telemetry.<name>, bench.<id>.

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
	case "ls", "set", "rotate", "rm", "test":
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
	asJSON, forKey := false, ""
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "--for" && i+1 < len(argv):
			i++
			forKey = argv[i]
		case strings.HasPrefix(a, "--for="):
			forKey = strings.TrimPrefix(a, "--for=")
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
	one := func() (string, bool) {
		if len(args) != 1 {
			fmt.Fprintf(stderr, "afk secret %s: name one secret (afk secret --help)\n", sub)
			return "", false
		}
		return args[0], true
	}
	ctx := context.Background()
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
			if !strings.HasSuffix(forKey, ".key") || config.KeyType(forKey) != "string" {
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
		fmt.Fprintf(stdout, "%s stored in %s · reference it as afk:%s\n", name, st.B.Name(), name)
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
		had, err := st.Delete(ctx, name)
		if err != nil {
			return fail(err)
		}
		if !had {
			fmt.Fprintf(stdout, "AFK has nothing stored as %s\n", name)
			return 0
		}
		fmt.Fprintf(stdout, "%s deleted from %s\n", name, st.B.Name())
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
	}
	fmt.Fprintf(stderr, "afk secret: unknown command %q (afk secret --help)\n", sub)
	return 2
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
	cf, err := config.Load(paths.Config)
	if err != nil || !cf.Exists {
		return nil
	}
	ref := "afk:" + name
	var out []string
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
	return out
}
