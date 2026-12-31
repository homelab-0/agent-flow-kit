package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// The Config tab reads like a settings screen: settings in named groups,
// each with a plain name, its value as a switch or a choice, and what it
// does beside (or under) the list. The config file's key is still shown,
// for anyone who edits the file.

// cfgMeta is how the Config tab presents one setting.
type cfgMeta struct {
	group, label, desc string
}

// The keys of [pilot] in config.toml, and the row that starts Pilot.
const PilotStopHotkey = "pilot.stop_key"
const PilotTalkHotkey = "pilot.talk_key"
const PilotVoiceSetupKey = "pilot.voice-setup"
const PilotStartKey = "pilot.start"
const PilotInspectKey = "pilot.inspect"
const PilotStopTestKey = "pilot.stop-test"
const PilotVoiceKey = "pilot.voice"
const PilotTalkKey = "pilot.talk"
const PilotWriterKey = "pilot.writer"
const PilotComposeKey = "pilot.compose"

var cfgKnown = map[string]cfgMeta{
	"serve.agent_gateway":              {"Gateways", "Agent inference gateway", "The named free gateway with openai-chat enabled for afk/agent. Agent keys never run a CLI."},
	"serve.agent_model":                {"Gateways", "Agent inference model", "The exact upstream model for afk/agent. Changes affect all agent keys on the next request."},
	"route.prefer":                     {"Routing", "Prefer", "How AFK weighs quality against cost. balanced weighs both, cheap puts free and local models first, best takes the strongest model for the kind of task. --prefer and /prefer win for one run."},
	"route.failover":                   {"Routing", "When a run fails", "Where a failed one-shot run goes next: any (the next best route), same-pool (another model on the same CLI and plan) or none (report the failure)."},
	"route.learn":                      {"Routing", "Learn from your runs", "Use ratings, checkout history, checks, races and other run signals to adjust scores."},
	"route.pacing":                     {"Routing", "Plan pacing", "Lean toward a plan whose quota is about to reset unused, and away from one that will run out first."},
	"route.zero_spend":                 {"Routing", "Local or verified free only", "Exclude plans, gateways and metered routes. Free remote models receive your prompts."},
	"route.prefer_free":                {"Routing", "Free first for small work", "Prefer free and local models for low-risk tasks."},
	"route.allow_metered":              {"Routing", "Pay-per-token models", "Allow routes billed per token: API models, and a CLI that runs on an API key. Off keeps routing on your plans, gateways and local models."},
	"route.allow_free_reviewers":       {"Routing", "Free reviewers", "Let free and local models take reviews."},
	"instructions.warn":                {"Project instructions", "Warn before a CLI starts without them", "Say on the route card, and before a one-shot run, when the chosen CLI would start without this project's instructions: it reads another file than the one the project has."},
	"instructions.commit":              {"Project instructions", "Let AFK's files be committed", "Off, the files AFK writes for a CLI (a pointer to AGENTS.md, or a copy) are listed in .git/info/exclude, so they stay out of commits. On, they are left for you to commit."},
	"project instructions":             {"Project instructions", "This project", "The instructions file of the project AFK is running in. AGENTS.md at the root of the repository is the source every CLI should end up reading."},
	"instructions (sync)":              {"Project instructions", "Write what is missing", "Write the small file a CLI needs when it reads another name than AGENTS.md: a pointer to AGENTS.md, or a copy where the CLI can't include a file. A file you wrote is never changed."},
	"hook (add)":                       {"Hooks", "Add a hook", "A command of yours AFK runs when something happens. Type the event, then the program and its arguments, such as: run.end notify-send AFK \"{text}\". Events: route.chosen, run.start, run.end, run.failed, needs.you, limit.alert, conversation.switch. An argument may hold {text} {cli} {model} {pool} {task} {mode} {where} {exit} {outcome} {duration} {dir} {event}. No shell runs it; it has 10 seconds, never fails a run, and what it prints goes to hooks.log."},
	"pack (add)":                       {"Packs", "Add a pack", "Someone else's setup from a git repository: route rules that can only narrow routing, and leaderboards fetched over https without a key. Type its url, and a branch, tag or commit if you want one. AFK fetches it and shows everything it brings before you install it; afk.lock pins it by commit and a hash of its files. Your own config.toml wins over a pack."},
	"route rule (add)":                 {"Route rules", "Add a rule", "A rule routing can't break. Give it a name, then set who it uses or never uses, and which tasks and folders it is for."},
	"alerts.at":                        {"Alerts", "Alert at", "Tell you when a plan's window is this full, by the figure its own CLI reports. Several shares are separated by commas (80, 95); off turns these alerts off, and the one for a plan set aside after a rate-limit or quota error. Each is raised once per window."},
	"alerts.pace":                      {"Alerts", "Running out early", "Tell you when a window is heading to run out before it resets, at the rate so far. Only for a window with a reported figure."},
	"alerts.unused":                    {"Alerts", "Unused at reset", "Tell you when a window is about to reset with at least this share projected unused, so you can spend it. 0 or off turns it off."},
	"alerts.unused_within":             {"Alerts", "How close to the reset", "How long before a reset the unused alert may be raised, such as 6h, 90m or 1d. The status line also shows the time to a reset this close."},
	"alerts.desktop":                   {"Alerts", "Desktop notifications", "Also send each alert as a desktop notification (notify-send on Linux, osascript on macOS). A status bar or a timer running afk pools check delivers them while AFK is closed."},
	"limits.plan.shared":               {"Background runs", "Share plan limits", "Apply the concurrency and hourly caps to every AFK headless plan attempt in this state directory, including CLI, MCP, API and race attempts. The reserve still applies to background work only."},
	"limits.plan.concurrent":           {"Background runs", "At once on one plan", "How many background runs (afk bg, afk queue) may run on one plan at the same time. With Share plan limits on, every headless AFK run counts (afk -p, MCP, the API, races). 0 or off takes the limit away."},
	"limits.plan.per_hour":             {"Background runs", "Starts an hour on one plan", "How many background runs may start on one plan in an hour. With Share plan limits on, every headless AFK start counts, retries included. 0 or off takes the limit away."},
	"limits.plan.reserve":              {"Background runs", "Left for you", "The share of each of a plan's windows that background runs leave for you: none starts on the plan while its CLI reports a window fuller than 100 minus this. A plan whose CLI reports no figure has no reserve AFK can check. 0 or off turns it off."},
	"host.service":                     {"Background runs", "Run afk host in the background", "afk host is one AFK process that runs in the background for you: it runs your background work as soon as it is queued, reads your plans' usage on a schedule and near each reset (each CLI's status command, never a prompt), passes every run's steps on as they happen, and offers AFK's local API on a socket only you can open. On installs it as a user service (systemd on Linux, launchd on macOS) that starts when you log in. Off removes the service and stops it. AFK works as it always has without it."},
	"host.serve":                       {"Background runs", "afk host answers the model API", "On, afk host also answers the model API that afk serve offers, on serve.listen, so one process does both. Takes effect when afk host next starts (afk host restart)."},
	"host.usage_every":                 {"Background runs", "Read plan usage every", "How often afk host reads each plan's usage, such as 10m or 1h (2m at the least), or off. It also reads shortly before and after each reset a CLI reported, so the usage history and afk report have a reading near the end of every window. Takes effect when afk host next starts."},
	"web.enabled":                      {"Web UI", "Serve the web UI", "On, afk host serves AFK's web UI on web.listen, on this computer only: your runs as they happen, their changes to apply or throw away, your plans' usage and limits, and your settings. A browser gets in only with a one-time link (afk web open, or Open below) and stays signed in for 30 days; afk web signout signs every browser out."},
	"web.listen":                       {"Web UI", "Web UI address", "Where the web UI listens: an address on this computer only, such as 127.0.0.1:8485. Takes effect when afk host next starts."},
	"web.control":                      {"Web UI", "What the web UI may do", "look shows everything and changes nothing. manage (the default) also applies or throws away a run's changes, stops runs, rates them and changes everyday settings. manage+start-runs can also start runs. Costly settings, trust, permissions, keys and secrets stay on this tab whatever you pick. Every change made in a browser is written to audit.ndjson."},
	PilotStopHotkey:                    {"Pilot", "Stop Pilot", "The key that stops Pilot from anywhere while it runs. Press ↵, then the keys you want. AFK changes no file of your desktop."},
	PilotTalkHotkey:                    {"Pilot", "Talk to Pilot", "The key that turns the microphone on and off while Pilot runs. Press ↵, then the keys you want."},
	PilotVoiceSetupKey:                 {"Pilot", "Voice", "Talk to Pilot instead of typing. Press ↵ to see what is still missing and to get it. AFK asks before it downloads or installs anything. Your speech is turned into words on this computer."},
	PilotStartKey:                      {"Pilot", "Start Pilot", "Say what you want done, and AFK does it with your mouse and keyboard while you watch. Its first screen says what it uses and asks before anything happens."},
	PilotTalkKey:                       {"Pilot", "Talk in the terminal", "Start a conversation that doesn't touch your desktop. Type or choose /voice. The microphone and reading aloud are off until you turn them on. Review each send."},
	PilotVoiceKey:                      {"Pilot", "Transcribe speech", "Enter bench to compare local English speech models or auto to use the winner. Recording needs your approval, pw-dump, pw-record and whisper-cli."},
	"pilot.open":                       {"Pilot", "Browser companion", "Ask for a text answer in a separate browser window. Use Float in supported browsers to keep it above your desktop. No microphone or screen access."},
	PilotInspectKey:                    {"Pilot", "Inspect a window", "List accessible windows and count controls in one. Read-only and local to this terminal. No model or browser involved."},
	PilotStopTestKey:                   {"Pilot", "Test a global shortcut", "See whether this desktop can give a program one shortcut. It is for this test only and doesn't change the Stop Pilot key above. The desktop may remember it. No app actions or model calls."},
	PilotWriterKey:                     {"Pilot", "Writer: insert a note", "Put a note into a temporary Writer document on Wayland. Press Enter at model selection to skip all model calls. Nothing is saved."},
	PilotComposeKey:                    {"Pilot", "Writer: draft a note", "Type auto for one reviewed AFK request or an Ollama tag for local drafting. Uses a temporary Writer document on Wayland."},
	"web.open":                         {"Web UI", "Open the web UI", "Signs this computer's browser in with a one-time link and opens the web UI, starting afk host if it isn't running."},
	"session.follow":                   {"Conversations", "Follow-ups continue the conversation", "On, a prompt you type after an answer goes to the same CLI and carries on its session, so it remembers what came before. /new starts a fresh conversation and /route routes the next prompt again. Off, every prompt is routed on its own."},
	"runs.titles":                      {"Conversations", "Keep each task's first line", "On, a run's record keeps the first line of its task (up to 80 characters), so the lists of runs, in afk runs and the web UI, say what each run was for. It stays in AFK's state folder on this machine. Off, a record keeps only a hash of the task, and lists show the CLI and the time instead. Served calls never keep one."},
	"terminal.status":                  {"Conversations", "Tell the terminal what AFK is doing", "AFK reports idle, working, done or error to the terminal it runs in (the Program Status Protocol, OSC 7501), so a terminal such as Orca shows it on AFK's tab the way it does for agent CLIs. auto reports in a terminal known to read it, which today is Orca; on reports in any terminal (one that doesn't read it ignores it); off never reports. Nothing is reported when AFK's output isn't a terminal."},
	"session.no_compact":               {"Context", "Keep sessions from compacting", "On, AFK turns a CLI's own auto-compaction off for every session it starts or reopens, where the CLI has a way to do that for one launch without changing its config. Today that is Claude Code. When a CLI compacts anyway, AFK says so under the answer. Off, each CLI compacts as its own settings say."},
	"session.rollover":                 {"Context", "Start afresh when full", "Auto keeps the conversation going quietly in a fresh native session. Use /context to see the pending note. Ask suggests /rollover so you can preview the note first. Off keeps the current session."},
	"session.rollover_at":              {"Context", "  at this share", "Continue in a fresh session at this percentage of a reported window, or sooner if another turn like the last could fill it. AFK can act only between turns. Set 0 to disable both checks."},
	"session.rollover_tokens":          {"Context", "  or at this many tokens", "Roll over once the session holds this many tokens, by its CLI's own figure, whatever the window. For a CLI that reports no window size, this is the only way it rolls over. With both set, the first one reached wins. 0 or off turns it off."},
	"session.checkpoints":              {"Context", "Save resume checkpoints", "Keep a private local note with prompts and answers after each eligible turn in a committed Git checkout. Off by default. /checkpoint saves just one. Use afk resume to continue."},
	"session.rollover_summary":         {"Context", "  ask for a summary", "Allow one extra read-only summary turn on the same plan. AFK skips it at 85% of a reported window. Turn off to use only local handoff notes."},
	"permissions.default":              {"Permissions", "Default mode", "What a CLI may do without asking: read-only, ask, edits or auto. /mode changes it for one session; yolo is always a deliberate y y on the route card."},
	"trust.repos":                      {"Permissions", "Trusted folders", "Folders allowing project tests and yolo. Separate them with commas."},
	"secrets.backend":                  {"Secrets", "Where AFK keeps keys", "Where a key you paste or give afk secret set goes. auto uses your OS keychain (GNOME Keyring, KWallet, the macOS Keychain, the Windows Credential Manager) when one can be reached, and AFK's encrypted vault file on a machine with none, such as a server you reach over SSH. keychain or vault always use that one. A key already stored stays where it is. Make the vault with afk secret vault init."},
	"secrets.vault.addr":               {"Secrets", "Vault server", "The HashiCorp Vault or OpenBao server that vault://mount/path#field references are read from, KV version 2. Empty uses VAULT_ADDR."},
	"secrets.vault.auth":               {"Secrets", "Vault sign-in", "How AFK signs in to Vault: token (the token in the key row, else VAULT_TOKEN, else ~/.vault-token), approle (the role_id in the role row, the secret_id in the key row) or kubernetes (the pod's service account and the role in the role row). A token AFK gets by signing in is kept in memory only."},
	"secrets.vault.role":               {"Secrets", "Vault role", "The AppRole's role_id, or the Kubernetes auth role."},
	"secrets.vault.key":                {"Secrets", "Vault token", "The Vault token, or the AppRole secret_id. Paste it and AFK keeps it in its own store (afk:vault), or type where it already is. It can't be a vault:// reference."},
	"secrets.vault.namespace":          {"Secrets", "Vault namespace", "The namespace on Vault Enterprise or OpenBao, sent with every request. Empty uses VAULT_NAMESPACE."},
	"secrets.vault.mount":              {"Secrets", "Vault sign-in mount", "Where the sign-in method is mounted, when it isn't at its usual path (approle, kubernetes)."},
	"secrets.vault.ca_cert":            {"Secrets", "Vault CA", "A PEM file of the CA that signed the Vault server's certificate, when your system doesn't trust it. Empty uses VAULT_CACERT."},
	"secrets.onepassword.auth":         {"Secrets", "1Password sign-in", "How op:// references sign in: app (the 1Password app, or op signin), service-account (a service account's token, for a server with no app) or connect (a Connect server). AFK sets the token in op's environment only, for that one read."},
	"secrets.onepassword.connect_host": {"Secrets", "1Password Connect server", "The Connect server's address, for 1Password sign-in = connect."},
	"secrets.onepassword.key":          {"Secrets", "1Password token", "The service account's or Connect's token. Paste it and AFK keeps it in its own store (afk:onepassword), or type where it already is. It can't be an op:// reference."},
	"gateway":                          {"Gateways", "In use", "The gateway AFK routes gateway models through: the default one, or the only one."},
	"gateway (add)":                    {"Gateways", "Add a gateway", "Its address and where its key is, for example: https://gw.example:4000 env:GW_KEY. A name first is optional; without one it comes from the address."},
	"local.engines":                    {"Local models", "Find local engines", "auto looks for Ollama, vLLM, llama.cpp, LM Studio and others on this PC; off skips them."},
	"local.installs":                   {"Local models", "Engine installs", "on lets AFK install, update and remove engines (always after showing the command); off turns that off on a locked-down machine."},
	"local.idle":                       {"Local models", "Unload when idle", "How long a model AFK loaded for its runs stays after the last run ends, before AFK unloads it (Ollama, llama.cpp, LM Studio) or stops the server it started (afk local run): 10m, 30m, 1h, or off to leave them loaded."},
	"local.idle_others":                {"Local models", "  also models you loaded", "on lets AFK unload, once idle, a model it ran on that you loaded yourself. AFK never stops a server it didn't start."},
	"local.start_on_route":             {"Local models", "Start on route", "on lets routing pick a model on a server AFK stopped for being idle, or on an engine AFK installed that isn't running; AFK starts it before the run. off routes only to engines that run now."},
	"local.busy_gate":                  {"Local models", "Mind other GPU use", "on reads the GPUs before routing to a local model: when other programs (a game, a render) keep a GPU more than 30% busy, local work goes elsewhere unless nothing else can take it, and a cold model that may not fit in the memory they leave is passed over for another route, and used only as the last local choice, before a plan's extra usage. off doesn't look."},
	"local.vllm_sleep":                 {"Local models", "Let vLLM sleep", "on starts vLLM recipes (afk local run) in sleep mode: once idle AFK puts the server to sleep, its weights moved to system memory (which needs room for them) and its GPU memory freed, and wakes it in seconds for the next run, instead of stopping it and loading again. It turns on vLLM's development endpoints, which any program on this machine can reach. Applies to servers started after the change."},
	"local.gpu":                        {"Local models", "GPU", "The GPU local models run on, as shown on the route card."},
	"local.sources.huggingface":        {"Local models", "Models from Hugging Face", "on lists Hugging Face's trending GGUF repos in the Local tab and lets you search it; off reads nothing from it. AFK checks each model against this machine itself and sends nothing about the machine."},
	"local.sources.installed":          {"Local models", "Models your engines hold", "on lists the models Ollama, llama.cpp, LM Studio and other engines here already have."},
	"local.sources.lmstudio":           {"Local models", "LM Studio's picks", "on lists the models LM Studio's staff picked, as its own app shows them, in the Local tab's Models view. The figures are LM Studio's and the list isn't a documented one. It is on once LM Studio is installed, unless you turn it off; nothing about this machine is sent."},
	"local.sources.registry":           {"Local models", "Local AI registry catalog", "on lists the Local AI registry's tested recipes, another project's catalog (MIT, by Sybil Solutions). Turning it on downloads nothing by itself: u in the Local tab's Models or Sources view downloads the catalog. It is off unless you turn it on, or its catalog was downloaded here before."},
	"local.sources.huggingface_token":  {"Local models", "Hugging Face token", "Optional, for gated repos and higher rate limits. Paste it and AFK keeps it in its own store (afk:hf.token), or type where it already is. HF_TOKEN in the environment wins over it."},
	"discovery.auto":                   {"Agent CLIs", "Auto discovery", "Ask each CLI again for its plan, models and usage when the last answer is five minutes old. Off keeps the last answer until you press D on the Harnesses tab or run afk harness scan."},
	"harness (off)":                    {"Agent CLIs", "Turned off", "CLIs AFK leaves out of routing. Turn one on again with afk config set harness.<name>.enabled true."},
	"bench.autosync":                   {"Benchmarks", "Daily refresh", "Fetch new benchmark scores in the background when the catalog is a day old."},
}

