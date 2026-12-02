package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// VaultFile is the vault's file name in AFK's state folder.
const VaultFile = "secrets.vault"

// CredName is the name the vault's key has in systemd-creds, and the file
// a service's LoadCredentialEncrypted= puts it in.
const CredName = "afk-vault"

const vaultSchema = "afk-vault/1"

// How a vault's key is sealed.
const (
	SealSystemd    = "systemd-creds" // by systemd-creds: the TPM2 chip or the host's key
	SealPassphrase = "passphrase"    // by a passphrase, through Argon2id
)

// ErrNoVault is a vault that hasn't been made yet.
var ErrNoVault = errors.New("AFK's encrypted vault hasn't been made here yet; make it with: afk secret vault init")

// ErrLocked is a passphrase vault whose key AFK doesn't have.
var ErrLocked = errors.New("AFK's encrypted vault is locked; unlock it with: afk secret unlock")

// ErrPassphrase is a wrong passphrase.
var ErrPassphrase = errors.New("that passphrase doesn't open AFK's vault")

// Argon2id cost for a passphrase: 64 MiB, three passes.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 4
)

// Vault is AFK's encrypted vault file, for machines with no keychain: an
// SSH-only server, the VM afk serve runs on, a container. Each value is
// sealed with XChaCha20-Poly1305 under a random 256-bit key, bound to its
// name. The key itself is sealed by systemd-creds (the TPM2 chip, or the
// host's key) or by a passphrase; the file never holds it in the clear,
// and AFK never falls back to a plain file.
//
// A passphrase vault is opened by afk secret unlock, which keeps the key
// in the kernel's keyring for this user for a set time (Linux), or by a
// long-running afk (afk serve) asking once when it starts.
type Vault struct {
	Path string
}

// VaultAt is the vault in the state folder dir.
func VaultAt(stateDir string) *Vault { return &Vault{Path: filepath.Join(stateDir, VaultFile)} }

type vaultDoc struct {
	Schema string `json:"schema"`
	Seal   struct {
		Kind string `json:"kind"`
		// Cred is the systemd-creds file beside the vault.
		Cred string `json:"cred,omitempty"`
		// Salt and Key: the passphrase's salt, and the vault's key
		// sealed under what Argon2id makes of it.
		Salt string `json:"salt,omitempty"`
		Key  string `json:"key,omitempty"`
		Time uint32 `json:"time,omitempty"`
		Mem  uint32 `json:"memory,omitempty"`
		Thr  uint8  `json:"threads,omitempty"`
	} `json:"seal"`
	// Check is a fixed text sealed under the key, to tell a key that
	// opens the vault from one that doesn't.
	Check string            `json:"check"`
	Items map[string]string `json:"items"`
}

var checkText = []byte("afk-vault key check")

func (*Vault) Kind() string { return "vault" }

func (v *Vault) Name() string { return "AFK's encrypted vault (" + v.Path + ")" }

// Exists reports whether the vault has been made.
func (v *Vault) Exists() bool {
	_, err := os.Stat(v.Path)
	return err == nil
}

func (v *Vault) load() (*vaultDoc, error) {
	b, err := os.ReadFile(v.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoVault
	}
	if err != nil {
		return nil, err
	}
	var d vaultDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("%s: %v", v.Path, err)
	}
	if d.Schema != vaultSchema {
		return nil, fmt.Errorf("%s: not a vault this afk can read (%q)", v.Path, d.Schema)
	}
	if d.Items == nil {
		d.Items = map[string]string{}
	}
	return &d, nil
}

func (v *Vault) save(d *vaultDoc) error {
	d.Schema = vaultSchema
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := statefile.WriteFile(v.Path, append(b, '\n')); err != nil {
		return err
	}
	return os.Chmod(v.Path, 0o600)
}

// lock serializes changes to the vault file across afk processes.
func (v *Vault) lock(ctx context.Context) (*statefile.Lock, error) {
	if err := os.MkdirAll(filepath.Dir(v.Path), 0o700); err != nil {
		return nil, err
	}
	left := 10 * time.Second
	if d, ok := ctx.Deadline(); ok {
		left = time.Until(d)
	}
	return statefile.Acquire(v.Path+".lock", left, time.Minute)
}

func seal(key, plain []byte, aad string) (string, error) {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(a.Seal(nonce, nonce, plain, []byte(aad))), nil
}

func open(key []byte, sealed, aad string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return nil, err
	}
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(b) < a.NonceSize() {
		return nil, errors.New("too short")
	}
	return a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(aad))
}

func itemAAD(name string) string { return vaultSchema + ":" + name }

func (v *Vault) Get(ctx context.Context, name string) (string, error) {
	d, err := v.load()
	if err != nil {
		return "", err
	}
	sealed, ok := d.Items[name]
	if !ok {
		return "", ErrNotFound
	}
	key, err := v.key(ctx, d)
	if err != nil {
		return "", err
	}
	p, err := open(key, sealed, itemAAD(name))
	if err != nil {
		return "", fmt.Errorf("%s: %s can't be opened; the vault was changed by something other than afk", v.Path, name)
	}
	return string(p), nil
}

