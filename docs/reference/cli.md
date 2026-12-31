# Command line

```text
afk [options] [prompt...]          the composer, or the route card for a prompt
afk -p [options] prompt...         print one answer and exit
afk --explain [options] [prompt]   show the choice and the alternatives
afk --launch-plan --route <json>   print the launch plan for a route
afk harness [list] [--all] [--json]   the agent CLIs found on this machine
afk harness doctor|login|add|update|remove <name>   check, sign in, install
afk harness scan [--json]          ask every installed CLI again for its plan, models and usage
afk harness files|settings ...     each CLI's own instruction file, sub-agents and settings, in place
afk harness adopt [--dry-run]      take on the MCP servers, skills and files your CLIs already have
afk harness extensions [on|off]    each CLI's hooks, plugins and commands, switched in place
afk harness update --all            update every installed CLI with something newer
afk bench models [--task KIND] [--harness NAME] [--free] [--local] [--json]  inspect task scores and costs
afk bench models [--measured] [--personal] [--tested] [--details]  compare results and sources
afk bench eval (--local ID [--endpoint URL] | --free opencode/ID) [--run] [--json]  preview or run five fixed questions
afk bench sync [--json]            refresh the benchmark catalog now
afk bench source list|add|test|on|off|rm   the leaderboards AFK blends
afk bench weight <source> <weight> [tasks]  a leaderboard's weight in the blend
afk bench mine [--task <class>] [--days N] [--json]  how each CLI and model did on your own runs
afk report [--month YYYY-MM] [--json]          a month on your plans: runs, windows used, tokens
afk insights [checks|usage] [--days n] [--repo <dir>] [--json]  your setup against best practices, and runs by kind of task and model
afk safety [--days n] [--json]                 how each plan is being used: sessions at once, hours with traffic, unattended runs, keys, where afk serve listens
afk assist [status] [--json]                 what each assist slot uses and where its text goes
afk assist shorten <file> [-y] [--json]      a shorter version of an instruction file, as a diff, written after a yes
afk hooks [--json] | add <event> -- <cmd...> | remove <n> | test <event>   your own commands on AFK's events
afk pack [list] [--json] | add <url> [--ref R] [-y] | show <name> | update [<name>] [-y] | remove <name>   packs from git
afk skills status|sync|diff|keep|restore|enable|disable|new|edit|scope   your skills in every CLI
afk mcp status|sync|test|add|import|keep|restore|enable|disable|scope|edit|path   your MCP servers in every CLI
afk mcp serve [--mode|--dir|--from|--per-minute|--per-day|--concurrent]   AFK as an MCP server for the CLI you are in
afk acp [--mode|--per-minute|--per-day|--concurrent]   AFK as an agent for an editor that speaks ACP
afk status [--tab <tab>]           the control panel on its own
afk version                        the version of this build
afk logos [--no-ask]               how this terminal gets AFK's logos, with every logo drawn
afk update [--check] [-y] [--dry-run]   update afk itself, the way it was installed
afk config get|set|edit|path|migrate   your settings (config.toml)
afk trust add|list|remove [dir]    where yolo may run
afk rules [add|set|remove|test]    rules routing can't break
afk advise --cli <cli> task        which of that CLI's models a sub-agent should use
afk gateway models [--json]        what the gateway's models are, cost, and if routing can pick them
afk local hw [--json]              this machine's GPUs, CPU, memory and disk, for local models
afk local gpu [--once] [--json]    how busy each GPU is now and whose programs hold it
afk local idle [--json]            the local models AFK lets go after local.idle
afk local models [--all] [--json] [model]   the models you have, Hugging Face repos, and recipes from catalogs you turned on
afk local sources [on|off|add|rm|refresh|token]   where those lists come from
afk local catalog [update [id]] [--json]  the recipe catalogs kept here, or download them again
afk local search <words|owner/repo> [--json]   GGUF models on Hugging Face, and how each fits here
afk local engines [--json]           the engines AFK knows, here: installed, running, their build and models
afk local engine add|update|remove|start|stop <engine>   install an engine its vendor's way, or run its server
afk local engine service <engine> on|off   run an engine as your user service
afk state [move]                   where AFK keeps its state, and moving it into AFK_STATE_DIR
afk instructions [sync|link|adopt] one set of project instructions for every CLI
afk pools [--json]                 each pool's state, what's left, and its pacing
afk pools --line | --waybar        every plan on one line, for a status bar
afk pools check [--json]           the limit alerts that are new since the last check
afk pools clear [pool...]          forget recorded pool failures
afk keys [add|set|rotate|revoke|rm ...]   AFK's own API keys
afk serve [--listen host:port]     AFK as a model API for gateways
afk serve start|status|stop        run it in the background, or ask about the running one
afk host [start|stop|restart|status|install|uninstall]   the AFK that runs in the background: runs, usage readings, the local API
afk pilot                          open the voice panel on Sway or Hyprland, or the text companion elsewhere
afk pilot --text                   open the text companion in the default browser
afk pilot --print                  print a private, single-use link to the text companion
afk pilot stop                     end a voice panel session (Linux) or afk pilot drive (Linux)
afk pilot mute                     turn the microphone of afk pilot drive off, or on again (Linux)
afk pilot drive ["GOAL"]           do a goal on your desktop with the mouse and keyboard (Linux with Wayland)
afk pilot talk                     keep a conversation in this terminal (Linux)
afk pilot voice [setup|bench|scores]   transcribe one short recording, set voice up, or compare local speech models (Linux)
afk pilot inspect                  list windows and count controls in one, read-only (Linux)
afk pilot stop-test                test a desktop portal shortcut, with confirmation (Linux)
afk pilot writer [--compose]       insert reviewed text in a temporary Writer window (Linux Wayland)
afk web open [--print]             sign this computer's browser in to the web UI and open it
afk web status [--json] | signout  is the web UI on, and where; sign every browser out
afk worktrees [--json]             runs whose changes wait in a worktree
afk runs prove <run> --check cmd   compare before and after a patch, optionally --learn
afk runs prove <run> --forget      remove the saved verification vote
afk runs recover <run>             continue a retained background patch
afk runs task <run> [--json]       trace saved turns up to this run
afk runs follow|events <run>       what a run does, live or after
afk runs diff|apply|discard <run>  look at, bring in or remove those changes
afk autopilot --check cmd prompt   verify a fix within --max-starts 1..3
afk autopilot --preview --check cmd prompt   forecast the path without running it
afk race [options] prompt          the task on two vendors at once; keep one
afk race keep <race> a|b|none      choose a race's side later
afk race review <race> [--json]    reopen a blind comparison
afk race diff <race> a|b           inspect a blind candidate
afk race reveal <race>             show both routes after deciding
afk bg [options] prompt            send a task to the background
afk bg list|show|stop|remove       the background runs
afk queue slots [--json]            active shared plan attempts
afk queue release <id> --confirmed-stopped   reconcile a dead owner's slot
afk queue add [--when reset] prompt hold a task until a plan has room
afk queue [list]                   the runs waiting to start, and why
afk sessions [--all] [--json]      the CLI sessions AFK started, to open again
afk attach <session>               open one in its CLI's own screen
afk --help
```

A line that starts with `secret`, `local` or `gateway` and goes on with a word that is nearly one of its commands is not run either, when that word stands alone or is followed only by what reads as arguments (an option, or a name with a dot, slash or colon): `afk secret list`, `afk local sourcs` and `afk local Models --json` say which command they look like (`afk secret ls`, `afk local sources`, `afk local models`) and exit 2, and `afk -- secret list` sends the words as a prompt. Plain words after it make the line a prompt as before (`afk local branch cleanup`, `afk secret santa ideas`).

A prompt of one word that is not a command (`afk gateway`) is not run: AFK says it is not a command and how to send it, since it is most likely a typo or a command AFK doesn't have. `afk -p gateway`, `afk -- gateway` and `afk --prompt gateway` send it as a prompt, and `afk --explain gateway` shows its route. Other options (`-y`, `--harness`) don't change that. Two words or more (`afk fix it`) run as before, and so does an empty prompt (`afk ""` opens the composer, like `afk`). `afk bg`, `afk race` and `afk queue add` take their prompt as it is, one word included.

