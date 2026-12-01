# Contributing

Thanks for looking. HEMB is a proof of concept with one maintainer, so the most useful things right now are:

- **Issues:** a bug, a setup that didn't work (what you ran and what `hemb check` said), or a program you'd like
  HEMB to set up. Leave passwords, tokens and keys out, and your home's addresses too if you'd rather not share them.
- **Catalog fixes:** a wrong image name, port or setting in `catalog/components/<id>/`. Say where you confirmed it
  (the program's docs or its source).

For anything bigger, please open an issue first, so we can agree on the approach before you spend time on it.

## Before a pull request

Read [AGENTS.md](AGENTS.md) (the project rules) and [docs/writing-components.md](docs/writing-components.md).
In short:

- No secrets in the repository, ever. Examples use placeholders.
- HEMB is glue: it installs, connects and checks other programs and never re-implements what they do. New software
  is a new component folder, not new Go code.
- No new outside Go modules without asking first.
- Every step is idempotent: check first, change only what differs.
- These must pass:

```bash
gofmt -l .            # must print nothing
go vet ./...
golangci-lint run
go test ./...
```

After changing a component's `requires`, `provides` or support data, regenerate the docs in the same change:
`go test ./catalog -run TestResourcesDoc -update` and `go test ./catalog -run TestSupportDoc -update`.

By sending a pull request you agree that your contribution is licensed under this repository's [license](LICENSE).
