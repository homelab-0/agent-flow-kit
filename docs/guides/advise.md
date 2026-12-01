# Which model a sub-agent should use: `afk advise`

When you work inside one CLI, it can start sub-agents of its own: Claude Code's Agent tool, an agent file with a `model:` line, an agent in OpenCode. Each one runs on a model, and the choice matters. A sub-agent that greps a codebase doesn't need your strongest model, and on a plan whose weekly window is nearly spent the difference is real.

`afk advise` answers that question for the CLI you are in, for the CLIs AFK routes to (Claude Code, Codex, OpenCode, Grok, Antigravity and Pi). It uses the same scoring AFK routes with: the benchmark score for the kind of task, and how much of the plan is left as the CLI reports it. It only looks at that CLI's own models on its own sign-in, and only at the ones its sub-agents can be put on. Nothing runs and no plan is spent.

```text
$ afk advise --cli claude --task review "look over the session handling in auth/"
claude sub-agent: opus, effort high
task: review  prefer: balanced
why: Selected claude/opus [...]
plan: anthropic-max, 38% left, available
with --prefer cheap: sonnet
give it as model on the Agent tool call, or as model: in the agent's file
```

The first line is the answer: the name to give the sub-agent, in the form that CLI takes. `with --prefer` lines show what saving the plan (`cheap`) or reaching for the strongest model (`best`) would pick, when that is a different model. A plan whose CLI reports no usage says `usage unknown`; AFK never guesses a figure. When the route would be billed beyond the plan (the CLI runs on an API key, or the plan is spent and draws on extra usage, both only with `route.allow_metered` on), a `billed:` line says so.

| Option | |
|---|---|
| `--cli <cli>` | the CLI the sub-agent runs in. Required |
| `--task <kind>` | `coding`, `quick`, `complex`, `review`, `architecture`, `webdev`, `research`, `security`; guessed from the text without it |
| `--prefer <mode>` | `balanced` (default), `cheap` or `best` |
| `--repo <dir>` | the project whose route rules and settings apply (default: the folder you are in) |
| `--json` | [`afk-advice/1`](../reference/json.md#advice-afk-advice1) |

`afk advise` is taken as this command when `-h` or `--help` comes right after it, or when one of `--cli`, `--task`, `--prefer`, `--repo`, `--json`, or one of the run options `--harness`, `--model`, `-p`, `--print`, `--effort`, `--mode`, `--yolo`, `-y`, `--pass`, `--prompt`, `--explain`, `--dry-run` or `--launch-plan` follows (before any `--`). So `afk advise --task quick "grep it"`, with `--cli` forgotten, or `afk advise --yolo ...`, is a usage error and never a run that starts a CLI. Without any of them, `afk advise me on the schema` is a prompt like any other. To run a prompt that starts with "advise" with run options, put the options first: `afk -p advise me on the schema`.

## From inside the CLI: `pick_model`

The CLI's own model can ask, too. [`afk mcp serve`](mcp-serve.md) has a `pick_model` tool that gives the same answer for the CLI that is asking. It knows which CLI that is from the name the CLI gives when it connects, the same way `route` and `run` do, so one registration synced into every CLI answers each one for its own models. A client AFK can't name passes `cli`. Claude Desktop and claude.ai are taken as Claude Code only when the client says it is Claude Code; otherwise they pass `cli` too.

```sh
afk mcp add afk -- afk mcp serve
afk mcp sync
```

Then tell the CLI when to use it, for example in your global `CLAUDE.md`:

```markdown
Before you start a sub-agent, call the afk pick_model tool with what the
sub-agent will do, and start it on the model it names.
```

`pick_model` is marked read-only and runs nothing. Whether your CLI still asks before it calls an MCP tool is up to its own permission settings.

## What AFK knows about each CLI's sub-agents

How a CLI lets a sub-agent's model be chosen is in its [manifest](../reference/harness-manifests.md#subagents), under `[subagents]`. A vendor change is a change to that one file.

| CLI | How a sub-agent gets its model | Names it takes | Checked against |
|---|---|---|---|
| Claude Code | `model` on the Agent tool call, or `model:` in an agent file | `sonnet`, `opus`, `haiku` | its documentation, 30 November 2026 |
| OpenCode | `model` in the agent's definition | any `provider/model` it lists | its documentation, 30 November 2026 |
| Codex, Grok, Antigravity, Pi | unknown | any model it lists | |
| Gemini CLI, Copilot, Cursor and the others | AFK doesn't route to them yet, so it has no scores to advise from and says so | | |

For a CLI with no `[subagents]`, the advice still names the model AFK would pick on that CLI, and says that AFK doesn't know how the CLI puts a sub-agent on it.

A CLI whose sub-agents take a fixed set of names (Claude Code's Agent tool) is only ever advised one of those. A model AFK routes to under its full name, such as `claude-opus-5-5`, is given as the name the CLI takes for it (`opus`). When several patterns match, the longest wins. Claude Code's aliases name the current model of each family, so the mapping assumes a full name it lists is the current one. A model the Agent tool has no name for is never the answer, even when it scores higher.

A CLI that is turned off for routing (`[harness.<cli>] enabled = false`) gets no advice either.

None of this has been checked against a signed-in install yet.

## What it doesn't do

- It doesn't change the model of a sub-agent for you. The CLI's model, or you, decides; AFK answers.
- It never suggests a gateway or a local engine: a sub-agent runs inside the CLI's own session, which can't be pointed at one.
- It doesn't hand the work to another plan. For that, use `run` in [`afk mcp serve`](mcp-serve.md), or `afk -p`.

## Over HTTP

[`afk serve`](serve.md#sub-agent-advice) answers the same question at `POST /v1/afk/advise`, for a gateway or a script that wants advice without a terminal. It takes an AFK key like the rest of the API.
