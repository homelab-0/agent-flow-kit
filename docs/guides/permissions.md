# Permission modes

AFK has five permission modes of its own. You pick one, and AFK turns it into the flags of whichever CLI runs, so the mode means the same thing on every CLI.

| Mode | The CLI may, without asking |
|---|---|
| `read-only` | read and search; no edits, no commands that change anything |
| `ask` (default) | nothing: it asks before acting, as each CLI does by default |
| `edits` | edit files in the project; it asks before running commands |
| `auto` | edit and run commands inside its sandbox |
| `yolo` | anything, with no prompts and no sandbox |

`ask` pins each CLI's own asking mode where the CLI has a flag for it (Claude `--permission-mode manual`, Grok `--permission-mode default`, Codex `--sandbox read-only --ask-for-approval on-request`, which asks before any write or command beyond reading), so a looser default in that CLI's settings can't turn it into something else. Agy and OpenCode have no such flag, so in their own screens a default you set in their own settings still applies. A one-shot agy run in `ask` runs as `read-only` with its tools off instead (below).

## What each CLI gets

Each flag was checked against the CLI's own `--help`; the version is in its [manifest](../reference/harness-manifests.md).

| Mode | `claude` (2.1.332) | `codex` (0.172.0) | `grok` (1.0.92) | `agy` (1.5.18) | `opencode` (2.4.2) | `pi` (1.6.1) |
|---|---|---|---|---|---|---|
| `read-only` | `--permission-mode plan` | `--sandbox read-only --ask-for-approval never` | `--permission-mode plan` | `--mode plan` | can't | `--tools read,grep,find,ls` |
| `ask` | `--permission-mode manual` | `--sandbox read-only --ask-for-approval on-request` | `--permission-mode default` | none | none | can't: runs `read-only` |
| `edits` | `--permission-mode acceptEdits` | can't: runs `ask` (`auto` in a race or background run's own worktree, [below](#edits-in-a-runs-own-worktree)) | `--permission-mode acceptEdits` | `--mode accept-edits` | can't: runs `ask` | `--tools read,grep,find,ls,edit,write` |
| `auto` | `--permission-mode auto` | `--sandbox workspace-write`, MCP calls to Codex's reviewer (below) | `--permission-mode auto` | `--mode auto` | can't: runs `ask` | can't: runs `edits` |
| `yolo` | `--dangerously-skip-permissions` | `--dangerously-bypass-approvals-and-sandbox` | `--always-approve` | `--dangerously-skip-permissions` | one-shot runs only: `--auto` | none (all tools) |

One-shot runs (`-p`, and every turn run inside AFK's own screen) use the same table, except Codex, Antigravity and OpenCode. `opencode run` takes `--auto` for `yolo`. `agy -p` puts no question to anyone either: with no `--mode` it wrote a file it was asked to write, and `--mode plan` wrote a plan file instead of answering (checked on agy 1.5.25). So a one-shot `read-only` on agy runs with `--settings '{"toolPermission":"strict"}'`, which answers with its tools off (it can't read your files either), and `ask` runs as that `read-only`. `edits`, `auto` and `yolo` are as in the table. `codex exec` can't put a question to anyone, so for Codex:

- `read-only` is `--sandbox read-only`. Nothing is put to anyone: only MCP tools their server marks read-only run.
- `ask` keeps the read-only sandbox, and an MCP tool call goes to Codex's own automatic reviewer in your place (see below).
- `auto` is `--sandbox workspace-write`, with MCP tool calls going to the reviewer the same way.

### `edits` in a run's own worktree

Codex has no `edits` mode, so `edits` normally runs as the stricter `ask`, a read-only sandbox in which Codex can change nothing. That would make an edit task pointless in `afk race`, `afk bg` and `afk queue`, whose runs each work in a [worktree](worktrees.md) of their own. There, a CLI with no `edits` mode steps up to `auto` instead, because whatever it writes stays on the run's `afk/<run>` branch until you apply or keep it. AFK says so when the run starts (in a race, among the side's lines; for `afk bg` and `afk queue`, in the supervisor's log, `supervisor.log` in the `bg` folder of AFK's state folder), and [hooks](hooks.md) get `auto` as the run's mode:

