# Packs

A pack is someone else's AFK setup that you bring in with one command: a team's route rules, or the leaderboards a group trusts. It is a git repository, and AFK reads it as data. Nothing in a pack runs.

```sh
afk pack add https://github.com/acme/afk-pack
```

AFK fetches the pack, shows everything it brings, and asks before it installs anything:

```
pack     acme-routing
         Routing rules for Acme work
from     https://github.com/acme/afk-pack (default branch), commit 594875b1fcd5
brings   1 route rule, 1 leaderboard
  rule "client code stays on paid plans": for coding tasks: never free, local
  leaderboard acme-evals (Acme evals): https://acme.example/board.json
files    afk-pack.toml, bench.toml, rules.toml
A pack brings data only: rules that can only narrow routing, and leaderboards fetched over https without a key. Your own config.toml wins over it.
Install the pack acme-routing? [y/N]
```

You can do the same from the **Config** tab, in the Packs group. Type the url (and a branch or tag if you want one) on the add row. AFK fetches it, and a row appears for installing it. Press ↵ there to see what the pack brings, then confirm.

## What a pack can hold

This version reads two kinds of file from a pack, at the top of the repository:

| File | What it brings |
|---|---|
| `afk-pack.toml` | required: `name` (lower-case letters, digits and dashes, at most 32) and an optional one-line `description` |
| `rules.toml` | `[[route.rule]]` blocks, the same as in `config.toml` ([route rules](routing.md#route-rules)). A rule can only narrow routing |
| `bench.toml` | `[bench.custom.<id>]` leaderboards, the same as in `config.toml`, with two limits: the url is `https://`, and there is no `key`, `key_header` or `file`. A pack never gets one of your secrets and never reads a file on your machine |

```toml
# afk-pack.toml
name = "acme-routing"
description = "Routing rules for Acme work"
```

```toml
# rules.toml
[[route.rule]]
name = "client code stays on paid plans"
task = ["coding"]
never = ["free", "local"]
```

AFK checks a pack as strictly as it checks `config.toml`. An unknown field, a rule it can't read, two rules with the same name, a file larger than 1 MB, or a file that is a symbolic link makes the whole pack bring nothing. So does a pack with more than 1,000 files or 10 MB outside `.git`: a pack holds data, not assets, and AFK hashes all of it each time it loads. AFK then warns about it with the reason, and `afk pack list` shows it. Other files in the repository, such as a README, are ignored.

Skills, MCP servers and CLI manifests in packs are planned. Anything in them that names a command will be listed when you add the pack, and nothing will be used until you accept.

## Your own setup wins

- A rule of yours in `config.toml` with the same name as a pack's rule is the one used. So is a leaderboard of yours with the same id. A project's `.afk/config.json` can't shadow a pack's rule: a project rule with the same name is just one more rule, and both apply.
- When two packs have a rule or leaderboard with the same name, the pack that comes first by name wins.
- A pack's rules come after yours and the project's. Rules only narrow routing, so a pack can keep work off some routes but can never send work somewhere your rules forbid.
- `afk rules`, the route card and `--explain` name the pack a rule came from: `the acme-routing pack's rule "client code stays on paid plans" (4 routes)`.
- "Only narrows" still lets a pack steer. A rule with `use = ["free"]` keeps the tasks it is for on free routes, and a leaderboard can rank the models its author likes. Read what a pack brings before you say yes. A leaderboard is on once the pack is installed, so the daily benchmark refresh fetches it from its author's server.
- A pack's leaderboard is turned on and off like a built-in one: `afk bench source off acme-evals`, or the Benchmarks tab. That writes `bench.sources.acme-evals.enabled` in `config.toml`. `afk bench weight` sets its weight. To drop it for good, remove the pack.

## Pinned, and checked before an update

`afk.lock` records each pack with the commit it is on and a hash of its files:

```toml
[[install]]
name = 'acme-routing'
kind = 'pack'
version = ''           # the --ref it follows; empty is the default branch
source = 'git:https://github.com/acme/afk-pack@594875b1fcd52582ed585a4b4702bbbf5ecdebff'
integrity = 'sha256-EIo3ykKNtwRn1BfzgVkZKi1R2g1dtob4CkTCRP2F6Y0='
```

`afk pack update` fetches the newest commit of the branch or tag the pack was added with. If anything changed, it shows git's summary of the changed files, and the rules and leaderboards that were added, changed or removed. Nothing is applied until you say yes. AFK hashes a pack's files every time it loads them. When they no longer match `afk.lock` (edited by hand, say), the pack brings nothing, AFK warns, and `afk pack list` says so. `afk pack update` then installs its branch or tag again, at the newest commit, after showing you what that brings.

An install or update is all or nothing, under `afk.lock`'s lock. The fetched files are hashed again just before they are put in place, so what is installed is what you were shown. An update is refused if the pack moved on (another afk updated it) since the update was fetched.

To follow another branch or tag, remove the pack and add it again with `--ref`. A whole commit id given to `--ref` is only ever that commit, even if someone pushes a branch with that name, so a pack pinned to a commit never moves. A shortened id that is also the name of a branch or tag is refused; give the whole id.

## Where packs come from

`afk pack add` takes an `https://` or `ssh://` url, `[user@]host:path` (a host alias from `~/.ssh/config` works), or an absolute path on this machine. It refuses `http://`, git's other transports (`ext::` and the rest), a network share, anything that starts with `-`, and a url with a token in it: an https user name, an ssh password, or a `?query` (`afk.lock` keeps the url, so the token would be kept too; git's own credential helper or your ssh key signs in). AFK never has git check a pack out: it clones without a checkout and writes the chosen commit's files itself, from git's objects, so no filter or attribute in the pack (or in your git config) runs on them. A symbolic link or a submodule in the pack's tree, a path into `.git` or out of the pack, more than 1,000 files or more than 10 MB makes AFK refuse the pack before anything is written. AFK runs git allowing only the https, ssh and file transports (a redirect to `http://` is refused as well), without a terminal prompt, submodules, hooks or Git LFS, and with line endings as committed, so a pack hashes the same on every machine. Your git config (its credential helper, proxy and CA settings), `GIT_SSH_COMMAND`, `GIT_SSL_CAINFO` and `GIT_CONFIG_GLOBAL` still apply. ssh runs without a prompt (`-o BatchMode=yes`, added to your `core.sshCommand` or `GIT_SSH_COMMAND` when you set one), so a key needs your ssh agent, and a host you've never connected to needs one `ssh` or `git` connection first to accept its key. File names and the text a pack shows (its description, rule names, leaderboard names) must be plain text: a control character or a text-direction mark makes the pack bring nothing, so nothing in it can redraw the summary you say yes to.

Packs are kept in `~/.local/share/afk/packs/<name>` (`$XDG_DATA_HOME/afk/packs` when that is set), each a git checkout.

## Commands

| Command | |
|---|---|
| `afk pack` (or `afk pack list`) | the installed packs: where each comes from, its commit, what it brings, and whether its files still match `afk.lock`. `--json` prints schema `afk-packs/1` |
| `afk pack add <url> [--ref <branch, tag or commit>] [-y]` | fetch a pack, show what it brings, and install it on your yes |
| `afk pack show <name>` | everything about one pack: url, commit, hash, folder, and each rule and leaderboard |
| `afk pack update [<name>] [-y]` | fetch the newest commit of one pack, or of every pack, show what changed, and apply it on your yes |
| `afk pack remove <name>` | take a pack out: its folder and its line in `afk.lock`. A line `afk pack list` shows with a quoted name (one that isn't a pack's) is removed by that quoted name, and no folder is touched |

`-y` accepts without asking. Outside a terminal, `add` and `update` change nothing without it.

In the Config tab, each installed pack has a row: ↵ checks for an update (a row for applying it appears when there is one), and x x removes the pack. Its rules are listed with your route rules, read-only and marked with the pack's name.
