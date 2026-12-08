# Keys and secrets

AFK needs a few secrets of its own: the key for a model gateway such as LiteLLM, and later a telemetry key. You don't have to put any of them in a `.env` file or your shell profile. Paste a key into AFK and it goes into your operating system's keychain. `config.toml` keeps only a reference to it, `afk:<name>`, and AFK reads the value at the moment it needs it.

## Where the key goes

AFK's secret store is the keychain your system already has:

| System | Where AFK keeps keys |
|---|---|
| Linux, BSD | your keyring, through the Secret Service on D-Bus: GNOME Keyring, KWallet or KeePassXC |
| macOS | the login Keychain (through `/usr/bin/security`; the value goes on its input, never its command line) |
| Windows | the Credential Manager |

Each key is an item under the service `afk`, with the secret's name as its account (`gateway.ai-api`), so you can see and delete AFK's keys in your keyring app too. AFK never falls back to a plain file. A machine with no keychain, such as a server you reach over SSH, uses [AFK's encrypted vault](#on-a-machine-with-no-keychain) instead. A locked keyring with no screen to ask for its password on (an SSH login to a desktop machine) is given 10 seconds before AFK gives up; with a screen, AFK waits up to a minute for you to unlock it. If you answer the prompt after AFK stopped waiting, the change is still made, and `afk secret ls` shows it; nothing else changes AFK's keys until that prompt is answered.

`afk secret where` says where new keys go and why. `secrets.backend` in config.toml (the Config tab's Secrets row) picks: `auto`, the default, uses the keychain when one can be reached and the vault otherwise; `keychain` or `vault` always use that one. A key already stored stays where it is when you change it, and AFK reads it from there; it never moves a key on its own.

## On a machine with no keychain

A server you reach over SSH, the VM that runs `afk serve`, or a container has no keychain. There AFK keeps keys in its own encrypted vault, one file in AFK's state folder (`secrets.vault`, mode 600). Make it once:

```sh
afk secret vault init
```

Each value in it is sealed with XChaCha20-Poly1305 under a random 256-bit key and bound to its name, so a value copied to another name doesn't open. The vault's key is never in the file. It is sealed one of two ways:

| Sealed by | How it opens | Pick it with |
|---|---|---|
| systemd-creds | by itself: systemd seals the key with the TPM2 chip, or the host's own key when there is no TPM2. Copying the files to another machine doesn't open them | the default where `systemd-creds` works (as root, or systemd 256 and later for a user) · `--seal systemd-creds` |
| a passphrase | `afk secret unlock` asks for it and keeps the key in the kernel keyring for this user for 8 hours (`--ttl` changes that; `afk secret lock` closes it sooner), so every afk you run can read keys until then. `afk serve` asks for the passphrase when it starts at a terminal and keeps the vault open while it runs | the default elsewhere · `--seal passphrase` |

The passphrase goes through Argon2id (64 MiB, three passes) and AFK never stores it. A command that needs a key from a locked vault fails and says to run `afk secret unlock`; at a terminal, `afk secret` commands ask for the passphrase instead (a change asks before it starts). A `secrets.backend` that isn't `auto`, `keychain` or `vault`, or a config.toml that can't be read, stops AFK storing new keys until it's fixed, rather than guessing. A container whose seccomp profile blocks the kernel keyring (Docker's default does) can't share an unlock between commands; use systemd-creds there, or start `afk serve` at a terminal.

`afk serve start` runs in the background with no terminal to ask at, so it reads keys only while an `afk secret unlock` lasts, and says so when it starts. `afk secret lock` doesn't close a vault that a running `afk serve` opened with the passphrase; stop it to do that.

For `afk serve` as a system service, with a vault made as root (sealed by systemd-creds with the host's key or TPM2), give the service the sealed key file and systemd hands it over decrypted:

```ini
[Service]
LoadCredentialEncrypted=afk-vault:/home/you/.local/state/afk/secrets.vault.key.cred
```

AFK reads `$CREDENTIALS_DIRECTORY/afk-vault` before anything else. A vault made by an ordinary user is sealed with that user's systemd key (`systemd-creds --user`, systemd 256 and later), which a system service can't open.

The vault protects keys at rest: in backups, on a stolen disk, or in a folder synced elsewhere. Like a keychain, it doesn't protect against something running as you while it is open. Someone who can write to your state folder can't read or forge a value, but could put back an older copy of the file or remove a key from it; AFK doesn't detect that.

Beside the keychain, AFK keeps an index of the names it stored, `secrets.json` (mode 600) in AFK's state folder (`$AFK_STATE_DIR`, else `$XDG_STATE_HOME/afk`, else `~/.local/state/afk`), so `afk secret` can list them. It holds names and dates only, never a value.

## Adding a gateway key

On the Config tab (`afk status`, then `7`):

1. **Add a gateway** takes the address, with a name first if you like: `ai-api https://ai-api.example.org`.
2. The gateway's key row opens next. Paste the key and press enter. The row shows dots while you type, AFK stores the key in your keychain, and the row changes to `afk:gateway.ai-api`.

The key never reaches `config.toml`, the screen or a message. Pasting a new key into the row replaces the stored one. Removing the gateway (`x` twice) deletes the key AFK stored for it too, unless another setting still points at it.

If the key already lives in a secret manager, type where it is instead: `op://Private/litellm/credential`, `keychain:my-item` or `cmd:pass show litellm`. The row shows a reference as you type it. A key pasted after the address on the **Add a gateway** row is drawn as dots and stored the same way.

From the command line:

```sh
afk secret set gateway.ai-api --for gateway.ai-api.key
```

AFK asks for the value without showing it, or reads it from stdin when you pipe it in (`op read op://... | afk secret set gateway.ai-api`). There is no option that takes the value, so AFK never puts it in your shell history or the process list. A value you type into the shell yourself (`echo sk-... | afk secret set ...`) is still recorded by the shell, so paste at the prompt or pipe from a tool that reads the key, as `op read` does. `--for` points the setting at the stored key; without it, set the reference yourself with `afk config set gateway.ai-api.key afk:gateway.ai-api`. `afk config set` refuses a key itself and tells you this command instead.

## Managing stored keys

| Command | What it does |
|---|---|
| `afk secret` or `afk secret ls` | the names AFK stored, where, when they changed and which settings use them; `--json` for scripts. Never a value |
| `afk secret set <name>` | stores a value, replacing one already there |
| `afk secret rotate <name>` | replaces a value AFK already has (refused when it has none) |
| `afk secret rm <name> [--force]` | deletes it. A key a setting or an MCP server (`bearer`) still points at is kept unless you add `--force`, and the message names what uses it |
| `afk secret test <name or reference>` | reads it the way AFK will and says whether that worked, without printing it. Takes any reference: `afk:...`, `op://...`, `env:...` |
| `afk secret import [<setting>]` | moves each key you keep in a variable or a file (`env:`, `file:`) into the keychain and points its setting at `afk:<name>`; then delete the variable from your `.env` or profile |
| `afk secret doctor` | lists every key setting and MCP token: which are still in a plain variable or file, which files others can read, which references don't resolve |

Names are lower-case words joined by dots, after what uses them: `gateway.<name>`, `telemetry.<name>`, `bench.<id>`, `mcp.<server>`, and `hf.token` for your [Hugging Face token](local-models.md#sources).

## Every kind of reference

A gateway's key, a telemetry key and the assist model's gateway key take any of these, and so does a launch plan's `env_ref`, except `env:` (a launch plan copies a variable with `env_from` instead). So does a benchmark source's key (`key` under `[bench.custom.<id>]`, or `afk bench source add --key`), read each time the source is fetched. So does an MCP server's token (`bearer` in `mcp.toml`): AFK reads it when it starts a CLI and sets it in that CLI's environment only, as `AFK_MCP_<NAME>_TOKEN` (see [MCP tokens](mcp.md#tokens)). See [configuration](../reference/configuration.md#secrets) for the details of each.

| Reference | Where the value is |
|---|---|
| `afk:NAME` | AFK's own store, in your keychain |
| `op://vault/item/field` | 1Password, through `op read` (signed in through the app, a service account or Connect, see below) |
| `vault://mount/path#field` | HashiCorp Vault or OpenBao, a KV version 2 secret (see below) |
| `keychain:NAME` | a keychain item you made yourself (`security` on macOS, `secret-tool` on Linux) |
| `cmd:program args` | what a command prints, such as `pass` or `sops` |
| `env:NAME` | an environment variable, for CI and containers that inject secrets that way |
| `file:/path` | a file only you can read, such as a mounted Kubernetes or Docker secret |

## HashiCorp Vault and OpenBao

`vault://secret/ai/gateway#key` reads the field `key` of the KV version 2 secret at `ai/gateway` under the mount `secret`. AFK reads it over Vault's HTTP API when the key is used, so it needs no `vault` program. Tell AFK where the server is and how to sign in, on the Config tab's Secrets rows or in `[secrets.vault]`:

```toml
[secrets.vault]
addr = "https://vault.example:8200"
auth = "approle"            # token (the default), approle or kubernetes
role = "<role_id>"          # the AppRole's role_id, or the Kubernetes role
key = "afk:vault"           # the token, or the AppRole secret_id
```

| `auth` | How AFK signs in |
|---|---|
| `token` | with the token `key` names; with no `key`, `VAULT_TOKEN`, then `~/.vault-token` (what `vault login` leaves) |
| `approle` | with `role` as the role_id and the secret_id from `key` |
| `kubernetes` | with the pod's service account token and `role` |

Store the token or secret_id with `afk secret set vault --for secrets.vault.key`, or paste it into the Vault token row; it can't be a `vault://` or `op://` reference. A token AFK gets by signing in is kept in memory only, until shortly before its lease ends, and AFK signs in again when the secret_id or JWT changes or a read is refused. AFK doesn't follow redirects (they would carry the token to another host), so point `addr` at the active node or a load balancer, and use `https://` anywhere but localhost. `addr`, `namespace` and `ca_cert` fall back to `VAULT_ADDR`, `VAULT_NAMESPACE` and `VAULT_CACERT`, and `mount` names the sign-in method's mount when it isn't at `approle` or `kubernetes`. Errors give Vault's status and its own message, never a token or a value.

## 1Password on a server

`op://` references run `op read`, signed in through the 1Password app by default. A server with no app can use a service account or a Connect server instead (`[secrets.onepassword]`, or the 1Password rows on the Config tab):

```toml
[secrets.onepassword]
auth = "service-account"    # app (the default), service-account or connect
key = "afk:onepassword"     # the service account's or Connect's token
# connect_host = "http://op-connect:8080"   # for auth = "connect"
```

Store the token with `afk secret set onepassword --for secrets.onepassword.key`; it can't be an `op://` or `vault://` reference. AFK sets it as `OP_SERVICE_ACCOUNT_TOKEN` (or `OP_CONNECT_HOST` and `OP_CONNECT_TOKEN`) in the environment of that one `op read`, never in AFK's own environment or a CLI's. With no `key`, a service account uses `OP_SERVICE_ACCOUNT_TOKEN` if it is already set.

## What this protects against

Keys stay out of dotfiles, `.env` files a repository might commit, backups and synced folders, screenshots of your config, the process list and AFK's own logs. The CLIs AFK starts don't get AFK's keys in their environment, except the one key a gateway launch needs.

It doesn't protect against a program running as you while your keyring is unlocked: anything that can run as you can ask the keyring as you. No local store can stop that. An agent CLI in yolo mode runs as you too, so treat what it can reach accordingly.

When a headless run prints a key AFK read and handed it (a gateway key, an MCP token kept in AFK's store or behind any reference AFK resolves), AFK hides the value as `[afk: secret hidden]` before the output reaches the answer, the run record, an `afk serve` reply or stream, a background log or a hook. That includes a key streamed a few characters at a time: AFK holds back the end of streamed text until it can tell it isn't the start of a key. A value shorter than 8 characters is left as it is, since hiding it would hide ordinary words, and a variable the CLI simply inherits from your own environment (`env:`) isn't one AFK handed it. An interactive session's screen is the CLI's own, so AFK can't change what it shows.

AFK's own API keys for [`afk serve`](serve.md) are a different thing: AFK keeps only a hash of each and never needs the key back. If you want to see one again later, make it with `afk keys add <name> --keep` (or press `k` on the API tab while the new key is shown): a copy goes into this store as `serve.<name>`, `afk keys show <name> --reveal` prints it, rotating updates it, and `afk keys set <name> --no-keep` or deleting the key removes it.

AFK doesn't sign in to MCP servers with OAuth itself. A CLI that does (Claude Code's `/mcp`, Codex's `codex mcp login`) keeps those tokens in its own store, so there is nothing for AFK to hold.
