# Signing a CLI in on another machine

A CLI on a server, a VM or a homelab box still has to be signed in to its plan, and its sign-in wants a browser on the same machine. `afk host` can run the CLI's own sign-in there and hand you the vendor's link, and the code when there is one, so you finish it in the browser you're sitting at.

AFK never sees or copies a login. The CLI signs itself in and writes its own login file on that machine, the way it would if you ran its sign-in there in a terminal. AFK only reads the link and code the CLI prints and, for Claude Code, types in the code you paste back. Nothing is copied between machines, so each machine keeps its own sign-in, which is what [each vendor asks for](safety.md).

## Which CLIs

| CLI | How it signs in | What you do |
|---|---|---|
| Claude Code | `claude auth login --claudeai` | open the link, sign in, copy the code the page shows, give it to AFK |
| Codex | `codex login --device-auth` | open the link and type the code AFK shows (it lasts 15 minutes) |
| Grok | `grok login --device-auth` | open the link and confirm the code AFK shows |
| GitHub Copilot | `copilot login --device-code` | open the link and type the code AFK shows |

The manifest's [`[auth.remote]`](../reference/harness-manifests.md#signing-in-from-another-machine) says how each one signs in and which hosts its link may point at. A CLI without one isn't offered.

## How it works

1. A client asks the host to start a CLI's sign-in. The host runs the CLI's sign-in command with no browser (`BROWSER` does nothing, `DISPLAY` is unset) and reads what it prints.
2. The CLI has a minute to print a link AFK accepts: https, no port or user name, a host the manifest lists (and a path, where it lists those), and no `redirect_uri` back to this machine (localhost or a loopback address). Any other link is never shown.
3. The client shows the link, and the code for a device sign-in. You sign in on the vendor's page. For Claude Code, you paste the code the page gives you, and the host types it into the CLI once. Claude's code has a `#` in the middle; a code without one is refused before it reaches the CLI, so you can paste the whole code again.
4. When the CLI ends, AFK asks it whether it is signed in ([`auth.status`](../reference/harness-manifests.md)), forgets the sign-in answers it had kept, and says how it went.

One sign-in runs at a time on a machine. A sign-in that takes longer than ten minutes (fifteen for Codex) is stopped, along with everything the CLI started. Cancelling stops it the same way. A CLI stopped while it was still writing its login could leave it half written; run the sign-in again if the CLI then says it isn't signed in.

The audit log records who started a sign-in, for which CLI, and how it ended. It never holds the link or a code, and once a link is out a failed sign-in reports only the CLI's exit status, not its words. The link and code are dropped as soon as the sign-in ends.

## Using it

Every way in needs the highest control level: the host's socket (the CLI and the TUI), or a [web UI](web.md) with `web.control` set to `manage+start-runs`. `afk host` must be running on the machine the CLI is on.

**Web UI.** On **Setup → CLIs and tools**, each CLI that can be signed in this way has a **Sign in** button (**Sign in again** once it is signed in). A box above the table shows the vendor's link, the device code with a **Copy** button, or, for Claude Code, a field for the code the page gives you. It moves on by itself once you've finished on the vendor's page, and **Cancel** stops the sign-in. To use it from another computer, forward the server's web UI over SSH and open it with a one-time link:

```sh
ssh -L 8485:127.0.0.1:8485 server       # on your computer; keep it open
afk web open --print                    # on the server, in that SSH session
```

The web UI must be on there (`afk config set web.enabled true`, and `web.control` set to `manage+start-runs`). Open the printed link in your browser within two minutes; it works once. The port on your computer must be the same number as `web.listen`'s, since the web UI refuses a request for another port; if something on your computer already uses it, change `web.listen` on the server, restart `afk host` (a web UI that is already open stays on its old port), and use the new port on both sides of `-L`. When `web.listen` is `[::1]:8485`, forward to `[::1]:8485` instead. Tailscale works the same way, through an SSH session on the tailnet; the host listens on no new address for this.

**CLI.** `afk harness login <cli> --remote` asks afk host to run the sign-in and prints the link and code. For Claude Code it asks you to paste the page's code. Ctrl+C cancels the sign-in and exits 1; a sign-in the CLI had already finished is followed to its end instead. If afk host stops answering (a restart, say), the command keeps trying for 30 seconds, then gives up with exit 1; a host that restarted has forgotten the sign-in, and the command says so. Over SSH (`ssh -t server afk harness login codex --remote`) this signs in a CLI on the server from any terminal, in the host's own environment.

**TUI.** On the Harnesses tab, `L` runs `afk harness login --remote` for the selected CLI (`l` still runs the CLI's own sign-in in your terminal). The CLI's detail pane says when `L` is offered.

**API.** The routes are listed under [`afk host`'s API](host.md#the-api). From a shell on the machine:

```sh
sock="$XDG_RUNTIME_DIR/afk/host.sock"
curl --unix-socket "$sock" -X POST http://afk/v1/afk/signin/codex/start
# {"id":"si-…","cli":"codex","state":"starting",…}
curl --unix-socket "$sock" http://afk/v1/afk/signin/si-…
# {"state":"waiting","link":"https://auth.openai.com/codex/device","code":"ABCD-EFGH2",…}
curl --unix-socket "$sock" -X POST http://afk/v1/afk/signin/si-…/code -d '{"code":"…"}'   # Claude Code
```

## What it can't do

- It doesn't run on a Windows host.
- It runs the sign-in a CLI offers. Cursor, OpenCode, Antigravity, Qwen Code, Kimi Code, Kiro and Devin have no `[auth.remote]` yet; sign them in on the machine itself with [`afk harness login`](harnesses.md).
- A CLI's own sign-in may still change. When the link it prints no longer matches its manifest, the sign-in fails with "no sign-in link AFK accepts" rather than showing a link AFK can't vouch for.
- Copilot's status check goes through `gh`, so after a Copilot sign-in AFK can't confirm it. The sign-in ends as `signed_in` with `"unconfirmed": true` once the CLI exits cleanly, and the same goes for any CLI whose check gives no answer.
