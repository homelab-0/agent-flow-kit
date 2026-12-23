# Development

## Layout

```text
cmd/afk/            the afk command and every subcommand (harness, bench, config, pools, rules, keys, serve, ...)
internal/cli/       command-line parsing
internal/harness/   the agent CLI registry: manifests, discovery, versions, sign-in, install methods
internal/router/    route selection, the benchmark catalog, pool probes, route rules
internal/core/      the Go engine: explain, launch plans, pools, -p, conversations
internal/pilot/     the browser companion and its separate desktop controller experiment
internal/oneshot/   -p: reading each CLI's answer, classifying failures, failover
internal/session/   one event stream from each CLI's output: text, steps, file changes
internal/failsig/   telling a sign-in, quota or model failure from a CLI's output
internal/bench/     the benchmark sync and its daily refresh
internal/config/    config.toml (schema, precedence, comment-keeping edits), afk.lock, project settings
internal/statefile/ the lock and atomic write for the small state files
internal/tui/       the composer, route card, Why panel, control panel, receipt and rating (Bubble Tea)
internal/launch/    starting a plan as a foreground child
internal/apikey/    AFK's own API keys (hashes only) and their rate limits
internal/serve/     afk serve: chat requests to a headless CLI run and back, in both API formats
internal/runrec/    run records
internal/alerts/    limit alerts and the status line
internal/instructions/  which instruction files reach which CLI
internal/skills/    one copy of every skill, synced into each CLI
internal/mcp/       one list of MCP servers, written into each CLI's config
internal/selfupdate/    fetch and check a release for an afk the install script installed
internal/gitstat/   files changed and commits for the receipt
internal/hw/        this machine: GPUs and their memory, CPU, memory, disk, container support
internal/engine/    route, explain, launch-plan and pool types (the JSON contract)
```

## Build and test

```sh
go vet ./...
go test ./...
CGO_ENABLED=0 go build -o /tmp/afk ./cmd/afk
```

Tests run offline and never start a real agent CLI or contact a provider: CLIs are shell stubs in temporary directories, and network calls go to `httptest` servers.

Linux CI also runs the compiled binary against two offline CLIs in a temporary Git checkout. It counts exact launches, checks that preview starts nothing, and compares the prediction with the live decision after three successes and three misses. Autopilot tests also verify the zero-start baseline, bounded retries, task history and consensus exclusions. Run it locally with `python3 cmd/afk/testdata/consensus_smoke.py /tmp/afk` after building the binary.

The optional Pilot browser smoke test needs Linux, Chromium, Node 22+ and `playwright-core` on the development machine. Run `node internal/pilot/testdata/browser.cjs /tmp/afk`. Set `CHROME_BIN` if Chromium is outside `/usr/bin/chromium`. It exercises the embedded page, including Float where supported, in an isolated browser with a temporary fake CLI. End users need no Playwright packages.

CI (`.github/workflows/ci.yml`) runs `gofmt`, `go vet` and `go test` on Linux, macOS and Windows for every pull request, runs `staticcheck` and `govulncheck`, and builds and vets `cmd/afk` for Linux, macOS and Windows on amd64 and arm64. Most tests stand in for the vendor CLIs with shell stubs and check unix file modes, so on Windows CI runs only the packages that don't depend on either (the list is in the workflow) plus the worktree round trip. When you make a package's tests portable, add it to that list. Run `staticcheck ./...` before pushing; its settings are in `staticcheck.conf`.

On Windows, `internal/launch` starts the CLI on afk's own console without unix job control: there is no ctrl+z suspend, and ctrl+c reaches the CLI directly while afk waits.

## Pilot voice

Run `go test -race ./internal/pilot/voice` and `go test -race ./cmd/afk -run '^TestPilotVoice'` on Linux. Tests use synthetic PCM, fake child processes and private terminals. They require no microphone or model. Check consent, process cleanup, deadlines and redaction whenever changing a recorder or transcriber. Run `go test -race ./internal/tui -run '^TestPilotLocalConfirmation$'` for local launches.