```
afk: codex: no edits mode, so it runs in auto inside this run's own worktree (MCP tool calls go to Codex's own reviewer, not you)
```

The step up is only ever to `auto`, never to `yolo`, and only from `edits`: a run you start in `read-only` or `ask` stays there. A repository whose own `permissions.default` (in `.afk/config.json`) is stricter than `auto` turns the step up off. AFK reads it once, when the run starts, so a run that changes the file can't lift it for a later attempt. A CLI with no `auto` either (OpenCode) still runs the stricter mode. Everywhere else, including a one-shot run in your own working copy and a served call, `edits` still falls back to a stricter mode. A worktree keeps changes apart but is not a sandbox; Codex's `workspace-write` sandbox is what keeps its commands to the worktree.

## MCP tool calls in Codex

Codex asks before an MCP tool call unless the server marks the tool read-only. With nobody to ask (`approval_policy = never`, which `codex exec` used to run with), every other call was turned away: `MCP tool call requires approval, but approval policy is never`. So in `ask` (one-shot) and `auto`, AFK gives Codex a granular approval policy with Codex's automatic reviewer (`approvals_reviewer = "auto_review"`):

- An MCP tool call goes to the reviewer, a model on your own Codex plan that allows it or refuses it with a reason.
- Anything else that would need approval is refused, as before: a command that asks to leave the sandbox, an exec-policy rule, a skill, a request for more permissions.

The sandbox still limits what Codex's own commands can touch. An MCP server runs outside it, though, so a call the reviewer allows can change things through that server (a filesystem server writing a file, a GitHub server opening a pull request): in `ask` and `auto`, a model approves those calls rather than you, and AFK says so on the line printed when Codex starts. Choose `read-only` to keep them to tools marked read-only, or `ctrl+o` to approve each one yourself in Codex's own screen. The reviewer runs on your Codex sign-in, so on an API key it is billed like any other call, and a Codex set up to use another model provider may have no reviewer to ask, in which case those calls fail. The flags are `-c approval_policy={granular={sandbox_approval=false,rules=false,skill_approval=false,request_permissions=false,mcp_elicitations=true}} -c approvals_reviewer="auto_review"`, checked on Codex 0.172.0. An older Codex refuses to start with them, so with one AFK passes the flags it used before (`--ask-for-approval never`, and one-shot `ask` running `read-only`), and MCP calls behave as they did then (`modes.older_before` in the [manifest](../reference/harness-manifests.md)). AFK reads the installed version with `codex --version` and keeps it for a day per binary, so after downgrading Codex behind a shim such as mise's, delete `cli-versions.json` in AFK's state folder (`~/.local/state/afk/` by default; `$XDG_STATE_HOME/afk/` or `AFK_STATE_DIR` when set) or wait a day. An [override](../reference/harness-manifests.md) that sets Codex's mode flags uses them on every version. `--pass` refuses a `-c` that sets `approvals_reviewer`, as it does for `approval_policy`.

## A CLI that can't do the mode

