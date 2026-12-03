package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

// defaultUnlock is how long afk secret unlock keeps the vault open.
const defaultUnlock = 8 * time.Hour

// readPassphrase reads a passphrase: from the terminal without echo, or
// one line of stdin when it is piped.
func readPassphrase(sio secretIO, prompt string, stderr io.Writer) (string, error) {
	if sio.inTerm() {
		fmt.Fprint(stderr, prompt)
		v, err := sio.readHidden()
		fmt.Fprintln(stderr)
		return v, err
	}
	line, err := bufio.NewReader(sio.in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// askPassphraseWith lets the vault ask at the terminal for its passphrase
// while this command runs.
func askPassphraseWith(sio secretIO, stderr io.Writer) func() {
	old := secrets.AskPassphrase
	if sio.inTerm() {
		secrets.AskPassphrase = func(prompt string) (string, error) { return readPassphrase(sio, prompt, stderr) }
	}
	return func() { secrets.AskPassphrase = old }
}

// secretVault is afk secret vault init, unlock, lock and where.
func secretVault(ctx context.Context, sub string, args []string, dir string, seal string, ttl time.Duration, asJSON bool, sio secretIO, stdout, stderr io.Writer) int {
	v := secrets.VaultAt(dir)
	fail := func(err error) int {
		fmt.Fprintf(stderr, "afk secret %s: %v\n", sub, err)
		return 1
	}
	switch sub {
	case "vault":
		if len(args) == 0 || args[0] == "status" {
			return secretWhere(ctx, dir, asJSON, stdout, stderr)
		}
		if args[0] != "init" || len(args) > 1 {
			fmt.Fprintln(stderr, "afk secret vault: init or status (afk secret --help)")
			return 2
		}
		if v.Exists() {
			return fail(fmt.Errorf("%s already exists", v.Path))
		}
		if seal == "" {
			seal = secrets.SealPassphrase
			if secrets.SystemdCredsWorks(ctx) {
				seal = secrets.SealSystemd
			}
		}
		pass := ""
		if seal == secrets.SealPassphrase {
			p, err := readPassphrase(sio, "A passphrase for AFK's vault (at least 8 characters; it isn't shown): ", stderr)
			if err != nil {
				return fail(err)
			}
			if sio.inTerm() {
				again, err := readPassphrase(sio, "The same passphrase again: ", stderr)
				if err != nil {
					return fail(err)
				}
				if again != p {
					return fail(errors.New("the two passphrases differ; nothing was made"))
				}
			}
			pass = p
		}
		if err := v.Init(ctx, seal, pass); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Made AFK's encrypted vault: %s\n", v.Path)
		switch seal {
		case secrets.SealSystemd:
			fmt.Fprintln(stdout, "Its key is sealed by systemd-creds (the TPM2 chip, or this host's key), so it opens by itself.")
		default:
			fmt.Fprintln(stdout, "Its key is sealed by your passphrase, which AFK doesn't keep. Open it with afk secret unlock; afk serve asks for it when it starts.")
		}
		switch secrets.Pick(dir).Kind() {
		case "vault":
			fmt.Fprintf(stdout, "New keys go to the vault: %s.\n", secrets.Where(dir))
		case "keychain":
			fmt.Fprintln(stdout, "New keys still go to your keychain, which is reachable here; set secrets.backend = \"vault\" to use the vault instead.")
		default:
			fmt.Fprintf(stdout, "New keys can't be stored yet: %s.\n", secrets.Where(dir))
		}
		return 0
	case "unlock":
		if len(args) > 0 {
			fmt.Fprintln(stderr, "afk secret unlock: takes no names")
			return 2
		}
		if !v.Exists() {
			return fail(secrets.ErrNoVault)
		}
		if v.Seal() == secrets.SealSystemd {
			fmt.Fprintln(stdout, "AFK's vault is sealed by systemd-creds and opens by itself; nothing to unlock.")
			return 0
		}
		p, err := readPassphrase(sio, "Passphrase for AFK's vault: ", stderr)
		if err != nil {
			return fail(err)
		}
		shared, err := v.Unlock(p, ttl)
		if err != nil {
			return fail(err)
		}
		if !shared {
			return fail(errors.New("the passphrase is right, but this system has no kernel keyring to keep the vault open in (a container may block it); afk serve asks for the passphrase when it starts instead"))
		}
		fmt.Fprintf(stdout, "AFK's vault is open for %s, for every afk you run. afk secret lock closes it sooner.\n", ttl.Round(time.Minute))
		return 0
	case "lock":
		if len(args) > 0 {
			fmt.Fprintln(stderr, "afk secret lock: takes no names")
			return 2
		}
		v.Lock()
		fmt.Fprintln(stdout, "AFK's vault is locked; afk secret unlock opens it.")
		return 0
	case "where":
		return secretWhere(ctx, dir, asJSON, stdout, stderr)
	}
	return 2
}

func secretWhere(ctx context.Context, dir string, asJSON bool, stdout, stderr io.Writer) int {
	v := secrets.VaultAt(dir)
	state := "none"
	if v.Exists() {
		state = "locked"
		if v.Unlocked(ctx) {
			state = "open"
		}
	}
	if asJSON {
		return printJSON(stdout, stderr, map[string]any{
			"schema": "afk-secret-where/1", "new_secrets_go_to": secrets.Pick(dir).Kind(), "why": secrets.Where(dir),
			"keychain_reachable": secrets.KeychainReachable(), "vault": map[string]any{"path": v.Path, "state": state, "sealed_by": v.Seal()},
		})
	}
	fmt.Fprintf(stdout, "New keys go to %s.\n", secrets.Where(dir))
	switch state {
	case "none":
		fmt.Fprintln(stdout, "AFK's encrypted vault: not made (afk secret vault init makes it).")
	default:
		line := fmt.Sprintf("AFK's encrypted vault: %s, sealed by %s, %s", v.Path, v.Seal(), state)
		if state == "open" && v.Seal() == secrets.SealPassphrase {
			if d := v.UnlockedFor(); d > 0 {
				line += fmt.Sprintf(" for %s more", d.Round(time.Minute))
			}
		}
		if state == "locked" {
			line += " (afk secret unlock opens it)"
		}
		fmt.Fprintln(stdout, line+".")
	}
	return 0
}

// vaultReady is what afk serve does at start: a locked passphrase vault
// that the store uses is opened now, asking at the terminal once, so no
// request waits on it. It says what it did, if anything.
func vaultReady(ctx context.Context, dir string, sio secretIO, stderr io.Writer) {
	v := secrets.VaultAt(dir)
	if !v.Exists() || v.Seal() != secrets.SealPassphrase || v.Unlocked(ctx) {
		return
	}
	if !sio.inTerm() {
		fmt.Fprintln(stderr, "afk serve: AFK's vault is locked, so keys kept in it (afk:...) can't be read; run afk secret unlock, or start afk serve at a terminal to be asked")
		return
	}
	for tries := 0; tries < 3; tries++ {
		p, err := readPassphrase(sio, "Passphrase for AFK's vault: ", stderr)
		if err != nil {
			break
		}
		if _, err := v.Unlock(p, 0); err == nil {
			fmt.Fprintln(stderr, "afk serve: AFK's vault is open while afk serve runs")
			return
		} else {
			fmt.Fprintln(stderr, "afk serve:", err)
		}
	}
	fmt.Fprintln(stderr, "afk serve: going on with AFK's vault locked; keys kept in it can't be read")
}
