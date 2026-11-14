# Working on HEMB

- **No secrets in the repo, ever:** API keys, passwords, tokens, restic passwords, share credentials, pairing keys.
  They belong only on the machines (`/etc/hemb/`, HA's own storage). Examples use placeholders.
- `manager/` is Go with **no outside modules** (standard library only). Keep it that way: it keeps builds
  reproducible for every target and the binary small. `gofmt`, `go vet` and `go test ./...` must pass.
- Everything `hemb deploy` does must be **idempotent**: check first, change only what differs.
- New user-facing behaviour gets a test. The Home Assistant entity ids are an interface (the HA package and
  people's dashboards use them): change them only deliberately, and update `ha_test.go` and `hemb.yaml` together.
- Builds must keep running on the oldest target: `GOAMD64=v1` (Core 2 Duo) and ARMv7.
- On the owner's machines, never run recursive find/search over whole drives; list specific folders one level at a time.
