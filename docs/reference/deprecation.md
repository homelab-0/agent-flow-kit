# Compatibility and deprecation

AFK is before 1.0, so its interfaces can still change. When one does, existing setups keep working through at least one release, and AFK tells you what to change.

## What is covered

- Command-line commands and options.
- `config.toml` keys, a repository's `.afk/config.json`, and other files you write for AFK.
- Environment variables AFK reads.
- Machine-readable output: every `--json` output, `afk serve`'s endpoints and the hook payloads.
- Where AFK keeps its state, and the files in it that other tools may read, such as run records.

Human-readable output (the TUI, messages, the route card) is not covered and can change in any release.

## How a change is made

A renamed or replaced name keeps working until the release after next. For example, a name renamed in 0.9 still works in 0.10 and goes in 0.11.

- **A config key or environment variable** is still read under its old name, and AFK warns once that names the new one. `afk config migrate` rewrites a config file where it can.
- **A JSON field or key** is written under both names, and the old one is still read on input.
- **A state file or folder** is moved to its new place by the first afk command after the upgrade. The move never replaces a file and never deletes run history. What it can't move stays where it was, and AFK says so.
- **Something removed outright** is listed as a breaking change in the release notes, with what to use instead. A removal that matters to your security, such as a secret reference AFK no longer supports, is refused with a message rather than ignored.

Every such change is in the [changelog](../../CHANGELOG.md), under the release that made it.

## JSON schemas

Each machine-readable output carries a `schema` field such as `afk-harnesses/3`. The one exception is the one-line answer of `afk -p --json`, which keeps its shape the same way but has no `schema` field. Adding a field is not a breaking change, so readers should ignore fields they don't know. Removing or renaming a field, or changing what a value means, gets a new schema version. The old field stays alongside the new one for the period above whenever the two can be written together. [JSON output](json.md) lists the schemas.

## After 1.0

From 1.0, breaking changes to anything covered here wait for a major version.