// cfgInfo is a row's group, name and description, for keys AFK knows and
// for the ones built per gateway or per CLI.
func cfgInfo(key string) cfgMeta {
	if m, ok := cfgKnown[key]; ok {
		return m
	}
	switch {
	case strings.HasPrefix(key, "instructions: "):
		h := strings.TrimPrefix(key, "instructions: ")
		return cfgMeta{"Project instructions", "  " + h, "Whether this project's instructions reach " + h + ", from the files " + h + "'s own documentation says it reads. AFK looks at the root of the repository."}
	case strings.HasPrefix(key, "instructions (link "):
		f := strings.TrimSuffix(strings.TrimPrefix(key, "instructions (link "), ")")
		return cfgMeta{"Project instructions", "Keep " + f + " too", "Keep " + f + " beside AGENTS.md: AFK adds one line at its top that includes AGENTS.md, so the CLIs that read " + f + " get both. It asks first, because you wrote that file."}
	case strings.HasPrefix(key, "instructions (adopt "):
		f := strings.TrimSuffix(strings.TrimPrefix(key, "instructions (adopt "), ")")
		return cfgMeta{"Project instructions", "Make " + f + " the source", "Make " + f + " the one source: its text becomes AGENTS.md, and " + f + " becomes a pointer to it. It asks first, because you wrote that file."}
	case strings.HasPrefix(key, "hook."):
		rest := strings.TrimPrefix(key, "hook.")
		if i := strings.IndexByte(rest, '.'); i > 0 {
			switch rest[i+1:] {
			case "on":
				return cfgMeta{"Hooks", "hook " + rest[:i], "The event this hook runs on. ←/→ changes it and x x removes the hook. The event reaches the hook as JSON on its stdin."}
			case "run":
				return cfgMeta{"Hooks", "  runs", "The program and its arguments, separated by spaces; quote an argument that holds spaces. No shell runs it, so nothing is expanded. An argument may hold {text} {cli} {model} {pool} {task} {mode} {where} {exit} {outcome} {duration} {dir} {event}; the program can't. afk hooks test <event> tries it."}
			}
		}
	case strings.HasPrefix(key, "pack rule."):
		rest := strings.TrimPrefix(key, "pack rule.")
		name, rule, _ := strings.Cut(rest, ".")
		return cfgMeta{"Route rules", rule, "A rule the pack " + name + " brings (afk pack show " + name + "). It can only narrow routing. A rule of yours with the same name is used instead; to drop this one, remove the pack in the Packs group."}
	case strings.HasPrefix(key, "pack (install "):
		name := strings.TrimSuffix(strings.TrimPrefix(key, "pack (install "), ")")
		return cfgMeta{"Packs", "install " + name, "A pack AFK fetched and hasn't installed. ↵ shows everything it brings and asks."}
	case strings.HasPrefix(key, "pack (update "):
		name := strings.TrimSuffix(strings.TrimPrefix(key, "pack (update "), ")")
		return cfgMeta{"Packs", "update " + name, "A newer commit of the pack " + name + ", fetched and not applied. ↵ shows what it changes and asks."}
	case strings.HasPrefix(key, "pack."):
		name := strings.TrimPrefix(key, "pack.")
		return cfgMeta{"Packs", name, "An installed pack: what it brings, the branch or tag it follows and its commit. ↵ fetches the newest commit and shows what changed before anything is applied; x x removes the pack."}
	case strings.HasPrefix(key, "project rule."):
		return cfgMeta{"Route rules", strings.TrimPrefix(key, "project rule."), "A rule this project adds in its .afk/config.json. It can only narrow routing, and it is the project's to change."}
	case strings.HasPrefix(key, "route.rule."):
		rest := strings.TrimPrefix(key, "route.rule.")
		if i := strings.LastIndex(rest, "."); i > 0 {
			who := "A CLI's name means that CLI on its own sign-in. A pool id names one pool. The classes are plan, free, local, gateway and metered."
			fields := map[string][2]string{
				"task":  {"for tasks", "The kinds of task the rule is for, separated by commas. Empty means every kind."},
				"repo":  {"in folder", "A path pattern for the git repository the task runs in, such as ~/work/acme/**. Empty means anywhere."},
				"use":   {"use only", "Only these may take a task the rule applies to. " + who},
				"never": {"never use", "These may not take a task the rule applies to. " + who},
			}
			if rest[i+1:] == "name" {
				return cfgMeta{"Route rules", rest[:i], "A rule routing can't break, by the name the route card shows. ↵ renames it and x x removes it. Rules only narrow routing; when they leave no route AFK says which rule did it."}
			}
			if f, ok := fields[rest[i+1:]]; ok {
				return cfgMeta{"Route rules", "  " + f[0], f[1] + " This is part of the rule \"" + rest[:i] + "\"."}
			}
		}
	case strings.HasPrefix(key, "gateway.") && strings.Contains(key, ".models.\""):
		rest := key[strings.Index(key, ".models.\"")+len(".models.\""):]
		if i := strings.LastIndex(rest, "\"."); i > 0 {
			model, field := rest[:i], rest[i+2:]
			if field == "is" {
				return cfgMeta{"Gateways", "  " + model, "The model behind the gateway's name " + model + ". It decides which benchmark scores the model gets. AFK fills it in when the gateway says (LiteLLM's /model/info, a vLLM server's weights); a name AFK only guessed from is a suggestion and counts once you confirm it. Routing picks a gateway model only when it knows what it is and what it costs."}
			}
			return cfgMeta{"Gateways", "    its cost", "What " + model + " costs: free (your own hardware or a free model), metered (pay per token; routed only with route.allow_metered), subscription (a plan behind the gateway), or unknown (never picked by routing). \"as reported\" goes back to what the gateway says."}
		}
	case strings.HasPrefix(key, "gateway."):
		parts := strings.SplitN(strings.TrimPrefix(key, "gateway."), ".", 2)
		if len(parts) == 2 {
			descs := map[string]string{
				"url":     "The gateway's base address, such as https://gw.example:4000. A password in it is never shown.",
				"key":     "The gateway's key. Paste it and AFK keeps it in your OS keychain; config.toml then holds only afk:gateway.<name>. Or type where it already lives: op://vault/item/field, keychain:NAME, cmd:..., env:NAME.",
				"default": "Use this gateway when there is more than one.",
				"kind":    "What it is, for the route card: litellm, openrouter, agentgateway, ...",
				"engine":  "What serves its models, for the route card: vllm, ollama, ...",
				"host":    "Where that engine runs, for the route card.",
			}
			return cfgMeta{"Gateways", parts[0] + " · " + parts[1], descs[parts[1]]}
		}
	case strings.HasPrefix(key, "harness.") && strings.HasSuffix(key, ".vendor_usage"):
		h := strings.TrimSuffix(strings.TrimPrefix(key, "harness."), ".vendor_usage")
		return cfgMeta{"Agent CLIs", h + " usage lookup", "Ask " + h + "'s vendor for your plan usage with the login " + h + " uses here. It asks before it turns on."}
	}
	return cfgMeta{"Other", key, ""}
}

