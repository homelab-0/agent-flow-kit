# Harness manifests

Each agent CLI AFK knows is described by a manifest: a small TOML file with its name, how it is found and signed in to, and the flags for each [permission mode](../guides/permissions.md). The defaults are built into `afk` ([`internal/harness/manifests/`](../../internal/harness/manifests/)).

## Overriding a manifest

A file `~/.config/afk/harnesses/<name>.toml` (under `$XDG_CONFIG_HOME/afk/harnesses/` when that is set) overrides the fields it sets; everything else keeps the built-in value. For example, if a new Claude Code release renames a flag:

```toml
name = "claude"

[modes]
verified = "2.2.0"
auto = ["--permission-mode", "auto"]
```

`name` must match the file name. A field AFK doesn't know, or a value of the wrong type, stops AFK with an error naming the file and line. A file for a CLI AFK doesn't know is ignored with a warning: adding a new CLI still needs a change to AFK.

## Fields

| Field | Meaning |
|---|---|
| `name` | AFK's id for the CLI |
| `display`, `vendor` | what people call it, and who makes it |
| `bins` | executable names to look for, in order |
| `npm_package` | the npm package, when it's installed that way. It must be a package name |
| `[[install]]` | the vendor's ways to install the CLI, in the vendor's order ([how a CLI is installed](../guides/harnesses.md#how-a-cli-is-installed)). Each has a `method`: `script` (with an https `url`, the `shell` it is run with, `bash`, `sh` or `powershell`, and `args`, plain words such as `stable`), or `npm`, `brew` or `winget` (with `package`, which for npm defaults to `npm_package`, and `cask = true` for a Homebrew cask). `os` limits a way to `linux`, `darwin` or `windows`, `note` is said beside the plan (one line, no control characters), and `checked` says what the entry was checked against. With no entries and an `npm_package`, npm is the one way. An override that lists any replaces the whole list |
| `efforts`, `effort_flag` | the effort levels it takes, weakest first, and how they're passed (for display) |
| `self_update` | the argument that makes a self-managed install update itself |
| `login_note` | shown instead of a login command when signing in has no single command |
| `policy_url`, `policy_checked` | the vendor's own page on what its plan may be used for (an https address in printable ASCII, at most 300 characters), and the day someone last opened it, as `2026-12-04`. [`afk safety`](../guides/safety.md) links it beside the plan. An override that sets `policy_url` brings its own `policy_checked`, or none |
| `models` | reserved: model hints |
| `auth.login`, `auth.device_login` | the sign-in command, and one that works without a local browser |
| `auth.status` | the CLI's sign-in check. On its own, a command that exits 0 when signed in and non-zero when not; only the exit code counts |
| `auth.status_json` | for a status command that exits 0 either way: the true/false field of the JSON it prints that says it is signed in (`isAuthenticated` for Cursor) |
| `auth.signed_in`, `auth.signed_out` | for a status command that exits 0 either way: words in its output that mean each answer, matched ignoring case, signed-out words first (`"Not logged in"` holds `"logged in"`). Output matching neither is no answer. Use these or `status_json`, not both |
| `auth.status_via` | the status command is another program's check of a login the CLI falls back to: `"gh"` for Copilot. It is run only when the CLI has no login of its own AFK can see; a yes shows `signed in via gh`, and a no is no answer |
| `auth.expiry` | a command that reports when the login expires, if the CLI has one |
| `auth.errors` | words in a failed run's output that mean the login is gone |
| `auth.api_key_env`, `auth.api_key_when`, `auth.api_key_runs`, `auth.api_key_checked` | the variables that put a run of the CLI on an API key in place of its plan (an empty list in a manifest of your own: none), when they do (left out or `"always"`: whenever one is set; `"signed-out"`: only when the CLI has no saved sign-in, because the saved one wins), the command that reads the variable when not every run of the CLI does (`"codex exec"`), and what that was checked against. AFK looks only at whether a variable is set, and then counts the CLI as [pay-per-token](../guides/pools.md#a-cli-on-an-api-key) |
| `session.resume`, `session.verified` | the command that reopens one of the CLI's sessions in its own screen, with `{id}` where the session id goes, and the CLI version it was checked against |
| `session.continue`, `session.continue_verified` | the arguments that make a one-shot run carry on one of the CLI's sessions, with `{id}` where the session id goes (`["--resume", "{id}"]` for Claude Code), and the CLI version a continued run was made on. With these and a `stream.format` that reports the session id, a prompt typed after an answer is a [follow-up](../guides/route-card.md#conversations). Without `continue_verified`, AFK closes a conversation whose follow-up the CLI refuses outright |
| `model_list.command`, `model_list.format`, `model_list.verified` | the command that prints the models this account can use, how to read its output (`codex-json`, `grok-text`, `tsv` for `id<TAB>name` lines, or `lines` for one name per line), and the CLI version it was checked against. AFK then [routes only to those models](../guides/harnesses.md#what-afk-asks-each-cli) |
| `stream.flags`, `stream.format`, `stream.env`, `stream.verified` | for [`afk serve`](../guides/serve.md#streaming): the flags that make a one-shot run print its answer as it is written, and how its output lines carry the text (`claude-events` or `codex-items`). A CLI with no format is answered in one piece. `stream.env` is environment set for a served run, such as Claude Code's `CLAUDE_CODE_MAX_RETRIES = "2"`, so a refused request is reported in seconds |
| `nested.marker`, `nested.drop`, `nested.keep` | what to take out of the environment when AFK itself was started by this harness (an agent in a Claude Code session running `afk`): the variable that marks such a session, the names to drop and the names to leave in (each a name, or a prefix ending in `*`). A CLI AFK runs headless then doesn't inherit the parent session's id or socket. A `keep` or `drop` in your own manifest file replaces the built-in list |
| `context.no_compact_env`, `context.verified` | the CLI's own variables that turn its auto-compaction off for one launch (Claude Code `DISABLE_AUTO_COMPACT = "1"`), set on every session AFK starts or reopens while `session.no_compact` is on ([context and compaction](../guides/route-card.md#context-and-compaction)), and the CLI version that was checked on. An override adds to the table |
| `completion.flags`, `completion.format`, `completion.checked` | for [tool calling in `afk serve`](../guides/serve.md#tool-calling): the flags that switch the CLI's own tools off and offer it only the caller's, through the MCP config file AFK writes for the call (`{mcp_config}` is its path), the format of that file (`claude-json`, an `mcpServers` object, is the one AFK writes), and the CLI version the flags were checked against. They replace the mode's flags for that run. A CLI without them answers text only, and a call with tools is refused |
| `pictures.input`, `pictures.flags`, `pictures.models`, `pictures.checked` | how a one-shot run is given pictures. `input` is `claude-messages` (messages on stdin, so a run can also stay open for more) or `files` (a private temporary file for each, removed when the run ends). `flags` are added to the run; for `files` they are added once for each picture, with its path in place of `{file}` (Codex `["-i={file}"]`). `models` names the CLI's own models that take pictures, as patterns (`claude-*`), and `checked` is the CLI version this was checked against. A CLI without the block, or a model it doesn't name, [isn't used for a task with pictures](../guides/routing.md). A gateway or local model is judged by what the gateway or engine says of it |
| `modes.verified` | the CLI version the mode flags were checked against |
| `modes.read-only`, `modes.ask`, `modes.edits`, `modes.auto`, `modes.yolo` | the flags for each mode; leave a mode out when the CLI can't do it, and AFK runs the next stricter one |
| `modes.older_before`, `modes.older`, `modes.older_print` | for a CLI older than `older_before`, the mode tables to use in place of the current ones (`older_print` for one-shot runs), when the current flags would stop that version from starting. An override that sets mode flags of its own drops the built-in older tables, so its flags apply on every version |
| `modes.print.notes` | per mode, a line AFK prints when the CLI starts in that mode, for a difference you should know about. An override that redefines a mode drops the built-in note for it, and its own notes are added |
| `modes.bypass_flags` | other spellings of the yolo flag (Codex `--yolo`); given through `--pass`, they make the run yolo |
| `modes.dir_flags` | flags that move the CLI to another directory (Codex `--cd`, `-C`); yolo refuses them in `--pass` |
| `modes.user_config` | flags that keep the CLI to your own settings (Claude `--setting-sources user`); added to a one-shot run outside a trusted repository |
| `modes.project_config` | `trusted` when the CLI itself loads a directory's settings only after you trusted it there (Codex), `never` when it has none; left out, or `unknown`, AFK assumes it may load them. An override uses `unknown` to undo a built-in `trusted` |
| `modes.mode_flags` | the CLI's other flags that change what it may do without asking (permission mode, sandbox, settings source, tool allowlist); `--pass` refuses them unless the run is yolo |
| `modes.config_flags`, `modes.config_keys` | flags that take a `key=value` setting (Codex `-c`), and the keys among them that change the mode; `--pass` refuses those keys, and any key below them, unless the run is yolo |
| `modes.print.*` | the same table for one-shot (`-p`) runs, when it differs; an override changes only the entries it sets |

### Instructions

Which files at a repository's root the CLI reads as the project's instructions. See [project instructions](../guides/instructions.md).

| Field | Meaning |
|---|---|
| `instructions.reads` | the file names, relative to the repository root, in groups: `[["CLAUDE.md", ".claude/CLAUDE.md"], ["AGENTS.md"]]`. Leave it out when you don't know; AFK then shows `unknown` and never warns about that CLI |
| `instructions.pick` | `first` when only the first group that has a file is read (Claude Code reads `AGENTS.md` only when there is no `CLAUDE.md`); `all`, the default, when every file is |
| `instructions.since` | the CLI version a name started being read at, for names an older install doesn't read: `{ "AGENTS.md" = "2.1.277" }`. An install whose version AFK can't learn is taken not to read the name |
| `instructions.include` | how one of its files includes another, with `{path}` where the other file's path goes, as seen from the file that holds the line, and `{name}` for its name: `@{path}` for Claude Code, `@[{name}]({path})` for Antigravity. Leave it out when it can't |
| `instructions.writes` | the file `afk instructions sync` writes for this CLI when it reads none that carries `AGENTS.md`: a pointer when every CLI that needs the file has an `include`, a copy otherwise. Leave it out for a CLI that reads `AGENTS.md` itself |
| `instructions.checked` | what the table was checked against: a CLI version, or `docs <date>` for its documentation as read that day |

An override that sets `instructions.reads` replaces the built-in list, and `reads = []` marks the CLI as unknown. The other fields change only when the override sets them.

### Subagents

How the CLI puts a sub-agent on a model of its own, for [`afk advise`](../guides/advise.md).

| Field | Meaning |
|---|---|
| `subagents.ways` | how the model is given: `tool` (on the call that starts the sub-agent), `agent-file` (a model line in an agent definition), `config` (a setting). Leave it out when you don't know; the advice then says so |
| `subagents.accepts` | the only names a sub-agent takes, when the CLI takes a fixed set: `["sonnet", "opus", "haiku"]`. Left out: any model the CLI lists |
| `subagents.names` | a model AFK routes to, by glob pattern, and the name a sub-agent takes for it: `{ "claude-opus-*" = "opus" }`. A model no pattern matches keeps its name |
| `subagents.note` | said with the advice: where the name goes |
| `subagents.checked` | what this was checked against: a CLI version, or `docs <date>` |

An override's `ways`, `accepts` and `names` replace the built-in ones when it sets them.

### Files

A CLI's own files outside any repository, for [`afk harness files`](../guides/harness-files.md). Paths take the same `~/`, `$NAME/rest` and `|` rules as `skills.dir`, with one difference: among plain paths the first that exists wins, so `"~/.config/opencode/opencode.json|~/.config/opencode/opencode.jsonc"` edits whichever file you have (the first when neither exists yet). A `$NAME/rest` alternative whose variable is set still wins outright. Leave a path out when the CLI has no such file or you don't know it.

An override file may set only part of `[files]`, such as one more `[[files.setting]]` for the default settings file. It is checked once it is laid over the built-in module.

| Field | Meaning |
|---|---|
| `files.instructions` | the global instruction file, read in every project |
| `files.agents` | the folder of user-level sub-agent definitions, one Markdown file each |
| `files.project_agents` | a repository's own sub-agent folder, relative to its root |
| `files.persona` | a file that sets the agent's character, such as Hermes' `SOUL.md` |
| `files.settings` | the global settings file |
| `files.settings_format` | `json` or `toml` |
| `files.checked` | what this was checked against: a CLI version, or `docs <date>` |

Each `[[files.setting]]` declares one setting AFK can change:

| Field | Meaning |
|---|---|
| `name` | AFK's name for it: `model`, `permissions`, `effort`, ... |
| `key` | where it sits: a dotted path in JSON (`permissions.defaultMode`); in TOML a top-level key or a key of a top-level table (`models.default`) |
| `flat` | true when the key is one JSON key with dots in its name (Kiro's `"chat.defaultModel"`), not a path |
| `kind` | `string`, `bool`, `int` or `enum` |
| `values` | an enum's values |
| `loosens` | values that let the CLI do more without asking; setting one gets a warning |
| `note` | what it does, shown beside it |

An override's paths replace the built-in ones when it sets them, and its `[[files.setting]]` list replaces the whole built-in list.

### Extensions

Each `[[extensions]]` declares one kind of thing the CLI loads besides MCP servers and skills, for [`afk harness extensions`](../guides/extensions.md). User paths take the `[files]` rules, except that `dir` and `file` read every `|` alternative that exists (OpenCode reads `commands/` and `command/` both, and `opencode.json` and `opencode.jsonc` both). When a `$NAME/rest` alternative's variable is set, only the alternatives whose variable is set count, even when none of them exists yet: the CLI reads its folder from the variable then, so `~/.claude/commands` isn't read while `CLAUDE_CONFIG_DIR` is set. Project paths are inside the repository. In a `json-array`, an element is a string or a `[name, options]` pair (OpenCode takes both); it is listed by its name, and a parked one goes back whole and in its place.

| Field | Meaning |
|---|---|
| `kind` | `hook`, `plugin`, `command`, `output-style`, `status-line` or `extension` |
| `format` | `files` (a folder of files, subfolders too), `folders` (a folder of folders that each hold `marker`; listed only), `claude-hooks` (the `hooks` object of a Claude Code settings file), `json-key` and `toml-key` (one key; TOML top-level only), `json-array` (each string of the array at `key`), `claude-plugins` (the JSON that `list` prints), `toml-tables` (each table under `key` in a TOML file, off when its `enabled` is false; listed only), `json-tables` (the same for each object under `key` in a JSON file, `.` for the top level) |
| `dir`, `project_dir`, `ext` | a `files` or `folders` kind's folders, and the file endings that count (`[".md"]`) |
| `marker` | the file that makes a folder an extension (`gemini-extension.json`) |
| `file`, `project_files`, `key` | a key kind's user file, the repository's files (each read), and the dotted key |
| `list`, `enable`, `disable` | the CLI's own commands for the kind; `{id}` and `{scope}` are filled in. With `enable` and `disable` AFK runs them instead of writing the CLI's files |
| `list_only` | true when AFK shows the kind but doesn't switch it (the CLI has no switch AFK has checked) |
| `state_file`, `state_table` | for hooks: a TOML file and table that say which hooks the CLI runs, keyed `<file>:<event_in_snake_case>:<group>:<hook>` with `enabled` (Codex's `[hooks.state]`) |
| `note` | shown beside the kind |
| `checked` | what this was checked against |

An override's `[[extensions]]` list replaces the whole built-in list.

### Skills

| Field | Meaning |
|---|---|
| `skills.dir` | where the CLI reads skills. `~/` is your home folder; `$NAME/rest` uses that variable when it is set to an absolute path. Alternatives are separated by `\|` and the first that applies wins: `"$CODEX_HOME/skills\|~/.codex/skills"`. Leave it out when the CLI has no skills folder |
| `skills.format` | `skill-md`: one folder per skill with a `SKILL.md` |
| `skills.verified` | the CLI version the folder was checked against |

See [Skills](../guides/skills.md).

### MCP

| Field | Meaning |
|---|---|
| `mcp.file` | the CLI's user-level MCP config file, with the same `~/`, `$NAME/rest` and `\|` rules as `skills.dir` |
| `mcp.format` | how servers are stored: `claude-json`, `codex-toml`, `opencode-json`, `gemini-json`, `copilot-json`, `agy-json`, `kimi-json`, `grok-toml` or `plain-json` (`command`/`args` or `url` only: a server with a token or env isn't written). Leave it out when the CLI has no MCP config AFK can write |
| `mcp.verified` | the CLI version the file and format were checked against |

See [MCP servers](../guides/mcp.md).

AFK only ever runs the `auth` commands and reads their exit code, or the one JSON field or words named above, then drops the output. It never reads the credentials a CLI writes.

### Signing in from another machine

`[auth.remote]` says how [`afk host` runs the CLI's sign-in for someone on another machine](../guides/remote-signin.md). A CLI without it isn't offered.

| Field | Meaning |
|---|---|
| `login` | the sign-in command, one that prints a link instead of needing a browser on this machine |
| `kind` | `device`: the CLI prints a link and a code to type on the vendor's page, and ends once you have; `paste`: it prints a link, then waits for the code the vendor's page shows |
| `link_hosts` | the only hosts a link may point at (lowercase host names). Required |
| `link_paths` | when set, the only paths a link may have |
| `link_after`, `code_after` | text the link, or the device code, comes after; anything before it is never offered. Without `code_after`, the code is looked for after the link |
| `code_pattern` | what a device code looks like, a Go regular expression (default `[A-Z0-9]{4,}(?:-[A-Z0-9]{4,})+`) |
| `paste_pattern`, `paste_hint` | for a paste sign-in: what the whole pasted code looks like (a Go regular expression the code must match in full), and what to say when it doesn't. Claude Code's code has a `#` in the middle, and given part of it Claude keeps waiting rather than failing |
| `timeout` | how long the whole sign-in may take, up to `1h` (default `10m`) |
| `checked` | what the output was checked against |

An override that sets `auth.remote.login` replaces the whole table.

`afk harness login` runs `auth.login` (or `auth.device_login` with `--device`) in your terminal, and `afk harness doctor` and `login` run `auth.status` and read its answer the same way discovery does. An override that sets `auth.status` replaces the whole check: the default's `status_json`, words and `status_via` don't carry over to the new command. `auth.expiry` and `auth.errors` are recorded but not used yet.