A prompt that starts with the word `harness` (or `harnesses`), `bench`, `config`, `trust`, `rules`, `instructions`, `pools`, `skills`, `mcp`, `acp`, `status`, `keys`, `serve`, `worktrees`, `runs`, `race`, `bg`, `queue` or `version` needs `--` before it. So does a prompt that is just `update`, or `update` followed only by its options (`--check`, `-y`, `--dry-run`); any other prompt that starts with `update` is routed as a prompt. The same goes for `report` and its options (`--month`, `--json`): `afk report the flaky test` is a prompt. And for `insights` with only `checks`, `usage` and its options (`--days`, `--repo`, `--json`): `afk insights on the parser` is a prompt. See [best practices and usage](../guides/insights.md). And for `safety` with only its options (`--days`, `--json`): `afk safety review of the parser` is a prompt. See [the account safety report](../guides/safety.md). And for `assist`: `afk assist`, `afk assist status` and anything starting `afk assist shorten` are the command (`-y` and `--json` are its options), so a missing file or a flag it doesn't know is an error, not a prompt; `afk assist me with the parser` is a prompt, and `afk -- assist shorten ...` sends such a line as one. See [the assist model](../guides/assist.md). And for `hooks`: `afk hooks`, `afk hooks --json`, `afk hooks list`, `afk hooks test <event>`, `afk hooks remove <n>` and `afk hooks add <event> -- <command>` are the command; `afk hooks are broken` is a prompt. `afk hooks add` with an event's name is always the command, so one missing its `--` gets an error, not a run. So is `afk hooks list`, `test` or `remove` followed by a flag (`afk hooks remove 1 -y`): the flag it doesn't take is an error. And for `pack` (or `packs`): `afk pack`, `afk pack list`, `afk pack add <url>` (an https, ssh or `user@host:path` url, or an absolute path, then `--ref` and `-y`), `afk pack show <name>`, `afk pack remove <name>` and `afk pack update` with at most one name are the command; `afk pack my bags for the trip` is a prompt. `afk pack add` followed by anything that looks like a url, a path or a flag (`://`, `user@host:path`, an absolute path, `./` or `~/`, a leading `-`) is the command too, so a url AFK can't take or a flag it doesn't know gets an error instead of being sent to a CLI as a prompt (with `-y`, without even a route card). Its error says how to send such a line as a prompt: `afk -- pack add ...`. The same goes for `afk pack list`, `show`, `remove` and `update` followed by a flag or a url: `afk pack remove acme -y` gets an error, since remove takes only a name, and is never sent to a CLI.

`afk help <command>` and `afk <command> --help` print that command's help. So does a `-h` or `--help` after a subcommand of a command whose subcommands have no help of their own (`afk keys add --help`, `afk secret vault init --help`); one with help of its own (`afk bench mine --help`, `afk harness adopt --help`, `afk mcp serve --help`) prints that. Nothing is sent to a CLI. After `--`, after the server's name in `afk mcp add`, or after the event in `afk hooks add`, a `--help` belongs to the command those run.

## Options