// cfgValue draws a value: switches as ● on / ○ off, choices with ‹ › on
// the selected row.
func (p *Panel) cfgValue(key, val string, e ConfigEdit, editable, selected bool) line {
	t := p.theme
	if !editable {
		return line{sg(t.Dim, "  "+val)}
	}
	if len(e.Choices) == 2 && e.Choices[0] == "on" {
		if val == "on" {
			return line{sg(t.OK, "  ● on")}
		}
		return line{sg(t.Dim, "  ○ off")}
	}
	if len(e.Choices) > 0 && selected {
		return line{sg(t.Accent, "‹ "), sg(t.Plain, val), sg(t.Accent, " ›")}
	}
	if len(e.Choices) > 0 {
		return line{sg(t.Plain, "  "+val)}
	}
	return line{sg(t.Plain, "  "+val)}
}

// configList is the settings, grouped, with the selection bar.
func (p *Panel) configList(w int) []line {
	t := p.theme
	v := p.data.config
	focus := p.cfgKey != "" || p.cfgAskKey != ""
	var out []line
	group := ""
	for i, kv := range v.Rows {
		if focus && i != p.sel[TabConfig] {
			continue
		}
		info := cfgInfo(kv[0])
		if info.group != group && !focus {
			if group != "" {
				out = append(out, nil)
			}
			group = info.group
			out = append(out, line{sg(t.Accent.Bold(true), "  "+group)})
		}
		e, editable := v.Edit[kv[0]]
		sel := i == p.sel[TabConfig]
		val := p.cfgValue(kv[0], kv[1], e, editable, sel)
		if kv[0] == p.cfgKey {
			shown := p.cfgText
			switch {
			case e.Secret:
				shown = maskSecret(shown)
			case e.MaskAfterAddress:
				shown = maskAfterAddress(shown)
			}
			val = line{sg(t.Plain, shown), sg(t.Accent, "▏")}
		}
		st := t.Plain
		if !editable {
			st = t.Dim
		}
		row := append(line{sg(st, "  "+col(info.label, 26))}, val...)
		if focus {
			row = append(row, sg(t.Dim, "   "+kv[0])) // its key, for the file
		}
		out = append(out, p.selRow(fitLine(row, w-1), i, w))
	}
	return out
}

