# Model gateways

A model gateway serves models through one API: a proxy such as LiteLLM in front of local GPUs, OpenRouter, or a company endpoint. AFK can route work to a gateway model when it scores best, while keeping your plan logins away from the gateway.

## Today: one gateway, through Claude Code

Point AFK at a gateway that speaks the Anthropic Messages API, and give it the gateway's key:

```sh
export AFK_GATEWAY_URL="http://gateway.local:4000"
export AFK_GATEWAY_KEY="..."              # the key, in the default variable
```

Or keep the key in a variable of your own and tell AFK its name. The two are alternatives: when `AFK_GATEWAY_KEY_ENV` is set, only the variable it names is read.

```sh
export MY_GATEWAY_KEY="..."
export AFK_GATEWAY_KEY_ENV="MY_GATEWAY_KEY"
```

The gateway can also be added without leaving AFK. On the Config tab, **Add a gateway** takes the address, for example `https://litellm.example:4000`. A name first is optional (`work https://...`); without one AFK names it after the host (`litellm` here). Typing and pasting both work. The gateway is saved and its key row opens next: paste the key there and AFK keeps it in your OS keychain, writing only `afk:gateway.<name>` to `config.toml` (see [keys and secrets](secrets.md)). The row shows dots while you type a key. If the key already lives somewhere, type where instead (`op://Private/litellm/credential`); press esc if the gateway needs no key. A key or reference given after the address on the add row works the same way. Each field then has a row of its own (see [the control panel](control-panel.md#gateways)).

That writes a `[gateway.<name>]` to your `~/.config/afk/config.toml`, which you can also do by hand: a `[gateway.<name>]` with `url` and a `key` reference (or, while config.toml doesn't exist, in `~/.config/afk/router.json` as `litellm_base_url`). The key can be in any of these, read only when it is used:

| `key =` | where the key is |
|---|---|
| `"afk:gateway.<name>"` | AFK's own store in your OS keychain: what a pasted key becomes, or `afk secret set gateway.<name>` |
| `"env:NAME"` | the variable `NAME` |
| `"file:/path"` or `"file:~/path"` | a file only you can read (`chmod 600`) |
| `"op://vault/item/field"` | 1Password, through `op read` |
| `"keychain:NAME"` | the OS keychain (`security` on macOS, `secret-tool` on Linux) |
| `"cmd:program args"` | what a command prints, such as `cmd:pass show litellm` |

A project's `.afk/config.json` can never set it: the gateway receives your gateway key, so a repository you clone can't choose where it goes. See [configuration](../reference/configuration.md#gatewayname).

On the route card a gateway route is named after its `[gateway.<name>]` (an environment gateway is just "gateway"), and the headroom column says what serves it and where when the gateway sets `engine` and `host`, for example `[vLLM] vLLM · factory`:

```toml
[gateway.agentgateway]
kind = "agentgateway"
url = "https://gateway.lan:4000"
key = "env:AGENTGATEWAY_KEY"
engine = "vllm"
host = "factory"
```

AFK asks the gateway for its model list (`GET /v1/models`, with the gateway's key as a bearer token) when routing. A gateway that wants a key, such as LiteLLM with a master key, needs its key set for its models to be offered: on the Usage tab, a gateway that is down says why ("it wants a key", "it refused the key (401)", "its key can't be read: ..."). A key from 1Password, the keychain or a command is kept in memory for four hours for this, so a panel that refreshes doesn't ask 1Password each time. A gateway model is a candidate only while the gateway answers and lists it. A model with `embed` in its name, or one the gateway says makes embeddings, is left out. When a CLI runs the same model on its own sign-in (a gateway in front of OpenAI or Anthropic), `--model` alone goes to that CLI.

### What AFK knows about each gateway model

A gateway's model list gives names, and a name says little: `chatgpt-gpt-6-luna` may be a plan login, a pay-per-token API or a model on your own GPU. Routing picks a gateway model only when AFK knows two things about it: **what model it is** (which decides its benchmark scores) and **what it costs** (free, metered, subscription). Either can come from the gateway or from you. Anything else can still be named with `--model <name>` (or `/model` in the composer, or a call through `afk serve`), but routing never picks it by itself.

What each kind of gateway tells AFK:

| Gateway | What model it is | What it costs |
| --- | --- | --- |
| LiteLLM (`kind = "litellm"`, or no kind) | asked from `GET /model/info`: the model each name is sent to (`litellm_params.model`, or `base_model` when set) | the price per token LiteLLM has for it, when it is above zero; LiteLLM reports 0 for a price it doesn't have, so a zero price, or a model on a self-hosted provider (`hosted_vllm`, `ollama`, ...), stays unknown until you or the gateway's own `cost` say otherwise |
| OpenRouter | the name is the model (`deepseek/deepseek-v4.1-flash`) | the price in its model list; a zero price is free |
| A vLLM or SGLang server | the weights it serves (`root` in its model list) | not reported: the server may be yours or someone else's; set the gateway's `cost = "free"` when it runs on your hardware |
| A llama.cpp server | not reported; its file name is matched as a suggestion | not reported, as for vLLM |
| agentgateway, Portkey, Kong, Envoy, Cloudflare, Vercel, plain OpenAI- or Anthropic-compatible | names only | not reported; the gateway's own `cost = "free"` or `"metered"`, when you set it, counts for every model it lists |

LiteLLM's `/model/info` answer is kept for an hour in `~/.local/state/afk/gateway-models.json` (names, upstream model names and prices, never a key) while the model list stays the same, so routing doesn't ask each time. A key that can't read `/model/info` (a LiteLLM virtual key limited to some models may not) leaves those models as names only. If the gateway answers `/model/info` with something else (another kind of gateway), AFK doesn't ask again for an hour either; if it didn't answer in time or refused the key, AFK asks again after five minutes. A name LiteLLM sends to two different models (two deployments that disagree) stays unknown: AFK can't say which one a call reaches. The same goes for the cost of a name whose deployments price or host the same model differently, since LiteLLM spreads calls over them: it counts as metered when any of them is priced, and unknown otherwise, whatever the gateway's own `cost` says.

When the gateway doesn't say what a model is, AFK looks for a model of its catalog in the name (`team-gpt-6-astra` looks like `gpt-6-astra`). That guess is shown as a suggestion and counts for nothing until you confirm it, because a wrong match would route on another model's scores.

To set what a model is or costs, use the Config tab: under **Gateways**, each model of the gateway in use has an **is** row (type the model, or press enter twice to confirm a suggestion) and a **cost** row (enter steps through free, metered, subscription, unknown and "as reported"). Or from the command line:

```sh
afk gateway models                                  # what each model is, costs, and whether routing can pick it
afk gateway set deepseek-v4.1-flash cost free       # it runs on your own GPU
afk gateway set project-grok is grok-4.7            # the model behind the name
afk gateway set chatgpt-gpt-6-luna cost subscription
afk gateway unset deepseek-v4.1-flash cost          # back to what the gateway reports
```

Both write config.toml, under the gateway's own table:

```toml
[gateway.homelab.models."deepseek-v4.1-flash"]
is = "deepseek-v4.1-flash"
cost = "free"
```

How routing treats a gateway model it knows:

- **Scores.** A model whose identity is in AFK's catalog takes the catalog's scores for it, labelled as they are there. Otherwise it takes what the leaderboards measured for that model by name, which `afk bench sync` keeps for every model a board lists, not only the catalog's ([models scored by name](../reference/benchmark-catalog.md#models-scored-by-name)); a kind of task no board scored is unrated for it. A model nothing scores is **unrated**: it ranks below every scored route and shows no score, never a made-up one. That holds for a model you can only pin too. `afk gateway models` shows where each model's scores come from (`catalog`, `leaderboards` or `none`), and how many known models have none. Artificial Analysis lists more models than LMArena, but it needs your own key, so it stays off until you turn it on in the Benchmarks tab's Sources view.
- **Cost.** Free and subscription models are picked like any other route. A subscription model here is a plan behind the gateway, reached with the gateway's own key; AFK still never sends a CLI's own plan login to a gateway. A metered one is picked only with `route.allow_metered`, like every pay-per-token route. You can still run one by typing `--model` yourself; a call through `afk serve` or a model kept from an earlier turn needs `route.allow_metered` too. A conversation on a gateway model has that model's cost checked again on every turn, so one that was free or on a plan when it began and is billed per token now stops there with a message saying why, until you turn on `route.allow_metered` or set its cost. A conversation you began by typing a metered model yourself carries on (not one you typed while it was free). The check reads the gateway in use: a conversation still on a gateway you have since switched away from isn't checked. A model whose cost is unknown is never picked, and pinning it runs it with its cost shown as unknown.
- **Why.** The Why panel and `afk gateway models` say what keeps a model from routing: "AFK can't tell what model it is", "AFK can't tell what it costs".

A model listed by name, such as `qwen36-27b`, keeps its catalog scores and a bonus on low-risk coding and research. The gateway's pricing and your cost settings determine eligibility. A catalog entry alone cannot establish that a model is free. If the cost is unknown, AFK requires a pin and leaves automatic handoff off. Pinning a gateway model (`--model qwen36-27b`, or `/model` in the composer) runs it through the gateway, the same as when routing picks it (for a review, only with `route.allow_free_reviewers` on, as for any gateway model); only a model Claude Code's own plan serves is pinned to your plan.

### How a gateway route is launched

Gateway routes run on `claude` only, so that AFK can keep your Claude plan login out of the request:

- `ANTHROPIC_BASE_URL` is set to the gateway.
- `ANTHROPIC_AUTH_TOKEN` is set, at launch, from the gateway's key: copied from its variable (`env_from` in the launch plan), or read from the file, 1Password, the keychain or the command its `key` names (`env_ref`). The key is never printed or written to a launch plan; the plan only names where it is.
- `CLAUDE_CONFIG_DIR` points at a separate directory (`~/.local/state/afk/gateway-claude`), so your plan login isn't loaded.
- Every other Claude and Anthropic variable in your environment is unset for that process.
- A one-shot run (`afk -p`, or a task run in the composer) sets `CLAUDE_CODE_MAX_RETRIES=2`, as served calls do, so a gateway that refuses the key or the model (a 401 from LiteLLM) is reported in seconds instead of being retried for minutes with nothing on screen.

The key goes only to an address you configured: a `[gateway.<name>]` `url`, or the one from `AFK_GATEWAY_URL` (or `AFK_LITELLM_BASE_URL`, its older name, or the older `router.json`). A route that names any other address, such as a route saved before you changed the gateway, is refused with the addresses you do have, whichever variable holds the key, `AFK_GATEWAY_KEY_ENV` included. Route again and it launches.

A gateway on plain `http://` to what looks like a public host gets a warning each time AFK loads your settings, because the key and your prompts cross the network unencrypted. It still launches. Loopback and private addresses (10.x, 172.16-31.x, 192.168.x, 100.64.x), single-label names, and names under `.local`, `.lan`, `.home`, `.internal`, `.home.arpa`, `.ts.net`, `.svc`, `.cluster.local`, `.localhost` or `.test` don't warn.

The key variable must be a plain name that is not a vendor credential (`CLAUDE_*`, `ANTHROPIC_*`, `OPENAI_*`, `CODEX_*`, `XAI_*`, `GROK_*`, `GEMINI_*`, `GOOGLE_*`, `OPENCODE_*`), so AFK never picks up a plan token from a vendor's own variables by mistake. It checks the variable's name, not where its value came from: put only a key your gateway issued in it, never a copy of a plan login. With no gateway URL or no key, the route isn't launched and AFK says what to set.

A plan is never sent through a gateway, even on its own CLI.

The gateway key variables themselves are removed from the environment of every CLI AFK starts, gateway route or not, so the agent's shell commands can't read them. If you run `afk` from inside a CLI session and want gateway routes there, set `AFK_KEEP_SECRETS=1`.

## Planned: any gateway, any number of them

AFK is meant to work with whichever gateway you use. The plan:

- **Gateways in config**, as many as you like, each with a name, a preset or `custom`, the base URL, the API style it speaks (OpenAI-compatible, Anthropic Messages, or both), where its key comes from (an environment variable, the OS keychain or 1Password), where to list its models, its cost class, and optional model and benchmark mappings.
- **Presets** for the popular gateways: LiteLLM, OpenRouter, Portkey, Cloudflare AI Gateway, Vercel AI Gateway, Kong AI Gateway, Envoy AI Gateway, agentgateway, Helicone, Bifrost, and local OpenAI-compatible servers (Ollama, vLLM, LM Studio, llama.cpp).
- **Commands**: `afk gateway add | list | test | models | remove`.
- **More CLIs**: a gateway model runs on any CLI that speaks the gateway's API (Claude Code for Anthropic-style gateways, Codex and OpenCode for OpenAI-compatible ones, and others where their CLI allows a custom endpoint), each launch with its own config and the gateway's key only.
- **One pool per gateway**, with its own health check.

`AFK_GATEWAY_URL` and `AFK_GATEWAY_KEY` will keep working as a gateway named `default`. `AFK_LITELLM_BASE_URL`, the older name of `AFK_GATEWAY_URL`, is read too until the release after next, with a warning.
