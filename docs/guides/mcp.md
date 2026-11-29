# MCP servers

AFK keeps one list of MCP servers and writes each into every agent CLI you have installed, in that CLI's own format. Add a server once, run `afk mcp sync`, and Claude Code, Codex, OpenCode, Gemini CLI and Copilot CLI all have it.

## The list: `mcp.toml`

`~/.config/afk/mcp.toml` (`afk mcp edit` opens it, with a commented template the first time):

```toml
[[server]]
name = "github"
url = "https://api.githubcopilot.com/mcp/"
bearer = "env:GITHUB_MCP_TOKEN"     # the variable that holds the token

[[server]]
name = "tools"
via = "homelab"                     # a [gateway.homelab] in config.toml

[[server]]
name = "playwright"
command = ["npx", "@playwright/mcp@latest"]
env = ["PLAYWRIGHT_BROWSERS_PATH"]  # passed through by name
harnesses = ["claude", "codex"]     # default: all
```

| Key | Meaning |
|---|---|
| `name` | lowercase letters, digits, `-` and `_`; the entry's name in every CLI |
| `url` | an HTTP (streamable) server |
| `command` | a stdio server: the program and its arguments |
| `via` | `http`, `stdio`, or a gateway's name in `config.toml`. Through a gateway, the server's URL is the gateway's MCP endpoint (`mcp = "..."` in `[gateway.<name>]`, default `/mcp` on the gateway's host); `path = "/mcp/github"` picks another path on that host |
| `bearer` | `env:NAME`, the variable holding an HTTP server's token, or `op://vault/item/field`, a 1Password reference [AFK's bridge reads](#tokens-from-1password) |
| `op_account` | with an `op://` bearer: the 1Password account to read it from (`op read --account`), when you have more than one |
| `token_idle` | with an `op://` bearer: how long the token stays in memory after its last use (default `4h`, `1m` to `168h`) |
| `env` | names of variables a stdio server needs |
| `harnesses` | `"all"` (the default) or a list of CLI names |
| `[defaults] via` | the `via` for servers that set neither `url`, `command` nor `via` |

**Tokens never pass through AFK's files.** `mcp.toml` holds variable names or 1Password references, never values. Each CLI is told to read the variable in its own syntax: `${NAME}` for Claude Code, `bearer_token_env_var` and `env_vars` for Codex, `{env:NAME}` for OpenCode and `$NAME` for Gemini CLI. AFK doesn't know such a syntax for Copilot CLI, so a server with a token variable or `env` shows as not supported there (`–`) rather than being written with a secret. A server with an `op://` token works in every CLI, Copilot CLI included, since each runs AFK's bridge instead.

## Where each CLI's entry goes

| CLI | File | Format |
|---|---|---|
| Claude Code | `$CLAUDE_CONFIG_DIR/.claude.json`, else `~/.claude.json` (user scope) | `mcpServers` |
| Codex | `$CODEX_HOME/config.toml`, else `~/.codex/config.toml` | `[mcp_servers.<name>]` in a marked section |
| OpenCode | `~/.config/opencode/opencode.json` | `mcp` |
| Gemini CLI | `~/.gemini/settings.json` | `mcpServers` |
| Copilot CLI | `~/.copilot/mcp-config.json` | `mcpServers` |
| Grok CLI, Antigravity, pi | not supported (`–`) | |

Claude Code's format was checked with `claude mcp add` and `claude mcp get` (2.1.332). The others come from each CLI's documentation; if yours differs, [override its manifest](../reference/harness-manifests.md#mcp).

JSON files keep every other key, in order; only the servers object changes. Codex's `config.toml` is never rewritten: AFK's servers live in one section between two marker comments at the end, and only that section changes, so your comments and layout stay. A symlinked config file (dotfiles) stays a symlink.

## Commands

```text
afk mcp [status] [--json]             each server in each CLI; changes nothing
afk mcp sync [--dry-run] [--json]     write new and changed servers into the CLIs
afk mcp test <server> [--json]        connect and list its tools (tools/list)
afk mcp add <server> <where...>       add a server to mcp.toml (see below)
afk mcp bridge <server>               what a CLI runs for a server with an op:// token
afk mcp import [--all|<server>...]    list servers you added to a CLI yourself, or add them to mcp.toml
afk mcp keep <server> <cli>           leave a CLI's edited entry as its own
afk mcp restore <server> <cli>        write AFK's entry back over a CLI's edit
afk mcp enable|disable <server> <cli> turn a server on or off for one CLI
afk mcp scope <server> project|global add a server from .mcp.json for this project or every project
afk mcp edit                          open mcp.toml in your editor
afk mcp path                          print where mcp.toml is
afk mcp serve [--mode …] [--from …]   AFK itself as an MCP server (see AFK inside your CLI)
```

`test` reads the token from its variable and sends it only to that server. Its result (up or down, how many tools) is kept for the MCP tab.

`add` takes the same line as `a` in the [MCP tab](#the-mcp-tab): the server's name, then an address with the variable holding its token or its `op://` reference, a command, or `via:<gateway>`. Everything after the name belongs to the server, so a command keeps its own flags:

`afk mcp add <server> -- <command>` works too, as `claude mcp add` takes it. To give every CLI AFK itself, see [AFK inside your CLI](mcp-serve.md): `afk mcp add afk -- afk mcp serve`.

```sh
afk mcp add open-connector https://connector.example/mcp env:CONNECTOR_TOKEN
afk mcp add playwright npx -y @playwright/mcp@latest
afk mcp add tools via:work
```

The same checks apply as in the tab, and a refused line leaves `mcp.toml` alone. AFK refuses a token after an address, a password in it, and a query string or `#fragment` (either may hold a key). It can't tell a token passed to a command as an argument, so give a command its secrets with `env` in `mcp.toml` instead. Either way, type the variable's name, never the token: your shell saves the line in its history. Then `afk mcp sync` writes the server into your CLIs.

### Tokens from 1Password

Give a server `bearer = "op://..."` and the token stays out of every CLI's config and environment:

```toml
[[server]]
name = "open-connector"
url = "https://connector.example/mcp"
bearer = "op://Private/connector/credential"
op_account = "my.1password.com"   # only with more than one account
```

or `afk mcp add open-connector https://connector.example/mcp op://Private/connector/credential account:my.1password.com`. The server's address must be `https://` (plain `http://` only on this machine, such as `localhost`), and the bridge never follows a redirect, so the token goes to that address alone. A vault or item name may hold spaces (`op://Private/My Item/credential`).

`afk mcp sync` writes the server into each CLI as a command, `afk mcp bridge open-connector`, which the CLI starts on its own. The bridge is a small local MCP server. It passes every call on to the real server with the token added, and reads that token itself:

- **From memory first.** On Linux the token is kept in the kernel keyring, which is in memory only, never on disk, and readable by your user's processes alone. That includes an agent's own shell: while the token is cached, a command run as you could read it with `keyctl`, as it could have read the variable before. Where the keyring can't time and remove its entries (some services and sandboxes), the bridge keeps the token in its own memory instead. Every CLI and session shares that one copy. It expires once it goes unused for `token_idle` (4 hours by default). Each use starts the clock again.
- **From 1Password when it isn't there,** with `op read`. That is the one time you see a 1Password prompt. Bridges that start together (several CLIs, or a CLI with several sessions) wait for one read under a lock, so one approval covers them all. On Linux and macOS the lock is a file lock (in `/run/user/<uid>/afk/` on Linux), which the system lets go when a bridge exits however it exits, so a CLI closed mid-prompt never leaves the others waiting. On Windows it is a lock folder, which a killed bridge leaves behind for up to five minutes. A CLI that stops the bridge also stops any 1Password read it had in flight. Codex starts a server with only a few variables, so AFK's Codex entry passes the desktop session's (`XDG_RUNTIME_DIR`, `DBUS_SESSION_BUS_ADDRESS`, `WAYLAND_DISPLAY`, `DISPLAY`) for `op` to reach the 1Password app, and the bridge fills in the first two itself where a CLI leaves them out. A read that failed (a dismissed prompt) is reused for 30 seconds so the prompt doesn't come straight back.
- **When 1Password is locked or signed out,** the CLI still gets the server. Until the token comes, it offers one tool, `unlock`, and each call says what 1Password needs (unlock it, sign in, or turn on the desktop app's CLI integration). Unlock or sign in, then call `unlock`: the bridge reads the token and tells the CLI its tools have changed, so you don't need to restart anything. A prompt that is still on screen when the CLI stops waiting carries on, and the tools appear once you approve it. While it waits like this, the bridge offers tools only: a server's resources and prompts show up after the CLI next starts it.
- **When the token expires while the CLI is running,** the next call asks 1Password again and waits up to two minutes for you to approve. If you don't, that call fails with what 1Password needs, and the next tool call asks again.
- **When the server turns the token away** (HTTP 401, say after a rotation), the bridge drops it, reads it from 1Password once more and tries again.

The bridge needs the 1Password CLI (`op`) and the desktop app with Settings → Developer → Integrate with 1Password CLI turned on. It leaves out `OP_SERVICE_ACCOUNT_TOKEN` and `OP_CONNECT_*`, so `op` asks the desktop app. Its log goes to the CLI's MCP log and never holds the token. Off Linux there is no shared keyring: each bridge keeps its own copy in memory, so each CLI session asks 1Password once.

`afk mcp test` reads the token the same way.

### Tokens from a variable

With `bearer = "env:NAME"`, each CLI reads the token from its own environment when it starts, so the variable has to be set in the shell that launches it. Until it is set, a CLI connects without the token and the server turns it away (Claude Code shows a 401 in `/mcp`). `afk mcp test` needs the variable the same way.

## Tool calls and permission modes

A CLI asks before calling most MCP tools, and a turn AFK runs in its own screen (or with `-p`) can't stop to ask you. How each CLI handles that:

- **Codex:** in `ask` and `auto`, AFK hands those calls to Codex's own automatic reviewer, so they run unless it refuses them; in `read-only` only tools their server marks read-only run. See [MCP tool calls in Codex](permissions.md#mcp-tool-calls-in-codex).
- **Claude Code:** a one-shot run turns MCP calls away in `ask` and `edits` ("you haven't granted it yet"). In `read-only` it turns them away too, except tools marked read-only, which go to its own classifier as every call does in `auto`. Use `auto`, or `ctrl+o` to work in Claude Code's own screen and approve calls there.

## Importing servers you already have

`afk mcp import` lists the servers in your CLIs' own MCP configs that `mcp.toml` doesn't have yet: ones you added to Claude Code, Codex, OpenCode or another CLI by hand. `--all` adds every one it can to `mcp.toml`, and naming servers adds just those. Only `mcp.toml` changes, and your CLIs' files stay as they are.

AFK copies names, never values. A token passed as a variable (`Bearer ${GH_TOKEN}`, `bearer_token_env_var = "GH_TOKEN"`, `{env:GH_TOKEN}`) becomes `bearer = "env:GH_TOKEN"`. An env variable written into the file with its value is imported by name only, and the listing says so; export it in your shell for the CLIs AFK writes it to. AFK doesn't import an SSE server, a URL with a query string (it may hold a key) or a header other than a bearer token, and the listing says why.

After an import, `afk mcp sync` gives the server to your other CLIs. A CLI whose entry is the one AFK would write is taken on as AFK's. One that differs (a value in it, other arguments) stays yours and is left alone.

## A project's own servers: `.mcp.json`

A repository can keep its own servers in `.mcp.json`, in the `mcpServers` format. Claude Code and Copilot CLI read that file themselves. For the others, AFK copies each server into the CLI's project file, per its documentation:

| CLI | Project file |
| --- | --- |
| Codex | `.codex/config.toml` (Codex reads it in trusted projects only) |
| Gemini CLI | `.gemini/settings.json` |
| OpenCode | `opencode.json` |

AFK asks before it copies a project server anywhere. You have two choices:

- **This project only** (`p`): AFK writes the server into those project files, in this repository only. A file AFK creates is listed in `.git/info/exclude`, so git never sees it.
- **Every project** (`g`): AFK adds the server to `mcp.toml`. From then on it is synced into every CLI's own config like any other server, and AFK removes its project copies.

`afk mcp sync` asks in a terminal, and Enter leaves a server for later. `afk mcp scope <server> project|global` answers without a prompt. `afk mcp status` shows the project's servers under the others. Add `--project` to `keep`, `restore`, `enable` or `disable` to act on a project server's copies rather than on `mcp.toml`'s.

Some servers are never copied:

- **A project file that is committed to the repository.** AFK won't edit a file your team shares, so that CLI gets no copies.
- **A project file whose path leads out of the repository through a symlink.** AFK only writes inside the repository.
- **A server whose `env` or headers hold values.** AFK copies only variable references: `"env": {"DB_URL": "${DB_URL}"}`, and `"Authorization": "Bearer ${TOKEN}"` for an HTTP server. A server with any other value is skipped, and `status` says why without showing the value. An HTTP server's url must be a plain `http(s)://host/...` with no user or password in it.
- **SSE servers.** AFK copies only stdio and streamable HTTP servers.

A server added for every project never overwrites a different server with the same name in `mcp.toml`; AFK tells you to rename one.

## What a sync will and won't do

- It **adds** a server to each CLI it's for, and **updates** an entry AFK wrote when `mcp.toml` changed.
- It **removes** AFK's entry when the server left `mcp.toml` or was turned off for that CLI.
- It **adopts** an identical entry you added by hand (except in Codex, where AFK only manages its own section).
- It **never touches an entry of your own** with the same name (a conflict, `!`).
- It **never overwrites an edit made in a CLI** (drift, `↻`): `restore` writes AFK's entry back, and `keep` leaves the edited one as yours (AFK stops managing it).
- It leaves a file it can't parse alone (`?`), and says why.

Every change runs under a lock. A file is backed up under `~/.config/afk/state/backups/mcp/<time>/<cli>/` first, written beside the old one and renamed into place, then read back to check each entry. If anything fails, every file already written is put back. AFK records what it wrote in `~/.config/afk/state/mcp.json`.

A CLI that is running may rewrite its own config (Claude Code does). Sync while the CLIs are idle; if a CLI overwrote AFK's entry, the next status shows it as drift.

## The MCP tab

Press `5` in the [control panel](control-panel.md) (or `/mcp` in the composer): one row per server with how it's reached, its tool count and health from the last test, and a column per CLI under its logo with the same marks as the [Skills tab](skills.md#the-skills-tab), plus `✗` for a file AFK can't read.

Servers found in your CLIs' own configs that `mcp.toml` doesn't have are listed in a box at the top, with the CLIs that have each and what an import would leave out. `i` imports all the ones it can, the same as `afk mcp import --all`.

A box under the list shows the selected server: its URL or command, the variable holding its token and the env names it gets, its last test (with the error when it failed), and what the selected CLI has of it and in which file. When the server was edited in a CLI, the box shows that edit instead.

`a` adds a server without leaving the tab. Type one line, a name and where the server is:

| You type | AFK writes |
|---|---|
| `github https://api.example/mcp env:GITHUB_MCP_TOKEN` | an HTTP server; the last part names the variable holding its token (leave it out when there is none) |
| `conn https://c.example/mcp op://Private/conn/credential account:my.1password.com` | an HTTP server whose token [the bridge reads from 1Password](#tokens-from-1password); `account:` is optional |
| `playwright npx @playwright/mcp@latest` | a command AFK's CLIs run |
| `tools via:work` | a server reached through your `[gateway.work]` |

The line is checked against the whole of `mcp.toml` before anything is written. A token itself, a password or query string in the address, a name already in use or a gateway you don't have is refused and the file is left alone. Then `s` adds the server to your CLIs and `t` tests it.

`↑` `↓` pick a server and `←` `→` a CLI. `space` turns it on or off for that CLI, `s` syncs, `t` tests the server, `↵` connects and lists its tools with their descriptions (`↑` `↓` scroll, `esc` goes back; it counts as a test), and `e` opens `mcp.toml` in your editor. When an entry has drifted, a box names it: `k` keeps the CLI's entry and `c` restores AFK's.

The repository's `.mcp.json` servers are listed below the others, marked `project`. A server waiting for an answer shows `◆`, and `space` asks: `p` for this project, `g` for every project, `esc` for later.
