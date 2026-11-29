# Hooks

A hook is a command of yours that AFK runs when something happens: a run ends, a plan reaches a limit, a conversation moves to another CLI. Use one to get a desktop notification, post to a chat, log runs somewhere of your own, or start something else when a run is done.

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
| `run.end` | a run ended, however it ended: `outcome` is `ok`, `failed` or `stopped` |
| `run.failed` | a run failed, after any failover. It fires with `run.end`, not in place of it |
| `needs.you` | AFK stopped and is waiting on you: a run you started in AFK or with `afk -p` failed with no route left to try, or AFK couldn't pick a route for the prompt at all. Served calls, race sides and second opinions don't raise it |
| `limit.alert` | a [limit alert](pools.md#limit-alerts) went off. Each alert reaches the hooks once, whether the TUI, a status bar or `afk pools check` saw it first |
| `conversation.switch` | `/switch` moved the conversation to another CLI |

A hook fires for the runs AFK starts: in AFK, with `afk -p`, a CLI opened from the route card, `afk race`, `/second`, `/switch --summary` and served calls (`afk serve`). `where` says which (`here`, `print`, `open`, `race`, `second`, `switch`, `serve`).

## What a hook gets

The event is one line of JSON on the hook's stdin, schema `afk-hook-event/1`. Only the fields that apply are set:

```json
{"schema":"afk-hook-event/1","event":"run.end","at":"2026-11-29T14:02:11Z",
 "text":"claude / claude-opus-4-5 finished in 2m 5s","where":"here",
 "cli":"claude","model":"claude-opus-4-5","pool":"anthropic-max","task":"coding_standard",
 "mode":"edits","dir":"/home/you/src/app","exit":0,"outcome":"ok","duration_s":125,
 "tried":["claude/claude-opus-4-5"]}
```

A failed run adds `error` (at most 600 bytes). A `limit.alert` has `alert` (`id`, `pool`, `kind`, `window`, `level`, `threshold`, `resets_at`), and a `conversation.switch` has `from` (`cli`, `model`) with `cli` the CLI it moved to. The prompt you typed is never in it.

An argument of `run` may hold placeholders, which AFK fills in from the event: `{event}` `{text}` `{cli}` `{model}` `{pool}` `{task}` `{mode}` `{where}` `{exit}` `{outcome}` `{duration}` `{dir}`. One the event has no value for becomes empty. `{text}` is the line AFK would show you, so `["notify-send", "AFK", "{text}"]` makes sense for every event. A value never spans lines.

## How a hook runs

- `run` is an argument list. No shell runs it, so nothing in it is expanded: a pipe or `$VAR` is passed as it is. For a shell, say so: `["sh", "-c", "jq -r .text >> ~/afk-runs.log"]`.
- The program, the first item, can't hold a placeholder: a value AFK got from a CLI never decides what runs.
- It starts in your home folder with AFK's environment, in a process group of its own, so the Ctrl+C you press in AFK doesn't reach it.
- It has 10 seconds. Then it is stopped, with what it started.
- It never fails a run and never holds one up: AFK goes on while it runs. When AFK is about to exit, it waits for the hooks still running, up to their 10 seconds.
- What it prints, and how it ended, goes to `~/.local/state/afk/hooks.log` (first 4 KB of output per run). The log moves to `hooks.log.1` past 1 MB.

## Trying a hook

`afk hooks test run.end` runs the hooks for that event now, with a test event (`"test": true`, `where` is `test`, and only `text` and `dir` are set), and shows what each printed and how it ended. The test is logged too.

## Only your own config

Hooks live only in `config.toml`. A project's `.afk/config.json` can't add one, and AFK ignores it if it tries, so cloning a repository never gives it a way to run a command through AFK. A hook config.toml can't read (a wrong event, a placeholder AFK doesn't know, a placeholder in the program) is an error naming its line, like any other setting.
