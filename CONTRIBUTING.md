# Contributing to AFK

Thanks for helping. Bug reports, fixes, new CLI manifests and docs are all welcome.

## Before you start

For anything bigger than a bug fix, open an issue first so we can agree on the approach before you write the code. A new agent CLI usually needs only a manifest; see [harness manifests](docs/reference/harness-manifests.md).

## Build and test

You need Go (the version in `go.mod`).

```sh
go vet ./...
go test ./...
CGO_ENABLED=0 go build -o /tmp/afk ./cmd/afk
```

CI also runs `go mod tidy -diff`, `gofmt`, [staticcheck](https://staticcheck.dev) (its settings are in `staticcheck.conf`) and `govulncheck`, so running them locally saves a round trip. Tests run offline: agent CLIs are stand-in scripts in temporary folders and network calls go to `httptest` servers. A test must never depend on a real sign-in, a real CLI or the network, and must never write outside its temporary folders. [Development](docs/development.md) has the layout of the code and the parity fixtures.

## Pull requests

- One concern per pull request, with tests.
- The title is a conventional commit (`fix(router): ...`, `feat: ...`, `docs: ...`). Pull requests are squash-merged and releases are built from these titles; the `pr-title` check enforces the format.
- Update `README.md` and `docs/` in the same pull request: add what is new and fix what the change made out of date.
- Everything AFK does should be possible from its TUI, not only by editing files.
- AFK never shows an estimate as a real figure. When a CLI doesn't report something, AFK says "unknown".
- Never commit secrets, tokens, personal hostnames or paths from your own machine, including in tests and examples.

## Compatibility

Changing a config key, a JSON field, an environment variable or a state file path follows the [deprecation policy](docs/reference/deprecation.md).

## Security

Please report a vulnerability privately, as [SECURITY.md](SECURITY.md) describes, not in a public issue.

## License

By contributing you agree that your contribution is licensed under the [Apache License 2.0](LICENSE).