// configDetail is what the selected setting does, its key and its values.
func (p *Panel) configDetail(w int) []line {
	t := p.theme
	key, val, e, _ := p.configRow()
	if key == "" {
		return nil
	}
	info := cfgInfo(key)
	out := []line{{sg(t.Bold, info.label)}, {sg(t.Dim, key)}, nil}
	// A value too long for the list is shown whole here.
	if utf8.RuneCountInString(val) > 15 {
		for _, l := range wrap("now: "+val, max(w, 20)) {
			out = append(out, line{sg(t.Plain, l)})
		}
		out = append(out, nil)
	}
	for _, l := range wrap(info.desc, max(w, 20)) {
		out = append(out, line{sg(t.Plain, l)})
	}
	if len(e.Choices) > 0 {
		out = append(out, nil)
		l := line{}
		cur := e.current(val)
		for i, c := range e.Choices {
			if i > 0 {
				l = append(l, sg(t.Dim, " · "))
			}
			if c == cur || strings.HasPrefix(cur, c+" ") {
				l = append(l, sg(t.Accent.Bold(true), c))
			} else {
				l = append(l, sg(t.Dim, c))
			}
		}
		out = append(out, l)
	} else if _, editable := p.data.config.Edit[key]; !editable {
		out = append(out, nil, line{sg(t.Dim, "shown only: change it with e (config.toml)")})
	}
	return out
}

