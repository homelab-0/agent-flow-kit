# The assist model: `afk assist`

AFK can use an optional model to help where its rules are weakest, such as rewriting text. It is off until you set it up, and with it off AFK works exactly as it does without it. The rule it follows: **the model advises, AFK's code decides.**

- Every answer says which model gave it and where it ran.
- Every job has a way that works without it.
- Nothing is written without the usual diff and your yes, with a backup first.
- No figure AFK shows as measured (usage, tokens, headroom, sizes) comes from the model.

## Two slots

| Slot | For | Sources |
|---|---|---|
| `assist.fast` | jobs in the routing path, which must answer in well under a second (3 seconds at most) | `off`, `local`, `gateway:<name>` |
| `assist.reasoning` | jobs you start and wait on, such as `afk assist shorten` (3 minutes at most, 10 for a plan) | `off`, `local`, `gateway:<name>`, `plan:<cli>` |

`assist.fast_model` and `assist.reasoning_model` name the model each slot asks, as the engine or gateway lists it. No job uses the fast slot yet; it is there so the jobs that will (a second opinion on the kind of task, or on why a run failed) have a place to go.

Set them on the control panel's Config tab, which also shows where each slot's text goes, or with `afk config set`:

```sh
afk config set assist.reasoning local
afk config set assist.reasoning_model qwen3:32b
```

Only your own `config.toml` sets `[assist]`; a project's `.afk/config.json` can't, since it decides where your text goes and what it may spend.

## Where the text goes

| Source | Money | Where your text goes |
|---|---|---|
| `local` | none beyond your hardware | an engine on this machine (Ollama, LM Studio, llama.cpp, vLLM and the rest AFK finds, see [local models](local-models.md)); the first one that lists the model answers |
| `gateway:<name>` | whatever the gateway's upstream charges | the [gateway](gateways.md) and whatever it sends your text on to. AFK speaks the OpenAI chat format to it (`/v1/chat/completions`), sending the key that the gateway's `key =` points at: `afk:`, `env:`, `file:`, `cmd:`, `op://` or `keychain:` (see [secrets](../reference/configuration.md#secrets)) |
| `plan:<cli>` | none extra; it draws on that plan | the CLI on its own sign-in, as an ordinary AFK run |

`afk assist` (or `afk assist status`) shows each slot, its model and where its text goes. For a `local` slot it asks the engines on this machine, so it says when none lists the model (not pulled, or the engine isn't running) before a job finds out. For a `gateway:` slot it says whether the gateway is free or metered (from its `cost =`), and it says when an `env:` or `file:` key can't be read. It never runs a `cmd:` or asks 1Password or the keychain, since those can prompt. `--json` prints [`afk-assist/1`](../reference/json.md#assist-afk-assist1).

### A gateway that may cost money

A gateway whose `cost` isn't `"free"` (a pay-per-token provider, or a gateway that doesn't say) is metered. Assist uses one only when:

- `assist.allow_metered` is on (the Config tab shows a warning first), and
- `assist.monthly_tokens` is more than 0. AFK counts the tokens the gateway reports for each answer against it, and starts no new call for the rest of the calendar month once they reach it. The call that crosses it can go over, since AFK only knows its size afterwards.

AFK marks each metered call in the count before it goes out, and the reported usage replaces the mark. If no usage comes back (an answer without it, one AFK can't read, no answer in time, or AFK stopped mid-call), AFK can't keep the cap, so metered assist stops for the rest of the month. A count file AFK can't read or open stops it too, rather than starting again from 0, until you fix or delete it (`afk assist` says which file). Two metered calls never run at once, so both can't slip under the cap. AFK never estimates usage or cost. The month's count is in `~/.local/state/afk/assist/metered.json`.

### A plan

`plan:<cli>` can only be the reasoning slot, and only jobs you start yourself use it: never anything automatic, in the background or in the routing path. Each job is an ordinary AFK run on that CLI, in answer mode (no tools, no MCP servers, in an empty folder of its own), so routing's pacing applies and it shows in [`afk runs`](runs.md) with `where` set to `assist`. AFK checks the route before it starts: a CLI signed in with an API key (which bills per token) or one that would run through a gateway or a local engine is refused, and the run is never moved to another CLI. A CLI that has no answer mode (Grok) can't be set as one, and neither can a name AFK doesn't know.

Be clear about what this is. The run is the real CLI on your own sign-in, so AFK impersonates nothing. But it is AFK, not you, deciding to spend that plan on its own feature, and it competes for the same 5-hour and weekly windows AFK rations. No vendor's terms rule on this case either way, so AFK doesn't call it safe; it keeps it to jobs you start by hand.

## Jobs

### `afk assist shorten <file>`

Proposes a shorter version of an instruction file (`CLAUDE.md`, `AGENTS.md` and the like) that keeps every rule, command, path and name. AFK sends the file to the reasoning slot and shows what comes back as a diff, with both sizes counted by AFK:

```text
$ afk assist shorten ~/.claude/CLAUDE.md
Asking local for a shorter CLAUDE.md (text goes to an engine on this machine; your text stays here)...

Suggested by qwen3:32b on this machine. AFK hasn't checked that it keeps every rule: read it before you say yes.

  # Rules
  
- Always run every one of the tests before you commit anything at all.
+ Run the tests before every commit.
...
~/.claude/CLAUDE.md: 24311 bytes, 402 lines now; 11960 bytes, 188 lines proposed (counted by AFK).
Write it? A backup is kept first. [y/N]
```

AFK refuses a proposal that is empty, isn't shorter, or keeps less than a fifth of the file (more likely lost rules than a shorter file). On a yes it copies the file to `~/.local/state/afk/backups/assist/` first, writes the new one only if the file hasn't changed since it was read, and if another program saves the file right after, AFK leaves that save alone and says so; the old file is in the backup either way. A file that is a link is written through the link, and a file with Windows line ends keeps them.

`-y` writes without asking. `--json` alone shows the proposal and writes nothing; with `-y` it writes too. Both print [`afk-assist-shorten/1`](../reference/json.md#assist-shorten-afk-assist-shorten1). Files over 256 KB aren't sent.

When `assist.reasoning` is on, the [`afk insights`](insights.md) finding about long instruction files names this command for the largest file. With it off, `afk assist shorten` says so and changes nothing.
