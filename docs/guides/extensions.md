# Hooks, plugins and commands in each CLI: `afk harness extensions`

Besides MCP servers and skills, each agent CLI loads other things you or a plugin put in its files: hooks that run a command when something happens, plugins, slash commands, output styles, a status line. Most of them run code on your machine. `afk harness extensions` lists them for every installed CLI, with the command each hook runs, and turns any of them off and on again where the CLI keeps it.

These are the CLI's own hooks. [AFK's hooks](hooks.md) are a different thing: commands AFK itself runs when a run ends or a plan reaches a limit.

```text
$ afk harness extensions
Claude Code
  hook          PreToolUse[Bash]#3f9a1c  user     on   ~/bin/guard.sh
  hook          Stop#a1b2c3              project  on   notify-send done
  plugin        tidy@market              user     on   1.2.0
  command       git/pr                   user     on   ~/.claude/commands/git/pr.md
  output-style  terse                    user     off  ~/.claude/output-styles/terse.md
  status-line   statusLine               user     on   ~/.claude/status.sh

Codex
  hook          notify                   user     on                       python3 ~/notify.py
  hook          PreToolUse#5d21e0        user     off (switch in the CLI)  ~/bin/guard.sh
  plugin        app-tools@openai-bundled user     on (switch in the CLI)   ~/.codex/config.toml
```

A long hook command is cut to its first 80 characters in this listing; `--json` has all of it.