// ConfigInfo is how the Config tab presents a setting: its group, its
// plain name and what it does. The web UI shows settings the same way.
func ConfigInfo(key string) (group, label, desc string) {
	m := cfgInfo(key)
	return m.group, m.label, m.desc
}

// ConfigGroups are the Config tab's groups, in order.
func ConfigGroups() []string { return append([]string(nil), cfgGroups...) }

// SortConfig puts a view's rows in group order, as the tab lists them.
func SortConfig(v *ConfigView) { sortConfig(v) }

// cfgGroups is the order the groups are listed in.
var cfgGroups = []string{"Routing", "Route rules", "Pilot", "Conversations", "Context", "Project instructions", "Alerts", "Background runs", "Web UI", "Hooks", "Packs", "Permissions", "Secrets", "Gateways", "Local models", "Agent CLIs", "Benchmarks", "Other"}

// sortConfig puts the rows in group order, keeping their order within a
// group, so each group is listed once.
func sortConfig(v *ConfigView) {
	rank := map[string]int{}
	for i, g := range cfgGroups {
		rank[g] = i
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		return rank[cfgInfo(v.Rows[i][0]).group] < rank[cfgInfo(v.Rows[j][0]).group]
	})
}

// ConfigLater is a PanelSource with rows whose values take a while. The tab is
// drawn without these, and ConfigLate then says what they are, by key.
type ConfigLater interface {
	ConfigLate(ctx context.Context) map[string]string
}