func (v *Vault) Set(ctx context.Context, name, value string) error {
	l, err := v.lock(ctx)
	if err != nil {
		return err
	}
	defer l.Release()
	d, err := v.load()
	if err != nil {
		return err
	}
	// Never asked for here: a write holds the store's locks, and a
	// person typing must not hold them (OpenForWrite asks first).
	key, err := v.keyWith(ctx, d, nil)
	if err != nil {
		return err
	}
	s, err := seal(key, []byte(value), itemAAD(name))
	if err != nil {
		return err
	}
	d.Items[name] = s
	return v.save(d)
}

func (v *Vault) Delete(ctx context.Context, name string) (bool, error) {
	l, err := v.lock(ctx)
	if err != nil {
		return false, err
	}
	defer l.Release()
	d, err := v.load()
	if errors.Is(err, ErrNoVault) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, ok := d.Items[name]; !ok {
		return false, nil
	}
	delete(d.Items, name)
	return true, v.save(d)
}

// Names are the names the vault holds.
func (v *Vault) Names() ([]string, error) {
	d, err := v.load()
	if err != nil {
		return nil, err
	}
	var out []string
	for n := range d.Items {
		out = append(out, n)
	}
	return out, nil
}

// Seal is how the vault's key is sealed, or "" with no vault.
func (v *Vault) Seal() string {
	d, err := v.load()
	if err != nil {
		return ""
	}
	return d.Seal.Kind
}

// The key AFK has for each vault in this process: from afk secret unlock
// in this process, or a passphrase afk serve asked for.
var (
	keysMu sync.Mutex
	keys   = map[string][]byte{}
)

// AskPassphrase, when set, asks the person at the terminal for the
// vault's passphrase. cmd/afk sets it when stdin is a terminal.
var AskPassphrase func(prompt string) (string, error)

// SystemdCreds runs systemd-creds; tests replace it.
var SystemdCreds = func(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "systemd-creds", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := bytes.TrimSpace(errb.Bytes())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("systemd-creds %s: %v %s", args[0], err, msg)
	}
	return out.Bytes(), nil
}

func credArgs(args ...string) []string {
	if os.Getuid() != 0 {
		// An unprivileged user seals with systemd's per-user key
		// (systemd 256 and later).
		args = append([]string{"--user"}, args...)
	}
	return args
}

// key is the vault's key, from the first place that has it.
func (v *Vault) key(ctx context.Context, d *vaultDoc) ([]byte, error) {
	return v.keyWith(ctx, d, AskPassphrase)
}

func (v *Vault) keyWith(ctx context.Context, d *vaultDoc, ask func(string) (string, error)) ([]byte, error) {
	ok := func(k []byte) bool {
		_, err := open(k, d.Check, "check")
		return err == nil
	}
	keysMu.Lock()
	k := keys[v.Path]
	keysMu.Unlock()
	if k != nil && ok(k) {
		return k, nil
	}
	// A systemd service with LoadCredentialEncrypted=afk-vault:... gets
	// the key in its credentials folder.
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		if k, err := os.ReadFile(filepath.Join(dir, CredName)); err == nil && ok(k) {
			v.remember(k)
			return k, nil
		}
	}
	switch d.Seal.Kind {
	case SealSystemd:
		cred := d.Seal.Cred
		if !filepath.IsAbs(cred) {
			cred = filepath.Join(filepath.Dir(v.Path), cred)
		}
		k, err := SystemdCreds(ctx, nil, credArgs("decrypt", "--name="+CredName, cred, "-")...)
		if err != nil {
			return nil, fmt.Errorf("AFK's vault key couldn't be unsealed: %w", err)
		}
		if !ok(k) {
			return nil, errors.New("systemd-creds gave a key that doesn't open AFK's vault")
		}
		v.remember(k)
		return k, nil
	case SealPassphrase:
		if k := kernelKey(v.keyID()); k != nil && ok(k) {
			return k, nil
		}
		if ask != nil {
			p, err := ask("Passphrase for AFK's vault: ")
			if err != nil {
				return nil, err
			}
			k, err := v.fromPassphrase(d, p)
			if err != nil {
				return nil, err
			}
			v.remember(k)
			return k, nil
		}
		return nil, ErrLocked
	}
	return nil, fmt.Errorf("%s: sealed in a way this afk doesn't know (%q)", v.Path, d.Seal.Kind)
}

func (v *Vault) remember(k []byte) {
	keysMu.Lock()
	keys[v.Path] = k
	keysMu.Unlock()
}

// keyID names the vault's key in the kernel keyring.
func (v *Vault) keyID() string {
	sum := sha256.Sum256([]byte(v.Path))
	return "afk-vault:" + hex.EncodeToString(sum[:8])
}

