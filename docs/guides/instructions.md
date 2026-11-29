# Project instructions

A project's instructions are the file that tells an agent how to work in the repository: its conventions, its commands, what not to touch. Every agent CLI reads one, but not all of them read the same name. When AFK routes a task to a CLI that reads another file than the one your project has, that CLI starts without your rules and nothing tells you.

AFK checks this for the project you are in, warns before such a run, and can fix it.

`AGENTS.md` at the root of the repository is the source. Most CLIs read it themselves.

## What each CLI reads

This comes from each CLI's own documentation, kept in its [manifest](../reference/harness-manifests.md#instructions). AFK looks at the root of the repository only.

| CLI | Reads at the root |
|---|---|
| Claude Code | `CLAUDE.md`, `.claude/CLAUDE.md` or `CLAUDE.local.md`. `AGENTS.md` only when none of those exists, and only from version 2.1.277. When AFK can't learn the installed version it takes it to be older |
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
afk instructions link CLAUDE.md adds a line to CLAUDE.md that includes AGENTS.md, for claude. afk instructions adopt CLAUDE.md --replace makes it the source instead, in place of what AGENTS.md says now.
```

The commands under the table are printed as they run. AFK plans each one before it names it, so `adopt` carries `--replace` when `AGENTS.md` says something else, and a command that would be refused isn't printed: the row's note says why AFK has no change to offer. When a CLI reads several files of yours and the first can't take a change, the row names the next one that can.

Each installed CLI has one of these states:

| State | Meaning |
|---|---|
| `ok` | the project's instructions reach it: it reads `AGENTS.md`, or a file that includes it |
| `missing` | it reads none of the project's instruction files |
| `shadowed` | it reads a file you wrote that leaves `AGENTS.md` out |
| `stale` | it reads AFK's copy of an older `AGENTS.md`, or a file of AFK's that has no line this CLI understands |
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

- a **pointer** where the CLI can include a file. For Claude Code and Gemini CLI that is one line, `@AGENTS.md`, so the file never goes out of date. Each CLI gets the line in its own form, and a file in a folder names the path from there: `.claude/CLAUDE.md` gets `@../AGENTS.md`.
- a **copy** where it can't. A copy goes `stale` when `AGENTS.md` changes, and the next `sync` refreshes every copy that is out of date.

The first line of each file says AFK wrote it and that `AGENTS.md` is the one to edit. It also carries a SHA-256 of the rest of the file, which is how AFK knows whether anyone changed it. If you edit AFK's file anyway, it counts as yours from then on: `sync` leaves it alone and takes it off the list of files kept out of commits.

`sync` never overwrites a file you wrote, and that includes a link: where the file's name is already a symlink, even one whose target is missing, AFK leaves it and says so. A link is never written through either. When a name a CLI reads is a link to one of AFK's copies elsewhere in the project, `sync` refreshes the copy and leaves the link as it is. When the copy a link leads to is outside the project, AFK has no file it may write: `afk instructions` shows the CLI as `stale` with no fix and says why. `--dry-run` shows what it would write.

`AGENTS.md` itself can be a link. The file it leads to is then the source, whatever its first line says, so `sync` never writes it, and neither does anything else.

### link: keep your file beside AGENTS.md

```sh
afk instructions link CLAUDE.md
```

Adds one line at the top of your file that includes `AGENTS.md`, in the form of each CLI that gets `AGENTS.md` only through that file. A CLI that reads `AGENTS.md` itself needs no line. The rest of the file stays as it is, with its own line endings. Use this when `CLAUDE.md` holds things that are only for Claude.

`link` writes that one line and nothing else. When another CLI still needs a file of its own, AFK says so afterwards and `sync` writes it.

Name the file the way `afk instructions` prints it. `CLAUDE.md` and `.github/copilot-instructions.md` are paths from the root of the project, and they mean those files from any folder of the repository, so the command AFK prints always works where you are. Any other path is taken as your shell takes it, from the folder you are in: `afk instructions link ../CLAUDE.md`, `./CLAUDE.md` for a file of that name in a subfolder, or an absolute path. A path with `.` or `..` in the middle of it (`sub/../CLAUDE.md`) is a path too, and is read from the folder you are in, whether or not a file is there. `--repo` doesn't change that. When a folder such as `.claude` is a link to another folder of the project, `./.claude/CLAUDE.md` and its absolute path mean the same file as `.claude/CLAUDE.md`: the name the CLI opens. The same goes for `adopt`.

An include counts when a CLI would follow it. AFK doesn't count a line inside a fenced code block or inside an HTML comment (`<!-- @AGENTS.md -->`): the first is an example, and AFK can't tell that a CLI follows the second, so it takes it that the CLI doesn't.

### adopt: make your file the source

```sh
afk instructions adopt CLAUDE.md
```

The file's text becomes `AGENTS.md`. What is left in the file depends on who reads it:

- a pointer, for the CLIs that get `AGENTS.md` only through that file
- a copy, when one of those CLIs can't include a file
- one line that says where the text went, when every CLI AFK knows of that reads the file reads `AGENTS.md` too. A second copy there would only say everything twice and go out of date. A tool AFK doesn't know that reads only that file finds the one line and no rules, so the plan says this before you agree.

With `AGENTS.md` in place, the CLIs that read another name need their file too, so `adopt` also writes what `sync` would write. Those files are part of what it shows you before it asks:

```text
AGENTS.md is created from CLAUDE.md.
CLAUDE.md becomes a pointer to AGENTS.md.
GEMINI.md is written for gemini: a pointer to AGENTS.md.
Go ahead? [y/N]
```

A line that is nothing but an include of `AGENTS.md` (the one `link` adds, in any form AFK counts as an include) is left out of the text that becomes `AGENTS.md`, which would otherwise include itself. When the include shares its line with anything of yours, a sentence ("See @AGENTS.md for the rest") or a comment, AFK doesn't rewrite the line: `adopt` stops, shows it, and asks you to take it out first.

The text is read from the root once it is `AGENTS.md`. For a file in a folder that changes what a path in it means: `@AGENTS.md` in `.claude/CLAUDE.md` names `.claude/AGENTS.md`, and at the root it would name the source itself. `adopt` stops on such a line and shows it. Other paths in the file are yours to check; AFK moves the text and doesn't rewrite it.

Another name can be a link to the file you adopt: a `CLAUDE.md` that is a symlink to `.github/copilot-instructions.md`, say. The two are one file, so `adopt` counts the CLIs that read either name. A CLI that gets to the file through a link in another folder is given a copy of `AGENTS.md` there in place of a pointer, because an include line is a path from a folder and AFK can't tell which of the two folders that CLI would start from. The same holds for a file in a folder that is itself a link. For the same reason `link` adds no line for such a CLI, and `afk instructions` doesn't call a CLI `ok` on the strength of an include line that names `AGENTS.md` from only one of the two folders. A link that leads out of the project is treated the same way: AFK can't say what an include line names from out there, so the CLI is shown as `shadowed` with a note that says so, and AFK writes nothing.

Use this for a project that only has a `CLAUDE.md`.

When the project already has an `AGENTS.md` that says something else, `adopt` stops and tells you. `--replace` goes ahead and replaces `AGENTS.md` with the file's text; `link` keeps both. Only the command line takes `--replace`. The Config tab never replaces an `AGENTS.md`.

`link` and `adopt` show every file they will write and ask before they do it. A yes writes those files and no others. `-y` answers yes, and without a terminal they need it. `--dry-run` shows the change and stops.

### What link and adopt refuse

- **A file that changed while AFK was asking.** AFK remembers what each file in the plan held when it showed you the change, and that includes `AGENTS.md` when the plan only counts on it staying as it is (your file says the same, and is about to become a pointer to it). If one of them is different or gone when you say yes, or a file has appeared where there was none, nothing is written. Run the command again and it works from the files as they are. AFK checks every file first and then writes them one after another, so a change made in the instant between the check and the write can still slip through.
- **A personal file.** `CLAUDE.local.md` and `AGENTS.override.md` are kept out of the shared instructions on purpose, so AFK never offers them and refuses them when named.
- **A link.** A `CLAUDE.md` that is a symlink to a file somewhere else stays a symlink. Change the file it points to, or put a real file in its place. `afk instructions` names no fix for a CLI whose only file is a link, and says why.
- **Anything outside the project.** When a folder in the path is a link that leads out of the repository (a `.claude` linked to your dotfiles, say), AFK writes nothing through it. The same goes for a link that leads nowhere and for a Windows junction. The junction check follows how Go reports a junction and hasn't been run on Windows.
- **A file that isn't small text.** AFK reads regular files of up to 1 MiB as instructions. A larger file, a pipe or a device is not read.

## What gets committed

A file AFK writes with `sync` is listed in the repository's `.git/info/exclude`, so it stays out of your commits and out of `git status`. Your teammates run `afk instructions sync` themselves, or don't need the file.

To commit AFK's files instead, turn `instructions.commit` on (`afk config set instructions.commit true`, or the Config tab). AFK then lists nothing, and the next `sync`, `link` or `adopt` takes its earlier entries out.

AFK keeps its lines between two comment lines of its own, `# afk: files AFK wrote in this repository …` and `# afk: end`, and only ever removes a line from between them. A line you add anywhere else in the file stays, also when it names the same file. The only names AFK looks for there are the ones it writes files under (`CLAUDE.md` and `GEMINI.md` today), so a line for `CLAUDE.local.md` is never its business.

