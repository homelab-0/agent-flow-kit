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
  hook          notify                   user     on   python3 ~/notify.py
```

The repository's own ones are listed too, from the folder you are in or `--repo <dir>` (your home folder doesn't count as one, since its `.claude` folder is your user one). `--json` prints [`afk-harness-extensions/1`](../reference/json.md#harness-extensions-afk-harness-extensions1).

## What AFK knows today

Each CLI's [harness module](../reference/harness-manifests.md#extensions) declares where it keeps each kind. A vendor change is a change to that one file.

| CLI | Kinds | Where | Checked against |
|---|---|---|---|
| Claude Code | plugins | `claude plugin list --json`, `enable` and `disable` | 2.1.333 `--help` |
| | hooks, status line | `hooks` and `statusLine` in `~/.claude/settings.json`, and in a repository's `.claude/settings.json` and `.claude/settings.local.json` | its documentation, 1 December 2026 |
| | commands, output styles | `~/.claude/commands`, `~/.claude/output-styles`, and the repository's `.claude/...` folders | its documentation |
| Codex | hook | `notify` in `~/.codex/config.toml`, run when a turn ends | its documentation |
| | commands | custom prompts in `~/.codex/prompts` | its documentation |
| OpenCode | plugins | `~/.config/opencode/plugins` (and `plugin`), `.opencode/plugins`, and the `plugin` list in `opencode.json` | its documentation |
| | commands | `~/.config/opencode/commands` (and `command`), `.opencode/commands` | its documentation |
| Gemini CLI | extensions | `~/.gemini/extensions`, listed only | its documentation |
| | commands | `~/.gemini/commands`, `.gemini/commands` | its documentation |
| Pi and the others | not known yet | | |

Only Claude Code's plugin commands have been run on an install so far.

A hook's name is its event, its matcher in brackets, and a short hash of what it runs, so the same hook keeps its name. A command's name is its path in the folder without the extension (`git/pr`).

## Off and on

```sh
afk harness extensions off claude hook 'PreToolUse[Bash]#3f9a1c'
afk harness extensions on claude hook 'PreToolUse[Bash]#3f9a1c'
afk harness extensions off claude plugin tidy@market
```

How AFK switches one depends on the kind:

- Where the CLI has its own command for it, AFK runs that command and writes nothing itself. Claude Code's plugins are turned off with `claude plugin disable <id> --scope <scope>`.
- Anything else is moved out of the CLI's files into AFK's state (`~/.local/state/afk/parked`). A command or output style file is moved there whole. A hook, a status line, Codex's `notify` or an OpenCode plugin entry is taken out of its settings file. The settings file is backed up first under `~/.local/state/afk/backups/files`, keeps its other keys in their order (a TOML file keeps its other lines and comments), and is read back. A JSON file with comments is left alone, with a message to change it in the CLI.
- `on` puts it back where it was, as it was: a hook goes back into the group with its matcher. If one by that name was made there since, AFK leaves both alone and says where its copy is.
- A kind AFK only lists (Gemini CLI's extensions) is switched in the CLI: `gemini extensions disable <name>`.

`--scope user` or `--scope project` picks between two of the same name. The CLI picks a change up when it next starts. Turning a repository's file off moves it out of the repository, so git shows it as deleted until you turn it on again.

Claude Code also has `disableAllHooks` in its settings, which turns every hook off at once. A plugin can add its own commands, agents, skills, hooks and MCP servers; `claude plugin details <name>` lists them.

## On the Harnesses tab

`f` on an installed CLI opens its files, settings and extensions. On an extension, `↵` turns it on or off. The selected one shows the command it runs or its path.

## What it doesn't do yet

- Install a hook or plugin from a pack. Packs still carry only route rules and leaderboards.
- Write one hook for several CLIs at once. Each CLI names its events differently, so this comes later.
- Mark the hooks a Claude Code plugin added. They live in the plugin, not your settings, and AFK doesn't read them yet.

[`afk serve`](serve.md) runs keep every CLI's hooks and plugins out already, as before.
