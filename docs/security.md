# Security and privacy

AFK sits between you and agent CLIs that hold your plan logins, so it is built to read as little as it needs and never to hand a login to anyone else.

## Your CLIs, your choice

AFK doesn't decide which CLI you may use with which login; whether a setup suits a provider's terms is between you and the provider. AFK no longer detects which vendor plan OpenCode or Pi is signed in to, because that is written only inside their credential files, which AFK never opens. So they are not mapped to vendor plans automatically: OpenCode is routed on its own free models, and Pi isn't matched to a plan pool.

## Credential safety

These hold for every route, pinned or not, and are checked again when a launch plan is built:

- **A plan login never goes through a gateway.** A gateway route runs `claude` with the gateway's own key, from a separate config directory, with every Claude and Anthropic variable unset, so your plan login isn't loaded or sent.
- **A CLI doesn't get your gateway key in its environment.** AFK removes `AFK_GATEWAY_KEY`, the variable `AFK_GATEWAY_KEY_ENV` names and each gateway's and benchmark source's `key = "env:NAME"` variable from the environment of every CLI it starts, so a command the agent runs can't read a key that works on every model behind your gateway. A benchmark source's variable stays when an MCP server that AFK synced into that CLI reads the same variable; a gateway key goes even then. A gateway launch still gets its key, as `ANTHROPIC_AUTH_TOKEN`. A vendor's own variables (`OPENAI_API_KEY` and the like) are left alone: the CLI may need them. Set `AFK_KEEP_SECRETS=1` to turn this off, for example when a CLI calls `afk` itself and needs to launch gateway routes.
- **The gateway key comes from a plain variable that is not a vendor credential**, so AFK never picks up a plan token from a vendor's own variables. The check is on the variable's name: put only a gateway-issued key in it.
- **A CLI AFK runs headless doesn't get your terminal tab's identity.** A terminal that watches its agents through hooks, such as Orca, marks each tab with a few variables (`ORCA_PANE_KEY`, `ORCA_AGENT_PANE`, `ORCA_AGENT_LAUNCH_TOKEN`, `ORCA_AGENT_HOOK_*`). AFK removes them before a headless run, and before it asks a CLI for its plan, models or usage, so the CLI's hooks can't report into AFK's tab as that CLI. A CLI you are handed to keeps them. See [AFK's state on your terminal tab](guides/terminal-status.md).
- **A key AFK hands a CLI doesn't come back out in its output.** When a headless run prints the gateway key or an MCP token that AFK resolved and gave it (`env_ref` and `env_from` targets, 8 characters or longer), AFK replaces the value, and its JSON-escaped spellings, with `[afk: secret hidden]` before the output goes anywhere: the answer, run records, `afk serve` replies and streams, background logs, hooks. A key split across streamed text lines is caught too (AFK holds back the end of the text until it can tell), and so is the start of one cut off where AFK stops keeping output. A variable the CLI inherits from your own environment isn't covered. An interactive session draws on your terminal directly, so its screen isn't filtered.
- **The gateway address comes from you**, never from a repository: the environment or your own `config.toml` (or the older `router.json`). A repository you clone can't send your gateway key to its own server. Its `.afk/config.json` can set only `route.prefer`, `route.prefer_free`, [route rules](guides/routing.md#route-rules) that narrow routing and a stricter `permissions.default`; a gateway, a key, metered models, free reviewers, security models, an install, telemetry or a looser mode is ignored with a warning naming the key, including in the older `router` block and for a project you trust. A project's rules can move its work among the routes you already allow (away from a free tier, or to one CLI only) and can leave it with no route; they can't bring in a route. The route card names each rule that applied, and `afk rules` lists them with where they came from.
- **The gateway key goes only to a gateway address you configured.** A route that names another address is refused, whichever variable holds the key. A gateway on plain `http://` to what looks like a public host gets a warning, not a block. AFK judges that from the address as written and doesn't look the name up, so a bare name such as `gateway` never warns, even if it points somewhere public.
- **Gateway addresses in run records and messages are trimmed** to scheme, host and path: user info, the query string and the fragment are dropped, since some gateways take a key there.
- **Secrets in config are references** (`afk:NAME`, `op://`, `vault://`, `keychain:`, `cmd:`, `env:NAME`, `file:`), never values. A `vault://` read signs in to Vault with a token or secret_id from AFK's store and keeps any token it gets in memory only; a 1Password service account or Connect token goes into the environment of that one `op read`. A value that isn't one is refused without being repeated, and AFK resolves a reference only when the secret is used, never writing or printing it.
- **A key you paste into AFK goes to your OS keychain.** A key row on the Config tab stores the value in the Secret Service (Linux), the Keychain (macOS) or the Credential Manager (Windows), under the service `afk`, and writes only `afk:<name>` to `config.toml`. `afk secret set` stores it the same way and writes the reference to a setting only with `--for <setting>`. The input shows dots, `afk secret set` reads without echo or from stdin and takes no value as an option, and nothing falls back to a plain file. On a machine with no keychain, keys go to AFK's encrypted vault (the file `secrets.vault` in AFK's state folder, mode 600; not the `[secrets.vault]` settings for a Vault server): each value sealed with XChaCha20-Poly1305 and bound to its name, the vault's key sealed by systemd-creds (TPM2 or the host's key) or by a passphrase through Argon2id that AFK never stores. An unlocked passphrase vault's key lives only in memory: the kernel keyring for your user until `--ttl` passes, or the `afk serve` process. `secrets.json` in AFK's state folder (`~/.local/state/afk` unless `AFK_STATE_DIR` or `XDG_STATE_HOME` moves it) lists the names AFK stored, never a value. See [keys and secrets](guides/secrets.md). `afk config migrate` won't copy a gateway address that carries user info.

