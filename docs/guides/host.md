# afk host: AFK in the background

`afk host` is one AFK process that runs in the background for you. Without it AFK works as it always has: each command does its job and leaves. With it, one process keeps doing the jobs nobody is at the keyboard for.

```
afk host install      start it at login, and now
afk host status       is it running, and where
afk host stop         stop it (afk host start brings it back)
```

Or turn it on from the TUI: **Config → Background runs → Run afk host in the background**.

## What it does

- **Runs your background work.** `afk bg` and `afk queue` hand their jobs to it, and it starts each one as soon as a plan has room. Without the host, a supervisor starts for the jobs and leaves when they are done; the jobs, the limits and the worktrees are the same either way. A supervisor that was already running when the host started keeps its jobs; the host takes over once it leaves.
- **Reads your plans' usage on a schedule.** Every `host.usage_every` (10 minutes by default), and again shortly before and after each reset a CLI reported. That puts a reading near the end of every window in the [usage history](report.md), so `afk report` has fewer windows it can't say anything about. It reads what AFK always reads: each CLI's status command, and the vendor lookups you turned on. It never sends a prompt to find out.
- **Passes every run's steps on as they happen.** Each run writes its [events](runs.md#following-a-run); the host follows all of them and passes them on to whatever listens (`afk runs follow` reads the files itself and doesn't need the host).
- **Answers the model API too**, when `host.serve` is on: the same API as [`afk serve`](serve.md), on `serve.listen`, so you run one process instead of two. A standalone `afk serve` that is already running keeps the port, and the host leaves the API to it.
- **Serves the [web UI](web.md)**, when `web.enabled` is on: your runs, their changes, your plans' limits and your settings in a browser on this computer.
- **Offers AFK's local API on a socket only you can open**: `$XDG_RUNTIME_DIR/afk/host.sock` (mode 600), or `host.sock` in the state folder when `XDG_RUNTIME_DIR` isn't set. Every change made through it is written to `audit.ndjson` in the state folder, with who made it.

## Starting it

| Command | What it does |
|---|---|
| `afk host` | runs it in this terminal until ctrl+c |
| `afk host start` | runs it in the background; it logs to `~/.local/state/afk/host.log`. With the service installed, it starts the service |
| `afk host stop` | stops it. Running background jobs are stopped and saved as stopped, as when a supervisor stops |
| `afk host restart` | stops it and starts it again: do this after `afk update`, so the host runs the new version |
| `afk host status [--json]` | whether it runs, its process, its socket, and whether it answers the model API |
| `afk host install` | installs it as a user service and starts it |
| `afk host uninstall` | removes the service and stops it |

On Linux, `install` writes a systemd user unit (`~/.config/systemd/user/afk-host.service`) and enables it, so it starts when you log in. To keep it running while you are logged out too, run `loginctl enable-linger` once. On macOS it writes a launchd agent (`~/Library/LaunchAgents/dev.afk.host.plist`). Both run the `afk` you installed it from, with the `PATH` you had then, so it finds the same CLIs you do. If you later install a CLI somewhere new, run `afk host install` again.

Elsewhere (Windows) there is no service to install; `afk host start` runs it until you log out.

## Settings

| Key | Default | |
|---|---|---|
| `host.serve` | `false` | the host also answers the model API on `serve.listen` |
| `host.usage_every` | `10m` | how often it reads the plans' usage, from `2m` up to `1d`, or `off` |

Both apply from the host's next start. See [`[host]`](../reference/configuration.md#host).

## The API

The API is plain JSON under `/v1/afk/`, the namespace `afk serve` already uses for `/v1/afk/advise`. Every answer carries the machine's name, so a later hub can tell hosts apart. Over the socket, anything you can do in AFK can be done. The [web UI](web.md) has a listener of its own, on this computer only, which checks its `web.control` level and adds the routes the web UI needs.

| Method and path | What |
|---|---|
| `GET /v1/afk/host` | the host: version, process, when it started, its socket, where it answers the model API |
| `GET /v1/afk/runs?since=&limit=` | runs, newest first: background jobs that wait or run, runs going on in AFK (from their events), then run records. Each has its status (`queued`, `running`, `done`, `failed`, `stopped`, or `unknown` for one whose process was killed) and whether it has events |
| `GET /v1/afk/runs/<run>` | one run: its record, and for a background run its job, with the task and the answer |
| `GET /v1/afk/runs/<run>/events?after=<n>` | the run's [events](../reference/json.md#run-events-afk-event1) after number `n` |
| `POST /v1/afk/runs/<run>/stop` | stop a background run (audited) |
| `GET /v1/afk/plans` | the plans as `afk pools --json` shows them, from the host's last reading, and when it was read |
| `GET /v1/afk/usage/history?from=&to=` | the usage readings kept between two times |
| `GET /v1/afk/audit?limit=` | the newest changes made through the API |
| `GET /v1/afk/signin` | the CLIs whose [sign-in can be run from another machine](remote-signin.md), whether each is installed, and the sign-in going on (highest level only) |
| `POST /v1/afk/signin/<cli>/start` | start a CLI's sign-in (audited; one at a time; 409 while another runs) |
| `GET /v1/afk/signin/<id>` | a sign-in: its state (`starting`, `waiting`, `checking`, `signed_in`, `failed`, `cancelled`), the vendor's link, a device code, whether it waits for a code, and its error. An ended one is kept ten minutes, without its link or code |
| `POST /v1/afk/signin/<id>/code` | `{"code": "..."}`: the code the vendor's page showed, typed into the CLI once (audited, without the code). A code the manifest's `paste_pattern` says is cut short gets 400 and the sign-in keeps waiting |
| `DELETE /v1/afk/signin/<id>` | cancel a sign-in (audited; 409 once it has ended, or while AFK checks a CLI that has already finished) |
| `GET /v1/afk/events` | a stream of [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html): `run.event` (a run's event), `runs.changed` (a background job was queued, started or ended), `plans.changed` (the plans were read again) and `audit`. `?run=<run>` and `?kinds=a,b` narrow it. A client that reconnects with `Last-Event-ID` gets what it missed, from the last thousand; when it missed more than that, a `gap` event comes first, to say it should read again what it shows. A client too slow to keep up is disconnected, so it reconnects and catches up rather than missing events without knowing |

From a shell:

```sh
curl --unix-socket "$XDG_RUNTIME_DIR/afk/host.sock" http://afk/v1/afk/runs
```

An error is `{"error": "..."}` with a status: 400 for a request that doesn't make sense, 403 for one the client's level doesn't allow, 404 for something that isn't there, 409 for a change that can't be made now.

## Files

| File | What |
|---|---|
| `~/.local/state/afk/host.json` | the running host: its process, socket and version. Removed when it stops |
| `~/.local/state/afk/host.lock` | held by the running host for its whole life. One host runs at a time: a second one started (by the service at login and by hand, say) sees the lock, says so and exits cleanly. A host that was killed lets it go, so its old pid never counts as running |
| `~/.local/state/afk/host.log` | what the host started in the background wrote (on macOS, the service's too). Begins again past 1 MB. On Linux the service logs to the journal: `journalctl --user -u afk-host.service` |
| `~/.local/state/afk/audit.ndjson` | every change made through the API: when, who (`cli`, `tui`, `web`), what, to what, and whether it worked. Never a secret or a prompt. Moved to `audit.ndjson.1` past 4 MB |
