# AFK's state on your terminal tab

Some terminals show what the agent in each tab is doing: working, waiting for you, or done. [Orca](https://github.com/stablyai/orca) does this for the agent CLIs it knows. AFK reports its own state the same way, so an AFK tab shows it too.

## What AFK reports

| When | State | Message |
|---|---|---|
| AFK opens, and when you come back from a CLI you were handed to | idle | |
| You send a task | working | `routing` |
| AFK has picked a route and the CLI is at work | working | the route, such as `claude / opus · high` |
| The CLI answered | done | the route that answered |
| No CLI answered | error | `no answer` |
| You stopped the turn | idle | |
| `/second` or `/switch` is at work | working | `second opinion`, `writing a handoff note` |
| It is ready | done | `second opinion`, `handoff note` |
| You hand the tab to a CLI (ctrl+o on the route card, `/open`), and when AFK exits | cleared | |

Back at the composer after a task, the tab keeps showing done or error until you send the next one, so you can see at a glance which tab has something for you.

After you hand the tab to a CLI, AFK clears its own report. Claude Code, Codex, Grok and pi then report for themselves, because the tab is theirs until you come back.

AFK reports with the Program Status Protocol (OSC 7501), as `app=afk`. It never reports into output that isn't a terminal, so `afk -p`, `afk bg`, `afk serve`, `afk acp` and `afk mcp serve` send nothing.

## The setting

`terminal.status` (Config tab, Conversations group):

- `auto` (the default) reports only in a terminal known to read it. Today that is Orca, which AFK recognizes by the `ORCA_PANE_KEY` variable Orca sets in each tab.
- `on` reports in any terminal. A terminal that doesn't read OSC 7501 ignores it.
- `off` never reports.

A change made on the Config tab applies as soon as you leave the tabs. Switching it off clears what AFK reported. A terminal narrower than 40 columns, or `TERM=dumb`, gets AFK's plain-text mode, which reports nothing.

```toml
[terminal]
status = "on"
```

## CLIs AFK runs in the background

A terminal that watches its agents through hooks, as Orca does, tells its tabs apart by a few variables it sets in each one (`ORCA_PANE_KEY`, `ORCA_AGENT_PANE`, `ORCA_AGENT_LAUNCH_TOKEN`, and the `ORCA_AGENT_HOOK_` ones). If a CLI that AFK runs headless kept them, its hooks would report into AFK's tab as if the tab were that CLI's. So AFK removes them before it runs a CLI headless, or asks one for its plan, models or usage. Every other variable is kept, including the ones an agent needs to use the terminal's own command line.

A CLI you are handed to (ctrl+o, `/open`) keeps them. It is the program in the tab then, the same as if you had started it there yourself.

## AFK in Orca

Today, open a terminal tab in Orca and run `afk`. The tab shows AFK's state as above. Orca's agent picker and its Settings → Agents list don't include AFK, because Orca's list of agents is built in and its plugins can't add one yet.

Orca's Chat view runs most of its agents over the [Agent Client Protocol](acp.md). Once Orca lets you add an ACP agent of your own, register `afk acp` there, as you would in Zed.