When a CLI can't do the mode exactly, AFK runs the next **stricter** mode it can do, never a looser one, and says so: on the route card (`opencode: can't run in auto, running in ask`), in `afk --explain`, and on the line printed when the CLI starts. A CLI that can't do anything as strict (OpenCode in `read-only`) isn't started.

Pi never asks before acting, so it can't do `ask`: by default it runs `read-only`.

In a one-shot run, failover keeps the mode, or goes stricter: if the first CLI ran in `edits` instead of `auto`, the next one runs in `edits` too.

## Where the mode comes from

The first of these wins:

1. `--mode <mode>` on the command line, or `--yolo` (the same as `--mode yolo`).
2. `permissions.task.<kind>` in your config.toml, for that kind of task (for example `review = "read-only"`).
3. `permissions.default` in your config.toml.
4. `ask`.

A project's `.afk/config.json` can set `permissions.default` too, but only to make the mode **stricter** than steps 2 to 4 give: a cloned repository can tighten your mode, never loosen it. `--mode` still wins over it. A command's own default mode is not one you gave, so the project tightens it too: `afk race`, `afk bg` and `afk queue` run in `edits` unless you pass `--mode`, and in a repository whose `permissions.default` is stricter they run in that mode instead and say so when the run starts (for `afk bg` and `afk queue`, in the supervisor's log). The checkout's `.afk/config.json` counts even before you commit it, though the run's worktree is made from the last commit. A background run's `mode` in `afk bg show --json` is the mode it was asked for.

```toml
[permissions]
default = "edits"
task = { review = "read-only" }
```

`afk --explain` shows the mode and where it came from (`mode: edits [from permissions.default]`), and what each CLI runs it as. `--explain --json` has `mode`, `mode_source` and `mode_by_harness`.

## yolo stays deliberate

yolo runs only inside a git repository that you trust, and never with your home directory itself as the repository:

```sh
afk trust add ~/src/app      # one repository
afk trust add ~/repos        # every git repository below this folder
afk trust list
afk trust remove ~/repos
```

`afk trust add` refuses your home directory and anything above it, and a folder with no git repository in it, and prints the repositories it now covers. A directory inside a repository trusts that repository (its root is what is saved). `afk trust remove` says so when another entry, such as a parent folder, still covers the directory, because yolo then stays allowed there. Entries in `trust.repos` must be absolute paths or start with `~`. When yolo is refused, the message gives the exact `afk trust add` command that would allow it. The list is `trust.repos` in config.toml. The Config tab's Trusted folders row makes the same checks for each folder you add there.

On the route card, `y` twice turns yolo on (a red `yolo` tag shows it; `y` again turns it off, and it stays off when you edit the prompt and the card reroutes). Outside a trusted repository, `y` says why it can't. Trust is checked again each time a yolo launch is built, so removing trust while a card is open, or between a one-shot run's retries, stops the next yolo launch.

A CLI's own skip-permissions flag given through `--pass` (for example `--pass --dangerously-skip-permissions`) counts as yolo, and so does an alias such as Codex's `--yolo`: it needs a trusted repository, and the plan reports yolo. Turning yolo off on the route card drops such a flag from the launch. Because trust is checked for the directory AFK runs in, yolo refuses a `--pass` flag that moves the CLI elsewhere (Codex `--cd`/`-C`); run AFK from that directory instead.

Trust also decides whether a one-shot run loads a repository's own CLI settings (hooks, permission rules, MCP servers): see [security](../security.md#a-repositorys-own-cli-settings).

AFK sets the mode, so `--pass` refuses any other flag of the CLI's that would change it: Claude's `--permission-mode`, `--settings`, `--setting-sources` and `--allowedTools`; Codex's `--sandbox`, `--ask-for-approval`, `--full-auto`, `--profile` and a `-c` that sets `sandbox_mode`, `approval_policy` or `approvals_reviewer`; Grok's `--permission-mode`; Antigravity's `--mode` and `--settings`; Pi's `--tools`. Such a flag would run after AFK's own and win, while the plan and the receipt still named the stricter mode. Use `--mode` instead. A yolo run in a trusted repository takes them. The lists are `modes.mode_flags`, `modes.config_flags` and `modes.config_keys` in each [manifest](../reference/harness-manifests.md).

AFK passes the mode on each launch only. It never writes a mode into a CLI's own settings.

## Planned

- One-shot runs (`-p`) defaulting to `auto` in their own git worktree, so changes land on a branch, never in your working copy. Until then `-p` uses the same mode as an interactive run (`ask` unless you set one).
- Shared allow and deny lists (for example, never `git push --force`), written into each CLI that supports them.
- The mode on the receipt and in the run record.