## A repository's own CLI settings

Most agent CLIs load settings from the directory they run in: hooks, permission rules, environment variables, MCP servers. Started in a terminal they ask whether you trust the folder first. Started one-shot (`afk -p`), or with no terminal, they don't ask: Claude Code, for one, runs a project's hooks straight away.

So for a one-shot run, or one without a terminal, outside a [trusted repository](guides/permissions.md):

- **Claude Code** is started with `--setting-sources user`, so it loads `~/.claude` and nothing from the directory. Its hooks, permission rules and environment don't apply.
- **Codex** needs nothing: it reads a project's config only for a project you trusted in Codex. That was checked on Codex 0.172.0; on an older Codex, set `project_config = "unknown"` in a [manifest override](reference/harness-manifests.md) to get AFK's note back.
- **OpenCode, Grok, Antigravity and Pi** have no flag AFK knows for this, so AFK starts them and says it couldn't keep the directory's settings out.

AFK prints one line on stderr for Claude Code and for the CLIs without such a flag, and the launch plan carries it as `config_note`. Codex gets no line. `afk trust add <repo>` lets Claude Code and those other CLIs load a repository's own settings in these runs, as well as allowing yolo there. It doesn't change Codex, which goes by the projects you trusted in Codex itself. Instruction files such as `CLAUDE.md` and `AGENTS.md` are still read: they are text for the model, not settings.

## AFK never opens a credential file, with one exception you turn on

