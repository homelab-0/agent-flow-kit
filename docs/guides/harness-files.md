# A CLI's own files and settings

Each agent CLI keeps files of its own outside your repositories: a global instruction file that it reads in every project, its sub-agent definitions, sometimes a persona file, and a settings file. AFK shows and edits them where the CLI keeps them. There is no central copy: the CLI's file is the only one, and AFK reads and writes it through that CLI's [harness module](../reference/harness-manifests.md#files).

Project instructions (`AGENTS.md` in a repository) are a different thing, covered in [project instructions](instructions.md).

## What AFK knows today

| CLI | Global instructions | Sub-agents | Settings AFK can change |
|---|---|---|---|
| Claude Code | `~/.claude/CLAUDE.md` | `~/.claude/agents/*.md` | `model`, `permissions` (`permissions.defaultMode`), `updates` (`autoUpdatesChannel`), `history-days` (`cleanupPeriodDays`) in `~/.claude/settings.json` |
| Codex | `~/.codex/AGENTS.md` | | `model`, `effort` (`model_reasoning_effort`), `approvals` (`approval_policy`), `sandbox` (`sandbox_mode`) in `~/.codex/config.toml` |
| Gemini CLI | `~/.gemini/GEMINI.md` | | `model` (`model.name`), `no-auto-update` (`general.disableAutoUpdate`), `usage-statistics` (`privacy.usageStatisticsEnabled`) in `~/.gemini/settings.json` |
| OpenCode | `~/.config/opencode/AGENTS.md` | `~/.config/opencode/agents/*.md` (or `agent/`) | `model`, `auto-update` (`autoupdate`), `share` in `~/.config/opencode/opencode.json` (or `opencode.jsonc`) |
| Qwen Code | `~/.qwen/QWEN.md` | | `model` (`model.name`), `approvals` (`tools.approvalMode`), `auto-update` (`general.enableAutoUpdate`) in `~/.qwen/settings.json` |
| Copilot CLI | `~/.copilot/copilot-instructions.md` | `~/.copilot/agents/*.md` | `model`, `effort` (`effortLevel`), `mode` (`defaultMode`), `permissions` (`defaultPermissionMode`), `auto-update` (`autoUpdate`) in `~/.copilot/settings.json` (all under `$COPILOT_HOME` when set) |
| Kiro CLI | `~/.kiro/steering/AGENTS.md` | `~/.kiro/agents` | `model` (`chat.defaultModel`), `no-auto-update` (`app.disableAutoupdates`) in `~/.kiro/settings/cli.json`, where each is one key with a dot in its name |
| Kimi Code | `~/.kimi-code/AGENTS.md` | `~/.kimi-code/agents` | `model` (`default_model`), `permissions` (`default_permission_mode`), `plan` (`default_plan_mode`), `effort` (`thinking.effort`) in `~/.kimi-code/config.toml` |
| Devin CLI | `~/.config/devin/AGENTS.md` | `~/.config/devin/agents` | `model` (`agent.model`), `permissions` (`permission_mode`), `auto-update` (`auto_update`) in `~/.config/devin/config.json` |
| Cursor Agent | | | `notifications` in `~/.config/cursor/cli-config.json` |
| Grok CLI | `~/.grok/rules/AGENTS.md` (Grok loads every `*.md` in `~/.grok/rules` in every project) | `~/.grok/agents/*.md` | `model` (`models.default`), `effort` (`models.default_reasoning_effort`), `auto-update` (`cli.auto_update`) in `~/.grok/config.toml` |
| Antigravity | `~/.gemini/config/AGENTS.md` (agy also reads `~/.gemini/AGENTS.md` and `GEMINI.md`, which Gemini CLI shares, so AFK keeps to `config/`) | `~/.gemini/config/agents/*.md` | `model`, `mode` (`agentMode`), `tool-permission` (`toolPermission`), `notifications` in `~/.gemini/antigravity-cli/settings.json` |
| Pi | `~/.pi/agent/AGENTS.md` | | `provider` (`defaultProvider`), `model` (`defaultModel`), `thinking` (`defaultThinkingLevel`) in `~/.pi/agent/settings.json` |

`$CLAUDE_CONFIG_DIR`, `$CODEX_HOME`, `$GROK_HOME` and `$PI_CODING_AGENT_DIR` move those CLIs' files when they are set. Grok's and Pi's rows come from the user guides each ships in its install (Grok 1.0.97, Pi 1.7.0). A setting in a table of a TOML file, such as Grok's `[models]`, is changed in that table; when the file has no such table AFK adds one at the end, and taking its last key out takes the table out again. Each module's `checked` says what its paths and settings were checked against: an install's own help, or the vendor's documentation. On 2 December 2026 each CLI's settings were set and taken out again on a real install, and the file came back byte for byte as it was; Kiro read the value AFK set with `kiro-cli settings`, Copilot with `copilot config` and Kimi passed `kimi doctor config`. Taking out an object's or a table's last setting takes the object or table out too. `$COPILOT_HOME` and `$KIMI_CODE_HOME` move those CLIs' files as well. A CLI whose module names no files is listed as one AFK doesn't know the files of. No module has a persona file yet: Hermes' `SOUL.md` arrives with a Hermes module.

## From the command line

```
afk harness files [<cli>] [--json]
afk harness files show <cli> instructions|persona|settings|agent <name>
afk harness files edit <cli> instructions|persona|settings|agent <name>
afk harness files adopt [<cli>]
afk harness files forget <cli> instructions|persona|settings|agent <name>
afk harness settings <cli> [--json]
afk harness settings <cli> <setting> <value>
afk harness settings <cli> unset <setting>
```

`afk harness files` lists each CLI's files with their size in bytes and lines, each sub-agent's `model:` line, and the declared settings with what the file says now. `--json` prints [`afk-harness-files/1`](../reference/json.md#harness-files-afk-harness-files1).

`edit` opens a copy in `$VISUAL` or `$EDITOR` and puts it in place when you save and something changed. The file is backed up first. A settings file must still parse, or nothing is written. If the file changed while your editor was open (the CLI rewrote it, or another part of AFK did), nothing is written and AFK tells you where your edited copy is. A new sub-agent starts from a short template with its name and an empty description; leaving the template as it is makes no file.

An agent is named by its file: `agent reviewer` is `reviewer.md`. When the `name:` in its front matter says something else, the list shows that name beside it. An agent file linked in from your dotfiles is listed too, and edited through the link.

Where a CLI reads either of two names, AFK uses the one you have: `opencode.json` or `opencode.jsonc`. OpenCode reads agents from both `agents/` and `agent/`, so AFK lists both, edits an agent in the folder it is in, and puts a new one in `agents/`.

`adopt` notes each file as it is now. Nothing in the files changes. From then on, an edit made inside the CLI (or by hand) shows as `changed outside AFK`, and AFK never undoes it. For a settings file only the declared settings count: a key AFK doesn't manage there, such as an MCP server that `afk mcp sync` wrote into Codex's `config.toml`, isn't a change. `forget` stops noting a file and leaves it as it is. A file AFK writes or edits is noted the same way.

## Settings

`afk harness settings claude` lists the settings Claude Code's module declares, with their values and a note on each. The rest of the file's keys are listed by name only, never their values (a settings file can hold keys and tokens), to change in the CLI itself. A key that holds only declared settings, such as Claude Code's `permissions` with just `defaultMode` in it, isn't listed among the rest.

`afk harness settings codex approvals on-request` writes the value into `~/.codex/config.toml`. `unset` removes it, and the CLI goes back to its own default. A value is checked first: an enum takes one of its values, `bool` takes `true` or `false`, `int` a whole number.

How the file is changed:

- A JSON file keeps its other keys in their order. AFK writes it back with two-space indentation.
- A JSON file with comments or trailing commas (JSONC, which OpenCode and Gemini CLI take) is read, but AFK doesn't rewrite it, since the comments would be lost. Change it with `afk harness files edit <cli> settings` or in the CLI.
- In a TOML file only that key's line changes (keeping a comment at its end and the file's line endings), or a line is added among the top-level keys, so comments and tables stay as they are. A value that spans several lines is refused; change that one in the CLI.
- AFK checks the result parses to the old file with only that setting changed before it writes anything, then reads it back. If it didn't come out right, the old file is put back.
- Every write is backed up under `~/.local/state/afk/backups/files`: the oldest backup (the file before AFK first changed it) and the newest 19.
- A symlinked file (dotfiles) is written through the link, which stays, even when its target doesn't exist yet.
- MCP sync and the settings editor take the same lock on a file both of them write, so they never race.

A value that lets the CLI do more without asking you first, such as Claude Code's `bypassPermissions` or Codex's approval `never` and `danger-full-access`, gets a warning. AFK writes it because you asked. It never blocks you.

Change settings while the CLI is idle. Some CLIs, Claude Code among them, rewrite their own files while they run, and a change made meanwhile can be lost. When that happens the file shows as changed outside AFK.

## Adopting what your CLIs already have

On a machine where Claude Code, Codex and the others ran before AFK, `afk harness adopt` finds what they hold that AFK doesn't manage yet, lists it, and takes it on after one yes:

- MCP servers in a CLI's config that aren't in AFK's `mcp.toml` are added to it, as [`afk mcp import`](mcp.md) does. A header, or an env value written into the CLI's entry, is never copied; the list says what was left behind. A server whose URL holds a user, password or query, or whose command line looks like it holds a secret (a URL with a password, the value after a `--*key*`, `--*token*` or `--*password*` flag, or `NAME=value` with such a name), isn't taken: the list shows it with the secret hidden, and you move the secret into an env variable and add the server by hand.
- Skills in a CLI's skills folder that aren't among AFK's central skills are copied into `~/.config/afk/skills`. The same skill in several CLIs is one row. Every CLI copy identical to the one taken counts as AFK's from then on. When the copies differ, AFK asks in a terminal which one to keep, or takes `--pick <skill>=<cli>`; with `-y`, or without a terminal, it skips that skill unless picked. A skill folder that is a symlink (linked in from dotfiles), a name AFK doesn't take, or a name the central folder already has is listed with why it can't be taken. A CLI's different copy is left where it is, and [skills sync](skills.md) shows it as a conflict until you decide.
- Each CLI's global instructions, sub-agents and settings file are noted as they are, as `afk harness files adopt` does. A file AFK noted before that has changed since is marked so in the list, since a yes takes the change as the new state.

Nothing in a CLI's own files changes. `afk mcp sync` and `afk skills sync` hand the adopted servers and skills to your other CLIs when you run them.

```
afk harness adopt [--dry-run] [--json] [-y] [--only mcp,skills,files] [--pick <skill>=<cli> ...]
```

`--dry-run` lists and changes nothing. Without a terminal, and with `--json`, it needs `-y`, and `-y` never asks anything. One item failing doesn't stop the rest: what failed is listed, and the command exits 1. `--json` prints [`afk-adopt/1`](../reference/json.md#adopt-afk-adopt1). What isn't adopted, because you skipped it or it couldn't be taken, is listed again the next time. On the Harnesses tab, `o` runs it in the terminal, and the command palette offers it too.

Project instructions are adopted per repository with [`afk instructions adopt`](instructions.md).

## On the Harnesses tab

`f` on an installed CLI opens its files and settings, and below them its [hooks, plugins and commands](extensions.md). `↵` on a file edits it in your editor. On a setting, `↵` steps a switch or a list of values and lets you type anything else. A value that loosens the CLI's permissions, stepped to or typed, asks for a second press. `x` unsets a setting (press it twice), or forgets a noted file. `a` adopts every file, and `esc` goes back to the CLIs.