type configLateMsg struct {
	panel, gen int
	values     map[string]string
}

func (configLateMsg) panelResult() {}

// configLate asks for the values that the load gen of the tab came without,
// and gives up on those of an earlier load.
func (p *Panel) configLate(gen int) tea.Cmd {
	src, ok := p.src.(ConfigLater)
	if !ok {
		return nil
	}
	p.lateStop()
	ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
	p.lateStop = cancel
	id := p.id
	return func() tea.Msg {
		defer cancel()
		return configLateMsg{id, gen, src.ConfigLate(ctx)}
	}
}

// recording hands a message to the recording and saves what comes of it.
func (p *Panel) recording(msg tea.Msg) tea.Cmd {
	k := p.rec
	cmd := k.update(msg)
	if !k.done {
		return cmd
	}
	p.rec, p.notice = nil, k.say
	if k.result == "" {
		return nil
	}
	save := p.configSave(p.recKey, k.result)
	return func() tea.Msg {
		m := save().(configSavedMsg)
		if m.err == nil && k.say != "" {
			m.text += ". " + k.say
		}
		return m
	}
}

// maskSecret is what a key field shows of what was typed: dots, one a
// character up to 24 and then a count, until it reads as a reference.
func maskSecret(s string) string {
	if s == "" || config.HasRefPrefix(s) {
		return s
	}
	n := utf8.RuneCountInString(s)
	if n <= 24 {
		return strings.Repeat("•", n)
	}
	return strings.Repeat("•", 24) + fmt.Sprintf(" (%d characters)", n)
}

