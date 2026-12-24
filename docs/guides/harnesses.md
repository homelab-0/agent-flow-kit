# Agent CLIs (harnesses)

AFK doesn't run models itself. It picks one of the agent CLIs you already have, and hands it the task.

## Supported CLIs

| CLI | Command | Found by `afk harness` | Routed and launched |
|---|---|:---:|:---:|
| Claude Code | `claude` | yes | yes |
| Codex CLI | `codex` | yes | yes |
| OpenCode | `opencode` | yes | yes |
| Grok CLI | `grok` | yes | yes |
| Antigravity CLI | `agy` | yes | yes |
| Gemini CLI | `gemini` | yes | planned |
| GitHub Copilot CLI | `copilot` | yes | planned |
| Cursor Agent | `cursor-agent` | yes | planned |
| Kiro CLI | `kiro-cli` | yes | planned |
| Qwen Code | `qwen` | yes | planned |
| Kimi Code | `kimi` | yes | planned |
| Pi | `pi` | yes | yes |
| Devin CLI | `devin` | yes | planned |

## `afk harness`

```sh
afk harness           # the CLIs installed here
afk harness --all     # every supported CLI, installed or not
afk harness --json    # machine-readable (schema afk-harnesses/3)
```

For each installed CLI it shows:

- **Version**, from `<cli> --version` (for a mise shim, from mise's own list instead; see below). All CLIs are asked at once, five seconds each at most, so one that hangs can't stall the rest. A CLI that fails or hangs is reported as unhealthy with the first line of its error.
- **Sign-in**: the [sign-in state](#sign-in-states): `authenticated` (with `via gh` for Copilot on the GitHub CLI's login), `signed_out`, `no login on disk` (signed out by AFK's look only: no login file where AFK looks and no status command to ask, as on the Harnesses tab; Grok and Antigravity, whose login is only ever in that file, say `signed_out`), `expired` or `unknown`. The Harnesses tab says the same in words: `signed in` or `signed out` when the CLI's own check says so (see [how each CLI is checked](#how-each-cli-is-checked)), `login on disk` when only a login file shows it, which AFK can't confirm still works, `no login on disk` when none is where AFK looks (it may be in a keyring, or the CLI may run on an API key), `token in env` for a token variable, and `not reported` for `unknown`. The same state is in `afk harness --json` as `auth`, `auth_checked` (`status_command`, `login_file` or `env_variable`) and, for a CLI using another program's login, `auth_via`.
- **Installed with**: mise, npm, bun, pnpm, Homebrew, uv, pipx, cargo or self-managed, and the package name.
- **Effort**: the effort levels it accepts.
- **Update with**: the command that updates it. For a CLI mise installed, that is `mise upgrade <tool>` with the tool's name as mise knows it (`http:kiro-cli`, not the folder name `http-kiro-cli`). A CLI npm installed under mise's node updates with npm, since upgrading node would leave it behind. When mise can't say which tool backs a shim, AFK says "via mise" instead of suggesting a bare `mise upgrade`, which would upgrade everything.

It changes nothing: `afk harness` only reads.

### Where AFK looks

On your `PATH` first, then the usual install folders (`~/.local/bin`, `~/.bun/bin`, `~/.cargo/bin`, `~/.npm-global/bin`, the mise shims, and the Grok and OpenCode installers' own folders), then `/opt/homebrew/bin`, `/usr/local/bin` and Linuxbrew. A relative `PATH` entry (`.` or an empty one) is skipped, so a file named `claude` in a project you opened is never taken for the CLI. Set `AFK_HARNESS_BIN_DIR` to make one folder the only place AFK looks; that is useful in containers and tests.

#### mise shims

mise puts a shim on your `PATH` for every tool its config asks for, including "lazy" tools it hasn't downloaded yet: the first run of the shim downloads the tool, and with `auto_update` a run can upgrade it. A mise command wrapper (a link to mise under the CLI's name, from a `[wrappers]` entry) works the same way. Some Linux setups (Omarchy, for one) ship a system-wide mise config that asks for dozens of agent CLIs this way, so a shim alone doesn't mean the CLI is there. AFK never runs a shim to find out. It reads `mise ls --current --json` from your home folder, which changes nothing, and counts a shim or wrapper as installed only when a tool mise reports as installed holds an executable of that name. A lazy CLI that was never downloaded, or one whose download never finished, shows as not installed, and checking doesn't download it. The version comes from the same list. Because `mise ls` runs from your home folder, your global config and the system config count, but a project's own `mise.toml` doesn't. If mise didn't say, the version shows as unknown. A shim of an installed CLI can still run for its sign-in status command or a usage lookup. Every command AFK runs only to ask a CLI something runs with `MISE_OFFLINE=1` and mise's auto-install switches off, so mise has no way to download or upgrade the tool for it. If mise doesn't answer, AFK looks in the `installs` folder next to the shims instead.

### Sign-in states

| State | Means |
|---|---|
| `authenticated` | the CLI's own status command says it is signed in; for a CLI without one, its login file exists and is larger than 4 bytes (`login on disk`) |
| `signed_out` | the status command says it isn't, or the login file is missing, or 4 bytes or less (an empty `{}` left by signing out); AFK shows the command to sign in |
| `unknown` | AFK can't tell: the CLI's check gave no answer it can read, the file can't be checked, or the login is somewhere AFK doesn't look (the macOS Keychain for Claude Code, the system keychain for Copilot). The Harnesses tab shows `not reported` |
| `not_installed` | the CLI isn't here |
| `API key` | the CLI's runs are billed per token to an API key, not to its plan: a variable it takes a key from is set (`ANTHROPIC_API_KEY`, `CODEX_API_KEY`, or `XAI_API_KEY` with no saved Grok sign-in), or `codex login status` says Codex is signed in with one. The line under the table says which. See [a CLI on an API key](pools.md#a-cli-on-an-api-key) |

### How each CLI is checked

Every supported CLI has a sign-in check; a test fails when a new one is added without one. AFK uses the CLI's own answer where it gives one, and never sends a prompt to find out.

| CLI | Check | Notes |
|---|---|---|
| Claude Code | `claude auth status` (exit code) | |
| Codex | `codex login status` (exit code) | also says whether it's a ChatGPT plan or an API key |
| GitHub Copilot CLI | `COPILOT_GITHUB_TOKEN`, `GH_TOKEN` or `GITHUB_TOKEN` set, else `gh auth status` (exit code) | Copilot has no status command. It uses those variables first, then its own keychain login, then the GitHub CLI's login. A yes from gh shows as `signed in via gh`. A no from gh shows `not reported`, because Copilot may still have a keychain login AFK doesn't read |
| Cursor Agent | `cursor-agent status --format json`, its `isAuthenticated` field | the command exits 0 either way |
| Devin | `devin auth status --process-model in-process`, `Logged in` or `Not logged in` | the command exits 0 either way |
| Grok | `grok models`: `You are logged in` or `You are not authenticated` | Grok sends any unknown word as a prompt (and `whoami` only exists in 2.x), so only `models` is run. It says `You are not authenticated` when its saved login has run out too, which AFK shows as `login expired` |
| Antigravity | `agy usage --json` answering `SUCCESS` | agy keeps its login in the system keyring and has no status command. Without that answer, its state folder decides |
| Kiro | `kiro-cli whoami` (exit code) | |
| OpenCode | `opencode auth list`; `No authenticated integrations` is signed out | its free models work signed out. With providers listed, the answer stays `not reported` until the signed-in wording is checked |
| Kimi Code | a login file in `$KIMI_CODE_HOME/credentials` (`~/.kimi-code/credentials`) | Kimi has no status command. Its device-code login and each provider's key are kept there. A provider whose key comes from a variable (`api_key_env` in `config.toml`) leaves the answer `not reported` |
| Qwen Code | `DASHSCOPE_API_KEY`, `~/.qwen/oauth_creds.json`, or an auth type in `~/.qwen/settings.json` (`security.auth.selectedType`) | `qwen auth` was removed in 0.29 and `/doctor` is interactive only. Only that one settings field is kept (older settings name it `selectedAuthType`). With none of these but `OPENAI_API_KEY` set, the answer is `not reported`, since Qwen can run on that key alone |
| Pi | `~/.pi/agent/auth.json` larger than an empty `{}` | `pi auth check` needs a provider name, so AFK doesn't run it |
| Gemini CLI | `~/.gemini/oauth_creds.json`, `GEMINI_API_KEY` or `GOOGLE_API_KEY` | |

A CLI whose saved login is still on disk but whose own check says it isn't signed in shows `login expired`: the login has run out or was revoked, and the CLI's own sign-in renews it. AFK only says this when the check answered in words or JSON (today Grok and Devin, the CLIs whose login file AFK can also see); a bare non-zero exit can be any failure, so for Claude Code and Codex it stays `signed out`. `afk harness --json` and `afk harness doctor --json` mark it `auth_expired`, `afk harness` and `afk harness doctor` print the sign-in command, the plan's card on the Usage tab says `login expired` and offline, and the CLI's Routes read `plan (offline)`: nothing is routed to that plan until you sign in again. AFK notices a new Grok, Claude Code or Codex login file and asks the CLI again; `afk harness scan` asks every CLI right away.

Where a status command's output is read (Cursor, Devin, Grok, Antigravity, OpenCode), only the words above are looked for, and the output is dropped. Commands that print secrets, such as `opencode auth export` or `pi auth print-api-key`, are never run.

Without a status command, the check only looks at whether the login file is there. AFK never opens it, so it never reads, prints or stores a token, and it can't prove the login still works; only a real request proves that. Claude's login is read from `CLAUDE_CONFIG_DIR` when set, otherwise `~/.claude`; Codex's from `CODEX_HOME` when set.

## Installing and updating CLIs from AFK

| Command | What it does |
|---|---|
| `afk harness doctor [name] [--json]` | checks each installed CLI: its version, its sign-in through the CLI's own status command (only the exit code counts; `claude auth status`, `codex login status`), whether its `--help` still lists the flags its [permission modes](permissions.md) use, and whether its version differs from the one those flags were checked on. Exits 1 when something needs attention |
| `afk harness login <name> [--device]` | runs the CLI's own sign-in in this terminal (`--device` for the sign-in that works without a local browser, where the CLI has one), then checks it with the status command. The prompts are the CLI's; AFK sees nothing you type. ctrl+c cancels and leaves the sign-in as it was |
| `afk harness login <name> --remote` | has [`afk host` run the sign-in](remote-signin.md) and prints the vendor's link and code, to open on any computer; for Claude Code it asks for the code the page shows. Works over SSH. ctrl+c cancels the sign-in and exits 1, unless the CLI had already finished it: then it follows the outcome, and exits 0 when it signed in |
| `afk harness add <name> [--method M] [--version V]` | installs a CLI [the way its vendor says to](#how-a-cli-is-installed): the first of the vendor's ways this machine can run. `--method script`, `npm`, `brew` or `winget` picks one, and `--version V` pins an npm install |
| `afk harness update <name>` | updates it the way it was installed: npm, pinned to the new latest, for one installed with npm (as the package that is installed); otherwise the CLI's own updater or its package manager's (`claude update`, `brew upgrade …`). A CLI that AFK installed with its vendor's script and that has no updater of its own (Codex, Copilot, Devin, Kimi Code, Qwen Code) is updated by [running that script again](#how-a-cli-is-installed) |
| `afk harness update --all` | updates every installed CLI that has something newer, each the way it was installed. The plan for all of them is shown first and asked once; a CLI already on npm's newest, one AFK can't update, or one whose update is its vendor's install script, is listed with why and left alone. A CLI updated by its own updater or its package manager (`claude update`, `brew upgrade`) only finds out whether there is something newer when that runs, so it is listed with a note saying it may already be current. One failing doesn't stop the rest. `/update` in the composer, `U` on the Harnesses tab and the command palette run it too |
| `afk harness remove <name>` | uninstalls a CLI that AFK installed from npm (it is in afk.lock); one that afk.lock has no record of (you installed it yourself, or AFK ran `brew` or `winget` for it) is left alone, with how to remove it. No vendor gives a command that undoes its install script, so for one installed that way AFK says how to remove it and, once it is gone, drops its record |

`add`, `update` and `remove` show the exact command first, including the install scripts an npm package runs, and ask once; `-y` skips the question, and without a terminal they need `-y`. `--dry-run` shows the plan and runs nothing; `--json` prints it. On the Harnesses tab, `i` on a CLI that isn't installed runs `afk harness add` for it.

### How a CLI is installed

Not everyone installs with the same tool, and each vendor has its own way. Each CLI's [manifest](../reference/harness-manifests.md) lists the ways its vendor documents, in the vendor's order, and `afk harness add` takes the first one this machine can run:

| CLI | The vendor's ways, in its order |
|---|---|
| Claude Code | install script, Homebrew cask, WinGet, npm |
| Codex | install script, npm, Homebrew cask |
| Grok | install script |
| OpenCode | install script, npm, Homebrew (the vendor's tap, then Homebrew's own formula) |
| Gemini CLI | npm, Homebrew |
| GitHub Copilot | npm, WinGet, Homebrew cask, install script |
| Cursor Agent, Antigravity | install script |
| Devin | install script, Homebrew cask (macOS) |
| Kimi Code | install script, npm |
| Qwen Code | install script, npm, Homebrew |
| Pi | npm |
| Kiro CLI | none AFK can run: its installation page gives no command for a first install |

A way is skipped when the machine lacks what it needs (no `brew`, no `npm`, a way for another system), and the plan names the other ways that would work here, so `--method` can pick one. When none works, AFK lists each way and what it lacks.

- **A vendor's install script is never piped into a shell.** AFK downloads it over https, keeps it in its state folder (`~/.local/state/afk/install-scripts/`), and shows where it came from (and where a redirect ended), its size, its SHA-256 and the path to read it at. Only after you say yes does it run that file, in your terminal, and not if the file changed while it waited for your answer. `--dry-run` downloads and shows it without running it.
- **`-y` alone doesn't run a script.** It agrees to a command, not to a program nobody has looked at. `afk harness add claude -y` is refused with the script's address; `-y --method script` runs it, and `-y --method npm` installs the pinned package.
- **A script installs what the vendor serves when it runs.** AFK can't pin a version or check a hash of that. `afk.lock` records the script's address and its hash, and the version the CLI reports once it is there; after an update by the CLI's own updater the record follows the CLI's version. `--method npm` is the way with a pinned version, a wait for new releases and a hash.
- **Updating by script follows the same rules.** `afk harness update codex` downloads the vendor's script again, shows it and asks. `-y` alone is refused, `-y --method script` runs it, and `afk harness update --all` never runs one: it names the CLI and the command to run.
- **`brew` and `winget` run as the vendor gives the command**, in your terminal, since they may ask for a password. They give AFK no hash, so `afk.lock` doesn't list what they install, and an older record of that CLI is taken out. `afk harness update` runs `brew upgrade` for a CLI Homebrew installed, including one whose formula wraps an npm package, and `afk harness remove` gives you the command (`brew uninstall …`) to run yourself. The same goes for WinGet: a CLI under WinGet's folders is updated with `winget upgrade --id <id> --exact`, using the id from the CLI's winget way, and `remove` tells you to run `winget uninstall --exact --id <id>`. An npm install that npm gives no hash for also takes out an older record, so update and remove don't act on the old way.
- **On Windows many vendors' way is a PowerShell script.** AFK doesn't run those yet. It says so and gives the vendor's command (`irm … | iex`) for you to run. WinGet and npm work there.
- After an install AFK looks for the CLI again. When the installer put it in a folder that isn't on `PATH` yet, AFK says so (`missing` in the plan with `--json`): open a new terminal and run `afk harness scan`.

The ways are from each vendor's documentation as read on 2026-11-29 (`checked` in the manifest). A file of your own in `~/.config/afk/harnesses/` can list other ways for a CLI, and replaces the built-in list.

Three things keep an npm install from pulling in something you didn't mean to:

- **npm runs in a directory of AFK's own**, not the project you're in. npm reads a `.npmrc` from the directory it runs in, and a repository's `.npmrc` can point at another registry. Your own `~/.npmrc` still applies.
- **A new release waits 3 days.** When `latest` was published less than 3 days ago, `add` and `update` plan the newest release that is older than that, and say so. A bad or hijacked release is usually pulled within days. `--version V` installs any version now, and `AFK_RELEASE_COOLDOWN_DAYS` changes the wait (`0` turns it off). `update` never goes below the version you have: it says nothing newer is ready yet.
- **A version's hash can't change.** If npm gives a different integrity hash for the exact version `afk.lock` recorded, nothing is installed and AFK says so.

AFK never handles a password or a token: signing in is always the CLI's own.

## What AFK asks each CLI

Finding a CLI is the first step. AFK then asks each installed CLI what this account has, and routes from the answer:

| | Plan | Models | Usage |
|---|---|---|---|
| Codex | `codex app-server` (`account/rateLimits/read`) | `model/list` on the same connection, else `codex debug models` | windows, reset times, credit balance and a workspace's monthly credit limit from the same call |
| Claude Code | `claude auth status` | a `list_models` control request to `claude -p --input-format stream-json`: no message is sent, so no turn runs. It does start Claude Code, so your SessionStart hooks run | a `get_usage` control request in the same start: Claude Code's own `/usage` read, no turn. An older Claude Code reports usage only with a run, see [pools](pools.md#how-usage-is-measured); from Anthropic with the [vendor usage lookup](pools.md#the-vendor-usage-lookup) on |
| Copilot | from GitHub, with the lookup on | the manifest's model list | not reported by the CLI; the monthly allowance from GitHub with the [vendor usage lookup](pools.md#the-vendor-usage-lookup) on |
| Grok | from xAI, with the lookup on | `grok models` | not reported by the CLI; from xAI with the [vendor usage lookup](pools.md#the-vendor-usage-lookup) on |
| Antigravity | not reported | `agy models` | `agy usage --json` (agy 1.5.22 and later), or `agy -p /usage --output-format json` on an older agy: local commands that run no turn |
| OpenCode | n/a | `opencode models` | n/a |

Two rules follow from the model list:

- **A CLI that listed its models is routed only to those.** If your Antigravity plan doesn't include a model, `agy models` leaves it out and AFK never offers it, whatever the benchmark catalog says.
- **A listed model the catalog doesn't have takes the leaderboards' scores for it by name** (from your last `afk bench sync`), as measured scores. Codex's GPT-6.2 Sol or GPT-6 Luna, say, are scored from the boards that list them.
- **A listed model with no benchmark is still offered**, marked `no benchmark`. It ranks below rated models and no score is shown for it, except on a [quick task](routing.md#quick-tasks), where a light model competes on its score either way.

A CLI that lists nothing (its command failed, or it has none) is routed from the catalog, as before.

Frequently repeated commands such as `afk pools --line` can reuse a sign-in answer for five minutes. During route discovery, AFK can check several CLIs in parallel. As each check finishes, it hands the cache to the next waiting writer immediately. Separate AFK processes still use a shared file lock. Cancelling a check also cancels its wait to save the answer.

`afk harness scan` asks every installed CLI again at once and prints what each said, including its sign-in, how many models it listed, its plan and which limits the plan has. With `discovery.auto = false` (the `discovery.auto` row on the Config tab), AFK uses the last answers until you scan. AFK checks for changes to the CLI path, modification time and visible login file metadata. It also checks known token expiry times. If you switch accounts through a system keychain, run `afk harness scan` to refresh status because that change may be invisible to AFK.

A plan whose CLI lists its limits and has no 5-hour one is shown as `no 5-hour limit` (`no limit on this plan` on the Usage tab), which is different from `unknown`: AFK says it only when the CLI's own report lists the plan's windows and that one isn't there. For Claude, only the usage service (when you turn it on) lists them; a newer figure from a run, which names just the window it was about, keeps that list, so the card doesn't flip to `unknown` after each run.

None of this sends a prompt. A login file is opened only for a CLI whose vendor usage lookup you turned on. `afk pools --json` shows what each CLI reported under `harnesses`.

## Adding support for a CLI

Each CLI is one [manifest](../reference/harness-manifests.md) in [`internal/harness/manifests/`](../../internal/harness/manifests/): its executable names, npm package, effort levels, sign-in commands, permission-mode flags and, when it has one, the command that lists its models (`[model_list]`, with `format` one of `codex-json`, `grok-text`, `tsv` or `lines`). If a release changes that command, an [override file](../reference/harness-manifests.md#overriding-a-manifest) fixes it without a new AFK. The command's first word must be one of the CLI's own executable names, and it needs at least one argument. For Codex the app server's model list comes first, so the command is used only when the app server gives no models.

A CLI that reports more (a plan, usage windows, credits) gets a module of its own: one file in [`internal/harness/`](../../internal/harness/) (`account_codex.go`, `account_claude.go`, `account_grok.go`, `account_agy.go`) that implements `Reporter` and returns an `Account`. The comment at the top of each file says which CLI version it was checked against. When a CLI changes how it reports, that file is the only one to change; the router reads the `Account` and knows nothing about how it was obtained.

A sign-in check that needs code goes in `authChecks` in [`internal/harness/registry.go`](../../internal/harness/registry.go). Launching needs an adapter in [`internal/core/launch.go`](../../internal/core/launch.go) too.