| Option | Meaning |
|---|---|
| `-p`, `--print` | one-shot: run headless and print the answer; see [print mode](../guides/print-mode.md) |
| `--prompt <text>` | the prompt, in addition to (after) any words on the command line |
| `--task <kind>` | `coding` (default), `quick`, `complex`, `review`, `architecture`, `webdev`, `research`, `security`; guessed from the prompt when not given |
| `--prefer <mode>` | `balanced` (default), `cheap`, `best` |
| `--harness <cli>` | only this CLI: `claude`, `codex`, `opencode`, `grok`, `agy`, `pi` |
| `--model <id>` | this model; without `--harness`, the CLI that serves it is looked up |
| `--effort <level>` | `low`, `medium` or `high` |
| `--repo <dir>` | the project whose `.afk/config.json` applies (default: the current directory); the CLI still starts in the current directory, so the [route rules](../guides/routing.md#route-rules) of that directory hold as well |
| `--explain`, `--dry-run` | show the decision; start nothing |
| `--json` | machine-readable output for `--explain` and `-p` |
| `--mode <mode>` | the [permission mode](../guides/permissions.md): `read-only`, `ask`, `edits`, `auto` or `yolo` |
| `--yolo` | the same as `--mode yolo`; only in a [trusted](../guides/permissions.md#yolo-stays-deliberate) git repository |
| `--pass <arg>` | pass one argument to the CLI unchanged; repeat for more. For opencode, a model can't be passed this way |
| `-y`, `--yes` | skip the route card and start the pick |
| `--launch-plan` | print a launch plan; with `--route <json or ->` and `--mode interactive\|print` (a permission-mode value of `--mode` sets the plan's mode) |
| `--` | everything after it is the prompt, even if it starts with a dash |
| `-h`, `--help` | the help |

Options that take a value also accept `--option=value`.

## `afk harness`

| Option | Meaning |
|---|---|
| `--all`, `-a` | also list supported CLIs that are not installed |
| `--json` | machine-readable output, schema `afk-harnesses/3` |

`afk harness files` and `afk harness settings` show and change each CLI's global instruction file, sub-agent definitions and declared settings where the CLI keeps them; see [a CLI's own files and settings](../guides/harness-files.md). `files --json` prints [`afk-harness-files/1`](json.md#harness-files-afk-harness-files1); `settings <cli> --json` prints that CLI's entry of it, and `settings <cli> <setting> <value> --json` the change (`harness`, `setting`, `file`, `before`, `after`, `was_set`, `unset`, `backup`).

`afk harness extensions [<cli>] [--repo <dir>] [--json]` lists each installed CLI's hooks, plugins, commands, output styles, status line and extensions, user and project ones; `afk harness extensions off|on <cli> <kind> <name> [--scope <scope>] [--path <file>]` turns one off or on in place (`ext` is short for `extensions`). See [hooks, plugins and commands in each CLI](../guides/extensions.md). `--json` prints [`afk-harness-extensions/1`](json.md#harness-extensions-afk-harness-extensions1), and for `on` and `off` the change (`harness`, `kind`, `scope`, `name`, `on`, `already`, `path`, `backup`, `stored`, `ran`).

`afk harness adopt [--dry-run] [--json] [-y] [--only mcp,skills,files] [--pick <skill>=<cli>]` lists the MCP servers, skills and files the installed CLIs have that AFK doesn't manage yet and takes them on after one yes; see [adopting what your CLIs already have](../guides/harness-files.md#adopting-what-your-clis-already-have). Exit status 2 for a usage error, including a run without a terminal and without `-y`.

`afk harness doctor`, `login`, `add`, `update` and `remove` are described in [agent CLIs](../guides/harnesses.md#installing-and-updating-clis-from-afk). Their options: `--json`, `-y`/`--yes` (don't ask), `--dry-run` (show, run nothing), `--method <script|npm|brew|winget>` and `--version <v>` (`add`), `--method script` (`update`, with `-y`, for a CLI whose update is its vendor's install script), `--device` (`login`). With `--json`, an `add` plan carries `method`, `other_methods` (the other ways this machine could use), for a vendor's script `script` (`url`, `final_url` when the download was redirected, `path`, `bytes`, `sha256`), and `missing` when the install finished and AFK can't find the CLI.

## `afk update`

Updates AFK itself. It shows what it will do and asks once; `-y` skips the question, `--dry-run` stops after showing it, and `--check` only says whether a newer afk is out.

What it does depends on how AFK was installed: an afk from the [install script](../getting-started/install.md#with-the-install-script) is replaced by AFK itself, from a release archive it checks first; npm, bun, pnpm, mise (`mise use -g npm:@homelab0/afk@<version>`), `go install` and Homebrew installs run that tool's own command; for anything else (Scoop, npx, a system package) it tells you what to run. For an npm-based install it first checks that npm serves this machine's platform package for the new version, and while it doesn't, it stops and says so (exit 1, nothing changed; `--check` exits 0, and `--dry-run` still shows the command). Exit status: 0 done or nothing to do, 1 no update was made (you said no, the download or a check failed, the tool it ran failed, or mise installed the new version but another mise config still picks the old one), 2 nobody to ask and no `-y`, 3 updated but the install script's receipt couldn't be rewritten. See [updating](../getting-started/install.md#updating).

## `afk trust`

`afk trust add <dir>`, `afk trust list` and `afk trust remove <dir>`, each with `--json`; `add` and `remove` take `--dry-run`. See [yolo stays deliberate](../guides/permissions.md#yolo-stays-deliberate).

## `afk rules`

[Route rules](../guides/routing.md#route-rules) say where work may go, and routing never breaks one.

| Command | What it does |
|---|---|
| `afk rules [--json]` | lists your rules, then the ones the project you are in adds. `--json` prints `{"rules": [...]}`, each with `name`, `task`, `repo`, `use`, `never` and `project: true` for a project's |
| `afk rules add <name> [--task <kinds>] [--repo <pattern>] [--use <who>] [--never <who>]` | adds a rule to config.toml. It needs `--use` or `--never`. Put the name in quotes when it has spaces |
| `afk rules set <name> [--name <new name>] [--task ...] [--repo ...] [--use ...] [--never ...]` | changes the parts you name in one write: when any of them is refused, none is saved. An empty value (`--repo ""`) takes that part out |
| `afk rules remove <name>` | takes a rule out of config.toml, with the comment lines right above it. Everything after the rule stays |
| `afk rules test [--task <kind>] [--repo <dir>] [--json] <prompt>` | shows which rules apply to the task, how many routes each removes, and the route that is left. It starts nothing |

`--task`, `--use` and `--never` take lists separated by commas. `<who>` is a CLI, a pool id or one of `plan`, `free`, `local`, `gateway`, `metered`. A name AFK doesn't know here is saved with a note on stderr, because it matches no route.

`add`, `set` and `remove` change only config.toml, keeping its comments and order. A rule written as an inline list (`rule = [{ ... }]`) is listed, and `set` and `remove` say to change it with `afk config edit`. A project's rules live in its `.afk/config.json` and are the project's to change. Exit status: 0 done, 1 the rule couldn't be saved or isn't there, 2 a usage error; `test` exits 4 when the rules leave no route, and names the rule.

## `afk advise`

| Command | What it does |
|---|---|
| `afk advise --cli <cli> [--task <kind>] [--prefer <mode>] [--repo <dir>] [--json] <text>` | which of that CLI's own models a sub-agent should run on for the task, on its own sign-in, kept to the models its sub-agents take. It starts nothing. `--json` prints [`afk-advice/1`](json.md#advice-afk-advice1). Taken as this command with `-h`/`--help` right after `advise`, or with `--cli`, `--task`, `--prefer`, `--repo`, `--json`, a run option (`--harness`, `--model`, `-p`, `--effort`, `--yolo` and the rest) anywhere before `--`, so a forgotten `--cli` is a usage error, never a run (for a prompt that starts with "advise", put the options first: `afk -p advise ...`); see [the guide](../guides/advise.md) |

## `afk instructions`

Whether the project's [instructions](../guides/instructions.md) reach each installed CLI, and the fixes.

| Command | What it does |
|---|---|
| `afk instructions [status] [--json]` | the project's instruction files, and for each installed CLI what it reads and its state (`ok`, `missing`, `shadowed`, `stale`, `-` or `unknown`). `--json` prints [`afk-instructions/1`](json.md#instructions-afk-instructions1) |
| `afk instructions sync [--dry-run] [--json]` | writes the file a CLI needs when it reads another name than `AGENTS.md`: a pointer, or a copy where the CLI can't include a file, and refreshes AFK's copies that are out of date. It never changes a file or a link you made |
| `afk instructions link <file> [-y] [--dry-run]` | adds a line at the top of a file you wrote that includes `AGENTS.md`, for each CLI that gets `AGENTS.md` only through that file. It writes nothing else |
| `afk instructions adopt <file> [--replace] [-y] [--dry-run]` | makes a file you wrote the source: its text becomes `AGENTS.md` and the file becomes a pointer (a copy where a CLI that needs it can't include a file, a one-line note where no CLI needs it). It also writes the files `sync` would then write, and shows them with the rest before it asks. `--replace` is needed when `AGENTS.md` exists and says something else |

`<file>` is the name `afk instructions` prints (`CLAUDE.md`, `.github/copilot-instructions.md`), which means that file of the project from any folder, or a path as your shell takes it from the folder you are in (`./CLAUDE.md`, `../CLAUDE.md`, an absolute path), with or without `--repo`. `adopt` stops when a line of the file includes `AGENTS.md` beside other text, or would include `AGENTS.md` itself once the text is read from the root. `link` and `adopt` write only the files they showed, and nothing when one of those changed while they were asking, and they refuse personal files (`CLAUDE.local.md`, `AGENTS.override.md`), symlinks, paths that leave the project through a linked folder, and files over 1 MiB. See [what link and adopt refuse](../guides/instructions.md#what-link-and-adopt-refuse).

All of them take `--repo <dir>` for another project. `link` and `adopt` change a file you wrote, so they print what they will do and ask; `-y` answers yes, and without a terminal they exit 1 unless it is given. Exit status: 0 done, 1 refused or failed, 2 a usage error.

## `afk pools`

`afk pools` lists each plan and gateway pool: its state and, when its CLI reported one, how much is left and where that figure came from (`usage unknown` otherwise; AFK never estimates). Under a measured pool whose window is 5 hours or a week, a second line says where its window is heading (or that it is too early in the window to say) at the rate so far, and how much [plan pacing](../guides/routing.md#plan-pacing) moves routing because of it. `--json` prints the [pools document](json.md#pools-afk-router-pools5), with every figure and each pool's `pacing`.

`afk pools --line` prints every plan on one line for a status bar (`claude 38% left ! · codex 71% left ↻4h · grok ?`), and `afk pools --waybar` prints that as JSON for a Waybar custom module (`text`, `tooltip`, `class`, `percentage`). See [in your status bar](../guides/pools.md#in-your-status-bar). `--json`, `--line` and `--waybar` are one at a time.

`afk pools check` prints the [limit alerts](../guides/pools.md#limit-alerts) that are new since its last run, one per line, and prints nothing when there are none. It exits 0 either way, and 1 only when it can't read the pools or record what it showed. `--json` prints `{"new": [...], "active": [...]}`.

None of these sends a prompt or asks a vendor anything new: they read what each CLI last reported.

## `afk status`

`afk status [--tab <tab>]` opens the [control panel](../guides/control-panel.md) full screen, on the Usage tab or the one `--tab` names: `harnesses`, `bench`, `skills`, `mcp`, `usage`, `config` or `api`.

## `afk version`

Prints the version of this build. It takes no arguments (exit 2 with one); `afk --version` is the same.

## `afk logos`

Shows how this terminal gets AFK's logos: the terminal variables AFK reads, the drawing method it picked, and what the terminal answers when asked (where the cursor is, whether it draws Sixel, the size of a cell). Then it draws every logo the way the TUI does, next to its tag, in three groups (the CLIs, the local engines and the model families), so you can see at a glance which ones work. An engine with no logo shows its tag alone. `--no-ask` skips asking the terminal. See [Logos](../guides/route-card.md#logos).

## `afk secret`

`afk secret` manages [AFK's own secret store](../guides/secrets.md): keys kept in your OS keychain, or AFK's encrypted vault on a machine with none, and referenced from config as `afk:<name>`. With no argument it lists them.

| Command | What it does |
|---|---|
| `afk secret [ls] [--json]` | the names stored, where, when they changed and the settings that use them; `--json` prints `afk-secrets-list/1`. Never a value |
| `afk secret set <name> [--for <setting>]` | stores a value read without echo at a terminal, or from stdin; `--for gateway.<name>.key` also writes the reference to that setting |
| `afk secret where [--json]` | where new keys go (the keychain or AFK's vault) and why, and whether the vault is made and open; `--json` prints `afk-secret-where/1` |
| `afk secret vault init [--seal systemd-creds\|passphrase]` | makes [AFK's encrypted vault](../guides/secrets.md#on-a-machine-with-no-keychain) for a machine with no keychain. Sealed by systemd-creds where that works, else by a passphrase it asks for twice (or reads from stdin) |
| `afk secret unlock [--ttl 8h]` | opens a passphrase vault for every afk you run, for `--ttl` (1m to 720h), by keeping its key in the kernel keyring (Linux) |
| `afk secret lock` | closes it again |
| `afk secret rotate <name>` | replaces a value AFK already has |
| `afk secret rm <name>` | deletes it from the keychain and the list |
| `afk secret test <name or reference>` | reads it and says whether that worked, without printing it. Takes any reference, `vault://` and `op://` included |
| `afk secret import [<setting>]` | moves each key config.toml reads from `env:` or `file:` into the keychain (as `gateway.<name>`, `telemetry.<name>` or `bench.<id>`) and points its setting at `afk:<name>`. The variable or file is left alone; delete it yourself. A different key already stored under that name is never replaced. Exits 1 when a key couldn't be moved |
| `afk secret doctor [--json]` | checks every key setting in config.toml and every MCP bearer in mcp.toml: keys still kept in a variable or a file, files others can read, references that don't resolve. Never prints a value; exits 1 when a reference doesn't resolve. `--json` prints `afk-secret-doctor/1` |

A prompt that starts with "secret" needs `--` only when the next word is one of these commands (`afk -- secret set ...`); `afk secret santa ideas` is a prompt.

## `afk keys`

`afk keys` manages the API keys that callers of [`afk serve`](../guides/serve.md) sign in with. With no argument it lists them; `--json` prints `afk-keys-list/1`.

| Command | What it does |
|---|---|
| `afk keys add <name>` | makes a router key (the caller asks for `afk/auto` or `afk/<task>`) and prints it once |
| `afk keys add <name> --agent` | [direct Chat Completions](../guides/serve.md#direct-inference-for-agents) on `afk/agent` only, without a CLI or workspace |
| `afk keys add <name> --harness <cli>` | makes a key for that one CLI (the caller asks for `<cli>/<model>`), after a note about the vendor's terms |
| `afk keys set <name> ...` | changes limits, models or folder |
| `afk keys show <name> [--reveal]` | one key; `--reveal` prints the copy kept with `--keep` |
| `afk keys rotate <name> [--keep]` | gives it a new secret; the old one stops at once, and a revoked key works again. A kept copy is updated |
| `afk keys revoke <name>` | stops it working and keeps its record |
| `afk keys rm <name>` | deletes it |

Options of `add` and `set`: `--per-minute N`, `--per-day N`, `--concurrent N` (0 turns a limit off), `--no-limits`, `--models a,b` (a harness key only), `--dir <folder>` with `--mode read-only|edits|auto|yolo` to let the key's calls work in one folder, and `--no-dir` (`set` only) to go back to answers only. `add --keep` also keeps a copy of the secret in AFK's [secret store](../guides/secrets.md) as `serve.<name>`; `set --no-keep` deletes that copy. `add --json` prints the key's record with the key itself in `key`; otherwise the key alone goes to stdout and everything else to stderr, so `AFK_KEY=$(afk keys add ci)` works.

## `afk serve`

`afk serve` runs [AFK's model API](../guides/serve.md) in the foreground until ctrl+c or `afk serve stop`: `POST /v1/chat/completions` (OpenAI format), `POST /v1/messages` (Anthropic format), `POST /v1/embeddings` (passed on to a local engine), `POST /v1/afk/advise` (sub-agent advice, as `afk advise`), `GET /v1/models` and `GET /healthz`. It listens on `serve.listen` (default `127.0.0.1:8484`) unless `--listen host:port` says otherwise. One `afk serve` runs at a time per user.

`afk serve start` runs it in the background instead and returns once it is listening; its output goes to `~/.local/state/afk/serve.log`.

`afk serve status` exits 0 and prints the address when one is running, 1 when none is (`--json`: `afk-serve-status/1`). `afk serve stop` asks it to finish.

## `afk host`

The [background AFK](../guides/host.md): one process per user that runs queued background work, reads every plan's usage on a timer (`host.usage_every`, 10m) and near each reset, passes run events on, answers the model API when `host.serve` is on, serves the [web UI](../guides/web.md) when `web.enabled` is on, and offers AFK's local API on a socket only you can open (`$XDG_RUNTIME_DIR/afk/host.sock`, else the state folder). Every change made through that API is written to `audit.ndjson`.

| Command | |
|---|---|
| `afk host` | runs it in this terminal until ctrl+c |
| `afk host start` | runs it in the background (as its service, when installed); it logs to `host.log` in the state folder |
| `afk host stop` | stops it |
| `afk host restart` | stops it and starts it again, after an update |
| `afk host status [--json]` | whether it runs, and what it does |
| `afk host install` | starts it at login as a user service (systemd on Linux, launchd on macOS), and starts it now |
| `afk host uninstall` | removes the service and stops it |

Nothing changes when it isn't running: `afk bg` and `afk queue` start their own supervisor, and the other commands read usage as they always have.

## `afk pilot`

Open [Pilot](../guides/pilot.md) on this computer. Bare `afk pilot` opens the [voice panel](../guides/pilot.md#search-by-voice-on-sway-or-hyprland) on Sway or Hyprland when Quickshell and a supported Chromium or Chrome are installed. Elsewhere it opens the text companion. **Open AFK Pilot** in `afk status` always opens the text companion.

| Command | |
| --- | --- |
| `afk pilot --text` | opens the text companion in the default browser. The terminal stays open until you quit or the session expires. Each request requires an explicit review and a separate send |
| `afk pilot --print` | prints the text companion's launch link and opens nothing. The link works once within two minutes |
| `afk pilot drive ["GOAL"]` | [works on your desktop](../guides/pilot.md#let-it-work-on-your-desktop) towards a goal, after you type yes. With more than one monitor it asks which one to use, and `--monitor NAME` skips that question. `--local` keeps pictures on this computer. You can also [talk with it](../guides/pilot.md#talk-while-it-works), and `--no-voice` turns that off |
| `afk pilot stop` | stops what `afk pilot drive` is doing. It also passes the key test of a voice panel session that is starting, or ends one that is running. The panel needs a [global shortcut](../guides/pilot.md#set-up-your-stop-key) to it. With no session waiting, it says so and exits with status 1 |
| `afk pilot mute` | does what Ctrl+T does in the window of `afk pilot drive`: it turns the microphone off, or on again if you allowed it in that session. The Talk key from [the settings](../guides/control-panel.md#pilot) runs it. Without a session, or if that doesn't listen, it says so and exits with status 1 |
| `afk pilot talk` | starts a [terminal conversation](../guides/pilot.md#talk-in-a-linux-terminal). `--help` lists speech options |
| `afk pilot voice` | [transcribes](../guides/pilot-voice.md) one short recording or a file. `setup` shows what Pilot needs to hear you and gets it, asking first. `bench` compares local models and `scores` shows the results |
| `afk pilot inspect` | [counts supported controls](../guides/pilot.md#inspect-a-linux-window) in one window you choose, read-only |
| `afk pilot stop-test` | tests a [desktop portal shortcut](../guides/pilot.md#test-a-global-stop-shortcut). It doesn't test the key for `afk pilot stop` |
| `afk pilot writer [--compose]` | inserts text you approve in a [temporary Writer window](../guides/pilot.md#try-writer-on-linux) |

`drive`, `stop`, `talk`, `voice`, `inspect`, `stop-test` and `writer` need Linux. An unknown option exits with status 2.

## `afk web`

The [web UI](../guides/web.md), which `afk host` serves when `web.enabled` is on.

| Command | |
|---|---|
| `afk web open` | starts `afk host` if it isn't running, asks it for a one-time sign-in link and opens your browser on it. The link works once, on this computer, for 2 minutes |
| `afk web open --print` | prints the link instead, for a browser you open yourself |
| `afk web status [--json]` | whether the web UI is on, its address and `web.control` (`--json`: `afk-web-status/1`) |
| `afk web signout` | signs every browser out, in the sessions file when the host isn't running |

Exit status: 0; 1 when `open` finds the web UI off or can't get a link; 2 an unknown command.

## `afk gateway`

```
afk gateway models [--json]             each model the gateway in use lists
afk gateway set <model> is <name>       the model behind the gateway's name
afk gateway set <model> cost <cost>     free, metered, subscription or unknown
afk gateway unset <model> is|cost       back to what the gateway reports
```

`afk gateway models` asks the gateway in use (and only it) for its models and prints, for each one it doesn't know from the catalog, what model it is and who said so (you, the gateway), what it costs, where its scores come from (the catalog, the leaderboards by name, or none), and whether routing can pick it or why not. `--json` prints the same as `{"gateway", "online", "note", "models": [...]}`, each model with `name`, `is`, `is_from`, `suggested`, `cost`, `cost_from`, `scored`, `scores_from`, `routable`, `why` and `info` (what the gateway reported: `upstream`, `provider`, `mode`, `in_per_mtok`, `out_per_mtok`, `context`, `tools`, `source`). It exits 1 when the gateway is down. `set` and `unset` write `[gateway.<name>.models."<model>"]` for the gateway in use; one set only by `AFK_GATEWAY_URL` has no table to write to. See [what AFK knows about each gateway model](../guides/gateways.md#what-afk-knows-about-each-gateway-model).

`afk gateway` alone, or followed by `models`, `set`, `unset` or an option, is the command; a prompt that starts with "gateway" and something else stays a prompt.

## `afk local`

```
afk local hw [--json]                   this machine's hardware, for running models on it
afk local gpu [--once] [--json]         how busy each GPU is now and whose programs hold it
afk local idle [--json]                 the local models runs hold, the ones AFK lets go after local.idle, and the servers it stopped
afk local models [--all] [--json] [MODEL|RECIPE]   which models can run here
afk local sources [--json]              where the lists of models come from
afk local sources on|off <source>       turn one on or off
afk local sources add <id> <https address or file> [name]
afk local sources rm <id>               forget a catalog of your own
afk local sources refresh               read every source that is on again now
afk local sources token [--clear]       store your Hugging Face token, or forget it
afk local catalog [update [ID]] [--json]   the recipe catalogs kept here, or download them again
afk local search <words> [--limit N] [--json]
afk local search <owner/repo> [--rev R] [--ctx N] [--json]
afk local engines [--json]              the engines here: installed, running, build, models
afk local engine add <engine> [--method script|brew|winget|uv|download|manual] [-y] [--dry-run] [--json]
afk local engine update|remove <engine> [-y] [--dry-run] [--json]
afk local engine start|stop <engine> [--json]
afk local engine service <engine> on|off [-y] [--dry-run] [--json]
afk local engine url [add|rm <address>]   an engine of your own, by the address it listens on
afk local pull <model> [--engine ollama|llama.cpp|lmstudio] [--ctx N] [--no-check] [-y] [--dry-run] [--json]
afk local load <model> [--engine ollama|llama.cpp] [--ctx N] [--keep] [-y] [--json]
afk local rm <model> [--engine ollama|llama.cpp] [-y] [--dry-run] [--json]
afk local pulled [--json]
afk local run <recipe> [--runtime docker|podman] [--port N] [--dry-run] [--no-wait] [--wait 30m] [--hf-token] [--gpu-memory F] [--json] [-y]
afk local run <recipe> --native [--port N] [--dry-run] [--no-wait] [--wait 30m] [--hf-token] [--gpu-memory F] [--json] [-y]
afk local stop <recipe> [--json]
afk local ps [--json]
afk local vllm [--json]
afk local vllm rm <version>
afk local bench <model|recipe> [--engine ollama|llama.cpp|lmstudio] [--prompt N] [--tokens N] [--runs N] [--json]
```

`afk local hw` reads the GPUs (from `nvidia-smi`, the kernel's GPU list under `/sys/class/drm` with `lspci` for names, `sysctl` on a Mac, or the display drivers on Windows), the CPU (`/proc/cpuinfo` and the kernel's lists of online and present CPUs), memory (`/proc/meminfo`, `sysctl` and `vm_stat` on a Mac, or Windows' own call), a container's CPU and memory limits (cgroup v2), the free space on each filesystem that holds your home folder or a folder an engine keeps models in, and whether Docker or Podman and the NVIDIA container toolkit (or a CDI spec) are installed. Each figure names where it was read; one nothing gave is unknown, never guessed. `--json` prints the record as `afk-machine/1` ([JSON](json.md#this-machine-afk-machine1)). Exit status: 0; 2 for an unknown command or option.

`afk local gpu` reads how busy each GPU is (three reads a second apart; `--once` reads once) and lists the programs holding it, each marked as AFK's, an engine AFK didn't start, or another program, and adds up the other programs' share of the cores and memory; see [who is using the GPU](../guides/local-models.md#who-is-using-the-gpu). `--json` prints `afk-gpu-now/1` ([JSON](json.md#gpus-now-afk-gpu-now1)). Exit status: 0; 2 for an unknown option.

`afk local idle` lists the local models AFK's runs hold now, the ones whose last run ended and that AFK lets go after `local.idle` (with when and how: Ollama's keep_alive, an unload, or stopping the server AFK started), and the servers AFK stopped for being idle, which a route starts again; see [loaded for the task, unloaded after](../guides/local-models.md#loaded-for-the-task-unloaded-after). `--json` prints `afk-local-idle/1` ([JSON](json.md#local-idle-afk-local-idle1)). Exit status: 0; 2 for an unknown option.

`afk local models` prints what the [sources](../guides/local-models.md#sources) that are on list: the models your engines hold, GGUF repos trending on Hugging Face, LM Studio's picks when that source is on, and for each catalog that is on its recipes for this machine's GPUs, checked against what `afk local hw` reads and printed by status, best first; see [which models fit](../guides/local-models.md#which-models-fit). Name a model (its id or name) or a recipe to print every check of it. `--all` adds the recipes for more cards than this machine has. `--json` prints `afk-local-models/2` ([JSON](json.md#local-models-afk-local-models2)). It reads Hugging Face's list again when the kept one is over a day old, and downloads a catalog that is on and not kept yet. Exit status: 0, also when a source couldn't be read (the list says so); 1 when nothing matches the model named; 2 for an unknown option.

`afk local sources` lists the sources, whether each is on, where it reads from and when it was last read, and says where the Hugging Face token comes from (never the token); `--json` prints `afk-local-sources/1` ([JSON](json.md#local-sources-afk-local-sources1)). `on` and `off` set `local.sources.<id>` (or a catalog's `enabled`). `refresh` reads Hugging Face's list, LM Studio's picks and every catalog that is on again now, as `u` does in the Local tab. `add` takes an id, an `https` address or a file, and a name, and `rm` forgets a catalog of your own and deletes its kept copy. `token` asks for your Hugging Face token without showing it, or reads it from a pipe, stores it in AFK's secret store as `hf.token` and points `local.sources.huggingface_token` at it; `--clear` removes both. Exit status: 0; 1 when the setting can't be written or the source isn't known; 2 for a usage error.

`afk local search <words>` asks Hugging Face for GGUF model repos matching the words, most downloaded first (`--limit`, 1 to 100, default 20), with their downloads, likes, last update and whether they are gated. `afk local search <owner/repo>` lists each quantization in the repo (a split file once, with all its parts) and works out how it fits this machine at `--ctx` tokens of context (default 64K, or what the model was trained for when less) from the header of one of its files, read from its first megabytes; see [any GGUF model on Hugging Face](../guides/local-models.md#any-gguf-model-on-hugging-face). `--rev` reads another branch, tag or commit. `--json` prints `afk-local-search/1` ([JSON](json.md#local-search-afk-local-search1)). Your [Hugging Face token](../guides/local-models.md#sources) is sent when you stored one or `HF_TOKEN` (or `HUGGING_FACE_HUB_TOKEN`) is set. Exit status: 0; 1 when the Hugging Face source is off, Hugging Face can't be reached, the repo has no GGUF files or its header can't be read; 2 for a usage error.

`afk local catalog` prints each catalog that is on and kept (when it was downloaded, its sha256, how many cards, models and recipes) and where; `--json` prints `afk-local-catalog/2` with `catalogs`, each with `source`, `name`, `path`, `catalog` (`url`, `fetched_at`, `sha256`, `bytes`), `cards`, `models` and `recipes`, or `not_downloaded` or `error`. `afk local catalog update` downloads every catalog that is on again, and `update <id>` one catalog; a catalog is kept only when its sha256 checks out. Exit status: 0; 1 when a download failed (the kept one stays) or no catalog is on.

`afk local engines` and `afk local engine` install, update, remove, start and stop Ollama, llama.cpp, LM Studio, Strata, KoboldCpp, Lemonade and MLX, each as far as its vendor's way allows (Lemonade's steps are shown, not run; Strata and KoboldCpp are started by you); `afk local engine url add <address>` has AFK look at an engine of your own on this machine; see [engines](../guides/local-models.md#engines). `<engine>` is `ollama`, `llama.cpp` (`llamacpp` works too), `lmstudio`, `strata`, `koboldcpp`, `lemonade` or `mlx`. add, update, remove and service show what they will run and ask once; `-y` skips the question, and runs a downloaded script only with `--method script`. A way that needs root runs only in a terminal, without `--json`. `start` and `stop` take only `--json`. When AFK's config can't be read, installs stay off until it can, since it may be the file that turns them off. `--json` on `afk local engines` prints `afk-local-engines/1`; on the others it prints `plan` (`verb`, `engine`, `command`, `method`, `script`, `build`, `needs_root`, `delete`, `service`, `notes`, `nothing_to_run`), `dry_run`, `done`, and after a change `engine`, the engine as read afterwards. Exit status: 0; 1 when it failed, was refused (an engine AFK didn't install, a system service, installs off) or the answer was no; 2 for a usage error, a downloaded script with `-y` alone, root without a terminal, or nobody to ask.

`afk local pull`, `load`, `rm` and `pulled` download models into Ollama, llama.cpp or LM Studio (`lms get`), or a recipe's weights into the Hugging Face cache, and check how a model fits by loading it once (not for LM Studio: its pull only downloads, and `load` and `rm` on it say which `lms` command to run instead); see [models](../guides/local-models.md#models). `afk local load` times the load and keeps it for routing, which counts a cold load against a quick task ([load times](../guides/local-models.md#models)). A load check refuses to start while an `afk local bench` is running, and the other way round. `pull` and `rm` show what they will do and ask once, as does `load` before it restarts llama.cpp; `-y` skips the question and is needed without a terminal or with `--json`. `--dry-run --json` prints `dry_run` and the plan; for a recipe, `plans` (each with `set`, `commit`, `files`, `have_bytes`, `total_bytes`, `dir` and `unlinked_bytes`, the bytes of files with no snapshot file yet), `need_bytes` and `total_bytes`. `--json` prints `verb`, `done`, `engine`, `model` and, after a load, `check` (`engine`, `model`, `ctx`, `asked_ctx`, `gpu_bytes`, `cpu_bytes` (a load with no GPU), `host_bytes` (llama.cpp's share of system memory beside the GPU), `gpu_full` (a GPU had under 1 GiB left), `devices`, `load_seconds`, `at`, `error`); for a recipe, `recipe` and `pulled`; on failure `error`. `afk local pulled --json` prints `afk-local-pulled/1` ([JSON](json.md#local-pulls-afk-local-pulled1)). Exit status: 0; 1 when it failed, the engine isn't running, installs are off or the answer was no; 2 for a usage error or nobody to ask; 130 when a recipe pull was stopped with Ctrl+C (what it downloaded stays, and the next pull goes on from there).

`afk local run`, `stop` and `ps` run a catalog recipe in a container (docker, or podman when docker's daemon doesn't answer) and stop it; see [running a recipe in a container](../guides/local-models.md#running-a-recipe-in-a-container). `run` shows the plan and asks once (`--hf-token` passes your Hugging Face token to a recipe that asks for it); `-y` skips the question and is needed without a terminal. `--json` without `-y` prints the plan only: `dry_run`, `spec` (`recipe`, `name`, `image`, `entrypoint`, `args`, `env`, `flags`, `dropped`, `shm`, `gpu`, `port`, `mounts`, `files`, `weights`, `ctx`, `served`, `token_env`), `runtime`, `port` (on 127.0.0.1), `command`, `gpu_users` (`pid`, `name`, `mib`) and, for a vLLM recipe whose share of GPU memory isn't free now, `gpu_memory` (why it won't start). `--gpu-memory F` replaces a vLLM recipe's `--gpu-memory-utilization` (0.05 to 0.98; a usage error on other recipes). With `-y` it prints `done`, `ready` and `run` (`recipe`, `name`, `runtime`, `image`, `id`, `port`, `served`, `ctx`, `started_at`) and `url`. `afk local ps --json` prints `runs`, the same records with `status` as the container program says it (`running`, `exited`, or `gone` when the container is no more). `--native` runs a vLLM recipe without a container (Linux; see [running a vLLM recipe natively](../guides/local-models.md#running-a-vllm-recipe-natively)): its `--json` plan has `native`, `vllm` (the release), `venv`, `install` (uv's two commands AFK runs first; `null` when the environment is there), `uv` (why it can't install yet, when uv isn't on PATH), `spec`, `port`, `command`, `env` (a token's value is never shown), `notes` and `gpu_users`. When the weights aren't pulled the plan has `weights` (the reason), and `command` and `env` may be missing (a recipe that reads the Hugging Face cache still gets them). Its record has `runtime.name` `native` and `id` the pid and start time; its `status` is `running`, `exited` (the first process is gone but workers of it are left; `stop` ends them), `unknown` (the pid runs but AFK can't read its start time, so it neither stops nor forgets it) or `gone`. `afk local vllm` lists the vLLM environments AFK installed (`in use` while a server started on one runs; `--json`: `afk-local-vllm/1`, `venvs` with `version`, `dir`, `ready` and `in_use`), and `afk local vllm rm <version>` deletes one (exit 1 when there is none or a recipe runs on it). Exit status: 0; 1 when AFK won't run the recipe (with the reason), the weights aren't pulled, no container program answers, the server didn't come up (the container is then removed; a native server is stopped, and when AFK can't stop it the record stays so `afk local stop` can try again), installs are off or the answer was no; 2 for a usage error or nobody to ask; 130 when you stopped waiting for the server with Ctrl+C.

`afk local bench` times a model in Ollama, llama.cpp or LM Studio (0.4 or newer), or a recipe's server that `afk local run` started: a warm-up, then `--runs` runs (default 2, at most 10) of a fresh prompt of about `--prompt` tokens (default 4000, 64 to 131072) writing `--tokens` tokens (default 256, 16 to 8192); see [how fast it runs here](../guides/local-models.md#how-fast-it-runs-here). It prints the medians and each run, and keeps the result. `--engine <engine>` with no model asks which of the engine's models, in a terminal. `--json` prints `afk-local-bench/1` ([JSON](json.md#local-bench-afk-local-bench1)); on failure `done` false and `error`. Exit status: 0; 1 when the engine or the recipe's container isn't running, the model isn't there, another bench or load is using a model, or the server failed or stopped answering; 2 for a usage error or no model named without a terminal; 130 when stopped with Ctrl+C (nothing is kept).

`afk local` alone, or followed by `hw`, `models`, `catalog`, `engines`, `engine`, `pull`, `load`, `rm`, `pulled`, `run`, `stop`, `ps`, `vllm`, `bench` or an option, is the command; a prompt that starts with "local" and something else stays a prompt.

## `afk state`

```
afk state                               the state folder, and any older folder that still holds state
afk state move                          move that state into the state folder
```

AFK keeps run records, background runs, sign-in answers and the like in one [state folder](configuration.md#environment-variables). It moves an older AFK's folders there on its own, except while `AFK_STATE_DIR` is set: the folder it names starts empty, so pointing it at a scratch folder for a test never takes your state with it. `afk state move` moves your state into that folder when you mean to keep it there. A file written in the last two minutes waits (an older afk may still be using it), and the command exits 1 and says to run it again; a file the state folder already has is kept beside it as `<name>.old`. Worktrees and the install receipt never move, so they don't count as state still waiting. `AFK_STATE_DIR` set to the default folder (or a link to it) is no different from leaving it unset. `afk state` alone, or followed only by `move` or `--help`, is the command; a prompt that starts with "state" and goes on stays a prompt.

## `afk worktrees` and `afk runs`

`afk worktrees` lists the runs whose changes wait in a [worktree](../guides/worktrees.md) of their own: run id, branch, repository, what started the run and how many files changed. `--json` prints the same with each worktree's starting commit and changed files.

| Command | What it does |
|---|---|
| `afk runs prove <run> --check "command" [--timeout 10m] [--repeat 2] [--apply] [--json]` | [Compare fresh copies](../guides/worktrees.md#compare-a-check-before-and-after) of the base and the patch with a trusted command. Use `--show-output` instead of JSON for the last output line. |
| `afk runs recover <run> [--harness CLI] [--auto] [--start PATCH_SHA256 --prompt "instruction"] [--json]` | [Preview or continue a background patch](../guides/background.md#recover-a-patch). With just the ID, a terminal asks for the CLI and confirmation. |
| `afk resume [run] [--auto] [--preview]` | [Continue from a checkpoint](../guides/resume.md) in this working folder. The default is the newest checkpoint. `--auto` selects an eligible native agent. Preview checks for drift without starting an agent. |
| `afk resume --list`, `afk resume --forget <run>` | List local checkpoints in this folder or remove a specific private note. |
| `afk runs flight <run> [--json \| --diff]` | Open [Flight Recorder](../guides/autopilot.md#flight-recorder) through this run, including context readings, verification, remaining starts and replay where available. The optional direct diff compares the previous and selected Autopilot patches. Press **F** for the timeline or **D** for comparison in Usage → Runs. |
| `afk runs task <run> [--json]` | Show saved turns up to the selected run in order, including [Autopilot decisions](../guides/autopilot.md), switches, rollovers and background recovery. The task ID is the first saved run. The Runs panel shows it and the previous run. History excludes unsaved attempts, prompts, note contents and paths. A missing link or a cycle returns an error. Older background runs count as roots. |
| `afk runs follow <run>` | print what the run does as it does it (each tool call and file change its CLI reports) until it ends. A background run still queued is waited for. See [following a run](../guides/runs.md#following-a-run) |
| `afk runs events <run> [--json]` | the same for a run that is over, all at once; `--json` prints the `afk-event/1` lines |
| `afk runs diff <run>` | print the run's changes as a patch, against the commit it started from |
| `afk runs apply <run> [--discard]` | bring them into the checkout the run started from, as uncommitted changes. All or nothing: when a file doesn't apply, nothing is written and the error names it. `--discard` then removes the worktree and its branch |
| `afk runs discard <run>` | remove the run's worktree and its `afk/<run>` branch |

## `afk bg`

`afk bg [options] "<prompt>"` queues the task as a background run in a worktree of its own and returns at once. Options: `--mode` (default `edits`, or the repository's own `permissions.default` when that is stricter; in `edits`, a CLI that has no `edits` mode but has `auto`, such as Codex, runs in `auto` inside the run's worktree; other modes never step up), `--task`, `--harness`, `--model` (with `--harness`), `--effort`. `afk bg list [--json]` (schema `afk-bg/1`), `afk bg show <run> [--json]` (schema `afk-bg-run/1`), `afk bg stop <run>` and `afk bg remove <run>` follow them. Exit status: 0 done, 1 the run couldn't be queued (not a git checkout, for one) or the command failed, 2 a usage error. A run starts when a plan has room for it under `limits.plan.*`; until then it is queued, and its `waiting` field says why. See [background runs](../guides/background.md).

## `afk sessions`, `afk attach`

`afk sessions [--all] [--json]` lists the CLI sessions AFK started, the most recent first (20 without `--all`; `--json` is schema `afk-sessions/1`). `afk attach <session>` opens one in its CLI's own screen, in the folder it ran in, and waits first for a background run that is still queued or running (ctrl+c stops waiting). Exit status: the CLI's own, or 1 when nothing matches or the session can't be opened, 2 a usage error or no terminal, 130 when you stopped waiting. See [sessions](../guides/sessions.md).

## `afk queue`

`afk queue add [options] [--when now|reset] "<prompt>"` queues a task as a background run, with `afk bg`'s options. `--when now` (the default) starts it as soon as a plan has room; `--when reset` waits for a plan's window that is about to reset with quota unused. `afk queue` or `afk queue list [--json]` (schema `afk-queue/1`, the same run fields as `afk-bg/1`) lists the runs still waiting to start. See [plan limits](../guides/background.md#plan-limits).

## `afk race`

`afk race [options] "<prompt>"` runs the task on two routes from different vendors at once, each in a worktree of its own, and shows both. See [racing two routes](../guides/race.md).

| Option | Meaning |
|---|---|
| `--blind` | [Review randomized patches](../guides/race.md#blind-patch-review) and reveal the routes after the decision. Excludes `--keep`. |
| `--learn` | With `--blind --check`, save repeatable improvements and regressions for local routing. |
| `--check "<command>"` | Check each worktree in standard mode. Blind mode compares fresh base and patch copies twice. |
| `--check-timeout <d>` | how long the check may take (`10m` unless given) |
| `--harness <cli>` | race this CLI; give it twice to name both sides |
| `--task <kind>` | the kind of task, as for `afk --task` |
| `--mode <mode>` | the permission mode for both sides (`edits` unless given) |
| `--keep a\|b\|none` | choose now, without being asked |
| `--json` | Standard mode includes routes and patches. Blind mode returns only the race ID and a summary of each side. Both defer the decision by default. |

`afk race keep <race> a|b|none` chooses later. Exit status: 0 when at least one side finished, 5 when both failed, 1 when the race couldn't start or the kept side didn't apply, 2 a usage error (yolo outside a trusted folder too), 3 a CLI you named isn't installed, 4 no route AFK will start (as for `afk -p`), 130 when you stopped it before the sides were done.

## `afk pools clear`

`afk pools clear [<pool>...]` forgets the recorded failures for the named pools, so routing uses them again at once. With no pool named it clears every pool mark and every model mark. Takes `--dry-run` and `--json` (`{"cleared": [...], "dry_run": ..., "signals": "<path>"}`; models are listed as `model:<id>`). See [failure signals](../guides/pools.md#failure-signals).

## `afk config`

See [afk config](configuration.md#afk-config): `path`, `get`, `set`, `edit` and `migrate`. Every subcommand takes `--json` except `edit`, and `set` and `migrate` take `--dry-run`. Exit status: 0 done, 1 the file doesn't validate or couldn't be written, 2 a usage error.

## `afk bench sync`

Refreshes `~/.config/afk/benchmarks.json` (beside the file `AFK_CONFIG` names, when that is set and its folder can be written) from the public leaderboards; see [refreshing the catalog](benchmark-catalog.md#refreshing-it).

| Option | Meaning |
|---|---|
| `--json` | print the receipt, schema `afk-benchmark-sync/3` |

It exits 0 when at least one leaderboard was read, 3 when none was reachable (the previous catalog is kept), and 1 when the catalog could not be written.

## `afk bench source`

```text
afk bench source [list]                       every source, on or off, and the tasks it scores
afk bench source add <id> <url|file> [tasks]  add a leaderboard of your own
      [--name N] [--rows PATH] [--model FIELD] [--score FIELD] [--lower]
      [--format json|yaml|csv] [--weight W] [--key REF --key-header H] [--no-check]
afk bench source test <id>                    read it now: the fields used, the top rows, the models it matched
afk bench source on|off <id>                  turn a source on or off
afk bench source rm <id>                      remove a source you added
afk bench weight <id> <weight> [tasks]        set bench.weights.<task>.<id> for each task
```

`tasks` is comma-separated: `complex`, `standard`, `review`, `architecture`, `security`, `webdev`, `research`, `frontier`, or the full names; `add` defaults to `complex`. `add` reads the source once and saves it only when AFK could read a score for at least one model (`--no-check` saves it anyway); the fields it found are saved with it. `--key` takes where the key is (`afk:bench.<id>` after `afk secret set bench.<id>`, `op://...`, `env:NAME` and the other [references](configuration.md#secrets)), never the key itself; a reference other than `env:` is read each time the source is fetched. See [your own sources](benchmark-catalog.md#your-own-sources).

## `afk bench mine`

Prints what your run records say about each CLI and model, per task class: your ratings, the races you kept, the race check, the exit status, card picks and the same task asked again, as a share of runs once a cell has 5, and what they add to the route's score. See [your runs](../guides/routing.md#your-runs).

| Option | |
|---|---|
| `--task <class>` | only the task classes that contain it (`review`, `coding`) |
| `--days N` | how far back to read; 180 unless you give another, the same window routing reads |
| `--json` | one object, schema `afk-bench-mine/1`: `since`, `learn` and `rows`, each with `task_class`, `harness`, `model`, `runs`, every count, each signal with its weight and points, and `adjustment` |

## `afk report`

A month on your plans: runs and time per plan, how much of each window that reset was used at the last reading near its reset (`unknown` otherwise), on how many days AFK read each limit and how many of those it was used up (windows that haven't reset yet count here), the tokens CLIs reported, and the plans you barely touched. See [the plan report](../guides/report.md).

| Option | |
|---|---|
| `--month YYYY-MM` | which month, in local time; this one unless you give another |
| `--json` | one object, schema `afk-report/1`: `month`, `from`, `to`, `prices`, `outside_plans` (`runs`, `seconds`), and `plans`, each with `pool`, `plan`, `runs`, `seconds`, `windows` (`window`, `limit` for a limit on some models alone such as Claude's weekly Fable limit, `resets_at`, `used_pct` or null, `last_reading`, `before_reset_s`), `days` (each day of the month a limit was read: `date`, `window`, `limit`, `used_pct` at that day's last reading, `last_reading`; the web UI's month chart draws these), `tokens` (or null), `token_runs` and `barely_touched` |

Exit status: 0, 1 when there is no place for run records or the usage history can't be read, 2 a usage error.

## `afk insights`

`afk insights [checks|usage] [--days <n>] [--repo <dir>] [--json]` checks how your agent CLIs are set up and used against AFK's list of best practices (`checks`), and sums AFK's own run records by kind of task, CLI and model (`usage`); with neither, both. It reads only what AFK already sees: each CLI's files, the project's instruction files (the current folder, or `--repo`), skills, MCP servers and run records. No conversation is read, nothing runs and nothing changes; a figure a CLI didn't report is unknown. `--days` is the window of runs (default 30); `--json` prints `afk-insights/1`. See [insights](../guides/insights.md).

## `afk safety`

`afk safety [--days <n>] [--json]` shows, for each subscription plan, how it was used through AFK and what besides you can reach it: the most sessions at once, the most hours with traffic in a day and in a row, unattended runs (background runs and calls through AFK's keys), which AFK keys can run the plan, and whether `afk serve` can be reached from other machines while such a key exists. Each line reads "fine", "worth a look" or "nothing to go on"; the thresholds are AFK's own and are printed, and each plan links its vendor's policy page. Only runs AFK recorded count (not `afk -p`, nor anything started outside AFK). Nothing runs or changes. See [safety](../guides/safety.md).

## `afk assist`

`afk assist [--json]` shows what each assist slot uses and where its text goes. `afk assist shorten <file> [-y] [--json]` sends an instruction file to the reasoning slot and shows a shorter version as a diff, written after a yes (or with `-y`, keeping a backup first); AFK refuses a proposal that isn't shorter or keeps less than a fifth of the file. The assist model is off until you set a slot (`assist.fast`, `assist.reasoning`). See [assist](../guides/assist.md).

## `afk hooks`

Your [hooks](../guides/hooks.md): commands of yours AFK runs on its events.

| Command | |
|---|---|
| `afk hooks` | list them, numbered, and say where `hooks.log` is. A hook AFK can't run is listed with `ignored:` and why. `--json` prints schema `afk-hooks/1`: `hooks` (`on`, `run`, and `ignored` for such a hook) and `log` |
| `afk hooks add <event> -- <program> [argument...]` | add one to `config.toml`. Quote an argument with a placeholder for your shell: `afk hooks add run.end -- notify-send AFK '{text}'` |
| `afk hooks remove <n>` | take out hook `n`, as the list numbers them (a hook AFK ignores is listed and numbered too) |
| `afk hooks test <event>` | run the hooks for that event now with a test event, wait for them, and show what each printed |

Exit status: 0 done, 1 a hook couldn't be added or removed, config.toml doesn't load, or a tested hook failed, 2 a usage error.

## `afk pack`

[Packs](../guides/packs.md): someone else's route rules and leaderboards, from a git repository.

| Command | |
|---|---|
| `afk pack` | list the installed packs: url, commit, branch or tag, what each brings, and whether its files still match `afk.lock`. `--json` prints schema `afk-packs/1`: `dir` and `packs` (`name`, `description`, `url`, `ref`, `commit`, `integrity`, `state`, `rules`, `leaderboards`) |
| `afk pack add <url> [--ref <ref>] [-y]` | fetch the pack, show what it brings, and install it on a yes (`-y` answers yes; outside a terminal nothing changes without it) |
| `afk pack show <name>` | one pack in full |
| `afk pack update [<name>] [-y]` | fetch the newest commit of the branch or tag the pack follows (every pack when no name is given), show git's file summary and the rules and leaderboards that changed, and apply it on a yes |
| `afk pack remove <name>` | take out its folder and its line in `afk.lock` |

Exit status: 0 done (or up to date), 1 a fetch or read failed, the pack is bad, or the change wasn't accepted, 2 a usage error.

## `afk skills`

See [Skills](../guides/skills.md#commands). `edit <name>` opens a central skill in your editor, and `scope <skill> project|global` decides where a project skill goes. `status` and `sync` take `--json` (schemas `afk-skills/1` and `afk-skills-sync/1`), and `sync` takes `--dry-run`. Exit status: 0 done, 1 a change failed (everything it made was put back), 2 a usage error.

## `afk mcp`

See [MCP servers](../guides/mcp.md#commands). `status`, `sync`, `test` and `import` take `--json` (schemas `afk-mcp/1`, `afk-mcp-sync/1`, `afk-mcp-test/1`; `import` prints `afk-mcp-found/1` when it only lists, and `afk-mcp-import/1` when it adds), and `sync` takes `--dry-run`. Exit status: 0 done, 1 a change or test failed (a failed sync puts every file back), 2 a usage error.

## `afk mcp serve`

`afk mcp serve` is an MCP server on stdin and stdout, for a CLI to start: `claude mcp add afk -- afk mcp serve`. Its tools are `route`, `pick_model`, `run` (with `wait: false` it starts the run and returns an id), `run_result`, `usage` and `second_opinion` (which takes `not_vendor` when the caller runs several makers' models, as Hermes does). `--mode` (`read-only` by default, or `answer`, `edits`, `auto`, `yolo`), `--dir` (default: the folder it starts in), `--from <cli>` and `--per-minute`, `--per-day`, `--concurrent` set what its runs may do. See [AFK inside your CLI](../guides/mcp-serve.md).

`afk mcp tools --spec <file> --calls <file>` is the MCP server [`afk serve`](../guides/serve.md#tool-calling) starts for a call with tools. It offers the tools in the spec, writes each call the model makes to the calls file and never answers it. It isn't for running by hand.

## `afk hermes`

`afk hermes` (or `afk hermes status`, `--json` for a document) says whether [Hermes Agent](../guides/hermes.md) is on `PATH`, whether it has an MCP server called `afk`, and whether it takes over Claude Code's and Codex's logins (`auth.adopt_external_logins`). `afk hermes connect` shows and then runs `hermes mcp add afk --command <afk> --args mcp serve ...` and `hermes config set auth.adopt_external_logins false`, leaving out what is already done. Options: `--dir <folder>` and `--mode <mode>` (passed to `afk mcp serve`), `--keep-logins` (leave the login setting alone) and `-y` (don't ask; needed outside a terminal). An `afk` server that Hermes has switched off is switched back on (`hermes mcp enable afk`); one already there keeps its `--dir` and `--mode`. Either way `connect` ends with `hermes mcp test afk`. When Hermes can't say how the login setting stands, `connect` sets it to false unless `--keep-logins` is given. Running `connect` from the root of the disk needs `--dir` or `--mode answer`. Exit 1 when Hermes isn't found, a Hermes command fails, Hermes can't reach AFK or you answer no; 2 for a bad option, or when it would ask outside a terminal without `-y`.

## `afk acp`

`afk acp` is an Agent Client Protocol agent on stdin and stdout, for an editor to start. Each prompt is routed and run on the CLI AFK picks, in the session's folder; a follow-up carries on the conversation. The editor's model picker sets the route: AFK's pick, AFK's pick for a kind of task, or one installed CLI with AFK picking its model or one it reports. `--mode` (`edits` by default, or `read-only`, `auto`, `yolo`) is the mode sessions start in and the most they can be moved to, and `--per-minute`, `--per-day`, `--concurrent` limit its turns. See [AFK in your editor](../guides/acp.md).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | done |
| 1 | an internal failure |
| 2 | a usage error: unknown option, bad value, a model served by more than one CLI |
| 3 | the CLI asked for isn't installed, or none is |
| 4 | nothing usable for this task, or the route can't be launched |
| 5 | `-p`: every attempt failed |
| 127 | the CLI couldn't be started |
| 130 | cancelled on the route card of `afk "prompt"`, left the composer before running anything, or `-p` interrupted |

After an interactive session AFK goes back to its composer instead of exiting; leaving it after at least one session exits 0. With `--yes`, `afk` exits with the CLI's own exit code as soon as the CLI ends.