For a CPU comparison, follow the [file example](guides/pilot-voice.md#transcribe-a-file) with the whisper.cpp sample `samples/jfk.wav`. Use the same binary and clip for both models, time the whole command five times with each and compare the median and the actual words. Keep speech measurements separate from chat routing.

## Pilot desktop discovery

`afk pilot inspect` uses the existing Go D-Bus dependency and local Unix sockets on Linux. Its two connections to AT-SPI are independent. Discovery lists top-level windows only, then disconnects while you choose. Inspection checks the bus ID, unique application owner, PID, root, window path, parent, role and visibility. It checks the window again at the end. Child references must remain with the same owner and report the expected parent. Each phase has five seconds. The control tree is limited to 256 objects including roots and 16 traversal levels. The picker marks partial results. Inspection discards its counts on failure.

The reader dials the existing AT-SPI socket directly because asking the launcher for its address can start a bus. It asks for roles, state, parent and child references and supported interfaces. It rechecks parent links before returning. It never requests the cache, names, text, descriptions or values. A process hint comes from the executable basename. The shortcut portal probe only reads the version. Application-reported metadata can be inaccurate, a toolkit can reuse an object path and the scan is not atomic. These observations describe a moment in time and cannot authorize a controller step. No browser, host or model API exposes the picker.

## Pilot Stop test

On Linux, `afk pilot stop-test` runs a diagnostic with an inert task. A dedicated session bus connection subscribes before requesting the portal session and binding. The watcher checks the unique owner, request and session paths and shortcut ID. Every exit latches Task.Stop before cleanup. Only the matching activation after binding counts as success. There is no permanent registration, global input listener or saved readiness state in AFK.

`go test -race ./internal/pilot/desktop -run TestStop` exercises the watcher with a fake portal on a private dbus-daemon, including early responses, a stalled planner, rejected bindings, disconnects and cancellation. The integration cases skip when dbus-daemon is unavailable. A real desktop needs its own interactive test. Future live tasks would still need a fresh verified stop path for their entire lifetime.

## Pilot desktop controller

`internal/pilot/desktop` runs a single authorized scratch task. The [Writer command](guides/pilot.md#try-writer-on-linux) is the only user-facing desktop action path. The companion, host, MCP and HTTP server do not expose desktop actions.

The controller works with a trusted adapter bound to one window and a single non-sensitive draft. The planner receives just a fresh observation ID and whether the draft is ready. It may propose filling an empty draft with the supplied text, then previewing it. Each action needs its own local approval. A changed target, an intervening edit or lost permission stops the task. After posting, the very next revision must be attributed to the approved step and show the exact expected state. The receipt counts verified steps and flags an uncertain effect separately. Uncertain actions are never resent.

`Task.Stop` revokes future posts even while planning or awaiting approval. A new run needs a new task. The adapter must acquire the target exclusively, supply stable process and object identities, enforce conditional posting at the native boundary and provide independent emergency stop before any integration with user apps. A delivered action cannot be recalled. The test adapter handles only disposable controls inside its sandbox.

Run `go test -race ./internal/pilot/...` for portable controller and companion tests. The optional Linux integration test uses an isolated headless Wayland compositor and a private accessibility bus. It checks an idle launcher, GTK 4 controls and the actual accessibility requests made during GTK 3 inspection. On an Arch Linux development machine with Bubblewrap, Sway, dbus-run-session, dbus-monitor, gdbus, stdbuf, GTK 3 and 4, AT-SPI, Python 3 and PyGObject, use the following command.

```sh
bash internal/pilot/desktop/testdata/smoke.sh
```

Run the wrapper as a regular user. It builds a temporary Go driver with a scripted planner and test approvals, then starts the fixtures without access to the host desktop sockets, network or home. It runs the built CLI against a background window with a populated password field and a decoy with an extra toggle. It closes the selected window before a second inspection to check rejection. The controller test checks the background draft, the preview, cancellation between steps, manual edits (including an edit and restore between observations) and a button that accepts the action without producing the requested effect. The foreground decoy must remain focused and untouched. The native test dependencies are not required to use AFK.

### Test the Writer adapter

`afk pilot writer` starts a private LibreOffice profile after a verified test press and an explicit terminal approval. The same shortcut remains armed through preview. Bubblewrap mounts the pinned Wayland socket, system software and required system configuration. The home directory, temporary files, session bus and network are isolated from the caller. The embedded Python UNO helper binds one new document, disables input before showing it and checks text transitions, undo history, document and frame identity and the current view. A private sequenced socket carries the approved edit and single-use receipt IDs. The planner cannot name a UNO method or supply text.

Pressing Enter for exact text skips routing and uses fixed steps. With `--compose`, `auto` calls `pilotReview` after the Stop test. AFK ranks eligible routes in an empty folder. The terminal shows the bound prompt, CLI, model, destination and cost before the send challenge. The approved offer calls `pilotRun` once in answer mode, with route and cost revalidation and failover disabled. No later desktop state goes back to the harness. A supplied Ollama tag keeps the direct loopback path, including local planning and, with `--compose`, a separate JSON string response. Both composition paths require a visible, printable line up to 512 bytes and a separate review before opening Writer.

The private portal tests cover Stop during review and generation. Run `go test -race ./cmd/afk -run '^Test(Writer|PilotWriter)'` for the terminal tests and a temporary benchmark catalog with stub CLIs. The routing test changes the winning score and exhausts a plan between review and launch.

On a system with the Writer prerequisites, Sway and dbus-daemon, run the optional offline integration test as a regular user.

```sh
AFK_TEST_WRITER=1 go test -race -count=1 -run '^TestWriterNative$' ./internal/pilot/desktop
```

The test starts a fresh headless compositor, private bus and real Writer windows. It simulates model replies, approvals and portal signals. It verifies a delayed approval, actual Print Preview, closing Writer after preview, a denied preview, Stop during approval and loss of the display. It checks window visibility and teardown using the private compositor's IPC socket. It never binds a shortcut on your desktop. Physical keys and the user's portal need separate interactive verification.

The default CLI tests use private pseudo-terminals to check approval prompts, rejection of reused codes, input cleanup and Ctrl+Z cancellation. In a manual test, verify that each action code is legible in Writer and absent from the terminal prompt.

### Try the local planner

This optional Linux experiment runs from the source tree. It uses the same sandbox and dependencies as the offline test. Start a trusted local Ollama daemon with an installed GGUF completion model that supports structured output. For example, if you already have `qwen3:8b`, run the following from the repository root.

```sh
bash internal/pilot/desktop/testdata/smoke.sh --practice qwen3:8b
```

Watch for `PASS success` with both actions, then `PASS stop` with only the draft edit. A passing run uses **four model turns**. Each time the host sends a fixed goal and whether the draft contains the supplied note. The model can suggest filling the field, opening a preview or stopping. It never gets the note, window identifiers, pixels or a command channel. The controller checks each proposal against a fresh observation and verifies each effect. Approvals are simulated. The second case triggers Stop during approval of Preview and verifies that the foreground decoy and the preview stayed untouched.

The host checks the explicit model tag with `/api/show` before each `/api/chat` request at `127.0.0.1:11434`. It rejects advertised remote models, proxies and redirects. This relies on a trustworthy local daemon and stable model tags. AFK never pulls a model or falls back to a subscription. A refusal, repeated action, unsupported response or timeout ends the experiment. The private desktop has no host network access. Running the regular smoke test or launching Pilot never starts this model experiment.

## Optional Hermes protocol check

This Linux integration test uses an installed Hermes CLI and agentgateway, plus a simulated Chat Completions model. It needs a Python 3.11+ interpreter, user namespaces, `unshare` and `ip`. It runs with a temporary HOME and loopback-only networking. No subscription, GPU or cluster is needed. Use paths to installed binaries that can run offline. Tested with the Hermes v1.0.3 virtual environment entry point and agentgateway v1.8.1.

```sh
go build -o /tmp/afk-smoke ./cmd/afk
unshare -Urnpf --mount-proc sh -c 'ip link set lo up && exec python3 internal/serve/testdata/hermes_smoke.py "$@"' \
  smoke /tmp/afk-smoke /path/to/venv/bin/hermes /path/to/agentgateway
```

Hermes must read four temporary files, return each result with the correct tool-call ID and finish on the fifth streamed request. The test then stops agentgateway and expects HTTP 502. This verifies protocol compatibility, not the behavior of a production model or the Desktop UI.

## Parity fixtures

AFK started as a bash engine and lifecycle scripts, and the Go code was ported from them and checked against them. The bash code is gone; its last version is at the [`legacy-bash-final`](https://github.com/homelab-0/agent-flow-kit/tree/legacy-bash-final) tag, for anyone who needs the old scripts. What it decided is kept as frozen fixtures, which can't be regenerated:

- **Routing**: `internal/router/testdata/golden.json` is the bash router's decision for every scenario in `scenarios.json`, with the pools in `probes.json` and the models in `discovered.json`. `TestGoldenMatchesBashRouter` requires the Go router to match every field. A new scenario needs its expected decision written by hand and checked.
- **Launch plans**: `internal/core/testdata/plans.json` holds the bash engine's plan for each case; `TestLaunchPlansMatchBash` compares them.
- **Pool probe**: `TestProbePoolsMatchesBashProbe` rebuilds a home directory the bash probe was run against and asserts its figures.
- **Benchmark sync**: `internal/bench/testdata/feeds` holds the leaderboard fixtures the bash sync's tests used, and `internal/bench` asserts the same scores. Run over the same base catalog and feeds, the two syncs write the same catalog apart from timestamps and the Artificial Analysis label.
- **One-shot answers**: `internal/oneshot/testdata` holds what each CLI prints in JSON mode for an answer and for the failures `-p` reacts to.

### Deliberate differences from the bash engine

The Go engine fixes some things the bash engine got wrong, so on these points the fixtures and the code disagree on purpose:

- Codex's sessions are read from `$CODEX_HOME/sessions` when set (and `AFK_CODEX_SESSIONS_DIR` first), for both rate limits and activity.
- Codex signed in with an API key is metered usage: its sessions don't count against the ChatGPT plan pool.
- A project's `.afk/config.json` can't set a gateway, metered models, free reviewers or security models at all, not even through its older `router` block.
- A restricted model (Mythos, Daybreak Blue) that one CLI lists unlocks it for that CLI's account only.
- "patch" counts as asking for a change when guessing the task.
- A signals file that doesn't fully decode is ignored whole.
- A Claude usage answer with no figures isn't taken as 0%; the cached answer is tied to the login it was made with.
- The newest Codex rate-limit reading wins by when it was recorded, the last usable record in each file counts, and very long lines are skipped instead of ending the read.
- A gateway that answers with an HTTP error is offline.
- Without a terminal, `afk` never waits for a rating.
- No plan-login policy: the bash engine kept each vendor's plan to its own CLI and OpenCode to its own free models, and never launched Pi. AFK routes to any installed CLI that is signed in to the model's plan, and launches Pi, in `-p` too. `golden.json` was recorded with those two rules removed from the bash router.
- Pi never asks before acting, so in the default `ask` mode it runs `read-only` (`--tools read,grep,find,ls`); `plans.json` records that for its two `ask` cases.
- `-p` never tries the same route twice in one run, even if the signals file couldn't be written; an `error` given as a plain string is read as the message.
- The benchmark sync doesn't read Artificial Analysis: it needs an API key, and AFK never sends one. Its receipt reports that feed as `not_used`. With the key unset the bash sync gave the same scores.

The parity fixtures don't cover these cases; each has its own test.

## Commit and PR conventions

- One concern per pull request, with tests.
- Conventional commit PR titles (`feat(router): ...`, `fix(harness): ...`, `docs: ...`). PRs are squash-merged, so the title is the commit that releases are built from; the `pr-title` check enforces it.
- Never commit secrets, and never let a test depend on a real login or a network call.
- Update the docs in `docs/` in the same pull request as the behaviour they describe.

## Releases

Releases are automated with [release-please](https://github.com/googleapis/release-please); nobody pushes tags by hand.

1. Every merge to `master` updates one open release PR, `chore: release x.y.z`. It bumps the version from the PR titles merged since the last release and writes `CHANGELOG.md`.
   - `fix:` and `perf:` bump the patch version, `feat:` bumps the minor version.
   - While AFK is below 1.0, a breaking change (`feat!:` or a `BREAKING CHANGE:` footer) bumps the minor version too.
   - `docs:`, `chore:`, `ci:`, `test:`, `refactor:` and `build:` don't open a release on their own and stay out of the changelog.
2. Merging the release PR is the release. release-please tags the merge commit `vX.Y.Z` and creates the GitHub release with the changelog as its notes.
3. The tag starts `release.yml`. It tests, builds the archives with GoReleaser, signs the checksums with cosign, adds them to the release, and publishes `@homelab0/afk` to npm. A read-only verification job downloads all six archives, verifies the checksum signature against the exact tag and release workflow identity, and checks the platform list and each SHA-256 digest. If verification fails, investigate before retrying the failed jobs. The separate npm job waits for verification, then publishes the six platform packages, waits (up to 15 minutes) until npm serves every one of their files, then publishes the `@homelab0/afk` wrapper. If it fails, "Re-run failed jobs" runs only that job, with the packages the first job built, and skips whatever is already published.
4. A read-only job retries a clean Linux x64 npm install for up to 15 minutes. It compares both the launcher and native binary with the release build, with lifecycle scripts disabled. If npm is still propagating the wrapper, retry this job without republishing.

release-please runs as the Lb0Bot0 GitHub App, so the release PR, tag and release show as Lb0Bot0 and CI runs on the release PR. It needs `LB0BOT0_CLIENT_ID` (an Actions secret or variable) and the `LB0BOT0_PRIVATE_KEY` secret; without them it falls back to `github-actions[bot]` and starts `release.yml` itself.

To force a version, put `Release-As: x.y.z` in the body of a commit on `master`. A tag pushed by hand still runs `release.yml` as before.