// maskAfterAddress shows a line up to and including its address (the first
// word with :// in it, other than op://) and dots for each word after it
// that doesn't read as a reference. Words are split on any white space, as
// the add row reads them. Only cmd: and file: references take spaces, so
// only when one of those comes right after the address is the rest of the
// line left as typed.
func maskAfterAddress(s string) string {
	var toks []string // words and the white space between them, in turn
	start, inWord := 0, false
	for i, r := range s {
		if unicode.IsSpace(r) == inWord {
			if i > start {
				toks = append(toks, s[start:i])
			}
			start, inWord = i, !inWord
		}
	}
	if start < len(s) {
		toks = append(toks, s[start:])
	}
	isWord := func(t string) bool { r, _ := utf8.DecodeRuneInString(t); return !unicode.IsSpace(r) }
	at := -1
	for i, t := range toks {
		if isWord(t) && strings.Contains(t, "://") && !strings.HasPrefix(t, "op://") {
			at = i
			break
		}
	}
	if at < 0 {
		return s
	}
	first := true
	for i := at + 1; i < len(toks); i++ {
		t := toks[i]
		if !isWord(t) {
			continue
		}
		if first && (strings.HasPrefix(t, "cmd:") || strings.HasPrefix(t, "file:")) {
			break
		}
		first = false
		if !config.HasRefPrefix(t) {
			toks[i] = maskSecret(t)
		}
	}
	return strings.Join(toks, "")
}
