# Install

AFK is a single Go program, `afk`. It needs at least one supported agent CLI installed and signed in (see [harnesses](../guides/harnesses.md)).

## With the install script

On Linux and macOS (amd64 and arm64), with `curl` and `tar`:

```sh
curl -fsSL https://raw.githubusercontent.com/homelab-0/agent-flow-kit/master/install.sh | sh
```

The script:

1. finds the newest [release](https://github.com/homelab-0/agent-flow-kit/releases) and downloads the archive for your machine and the release's checksums file;
2. compares the archive's SHA-256 with the one in the checksums file, and installs nothing when they differ;
3. when `cosign` is installed, verifies that the checksums file was signed by this repository's release workflow, and installs nothing when that fails. Without `cosign` it says the signature wasn't checked;
4. puts `afk` in `~/.local/bin` and tells you if that folder isn't on your `PATH`.

The checksums file and the archive come from the same release, so the checksum catches a damaged or swapped download. The cosign signature is what ties the release to this repository; install `cosign` first if you want that checked.

| Variable | What it changes |
|---|---|
| `AFK_VERSION` | the version to install, such as `0.5.0`. The default is the newest release |
| `AFK_INSTALL_DIR` | where `afk` goes. The default is `~/.local/bin` |
| `AFK_BASE_URL` | a mirror of the repository's releases, for a machine that can't reach GitHub. `afk update` reads GitHub only, so on such a machine you update by running the script again, and the script says so when it finishes |

```sh
curl -fsSL https://raw.githubusercontent.com/homelab-0/agent-flow-kit/master/install.sh | AFK_VERSION=0.5.0 sh
```

To read the script before running it, download it first: `curl -fsSLO https://raw.githubusercontent.com/homelab-0/agent-flow-kit/master/install.sh`, then `sh install.sh`.

The script leaves a three-line receipt in `~/.local/state/afk/install` (`$XDG_STATE_HOME/afk/install`): the path it installed `afk` to and that file's SHA-256. That is how [`afk update`](#updating) knows it may replace the file. If the receipt can't be written, the script says so and exits with status 3: `afk` is installed, but `afk update` will leave it alone until you run the script again with that folder writable. `afk update` also leaves the file alone once it is no longer the one the script installed: a link to another afk, or an afk you built yourself and put at the same path. When the receipt names the path and another file is there, `afk update` says so; running the script again hands the path back to it.

`afk update` learned about the script in 0.6.0. When you install an older version with `AFK_VERSION`, the script tells you to run it again to update.

GitHub lists a release a few minutes before the release workflow has uploaded its files. If you run the script in that window it says the files may not be up yet. Try again shortly, or set `AFK_VERSION` to the release before.

On Windows, use npm or a release zip.

## With npm

You need Node 18 or newer.

```sh
npm install -g @homelab0/afk   # installs the `afk` command
npx @homelab0/afk harness      # or run it without installing
```

`@homelab0/afk` is a small launcher. Its optional dependencies are one package per platform (`@homelab0/afk-linux-x64`, `-linux-arm64`, `-darwin-x64`, `-darwin-arm64`, `-win32-x64`, `-win32-arm64`), each holding that platform's binary, and npm installs only the one that matches your machine. There is no install script and nothing is downloaded after install. If you install with `--omit=optional`, the launcher has no binary to run and says so. Every package is published from GitHub Actions with [npm provenance](https://docs.npmjs.com/generating-provenance-statements). To check where it was built, install it in a project (`npm install @homelab0/afk`) and run `npm audit signatures` there: the command checks that project's `node_modules`, not a global install.

Release candidates are published under the `next` tag: `npm install -g @homelab0/afk@next`.

## With Go

You need Go 1.26 or newer.

```sh
go install github.com/homelab-0/agent-flow-kit/cmd/afk@latest
```

This puts `afk` in `$(go env GOBIN)` when `GOBIN` is set, and in `$(go env GOPATH)/bin` otherwise. Make sure that folder is on your `PATH`.

## From a release archive

Each [GitHub release](https://github.com/homelab-0/agent-flow-kit/releases) has `afk_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows) for Linux, macOS and Windows on amd64 and arm64, a `afk_<version>_checksums.txt` file, and its cosign signature bundle `afk_<version>_checksums.txt.sigstore.json`.

To check a download, verify the checksums file was signed by this repository's release workflow, then check the archive against it:

```sh
v=0.1.0
cosign verify-blob \
  --bundle afk_${v}_checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/homelab-0/agent-flow-kit/\.github/workflows/release\.yml@refs/tags/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  afk_${v}_checksums.txt &&
sha256sum --ignore-missing -c afk_${v}_checksums.txt   # shasum -a 256 --ignore-missing -c on macOS
```

Unpack the archive only when both checks pass, then put `afk` on your `PATH`, for example in `~/.local/bin`.

## From source

```sh
git clone https://github.com/homelab-0/agent-flow-kit.git
cd agent-flow-kit
CGO_ENABLED=0 go build -o ~/.local/bin/afk ./cmd/afk
```

Make sure `~/.local/bin` is on your `PATH`.

## Check it

```sh
afk version
afk harness
```

That is all AFK needs: the route card, `-p`, `--explain`, `--launch-plan`, `afk harness` and `afk bench sync` run entirely in the `afk` binary. Nothing else (no `bash`, `jq`, `yq` or `curl`) has to be installed to run it.

## Settings

AFK needs no configuration. When you want some, `afk config set route.prefer cheap` creates `~/.config/afk/config.toml`; see the [configuration reference](../reference/configuration.md).

### Coming from an older AFK

If you have `~/.config/afk/router.json`, migrate it first: it keeps working only for as long as `config.toml` doesn't exist, so `afk config set` and `afk config edit` refuse to create config.toml until you do. To move to config.toml:

```sh
afk config migrate --dry-run   # shows the diff, writes nothing
afk config migrate             # writes config.toml
```

The old file is not deleted or changed, but once `config.toml` exists it is no longer read. A gateway key is never copied, only the name of the variable that holds it.

## Updating

```sh
afk update --check   # is a newer afk out?
afk update           # show what it will do, ask, then do it
```

`afk update` works the way AFK was installed:

| Installed with | What `afk update` does |
|---|---|
| the install script | downloads the new release archive from GitHub, checks its SHA-256 against the release's checksums file (and the signature, when `cosign` is installed), and replaces the `afk` file. A download that fails a check changes nothing. With `cosign` installed, a signature that is missing or couldn't be downloaded also changes nothing |
| npm, bun, pnpm | runs that tool's install command for the new version |
| mise (its npm backend) | runs `mise use -g npm:@homelab0/afk@<version>` from a folder of AFK's own, which sets your global mise config to that exact version and installs it. `mise upgrade` alone stays inside whatever version your config asks for, so from then on `afk update` is what moves it. Afterwards AFK asks `mise current` which afk mise picks; when another mise config outranks the global one, it says so and passes on mise's warning instead of claiming the update. A project whose own `mise.toml` pins afk keeps the version it pins there. When mise's npm installer turns afk away as a package that is newly published or little used (aube's `minimumPackageAge`, 30 days by default, or its `lowDownloadThreshold`, 1000 a week, which mise's embedded npm installer applies), AFK says so in plain words and shows `mise use -g 'npm:@homelab0/afk[allow_low_downloads=true]@<version>'`, which approves afk's own name and leaves the thresholds as they are for every other package (aube's malicious-package advisory check still runs); in a terminal it asks before running it (`-y` doesn't answer that question), and later updates keep the approval. An afk that `npm` put in a mise-managed Node is updated with npm into that same Node (`--prefix`). One built with `go install` under a mise-managed Go, or from another mise backend (github, ubi, aqua), gets the command to run |
| `go install` | runs `go install ...@v<version>` |
| Homebrew | runs `brew upgrade afk` and shows the last lines of what brew said. Homebrew installs what its own index has, which can trail a new release, so check `afk version` afterwards |
| Scoop, npx, a system package, an archive you unpacked | changes nothing and tells you the command to run. Scoop can't update an app while it is running, so close afk first |

The newest version comes from npm (`npm view`, against the registry your npm is set up with) for an npm, bun, pnpm, npx or mise install, and from this repository's GitHub releases for the others. For an npm, bun, pnpm or mise install, AFK also checks that npm serves the new version's package for your machine (`@homelab0/afk-linux-x64` and so on): right after a release npm can list a version a few minutes before its files download, and installing then leaves afk without its binary. Until the file downloads, `afk update` says so and changes nothing. If an afk ever reports its platform package missing, install it again: `npm install -g @homelab0/afk@<version>`, or `mise install -f npm:@homelab0/afk@<version>`. After an update from the install script, AFK rewrites the receipt for the new file; if it can't, afk is updated and it exits with status 3 and tells you to run the script again. `--dry-run` shows what would happen, and `-y` skips the question.

You can also run the same install command again: the script, `npm install -g @homelab0/afk@latest`, `go install ...@latest`, or a newer archive.

## Uninstall

Run `npm uninstall -g @homelab0/afk`, or delete the binary (`~/.local/bin/afk` after the install script). AFK's own files live under `~/.config/afk/` (`config.toml`, `afk.lock`, caches and signals; `$XDG_CONFIG_HOME/afk/` when that is set, and the file `AFK_CONFIG` names if you use it) and its one state folder, `~/.local/state/afk/` (run records, background runs, the separate Claude config used for gateway routes; `$XDG_STATE_HOME/afk/`, or `AFK_STATE_DIR`). Worktrees are always in `~/.local/state/afk/worktrees/` (`$XDG_STATE_HOME/afk/worktrees/`), even with `AFK_STATE_DIR` set. After an upgrade from an older version, check `~/.config/afk/state/` and `~/.local/state/agent-flow-kit/` too, in case something was left there. Delete them all if you want nothing left. AFK does not change your agent CLIs' own settings.