AFK checks that each CLI's login file **exists and is larger than 4 bytes** (bigger than the empty `{}` a CLI can leave behind when you sign out), and when it last changed. A smaller file counts as signed out. It never opens one, so no token is ever read, sent, stored or printed. That includes Claude's `~/.claude/.credentials.json`, Codex's `auth.json`, and the login files of Grok, Pi, Devin, Gemini, Kimi and Qwen. Where a CLI has a sign-in status command of its own, AFK runs it ahead of the file check. Most answer with their exit code and their output is dropped unread. Cursor, Devin, OpenCode, Grok and Antigravity exit 0 either way, so for them AFK looks for one JSON field or a few known words, then drops the output. For Copilot, which can run on the GitHub CLI's login, AFK runs `gh auth status` and reads only its exit code. Commands that print secrets, such as `opencode auth export` or `pi auth print-api-key`, are never run. For Qwen, which has no status command, AFK reads the one field of `~/.qwen/settings.json` that names its auth type and keeps nothing else from that file ([how each CLI is checked](guides/harnesses.md#how-each-cli-is-checked)). To tell whether Codex uses the ChatGPT plan or an API key, AFK runs Codex's own `codex login status` and looks only for those words.

### The vendor usage lookup

The one exception is the vendor usage lookup, which is off unless you turn it on for a CLI (`harness.<name>.vendor_usage = true` in `config.toml`, or the Config tab). It exists for Claude Code and Grok, which can't print plan usage outside a run.

With it on for a CLI, AFK:

- reads that CLI's login file (`~/.claude/.credentials.json`, `~/.grok/auth.json`) and takes the access token, the expiry and, for Grok, the user id. The refresh token is never read into a request;
- sends one `GET` with the token to the vendor's own usage address (`https://api.anthropic.com/api/oauth/usage`, `https://cli-chat-proxy.grok.com/v1/billing`), follows no redirect, and reads at most 1 MB back;
- keeps only the usage figures, the plan name and extra usage. The token is never written, cached, logged or put in an error message;
- never refreshes or rewrites the login. An expired or refused one is left for the CLI to renew.

A repository's `.afk/config.json` can't turn it on. These addresses are the ones each CLI's own usage screen calls; they are not a published API, so a vendor can change them, and a vendor's terms may not allow another tool to use its CLI's login. AFK says this before you turn the lookup on and leaves the choice to you.

## `afk serve` and API keys

[`afk serve`](guides/serve.md) is off until you run it, and listens on this machine only until you set `serve.listen`.

- Every call needs an AFK key. AFK stores a SHA-256 hash of each key (in `~/.local/state/afk/keys.json`, mode 600) and shows the key once; a key is 256 random bits and is compared in constant time.
- By default a call can only answer: the CLI runs in an empty folder that is deleted afterwards, with its tools, MCP servers, skills and hooks switched off, so it can't read your files by any path. The CLI's own global instructions (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md`) may still be part of its prompt. Only CLIs AFK can run that way (Claude Code and Codex) take such a call. A key reaches a folder of yours only if you give it one with `--dir`, and a call there can read whatever its mode allows. When that folder is in a git checkout and the mode edits, the call edits a [worktree](guides/worktrees.md) of its own on the branch `afk/<run>`, not your working copy, until you apply its changes. That keeps its changes apart. It doesn't stop the CLI from reading or writing elsewhere: a worktree is not a sandbox.
- A CLI's own sign-in answers calls only while `serve.plan_runs` is on. AFK still never reads or forwards that sign-in: it starts the CLI, and the CLI uses its own login as it always does.
- Every key has rate limits from the start. They are a guard against accidents, yours to change.
- The API is plain HTTP. Beyond this machine, use a private network or a TLS proxy; `afk serve` warns when it starts on such an address.
- Calls are logged by key name, model, route and status. Prompts and answers are never logged or stored.
- A call with tools runs its CLI with the CLI's own tools off, offered only the caller's, which AFK never runs: a call the model makes goes back to the caller. The tools and the model's calls are written to a private temporary folder while the run lasts, and removed with it.
- A model name from a caller is checked before it becomes a command argument, and a prompt can never be read as an option.

[`afk mcp serve`](guides/mcp-serve.md) runs only when a CLI of yours starts it, and talks only to that CLI, over stdin and stdout. Its runs use your CLIs' own sign-ins, read-only in its folder unless you registered it with another `--mode`, and within the rate limits on its command line. A run it starts never goes back to the CLI that asked, and another `afk mcp serve` inside that run hands nothing on. A call that came through `afk serve` gets nothing from it, so a caller of `afk serve` can't reach your plans that way. AFK tells both cases from the environment it gives each run, and from the processes above it, since some CLIs (Codex) drop most of the environment. When it can't read those processes, runs are refused. On Windows that includes being inside any `afk`.

[`afk acp`](guides/acp.md) runs only when an editor of yours starts it, and talks only to that editor, over stdin and stdout. Its turns use your CLIs' own sign-ins, in the session's folder, in the session's mode (at most the `--mode` it was registered with, `edits` by default), and within the rate limits on its command line. It refuses a session at the root of the disk, and runs nothing for a call through `afk serve` or from inside a run `afk mcp serve` started, found the same way.

## `afk host` and the web UI

[`afk host`](guides/host.md) offers AFK's local API on a socket only you can open (mode 600, in a folder only you can open). The [web UI](guides/web.md) is off until you turn it on, and then listens on a loopback address only: AFK refuses any other `web.listen`.

- A browser signs in only with a one-time link that only you can ask the host for, over the socket. A link is 256 random bits, works once, and runs out after 2 minutes. Links that don't work lock nothing, so no other program on the computer can keep you from signing in.
- The session cookie is `HttpOnly` and `SameSite=Strict` and lasts 30 days. The host keeps a hash of each session, never the session (`web-sessions.json`, mode 600). `afk web signout` ends them all.
- Every change needs the page's own token (`X-AFK-CSRF`) and the page's own `Origin`. The `Host` header must be the listener's own, so a page that rebinds a DNS name to 127.0.0.1 gets nowhere. The page runs under a strict content security policy and loads nothing from elsewhere. A request a page elsewhere starts (`Sec-Fetch-Site` other than `same-origin`) gets nothing, even a read. Each signed-in browser has its own rate limit, apart from requests without a session, so another program can't use up yours.
- `web.control` sets what a browser may do (`look`, `manage`, `manage+start-runs`). At every level the web UI leaves to the TUI what costs money, widens access or runs code: metered routes, the web UI's own settings, making or rotating keys (revoking one is allowed at `manage`), secrets, gateways, hooks, packs, permissions, trust, new API keys, MCP server commands, switching a server or skill on, and auto or yolo runs. It never shows a secret, a command that fetches one (`cmd:`), a hook's command, an MCP server's address or command, or the variables passed to it. Syncing from the web UI is refused while the sync would switch a server or skill on.
- A browser keeps its session in a cookie, and browsers send a cookie to every port of a host. So another server you run on 127.0.0.1 gets the cookie whenever your browser visits it. Don't run servers you don't trust on this computer's loopback ports while signed in, or sign out with `afk web signout` first.
- Every change through the socket or a browser is written to `audit.ndjson`, with who made it.

## What AFK reads

| What | Why | How much |
|---|---|---|
| Each CLI's login file | to show whether it looks signed in, and to clear a sign-in signal after a new login | whether it exists, its size and its modification time; never its contents |
| A CLI's login file, only with its vendor usage lookup on | to ask the vendor for plan usage | the access token, its expiry and (Grok) the user id, for one request; nothing is kept |
| `agy -p /usage --output-format json` | Antigravity's plan usage | the groups and windows; a local command that runs no turn |
| `claude -p --input-format stream-json` with a `list_models` control request | the models your Claude plan has | the model names; no message is sent, so no turn runs |
| `codex login status` | whether Codex uses the ChatGPT plan or an API key | only the words "ChatGPT" or "API key"; the rest of the answer is dropped |
| `ANTHROPIC_API_KEY`, `CODEX_API_KEY`, `XAI_API_KEY` | whether a CLI [runs on an API key](guides/pools.md#a-cli-on-an-api-key) in place of its plan | whether the variable is set; the value is never read further, kept or printed |
| Codex's session files | its rate-limit figures | the last line that mentions `rate_limits` in recent rollout files |
| Claude's output in `afk -p` runs | its plan usage | the `rate_limit_event`'s utilization, status and reset times; the answer is read as before |
| Session folders of each CLI | recent activity per pool | file names and modification times, not contents |
| `<cli> --version` | whether a CLI is installed and working | the version text, capped at 4 KiB |
| `~/.config/afk/config.toml` | your settings | the whole file; secrets in it are only references |
| Your OS keychain, service `afk` | a key stored with `afk secret set` or pasted into a key row | the one item an `afk:` reference names, at the moment it is used; kept in memory only |
| `~/.local/state/afk/secrets.vault` | keys stored on a machine with no keychain, sealed | the one value an `afk:` reference names, at the moment it is used, once the vault's key is available; kept in memory only |
| The instruction files at your project's root (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md` and the other names a CLI reads) | whether the project's [instructions](guides/instructions.md) reach each CLI | whether each exists, whether AFK wrote it, and whether it includes `AGENTS.md`; nothing from them is kept or sent anywhere |
| `~/.local/state/afk/install` (under `$XDG_STATE_HOME` when that is set to a full path) | whether the install script put this `afk` in place, so `afk update` may replace it | the path on its second line and the SHA-256 on its third, which AFK compares with the file's own. With no home directory AFK reads no receipt |
| A [pack](guides/packs.md) you installed, under `~/.local/share/afk/packs/` | its route rules and leaderboards | `afk-pack.toml`, `rules.toml` and `bench.toml`, checked as strictly as `config.toml`: regular files only, 1 MB each. Its rules only narrow routing, and its leaderboards are fetched over https without a key. A pack can't name a command, a gateway, a key or a local file, and it is never run. Nothing in it is used until you saw what it brings and said yes, and an update is shown before it is applied. Its files are hashed every time they are loaded, and a pack whose files no longer match `afk.lock` brings nothing. `afk pack` fetches it with git over https, ssh or a local path only, without a terminal prompt, submodules, hooks or Git LFS |
| `.afk/config.json` in your project | routing settings | `route.prefer`, `route.prefer_free`, `route.rules`, `permissions.default` and the older `router.prefer_free_for_low_risk`; anything else is ignored with a warning |

## What AFK writes

Caches, signals and run records under `~/.config/afk/` (see [configuration](reference/configuration.md#files-afk-keeps)). None of them hold a token, but they can quote a prompt or a CLI's error text, so a new file is readable by you alone (mode 600; a file that already exists keeps its mode). Run records keep a gateway's host but drop any user info in its address.

In a repository AFK writes only when you ask. The exception you can switch off is a served call that edits (`serve.worktrees`): AFK adds a worktree and an `afk/<run>` branch to the checkout for it, kept under `~/.local/state/afk/worktrees/`, and removes both when the call changed nothing or when you apply with `--discard` or discard. `afk race` does the same for each of its two sides, which you asked for by running it, and removes both when you keep a side or neither. A race's `--check` command runs in each side's worktree with your permissions, on code the CLI just wrote. Its git commands run with hooks and the fsmonitor off, and name the worktree's git folder outright, so a `.git` file or git folder the run writes inside the worktree is never used. A clean filter your own git config defines (Git LFS, say) still runs on the run's files, as it would on yours. `afk instructions sync` writes a CLI's instructions file when that file doesn't exist, marked as AFK's on its first line and listed in `.git/info/exclude`. It never changes a file you wrote; `afk instructions link` and `adopt` do, for the one file you name, after showing every file they will write and asking (`adopt` also creates `AGENTS.md` and writes what `sync` would). They write only regular files inside the repository: a symlink is left as it is, a path that leaves the repository through a linked folder is refused, and nothing is written when a file in the plan changed between the question and the answer.

`afk update` replaces AFK's own executable only when the install script's receipt names it, after showing what it will download and asking. For every other install it runs the package manager's command or tells you which to run. When mise's npm installer refuses afk as too new or too little used, AFK never lowers your thresholds: it offers to set `allow_low_downloads = true` on afk's own entry in your global mise config, which approves that one package, and runs it only after you answer yes in a terminal.

AFK does not change your CLIs' own settings. Yolo applies to one launch and is never written into a CLI's config.

## What AFK sends

- The gateway you configured, for its model list.
- The public benchmark feeds (Hugging Face's dataset server for the LMArena leaderboards, and models.dev), when the benchmark catalog is refreshed: about once a day, or when you run `afk bench sync`. These are plain GETs with no key, token or identifier of yours.
- Your npm registry, when you run `afk harness add` or `update`, or `afk update` on an afk that came from npm, bun, pnpm, npx or mise (`npm view` for the newest version): npm is run from a directory of AFK's own, so the registry is the one in your own npm settings, never one a repository's `.npmrc` names. `afk update`'s mise commands run from the same directory, so no project's `mise.toml` (its pins, environment or settings) applies to them. `afk harness update` runs `mise upgrade` where you are, so it upgrades the CLI you use there.
- A vendor's install script address, when `afk harness add` installs a CLI whose vendor's way is a script (`claude.ai/install.sh`, for one): one plain GET over https with no key, token or identifier of yours, following redirects to https addresses only. The script is kept for you to read and is run only after you agree, and never by `-y` alone ([how a CLI is installed](guides/harnesses.md#how-a-cli-is-installed)). What the script then downloads is the vendor's own doing.
- GitHub, when you run `afk update` on an afk that didn't come from npm: one request to this repository's releases page for the newest version. For an afk the [install script](getting-started/install.md#with-the-install-script) put in place, a yes then downloads that release's archive, checksums file and signature bundle. These are plain GETs with no key, token or identifier of yours. AFK replaces its own file only after the archive's SHA-256 matches the checksums file, and, when `cosign` is installed, after cosign verified that file's signature. cosign is a separate program, and to verify it makes requests of its own to Sigstore's servers.
- A [pack](guides/packs.md)'s git remote, when you run `afk pack add` or `update`, or check for an update in the Config tab. git signs in the way your own git config and ssh setup say (its credential helper, your ssh key); AFK adds nothing of its own to the request.
- The leaderboards a pack brings, when the benchmark catalog is refreshed, once you installed that pack: plain GETs over https with no key, token or identifier of yours. A pack can't make AFK send a key. `afk bench source off <id>` stops one.

With `alerts.desktop` on, [limit alerts](guides/pools.md#limit-alerts) are handed to this machine's own notifier (`notify-send` or `osascript`), with the alert's text as an argument and never as part of a script. They go nowhere else.

Nothing else leaves your machine: no telemetry, no analytics.

## Reporting a security issue

Please don't open a public issue for a vulnerability. Use GitHub's private vulnerability reporting on this repository; [SECURITY.md](../SECURITY.md) has the details.
