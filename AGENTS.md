# Working on HEMB

- **No secrets in the repo, ever:** API keys, passwords, tokens, restic passwords, share credentials, pairing keys.
  They belong only on the machines (`/etc/hemb/`, HA's own storage). Examples use placeholders.
- HEMB is glue: it installs, connects and checks other software. Never re-implement a feature another program
  already has; add a component instead. See docs/design.md.
- Knowledge goes in `catalog/components/` (data), not in Go. New software = a new component folder
  (docs/writing-components.md); new Go code only for a new verb or probe that many components need.
- The engine is Go with **as few outside modules as possible**: the standard library, plus only the small,
  pure-Go, well-maintained modules listed here, each replacing a parser or protocol HEMB would otherwise write by
  hand. `go.sum` pins them, so builds stay reproducible for every target. Ask the owner before adding another.
  - `go.yaml.in/yaml/v3`: reading compose files and Home Assistant's `configuration.yaml` (HEMB never rewrites them)
  - `github.com/coder/websocket`: Home Assistant's websocket API
  - `github.com/miekg/dns`: mDNS messages in device discovery
- Outside modules must build with the Go version in `go.mod` and with CGO off, on every CI target.
- `gofmt`, `go vet` and `go test ./...` must pass; `go test ./catalog` validates every manifest.
- Every step must be **idempotent**: check first, change only what differs; "already configured" is success.
- Anything that can't be automated is a `manual` step with exact instructions and the settings page to open.
- Builds must keep running on the oldest target: `GOAMD64=v1` (Core 2 Duo) and ARMv7.
- On the owner's machines, never run recursive find/search over whole drives; list specific folders one level at a time.