func (v *Vault) fromPassphrase(d *vaultDoc, pass string) ([]byte, error) {
	salt, err := base64.StdEncoding.DecodeString(d.Seal.Salt)
	if err != nil {
		return nil, err
	}
	// A damaged or edited file must not make Argon2 panic or take all
	// memory.
	if d.Seal.Time < 1 || d.Seal.Time > 16 || d.Seal.Mem < 8*1024 || d.Seal.Mem > 1024*1024 || d.Seal.Thr < 1 || d.Seal.Thr > 64 || len(salt) < 16 {
		return nil, fmt.Errorf("%s: its passphrase settings are out of range; the file was changed by something other than afk", v.Path)
	}
	kek := argon2.IDKey([]byte(pass), salt, d.Seal.Time, d.Seal.Mem, d.Seal.Thr, chacha20poly1305.KeySize)
	k, err := open(kek, d.Seal.Key, "key")
	if err != nil {
		return nil, ErrPassphrase
	}
	return k, nil
}

// Init makes the vault, sealed the way kind says. A passphrase vault
// needs pass; it is never stored.
func (v *Vault) Init(ctx context.Context, kind, pass string) error {
	l, err := v.lock(ctx)
	if err != nil {
		return err
	}
	defer l.Release()
	if v.Exists() {
		return fmt.Errorf("%s already exists", v.Path)
	}
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	d := &vaultDoc{Items: map[string]string{}}
	d.Seal.Kind = kind
	switch kind {
	case SealSystemd:
		cred := v.Path + ".key.cred"
		if _, err := SystemdCreds(ctx, key, credArgs("encrypt", "--name="+CredName, "-", cred)...); err != nil {
			return err
		}
		_ = os.Chmod(cred, 0o600)
		d.Seal.Cred = filepath.Base(cred)
	case SealPassphrase:
		if len(pass) < 8 {
			return errors.New("the passphrase is shorter than 8 characters")
		}
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return err
		}
		d.Seal.Salt = base64.StdEncoding.EncodeToString(salt)
		d.Seal.Time, d.Seal.Mem, d.Seal.Thr = argonTime, argonMemory, argonThreads
		kek := argon2.IDKey([]byte(pass), salt, d.Seal.Time, d.Seal.Mem, d.Seal.Thr, chacha20poly1305.KeySize)
		if d.Seal.Key, err = seal(kek, key, "key"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("a vault is sealed by %s or %s, not %q", SealSystemd, SealPassphrase, kind)
	}
	if d.Check, err = seal(key, checkText, "check"); err != nil {
		return err
	}
	if err := v.save(d); err != nil {
		return err
	}
	v.remember(key)
	return nil
}

// Unlock opens a passphrase vault with pass. For more than this process,
// the key goes into the kernel keyring for this user until ttl passes
// (Linux); it reports whether it did.
func (v *Vault) Unlock(pass string, ttl time.Duration) (shared bool, err error) {
	d, err := v.load()
	if err != nil {
		return false, err
	}
	if d.Seal.Kind != SealPassphrase {
		return false, errors.New("this vault is sealed by systemd-creds and needs no unlocking")
	}
	k, err := v.fromPassphrase(d, pass)
	if err != nil {
		return false, err
	}
	v.remember(k)
	if ttl <= 0 {
		return false, nil
	}
	return storeKernelKey(v.keyID(), k, ttl) == nil, nil
}

// OpenForWrite makes sure a passphrase vault can be written to before a
// change takes the store's locks: when it is locked, ask is asked for the
// passphrase (up to three times). It does nothing for a vault that opens
// by itself, or with no vault.
func (v *Vault) OpenForWrite(ctx context.Context, ask func(string) (string, error)) error {
	if !v.Exists() || v.Seal() != SealPassphrase || v.Unlocked(ctx) {
		return nil
	}
	if ask == nil {
		return ErrLocked
	}
	var err error
	for tries := 0; tries < 3; tries++ {
		var p string
		if p, err = ask("Passphrase for AFK's vault: "); err != nil {
			return err
		}
		if _, err = v.Unlock(p, 0); err == nil {
			return nil
		}
	}
	return err
}

// Lock forgets the key: in this process and in the kernel keyring.
func (v *Vault) Lock() {
	keysMu.Lock()
	delete(keys, v.Path)
	keysMu.Unlock()
	dropKernelKey(v.keyID())
}

// Unlocked reports whether AFK can open the vault now without asking.
func (v *Vault) Unlocked(ctx context.Context) bool {
	d, err := v.load()
	if err != nil {
		return false
	}
	_, err = v.keyWith(ctx, d, nil)
	return err == nil
}

// UnlockedFor is how long the kernel keyring keeps the key, when known.
func (v *Vault) UnlockedFor() time.Duration { return kernelKeyTTL(v.keyID()) }

// SystemdCredsWorks reports whether systemd-creds can seal a key here.
func SystemdCredsWorks(ctx context.Context) bool {
	if _, err := exec.LookPath("systemd-creds"); err != nil {
		return false
	}
	dir, err := os.MkdirTemp("", "afk-creds-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	probe := make([]byte, 32)
	_, _ = rand.Read(probe)
	f := filepath.Join(dir, "probe.cred")
	if _, err := SystemdCreds(ctx, probe, credArgs("encrypt", "--name="+CredName, "-", f)...); err != nil {
		return false
	}
	out, err := SystemdCreds(ctx, nil, credArgs("decrypt", "--name="+CredName, f, "-")...)
	return err == nil && bytes.Equal(out, probe)
}