One case is a guess. AFK 0.5.0 wrote its heading once and added every later line at the end of the file, so in a file from that version AFK can't tell its lines from yours by where they are. There it takes as its own the lines right under its old heading and any later line that has the shape of a skill copy's pattern (`/.claude/skills/<name>/` and the like), which is what 0.5.0 wrote. The skills and MCP commands also take a later line that is exactly the pattern they are adding or removing. 0.5.0 never listed an instruction file, so a `/CLAUDE.md` or `/GEMINI.md` line in such a file is yours and stays, right under the old heading or later, whichever AFK command changes the file first. The first change AFK makes puts the two comment lines in, and from then on nothing outside them is touched.

A file you wrote is never listed. That includes the pointer `adopt` leaves in place of your `CLAUDE.md`: it replaced a file of yours, so it is yours to commit.

## In the TUI

The Config tab has a **Project instructions** group for the project AFK is running in: the two settings, one line per installed CLI with its state, and a row for each fix that applies. `↵` on a fix row shows every file that will be written and asks before doing it. The question is drawn above the rows, whole. In a window too small to show all of it, too short or too narrow, AFK shows none of it, says so, and takes no yes until it fits. The yes is a yes to that question: if the project's files changed since it was asked, also when the tab has loaded again in the meantime, nothing is written and AFK says so. See [the control panel](control-panel.md#project-instructions).

## What AFK doesn't do

- It doesn't look below the root. A CLI may also read an `AGENTS.md` in a subfolder; that is between you and the CLI.
- It doesn't read your personal or override files for you. A `CLAUDE.local.md` or an `AGENTS.override.md` is yours alone: AFK tells you when one hides `AGENTS.md` from a CLI and offers no change to it. For Claude Code with only a `CLAUDE.local.md`, `sync` writes a `CLAUDE.md` pointer, which Claude reads alongside your personal file.
- It doesn't merge two files that disagree. That is a decision about your project's rules, so it is yours.
- It doesn't run a CLI to find out what it reads. A CLI's version is the only thing AFK asks it (`--version`), to know whether an older Claude Code reads `AGENTS.md`. An answer is kept for a day, or until the executable changes. When the CLI doesn't answer, AFK asks again after ten minutes and until then takes it that the CLI doesn't read `AGENTS.md`.
