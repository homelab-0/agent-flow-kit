# Security policy

## Reporting a vulnerability

Please don't open a public issue for a security problem. Report it privately through GitHub: on the repository's **Security** tab, choose **Report a vulnerability**. Include what you found, how to reproduce it, and which AFK version (`afk --version`) and operating system you used.

You'll get an answer within a week. Once a fix is released, the advisory is published with credit to you, unless you'd rather not be named.

## Supported versions

Only the latest release gets security fixes. AFK is before 1.0, so a fix ships in the next release rather than being backported.

## Scope

AFK starts agent CLIs that hold your plan sign-ins, so the most important reports are ones where AFK could expose a sign-in or key, run something you didn't approve, or let a repository you cloned change what AFK does. [Security and privacy](docs/security.md) describes what AFK reads, writes and sends, and the guarantees it makes.

Problems in the agent CLIs themselves (Claude Code, Codex and the rest) belong with their vendors.
