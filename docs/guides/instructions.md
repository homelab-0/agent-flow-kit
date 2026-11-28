# Project instructions

A project's instructions are the file that tells an agent how to work in the repository: its conventions, its commands, what not to touch. Every agent CLI reads one, but not all of them read the same name. When AFK routes a task to a CLI that reads another file than the one your project has, that CLI starts without your rules and nothing tells you.

AFK checks this for the project you are in, warns before such a run, and can fix it.

`AGENTS.md` at the root of the repository is the source. Most CLIs read it themselves.

## What each CLI reads

This comes from each CLI's own documentation, kept in its [manifest](../reference/harness-manifests.md#instructions). AFK looks at the root of the repository only.

| CLI | Reads at the root |
|---|---|
| Claude Code | `CLAUDE.md`, `.claude/CLAUDE.md` or `CLAUDE.local.md`. `AGENTS.md` only when none of those exists, and only from version 2.1.277 |
| Codex | `AGENTS.override.md` if there is one, else `AGENTS.md` |
| OpenCode | `AGENTS.md`, else `CLAUDE.md` |
| Grok CLI | `AGENTS.md` and `CLAUDE.md`, both |
| Antigravity CLI | `AGENTS.md` and `GEMINI.md`, both |
| Pi | `AGENTS.override.md` if there is one, else `AGENTS.md`, else `CLAUDE.md` |
| Gemini CLI | `GEMINI.md` |
| Copilot CLI | `AGENTS.md`, `.github/copilot-instructions.md`, `CLAUDE.md`, `GEMINI.md`, all of them |
| Cursor CLI | `AGENTS.md` and `CLAUDE.md`, both |
| Qwen Code | `QWEN.md` and `AGENTS.md`, both |
| Kiro, Kimi, Devin | unknown: AFK says so and warns about nothing |

None of this has been checked against a signed-in install yet; it is what each vendor's documentation said on 28 November 2026. A setting inside a CLI can change it (Claude Code's "Project instructions", Gemini CLI's `context.fileName`), and AFK doesn't read those settings. If a CLI on your machine reads something else, [override its manifest](../reference/harness-manifests.md#overriding-a-manifest).

Two cases cause most of the trouble:

- **A project with only a `CLAUDE.md`.** Claude Code, OpenCode, Grok and Pi read it. Codex and Antigravity read nothing.
- **A project with an `AGENTS.md` and a `CLAUDE.md` you wrote.** Claude Code reads the `CLAUDE.md` and stops there, so whatever is only in `AGENTS.md` never reaches it.

## See where you stand

```text
$ afk instructions
Project: /home/you/work/app
Source:  AGENTS.md
Files:   AGENTS.md (the source), CLAUDE.md (yours)

claude  ! shadowed  reads CLAUDE.md, which doesn't include AGENTS.md
codex   ok          reads AGENTS.md
gemini  ! missing   doesn't read AGENTS.md

afk instructions sync writes the file gemini needs.
afk instructions link CLAUDE.md adds a line to CLAUDE.md that includes AGENTS.md, for claude. afk instructions adopt CLAUDE.md makes it the source instead.
```

Each installed CLI has one of these states:

| State | Meaning |
|---|---|
| `ok` | the project's instructions reach it: it reads `AGENTS.md`, or a file that includes it |
| `missing` | it reads none of the project's instruction files |
| `shadowed` | it reads a file you wrote that leaves `AGENTS.md` out |
| `stale` | it reads AFK's copy of an older `AGENTS.md` |
| `-` | the project has no instructions file at all, so there is nothing to miss |
| `unknown` | its manifest doesn't say what it reads |

`--json` prints the same as `afk-instructions/1`. `--repo <dir>` looks at another project.

## The warning

When the CLI a task is about to go to is `missing`, `shadowed` or `stale`, AFK says so:

- on the route card, under the routes, for the route that is selected
- in `--explain`, as an `instructions:` line
- before a one-shot run (`afk -p`), on stderr

```text
 ! codex would start without this project's instructions: it reads none of
   this project's instructions (CLAUDE.md) (afk instructions adopt CLAUDE.md
   shares them)
```

It is a warning, and the run goes ahead. `afk config set instructions.warn false`, or the switch on the Config tab, turns it off. A CLI in the `unknown` state is never warned about.

## Fixing it

There are three commands. Only the first works without asking, because it never touches a file you wrote.

### sync: write what is missing

```sh
afk instructions sync
```

For each CLI that reads another name than `AGENTS.md`, AFK writes that CLI's file when it isn't there:

- a **pointer** where the CLI can include a file. For Claude Code and Gemini CLI that is one line, `@AGENTS.md`, so the file never goes out of date.
- a **copy** where it can't. A copy goes `stale` when `AGENTS.md` changes, and the next `sync` refreshes it.

The first line of each file says AFK wrote it and that `AGENTS.md` is the one to edit. If you edit AFK's file anyway, it counts as yours from then on and `sync` leaves it alone.

`sync` never overwrites a file you wrote. `--dry-run` shows what it would write.

### link: keep your file beside AGENTS.md

```sh
afk instructions link CLAUDE.md
```

Adds one line at the top of your file that includes `AGENTS.md`, in the form the CLIs that read that file understand. The rest of the file stays as it is. Use this when `CLAUDE.md` holds things that are only for Claude.

### adopt: make your file the source

```sh
afk instructions adopt CLAUDE.md
```

The file's text becomes `AGENTS.md`, and the file becomes a pointer to it. Use this for a project that only has a `CLAUDE.md`.

When the project already has an `AGENTS.md` that says something else, `adopt` stops and tells you. `--replace` goes ahead and replaces `AGENTS.md` with the file's text; `link` keeps both.

`link` and `adopt` show what they will change and ask before they do it. `-y` answers yes, and without a terminal they need it. `--dry-run` shows the change and stops.

## What gets committed

A file AFK writes with `sync` is listed in the repository's `.git/info/exclude`, so it stays out of your commits and out of `git status`. Your teammates run `afk instructions sync` themselves, or don't need the file.

To commit AFK's files instead, turn `instructions.commit` on (`afk config set instructions.commit true`, or the Config tab). AFK then lists nothing and takes its earlier entries out.

A file you wrote is never listed. That includes the pointer `adopt` leaves in place of your `CLAUDE.md`: it replaced a file of yours, so it is yours to commit.

## In the TUI

The Config tab has a **Project instructions** group for the project AFK is running in: the two settings, one line per installed CLI with its state, and a row for each fix that applies. `↵` on a fix row shows exactly what will change and asks before doing it. See [the control panel](control-panel.md#project-instructions).

## What AFK doesn't do

- It doesn't look below the root. A CLI may also read an `AGENTS.md` in a subfolder; that is between you and the CLI.
- It doesn't read your personal or override files for you. A `CLAUDE.local.md` or an `AGENTS.override.md` is yours alone: AFK tells you when one hides `AGENTS.md` from a CLI and offers no change to it. For Claude Code with only a `CLAUDE.local.md`, `sync` writes a `CLAUDE.md` pointer, which Claude reads alongside your personal file.
- It doesn't merge two files that disagree. That is a decision about your project's rules, so it is yours.
- It doesn't run a CLI to find out what it reads. A CLI's version is the only thing AFK asks it (`--version`), once per install, to know whether an older Claude Code reads `AGENTS.md`.
