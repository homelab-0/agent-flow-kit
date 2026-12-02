# Hooks

A hook is a command of yours that AFK runs when something happens: a run ends, a plan reaches a limit, a conversation moves to another CLI. Use one to get a desktop notification, post to a chat, log runs somewhere of your own, or start something else when a run is done.

The hooks inside each CLI (Claude Code's `hooks` in its settings, Codex's `notify`) are listed and switched with [`afk harness extensions`](extensions.md).

```toml
[[hook]]
on = "run.end"
run = ["notify-send", "AFK", "{text}"]

[[hook]]
on = "limit.alert"
run = ["ntfy", "publish", "my-alerts", "{text}"]
```

You can add, change and remove hooks in the **Config** tab, under Hooks. The add row takes the event, then the program and its arguments: `run.end notify-send AFK "{text}"`. From the command line, `afk hooks add run.end -- notify-send AFK "{text}"` does the same. `afk hooks` lists them and `afk hooks remove 2` takes one out.

## Events

| Event | When |
|---|---|
| `route.chosen` | AFK has the route a prompt will run on: the card's pick, a follow-up's CLI, or the route `afk -p` chose |
| `run.start` | a CLI starts. A run that fails over to another route starts again, so this can fire more than once for one prompt |
| `run.end` | a run ended, however it ended: `outcome` is `ok`, `failed` or `stopped`. A route that couldn't be started ends this way too, as `failed` |
| `run.failed` | a run failed, after any failover. It fires with `run.end`, not in place of it |
| `needs.you` | AFK stopped and is waiting on you: a run you started in AFK or with `afk -p` failed with no route left to try, or AFK couldn't pick a route for the prompt at all. Served calls, `afk acp` turns, race sides, second opinions and `/switch`'s summary don't raise it, and neither do a mistyped command or a Ctrl+C |
| `limit.alert` | a [limit alert](pools.md#limit-alerts) went off. Each alert reaches the hooks once, whether the TUI, a status bar or `afk pools check` saw it first |
| `conversation.switch` | `/switch` moved the conversation to another CLI, or AFK [rolled it over](route-card.md#starting-afresh-when-the-session-fills) to a fresh session of the same CLI |

A hook fires for the runs AFK starts: in AFK, with `afk -p`, a CLI opened from the route card, `afk race`, `/second`, `/switch --summary` served calls (`afk serve`) runs [`afk mcp serve`](mcp-serve.md) starts and turns from an editor through [`afk acp`](acp.md). `where` says which (`here`, `print`, `open`, `race`, `second`, `switch`, `serve`, `mcp`, `acp`).

## What a hook gets

The event is one line of JSON on the hook's stdin, schema `afk-hook-event/1`. Only the fields that apply are set:

```json
{"schema":"afk-hook-event/1","event":"run.end","at":"2026-11-29T14:02:11Z",
 "text":"claude / claude-opus-4-5 finished in 2m 5s","where":"here",
 "cli":"claude","model":"claude-opus-4-5","pool":"anthropic-max","task":"coding_standard",
 "mode":"edits","dir":"/home/you/src/app","exit":0,"outcome":"ok","duration_s":125,
 "tried":["claude/claude-opus-4-5"]}
```

For a run AFK starts headless (`afk -p`, a turn in AFK's own screen, a race side, a background run, a served call), `mode` is the permission mode the run ran in once it started (`run.start`, `run.end`, `run.failed`, and the `needs.you` after a failed run), which can differ from the one asked for: a CLI that can't run a mode runs a stricter one, and Codex asked for `edits` in a race or background run's worktree runs `auto` ([permissions](permissions.md#edits-in-a-runs-own-worktree)). Before a run starts (`route.chosen`), or when the route that failed never started, it is the mode asked for. A CLI AFK opens for you to work in has no `mode`.

A failed run adds `error` (at most 600 bytes). A `limit.alert` has `alert` (`id`, `pool`, `kind`, `window`, `level`, `threshold`, `resets_at`), and a `conversation.switch` has `from` (`cli`, `model`) with `cli` the CLI it moved to. AFK never puts the prompt you typed in it. `text` and `error` can still quote what a CLI printed, and a failed run's error can include part of the model's answer, which may repeat your prompt or text from files the model read.

An argument of `run` may hold placeholders, which AFK fills in from the event: `{event}` `{text}` `{cli}` `{model}` `{pool}` `{task}` `{mode}` `{where}` `{exit}` `{outcome}` `{duration}` `{dir}`. One the event has no value for becomes empty. `{text}` is the line AFK would show you, so `["notify-send", "AFK", "{text}"]` makes sense for every event. A value never spans lines.

## How a hook runs

- `run` is an argument list. No shell runs it, so nothing in it is expanded: a pipe or `$VAR` is passed as it is. For a shell, say so: `["sh", "-c", "jq -r .text >> ~/afk-runs.log"]`.
- Never put a placeholder inside a shell script. `["sh", "-c", "echo {text} >> log"]` hands the shell text a CLI or a model wrote, and it would run what is in it. Read the event from stdin, as above, or pass the value as an argument of its own: `["sh", "-c", "echo \"$1\" >> log", "sh", "{text}"]`.
- The program, the first item, can't hold a placeholder: a value AFK got from a CLI never decides what runs.
- It starts in your home folder with AFK's environment (your API and gateway keys included, if AFK has them), in a process group of its own, so the Ctrl+C you press in AFK doesn't reach it.
- It has 10 seconds. Then it is stopped, with what it started. On Linux and macOS, whatever it leaves running in the background is stopped when it ends, too, including a program it handed something to in the same process group; a hook is for something quick. To start something that outlives the hook, hand it to a service manager, such as `systemd-run --user prog` on Linux: a process the hook puts in the background itself is stopped with it, and one that escapes the group but still writes to the hook's output loses that output a second after the hook ends. On Windows only the hook itself is stopped.
- AFK keeps the first 4 KB of what it prints and reads past the rest, so a chatty hook fills neither memory nor disk.
- It never fails a run and never holds one up: AFK goes on while it runs. When AFK is about to exit, it waits for the hooks still running, about 13 seconds at most (their 10, and a moment to collect what they printed). That includes `afk pools --line`, so a slow `limit.alert` hook holds a status bar's call that long, once per alert.
- What it prints, and how it ended, goes to `~/.local/state/afk/hooks.log` (first 4 KB of output per run). The log moves to `hooks.log.1` past 1 MB.

## Trying a hook

`afk hooks test run.end` runs the hooks for that event now, with a test event (`"test": true`, `where` is `test`, and only `text` and `dir` are set), and shows what each printed and how it ended. The test is logged too.

## Only your own config

Hooks live only in `config.toml`. A project's `.afk/config.json` can't add one, and AFK ignores it if it tries, so cloning a repository never gives it a way to run a command through AFK. A hook AFK can't run (an event it doesn't know, a placeholder it doesn't fill in, a placeholder in the program) never runs, and AFK warns about it with its line; the rest of config.toml still loads. `afk hooks` and the Config tab still list it in its place, marked `ignored` with the reason, so `afk hooks remove <n>` can take it out. The Config tab and `afk hooks add` refuse to write one.
