# AFK as an API: `afk serve` and API keys

`afk serve` turns AFK into a model API. A gateway such as LiteLLM, or any client that speaks the OpenAI or Anthropic format, calls it with an AFK key. AFK can send structured chat directly to a configured model or run one of your agent CLIs headless.

There are three kinds of key.

- An **agent key** uses [direct inference](#direct-inference-for-agents) on a fixed model without a CLI.
- A **router key** lets AFK decide. The caller asks for the model `afk/auto` and AFK picks the CLI and model from the benchmarks and what each plan has left, the same way `afk -p` does.
- A **harness key** is tied to one CLI. The caller asks for `grok/<model>` (or `claude/<model>`, `codex/<model>`, and so on) and AFK runs exactly that. It makes no routing decision.

So a gateway can treat AFK as one smart provider, or take each of your subscriptions as its own provider with its own key and limits.

## Direct inference for agents

Use `afk keys add hermes --agent` when the caller owns the tool loop. The key reaches only `afk/agent` on OpenAI Chat Completions and model discovery. No vendor CLI starts, even when `serve.plan_runs` is on. No folder, harness or model list can be granted to this key. Router and harness keys keep their existing behavior.

Pick one trusted, already running local endpoint or a dedicated agentgateway route with **only local upstreams**. In the owner's `config.toml`, merge these fields into the existing sections. Replace the example model with the exact name served by that endpoint.

```toml
[gateway.gpu]
url = "http://127.0.0.1:8080"
formats = ["openai-chat"]
cost = "free"
# key = "env:GPU_GATEWAY_KEY"

[serve]
agent_gateway = "gpu"
agent_model = "local-instruct"
plan_runs = false
```

The base URL excludes `/v1/chat/completions`. AFK appends it. Use HTTPS outside loopback. The gateway's own key is optional. Never point this route back to AFK. A sole configured gateway can become the default for other AFK features, so check [gateway selection](gateways.md) before adding it.

**Billing boundary.** Mark a gateway free only if you control its upstreams and it cannot fall back to a paid model. AFK checks the configured cost and refuses conflicting per-model overrides. It cannot verify the gateway's internal billing or retry rules. Agent keys share the current pinned model. Config changes affect the next request, including a conversation in progress.

With `afk serve` running, give the client the AFK key, base URL `http://127.0.0.1:8484/v1` and explicit model `afk/agent`. Keep the listener private. A local check with the key already in `AFK_KEY` is:

```sh
curl -sS http://127.0.0.1:8484/v1/chat/completions \
  -H "Authorization: Bearer $AFK_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"afk/agent","messages":[{"role":"user","content":"Reply OK"}]}'
```

- Discovery lists the alias when the configuration qualifies. It does not probe availability. An unconfigured profile returns 503 on chat. The response names the alias, with the actual model in `X-AFK-Route` and run ID in `X-AFK-Run`.
- Text messages, function schemas, call IDs, tool results, sampling settings, structured output requests and streamed tool arguments travel as Chat Completions JSON. The upstream must support the requested features. The caller executes tools. Unsupported top-level options are rejected. No vision, Responses or Anthropic endpoint for this key.
- The HTTP request, nonstreaming answer and individual SSE line are bounded at 8 MiB each. The CLI prompt limit does not apply. The upstream sets its own context limit. The ten-minute gateway timeout includes streaming. A partial stream fails explicitly without replay.
- Limits start at 60 requests per minute, 5,000 per day and two simultaneous calls, because each inference step of the caller's tool loop is one request. Change them per key with `afk keys set` or Enter on the key in the API tab. Agent keys made with an older AFK keep the 10 a minute and 500 a day they were made with. The separate [MCP server](mcp-serve.md) still has its own limits and can run approved plan tasks.

## CLI-backed keys and their limits

An agent CLI does one thing: it takes a prompt and writes back text. So a subscription reached through AFK can answer chat-style calls, and, through Claude Code, call the tools a request offers ([Tool calling](#tool-calling)). That covers a gateway's chat models, summarising, classifying, extraction, review, and agents that send a conversation and read the reply or run the tools the model asks for.

It does not cover:

- **Embeddings from a subscription.** No agent CLI produces them. `afk serve` passes an embeddings call on to a local engine on this machine instead (see [Embeddings](#embeddings)).
- **Images, audio and speech**, in either direction.
- **Strict JSON output.** `response_format` is ignored and named in the `X-AFK-Ignored` header. You can ask for JSON in the prompt, but nothing forces the shape of the answer, so check it.
- **Fast, high-volume traffic.** Each call starts a CLI, which takes seconds, and the limits below are set for what one person would send. This is for automation at a person's pace, not for serving an app's users.

## Quick start

```sh
afk keys add gateway                 # a router key; the key is printed once
afk keys add my-grok --harness grok  # a key for the Grok CLI only
afk config set serve.plan_runs true  # let your CLIs' own sign-ins answer (see below)
afk serve                            # http://127.0.0.1:8484 until ctrl+c
```

All of this can be done from the control panel's [API tab](control-panel.md#api) instead: press `8`.

Try it:

```sh
curl http://127.0.0.1:8484/v1/chat/completions \
  -H "Authorization: Bearer $AFK_KEY" \
  -d '{"model":"afk/auto","messages":[{"role":"user","content":"What does a mutex do?"}]}'
```

## Adding AFK to a gateway

AFK is an ordinary OpenAI-compatible provider: a base URL ending in `/v1`, an API key, a model name. In LiteLLM's `config.yaml`:

```yaml
model_list:
  - model_name: afk-auto
    litellm_params:
      model: openai/afk/auto            # the part after openai/ is sent to AFK
      api_base: http://afk-host:8484/v1
      api_key: os.environ/AFK_ROUTER_KEY
  - model_name: grok-subscription
    litellm_params:
      model: openai/grok/grok-5         # a model your Grok CLI lists
      api_base: http://afk-host:8484/v1
      api_key: os.environ/AFK_GROK_KEY
```

The Anthropic format works the same way through `/v1/messages`, with the key in `x-api-key`. Any other gateway or client that can point at a custom OpenAI or Anthropic endpoint works too; nothing here is specific to LiteLLM.

When the gateway runs on another machine, AFK has to listen beyond this one:

```sh
afk config set serve.listen 0.0.0.0:8484
```

The API is plain HTTP. On a network you don't control, keep it on a private network (Tailscale, a VPN) or put a TLS reverse proxy in front, because keys and prompts travel in the clear. `afk serve` says so when it starts on such an address.

## Model names

| Key | Model | What runs |
|---|---|---|
| agent | `afk/agent` | direct Chat Completions to the configured free model, no CLI |
| router | `afk/auto` | AFK guesses the kind of task from the prompt and routes it |
| router | `afk/coding`, `afk/quick`, `afk/complex`, `afk/review`, `afk/architecture`, `afk/webdev`, `afk/research`, `afk/security` | routed as that [kind of task](routing.md) |
| harness | `<cli>/<model>`, or just `<model>` | that model on the key's CLI |
| harness | `<cli>/default` | the CLI's own default model, when it reports one |

`GET /v1/models` lists what the key can ask for. For a router key that is AFK's own names (`afk/auto`, `afk/review` and the rest) and the embedding models the local engines on this machine have, as `local/<model>`. For a harness key that is the list the CLI itself reported for your account, never a catalog's guess. When a CLI reports a list, a model outside it is refused with 404; when it reports none, the name is passed to the CLI as given. Either way a model named for AFK's router or for another CLI (`afk/auto` or `claude/opus` on a codex key) is refused with 404, since it was meant for somewhere else.

`reasoning_effort` (OpenAI) and `output_config.effort` (Anthropic) set the CLI's effort: `low`, `medium` or `high`.

## How a chat request becomes a CLI run

This section applies to router and harness keys. Agent keys use [direct inference](#direct-inference-for-agents).

A gateway sends a list of chat messages. An agent CLI takes one prompt. AFK's translation layer sits between them:

1. **Messages become one prompt.** A single user message is passed as it is. A longer conversation is laid out with the system instructions first, then the earlier turns in order, then the message to answer. Every call is a new CLI session; the caller sends the whole conversation each time, as the chat APIs expect, and AFK keeps none of it.
2. **The CLI runs headless**, the way [`afk -p`](print-mode.md) runs it, with the same failover for a router key. A harness key never fails over: its failure is reported.
3. **The answer goes back in the caller's format**: a chat completion or an Anthropic message, whole or as a server-sent stream.

Some things a chat API offers have no equivalent in a CLI run, and AFK is explicit about each:

- **Text only.** A message with an image, audio or a file is refused with 400. It is not dropped and answered as if it had been seen.
- **Your tools are offered to the model** (see [Tool calling](#tool-calling)). One that forces a tool call (`tool_choice` other than `auto` or `none`) is refused with 400: a CLI can't be made to call one.
- **Sampling settings are ignored**: `temperature`, `top_p`, `max_tokens`, `stop` and the like. The response's `X-AFK-Ignored` header names the ones the request carried.
- **Token usage is the CLI's own count or nothing.** Claude Code and Codex report tokens, and AFK passes them on (the CLI's own figure, its system prompt included; Claude Code's leaves out what its subagents spent). For a CLI that reports none, an OpenAI response has no `usage`; an Anthropic response, where the field is required, carries zeros and the header `X-AFK-Usage: not-reported`. AFK never estimates.
- **A prompt is at most 120 KiB.** It reaches the CLI as one command argument, and that is what the operating system allows. A longer conversation gets 413.

### Streaming

With `"stream": true` the answer is sent as it is written, for the CLIs that print it that way:

| CLI | Streams |
|---|---|
| Claude Code | word by word |
| Codex | one message at a time |
| others | the whole answer in one piece when the run ends |

While a run is working and has nothing to say yet, AFK sends a keep-alive every 15 seconds, so a gateway doesn't take the silence for a dead connection. For long tasks, prefer streaming: a non-streamed call is one HTTP request that stays open until the run ends, and most gateways give up on those after a few minutes.

The stream opens with the first text or the first keep-alive, not before. A call that fails earlier than that (a model the key can't ask for, a plan out of quota) still gets its own HTTP status, so a gateway can move on to its next provider.

If a run fails after part of its answer was already streamed, the stream ends with an error event. AFK does not fail over at that point, because the caller has already read text from the first route.

Every response says which CLI and model answered: the `X-AFK-Route` and `X-AFK-Run` headers, and an `afk` object beside the standard fields (`{"harness": "claude", "model": "sonnet", "run": "r-1c04"}`).

A request with no `model` runs on the key's default: `afk/auto` on a router key, the CLI's own default model on a CLI's key, and the response names that (`afk/auto`, `claude/default`). A caller that goes away mid-run stops the run; its record and the serve log say it was stopped (`error=cancelled`, exit 130), not that it failed. A path AFK doesn't serve answers 404 naming the path, not a missing model.

### Tool calling

A request that lists `tools` has them offered to the model, the way a model API would. The model answers in text, or calls one or more of them (several when it calls them at the same time), and a call comes back in the caller's own format: `tool_calls` with `finish_reason: "tool_calls"` (OpenAI), or `tool_use` blocks with `stop_reason: "tool_use"` (Anthropic), streamed or whole. Any words the model said before the call come with it. The caller runs the tool and sends the result in its next request, with the conversation so far, as it would to any model.

How it works, for each request with tools:

1. AFK writes the tools to a new temporary folder, with an MCP config that starts `afk mcp tools`: a small MCP server that offers only those tools.
2. The CLI runs in a new empty folder, with its own tools, MCP servers, skills and settings switched off, and that one server allowed. It can answer or call your tools, and nothing else. A key with a folder runs this way too, since the CLI must not use its own tools in place of yours.
3. When the model calls a tool, the server writes the call down and holds it. AFK waits a moment for any calls the model makes at the same time, stops the CLI, and answers with the calls. The run counts as finished: its record has exit 0, and hooks hear `run.end` with `ok`.
4. The next request carries the result in the conversation, with the call's id, and starts a new run, as every call does.

The model sees each tool as the CLI names MCP tools (`mcp__afk-tools__lookup` in Claude Code), and the call comes back to you under your own name.

Which CLIs take tools is in each CLI's manifest (its [`completion` block](../reference/harness-manifests.md#fields)). Today that is Claude Code. A router key with a tool request routes only to those CLIs; a harness key for another CLI gets 400, and a request when none of them is installed gets 503.

- `tool_choice: "none"` (or Anthropic's `{"type": "none"}`) sends the request without its tools.
- `parallel_tool_calls: false` (or Anthropic's `disable_parallel_tool_use`) returns only the first call when the model made several.
- OpenAI's older `functions` field gets 400: send the same functions as `tools` of type `function`. An earlier `function_call` in the conversation is read as a tool call.
- Only your own function tools: a `custom` OpenAI tool or one of Anthropic's server tools (web search, code execution) gets 400, since a CLI has nothing to run it with. A tool name is 1 to 48 letters, digits, `_` or `-` (the CLI adds `mcp__afk-tools__` in front, and the whole name must fit in the APIs' 64), and its arguments must be an object.

## What a call may do

By default a call can only answer. The CLI runs in a new empty folder that is deleted when the run ends, with its tools switched off: no file reads, no shell, no web fetch, no MCP servers, no skills and no hooks. It cannot see or change your files, wherever they are.

Claude Code is told it has no tools, so a request that needs one ("list the files here") gets a short answer saying so, and the run saves no transcript in `~/.claude/projects` (nor does a call that uses your tools). The empty folder Claude Code still makes there (or in the Claude config AFK gives gateway and local routes) for the run's throwaway folder is removed when the run ends. A run stopped by AFK's own time limit is recorded with exit 124, as a failure. A server started from inside a CLI's own session, such as a terminal Claude Code opened, drops that session's variables first, so nothing it runs is mistaken for part of that session.

Read-only mode alone would not do this. A read-only CLI can still read any file you can, by its full path, and send it back to the caller.

Only some CLIs can be run with their tools off:

| CLI | How AFK switches its tools off |
|---|---|
| Claude Code | `--permission-mode dontAsk`, `--tools ""`, `--strict-mcp-config`, `--disable-slash-commands`, `--setting-sources ""` |
| Codex | `--ignore-user-config`, `--ephemeral` (no session saved in `~/.codex/sessions`), and every feature that runs or reads something disabled (`shell_tool`, `unified_exec`, `code_mode_host`, `view_image`, and others) |

Codex's flags switch named tools off, so a newer Codex could bring a tool they don't name. Answer mode is therefore refused on any Codex version but the ones it was checked on (`modes.answer_only` in its manifest, now 0.172.0 and 0.174.0), until AFK is updated for the new one. Until then a key with no folder reaches Claude Code only. If you have checked a newer Codex yourself, an override in `~/.config/afk/harnesses/codex.toml` can set `modes.answer_only` to it (several versions go in one string, separated by spaces; an override replaces AFK's list, so include the versions AFK names too). An override of `modes.print.answer` itself also replaces the whole list of flags, so keep `--ephemeral` in it, or answer-only runs are saved in `~/.codex/sessions` again.

The CLI may still read its own global instruction file into the prompt (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md`) and list your skills' names. A caller could ask for that text back. Keep secrets out of those files.

A key with no folder can't reach any other CLI. A harness key for one gets a 403 that says so, and a router key never picks one. Grok, for example, reads files and loads MCP servers and skills from other CLIs' settings, even with `--tools` set. To use such a CLI through a key, give the key a folder.

If you want a key whose calls do real agent work, give that key one folder and a mode:

```sh
afk keys add builder --harness codex --dir ~/work/app --mode auto
```

Calls through `builder` then work on `~/work/app` in `auto`. The modes are `read-only`, `edits`, `auto` and `yolo`; `ask` is left out because nobody is there to answer, and `yolo` needs the folder to be [trusted](permissions.md#yolo-stays-deliberate) as it does everywhere else. Anyone who holds that key can change that folder, so treat it accordingly.

When the folder is in a git checkout and the mode edits, each call works in a [worktree](worktrees.md) of its own, on the branch `afk/<run>`, started from your last commit. Its changes wait there until you bring them in with `afk runs apply <run>` or throw them away with `afk runs discard <run>`. The response names the branch in `X-AFK-Worktree` and as `worktree` in the `afk` object. A call that changed nothing leaves no worktree. `afk config set serve.worktrees false` makes calls edit the folder directly instead.

## Using your subscriptions

A CLI signed in to a subscription answers API calls only when you say so:

```sh
afk config set serve.plan_runs true
```

The same switch is on the control panel's API tab (`p`), and on the Config tab as `serve.plan_runs`, next to `serve.listen`.

A CLI that [runs on an API key](pools.md#a-cli-on-an-api-key) counts as on its own sign-in here too, so it answers served calls only with this switch on. It also needs `route.allow_metered` on, for a router key and for a harness key that names that CLI: a served call is someone else's choice of route, and AFK doesn't spend per token for them unasked.

While it is off (the default), a call can be answered only by a [gateway](gateways.md), a [local engine](local-models.md) or a free pool, and a harness key's call is refused with 403 and a message that names this setting. The switch takes effect at once, without restarting `afk serve`.

It is off by default because it changes what your sign-ins are used for. Each vendor's terms decide what its plan sign-in may do, and they differ. AFK doesn't check them and doesn't stop you: it tells you, starts you with careful limits, and leaves the choice with you. What most often gets an account limited or closed:

- several people sharing one subscription
- traffic no single person would produce: around the clock, or many runs at once
- reselling access, or putting the sign-in behind a public service

Making a harness key prints the same warning. [`afk safety`](safety.md) shows how each plan has been used through AFK: the most runs at once, the hours with traffic, how much came through keys, and which keys can run it. It reads "fine" or "worth a look" against AFK's own lines, never "safe".

## Embeddings

`POST /v1/embeddings` takes OpenAI's embeddings format and passes the call on, unchanged but for the model name, to a local engine on this machine that has the model: Ollama, LM Studio, llama.cpp, vLLM and the other engines AFK finds. No CLI runs and no subscription is used.

Name the model `local/<model>`, as the engine lists it (a router key's `GET /v1/models` lists them). A chat model AFK knows the engine has is refused with a 404 that says so and names the embedding models there, and a `local/` name sent to `/v1/chat/completions` gets a 404 that points to `/v1/embeddings`:

```sh
curl http://127.0.0.1:8484/v1/embeddings \
  -H "Authorization: Bearer $AFK_KEY" -H 'content-type: application/json' \
  -d '{"model": "local/nomic-embed-text", "input": ["first text", "second text"]}'
```

For Ollama, a name without a tag also finds the `:latest` one, so `local/nomic-embed-text` reaches `nomic-embed-text:latest`.

- Only a router key can make an embeddings call. A harness key reaches its one CLI and nothing else, so it gets a 403.
- AFK finds embedding models the way it finds chat models. Ollama says which of its models make embeddings. LM Studio says too. For other engines AFK goes by the model's name (`embed`, `bge-`, `e5-`, `gte-`, `minilm`).
- Each call counts against the key's limits like a chat call. Indexing a folder sends many calls in a row, so give the key it uses higher limits, or none.
- A model no engine here has gets a 404 that lists the embedding models that are there. With no engine running, the call gets a 503.

In LiteLLM, add it like any OpenAI-compatible embedding model:

```yaml
- model_name: local-embed
  litellm_params:
    model: openai/local/nomic-embed-text
    api_base: http://127.0.0.1:8484/v1
    api_key: os.environ/AFK_KEY
```

## Sub-agent advice

`POST /v1/afk/advise` is [`afk advise`](advise.md) over HTTP: which of one CLI's own models a sub-agent should run on, and the name to give it. It answers with the same [`afk-advice/1`](../reference/json.md#advice-afk-advice1) document as `afk advise --json` and the `pick_model` tool. Nothing runs and no plan is spent.

```sh
curl http://127.0.0.1:8484/v1/afk/advise \
  -H "Authorization: Bearer $AFK_KEY" -H 'content-type: application/json' \
  -d '{"cli": "claude", "task": "review", "prompt": "look over the session handling in auth/"}'
```

The body takes `cli`, `task`, `prefer` (`balanced`, `cheap` or `best`) and `prompt`. Any other field is refused. Without `task`, the kind of work is guessed from `prompt`, so give at least one of the two.

- A router key may ask about any CLI AFK routes to. A harness key asks about its own CLI, and may leave `cli` out; naming another CLI gets a 403.
- The key's folder (`--dir`) is the project whose route rules and settings apply. A key with no folder uses only your global settings, never those of the folder `afk serve` was started in.
- Advice counts as a request against the key's requests a minute and a day. It starts no CLI, so it doesn't take one of the key's runs at once: a CLI can ask while a run on the same key is going.
- A harness key's answer carries sign-in alerts about its own CLI only.
- A CLI that isn't installed, or that has nothing AFK can score right now, gets a 503.

## Limits

Every key starts with limits, so a script in a loop or a busy gateway can't drain a plan or look like abuse by accident:

| | requests a minute | requests a day | runs at once |
|---|---|---|---|
| router key | 10 | 500 | 2 |
| harness key | 6 | 200 | 1 |

They are yours to change, one by one, or to turn off:

```sh
afk keys set my-grok --per-minute 20 --per-day 0   # 0 turns a limit off
afk keys set my-grok --no-limits
```

A call over a limit gets HTTP 429 with `Retry-After`, in the caller's error format. A gateway treats that like any provider's rate limit and moves on to its next one, which is what makes AFK safe to put in a rotation. A change applies to the next call. The counts live in the running `afk serve`; after a restart the day's count is rebuilt from the [run records](runs.md).

A CLI's own limit shows up the same way: when the run fails because the plan is out of quota or needs a sign-in, the call gets 429, and the router sets that pool aside as it does for `afk -p`.

## Keys

```sh
afk keys                      # every key, what it reaches, its limits
afk keys add <name> [--harness <cli>] [--models a,b] [limits] [--dir <folder> --mode <mode>]
afk keys set <name> ...       # change limits, models or folder
afk keys rotate <name>        # a new secret; the old one stops at once
afk keys revoke <name>        # stop it working, keep the record
afk keys rm <name>            # delete it
```

A key looks like `afk_3401a228_…`: the eight characters after `afk_` are its public id, which is what logs and `afk keys` show. The rest is the secret. AFK shows it once, when the key is made or rotated, and stores only a SHA-256 hash, in `~/.local/state/afk/keys.json` (mode 600). Nobody, AFK included, can read a key back; rotate it if you lose it. The one exception is a key you asked AFK to keep: `afk keys add <name> --keep` (or `k` on the API tab while the new key is shown) puts a copy in AFK's [secret store](secrets.md), your OS keychain or AFK's encrypted vault, and `afk keys show <name> --reveal` (`S` on the API tab) prints it again.

`--models` narrows a harness key to the models you list.

## Running it

```sh
afk serve [--listen host:port]   # in the foreground
afk serve start                  # in the background; it outlives the terminal
afk serve status                 # is it running, and where
afk serve stop
```

`afk serve start` runs the same server detached from the terminal and returns once it is listening. Its output goes to `~/.local/state/afk/serve.log`, which is replaced at each start. The API tab's `s` key does the same. Neither one starts it again after a reboot. For that, turn on `host.serve` and install [`afk host`](host.md) (`afk host install`): the host answers the same API, starts when you log in, and `afk serve status` shows it there.

`afk serve` logs one line per call to stderr: the key's name, the model asked for, the route that answered, the status and the time. It never logs a prompt or an answer. Each call that ran is also a [run record](runs.md) with `where: "serve"` and the key's name.

A run is stopped when its caller hangs up, when `afk serve` stops, or after 30 minutes.

## Status codes

| Status | When |
|---|---|
| 400 | the request can't be run: no text, an image, a forced tool call, a tool AFK can't offer or a CLI that can't take tools, an unknown role; an advice request with no CLI, nothing to go on, or a CLI or task AFK doesn't know, doesn't route to yet, or has turned off |
| 401 | no key, or one that is revoked, rotated or mistyped |
| 403 | the call needs a CLI's own sign-in and `serve.plan_runs` is off; a key with no folder names a CLI that can't run with its tools off; a harness key makes an embeddings call, or asks advice about another CLI |
| 404 | a model the key can't ask for (outside its list, or named for another CLI), or one the CLI refused |
| 413 | the request or its prompt is too large |
| 429 | a limit of the key, or of the plan behind it |
| 502 | the CLI ran and failed; the message carries the start of its error |
| 503 | nothing here can answer: the CLI isn't installed, or no route is usable right now |
| 504 | the run passed 30 minutes and was stopped |

## Not there yet

- The OpenAI Responses API (`/v1/responses`).
- Passing an embeddings call on to a gateway. Local engines take them (see [Embeddings](#embeddings)), and a subscription never can.
- Strict JSON output.
- Tool calling through Codex and the other CLIs (Claude Code takes tools today).
- Prompts above 120 KiB.
- TLS in `afk serve` itself (`serve.tls` is reserved).
- A key that reaches one provider across several CLIs.