The repository's own ones are listed too, from the folder you are in or `--repo <dir>` (the control panel uses the project it was started for) (your home folder doesn't count as one, since its `.claude` folder is your user one). `--json` prints [`afk-harness-extensions/1`](../reference/json.md#harness-extensions-afk-harness-extensions1).

## What AFK knows today

Each CLI's [harness module](../reference/harness-manifests.md#extensions) declares where it keeps each kind. A vendor change is a change to that one file.

| CLI | Kinds | Where | Checked against |
|---|---|---|---|
| Claude Code | plugins | `claude plugin list --json`, `enable` and `disable` | 2.1.333 `--help` |
| | hooks, status line | `hooks` and `statusLine` in `~/.claude/settings.json` (under `$CLAUDE_CONFIG_DIR` when it is set), and in a repository's `.claude/settings.json` and `.claude/settings.local.json` | its documentation, 1 December 2026 |
| | commands, output styles | `~/.claude/commands`, `~/.claude/output-styles`, and the repository's `.claude/...` folders | its documentation |
| Codex | hook | `notify` in `~/.codex/config.toml` (under `$CODEX_HOME` when it is set), run when a turn ends | its documentation |
| | hooks | `~/.codex/hooks.json`, on or off as its `[hooks.state]` table in `config.toml` says; listed only | codex-cli 0.172.0 install |
| | plugins | the `[plugins."<name>"]` tables in `config.toml`, on or off by their `enabled`; listed only | codex-cli 0.172.0 install |
| | commands | custom prompts in `~/.codex/prompts` | its documentation |
| OpenCode | plugins | `~/.config/opencode/plugins` (and `plugin`; under `$XDG_CONFIG_HOME` when it is set), `.opencode/plugins`, and the `plugin` list in `opencode.json` and `tui.json`. A plugin file that a list loads by its `file://` URL is listed once, as that list entry, whether it is on or off | its documentation; `tui.json` on opencode 2.4.3 |
| | commands | `~/.config/opencode/commands` (and `command`), `.opencode/commands` | its documentation |
| Antigravity | hooks | each hook in `~/.gemini/config/hooks.json`, off when its `enabled` is false; listed only | agy 1.5.22 |
| | plugins | `plugins` in `~/.gemini/config/config.json`, each with `enabled`; listed only (switch one with `agy plugin enable` or `disable`) | agy 1.5.22 |
| Copilot CLI | hooks | one JSON file each in `~/.copilot/hooks` and `.github/hooks` | copilot 1.0.118 |
| | plugins | `copilot plugin list --json`, `enable` and `disable` | copilot 1.0.118 |
| Grok CLI | hooks | one JSON file each in `~/.grok/hooks` and `.grok/hooks` | its user guide (1.0.97) |
| | plugins | `grok plugin list --json`, `enable` and `disable` | its user guide (1.0.97) |
| Kiro CLI | hooks | one JSON file each in `~/.kiro/hooks` and `.kiro/hooks` | kiro-cli 3.8 |
| Qwen Code | hooks | the `hooks` object of `~/.qwen/settings.json`, in Claude Code's shape; listed only | qwen 0.29.2 |
| | extensions | folders in `~/.qwen/extensions` holding `qwen-extension.json`; listed only | qwen 0.29.2 |
| Devin CLI | hooks | the `hooks` object of `~/.config/devin/config.json`; listed only | devin 3000.15 |
| pi | extensions | `~/.pi/agent/extensions/*.ts` and `*.js`, and `.pi/extensions` | its docs (1.7.0) |
| Gemini CLI | extensions | `~/.gemini/extensions`, listed only | its documentation |
| | commands | `~/.gemini/commands`, `.gemini/commands` | its documentation |
| Pi and the others | not known yet | | |

Claude Code's hooks and plugins, Codex's hooks and plugins, and OpenCode's plugin folders and `tui.json` have been checked on an install (1 December 2026). Codex has no command to switch one hook or plugin, so AFK lists them and says where to switch them.

A hook's name is its event, its matcher in brackets, and a short hash of what it runs, so the same hook keeps its name. A command's name is its path in the folder without the extension (`git/pr`).

## Off and on

```sh
afk harness extensions off claude hook 'PreToolUse[Bash]#3f9a1c'
afk harness extensions on claude hook 'PreToolUse[Bash]#3f9a1c'
afk harness extensions off claude plugin tidy@market
```

How AFK switches one depends on the kind:

- Where the CLI has its own command for it, AFK runs that command and writes nothing itself. Claude Code's plugins are turned off with `claude plugin disable <id> --scope <scope>`.
- Anything else is moved out of the CLI's files into AFK's state (`~/.local/state/afk/parked`). A command or output style file is moved there whole. A hook, a status line, Codex's `notify` or an OpenCode plugin entry is taken out of its settings file. The settings file is backed up first under `~/.local/state/afk/backups/extensions`, and is read back. In a JSON file nothing is lost and keys keep the order the file had, and one put back keeps the order it was written in even when nothing like it is left in the file (a key new to its place goes last), but the file is written with two-space indentation, so a file written that way already comes back byte for byte. A TOML file keeps its other lines and comments. A JSON file with comments is left alone, with a message to change it in the CLI.
- `on` puts it back where it was, as it was: a hook goes back into its own group at its place (a group of its own again if it was alone in one; AFK keeps track of its group and its order through its own changes, so hooks switched off and on in any order come back as they were, even when two groups look the same; if the group was changed by hand since, it gets a group of its own there instead, which runs it the same way), and an OpenCode plugin goes back to its place in the list, options and all. A TOML number comes back as the kind it was, so `1.0` stays a float. A key under another (`ui.statusLine`) isn't put back over a value that is no longer an object (a `null` included); AFK says so and keeps its copy. If one by that name was made there since, AFK leaves both alone and says where its copy is. If AFK's copy of a file is gone (its state was cleared), it says so and stops listing it.
- A kind AFK only lists (Gemini CLI's extensions) is switched in the CLI: `gemini extensions disable <name>`.

`off` looks only at the ones that are on and `on` at the ones that are off, so a parked one and one made since by the same name don't get in each other's way. Between two that are both on (the same status line in a repository's `.claude/settings.json` and `.claude/settings.local.json`), `--scope` (`user`, `project`, or a plugin's own scope such as `local`) and `--path <file>` pick one. Two identical hooks in one file are switched one at a time. The CLI picks a change up when it next starts. Turning a repository's file off moves it out of the repository, so git shows it as deleted until you turn it on again.

Claude Code also has `disableAllHooks` in its settings, which turns every hook off at once. A plugin can add its own commands, agents, skills, hooks and MCP servers; `claude plugin details <name>` lists them.

## On the Harnesses tab

`f` on an installed CLI opens its files, settings and extensions. On an extension, `↵` turns it on or off. The selected one shows the command it runs or its path.

## What it doesn't do yet

- Install a hook or plugin from a pack. Packs still carry only route rules and leaderboards.
- Write one hook for several CLIs at once. Each CLI names its events differently, so this comes later.
- Mark the hooks a Claude Code plugin added. They live in the plugin, not your settings, and AFK doesn't read them yet.

[`afk serve`](serve.md) runs keep every CLI's hooks and plugins out already, as before.
