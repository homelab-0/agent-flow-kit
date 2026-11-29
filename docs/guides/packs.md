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

AFK checks a pack as strictly as it checks `config.toml`. An unknown field, a rule it can't read, two rules with the same name, a file larger than 1 MB, or a file that is a symbolic link makes the whole pack bring nothing. AFK then warns about it with the reason, and `afk pack list` shows it. Other files in the repository, such as a README, are ignored.

Skills, MCP servers and CLI manifests in packs are planned. Anything in them that names a command will be listed when you add the pack, and nothing will be used until you accept.

## Your own setup wins

- A rule of yours in `config.toml` with the same name as a pack's rule is the one used. So is a leaderboard of yours with the same id.
- When two packs have a rule or leaderboard with the same name, the pack that comes first by name wins.
- A pack's rules come after yours and the project's. Rules only narrow routing, so a pack can keep work off some routes but can never send work somewhere your rules forbid.
- `afk rules`, the route card and `--explain` name the pack a rule came from: `the acme-routing pack's rule "client code stays on paid plans" (4 routes)`.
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

`afk pack update` fetches the newest commit of the branch or tag the pack was added with. If anything changed, it shows git's summary of the changed files, and the rules and leaderboards that were added, changed or removed. Nothing is applied until you say yes. `afk pack list` says when a pack's files on disk no longer match the hash in `afk.lock`. `afk pack update` then puts them back.

To follow another branch or tag, remove the pack and add it again with `--ref`.

## Where packs come from

`afk pack add` takes an `https://` or `ssh://` url, `user@host:path`, or an absolute path on this machine. It refuses `http://`, git's other transports (`ext::` and the rest), anything that starts with `-`, and an https url with a user name or token in it (`afk.lock` keeps the url, so the token would be kept too; git's own credential helper signs in). AFK runs git without a terminal prompt, without submodules and without hooks.

Packs are kept in `~/.local/share/afk/packs/<name>` (`$XDG_DATA_HOME/afk/packs` when that is set), each a git checkout.

## Commands

| Command | |
|---|---|
| `afk pack` (or `afk pack list`) | the installed packs: where each comes from, its commit, what it brings, and whether its files still match `afk.lock`. `--json` prints schema `afk-packs/1` |
| `afk pack add <url> [--ref <branch, tag or commit>] [-y]` | fetch a pack, show what it brings, and install it on your yes |
| `afk pack show <name>` | everything about one pack: url, commit, hash, folder, and each rule and leaderboard |
| `afk pack update [<name>] [-y]` | fetch the newest commit of one pack, or of every pack, show what changed, and apply it on your yes |
| `afk pack remove <name>` | take a pack out: its folder and its line in `afk.lock` |

`-y` accepts without asking. Outside a terminal, `add` and `update` change nothing without it.

In the Config tab, each installed pack has a row: ↵ checks for an update (a row for applying it appears when there is one), and x x removes the pack. Its rules are listed with your route rules, read-only and marked with the pack's name.
