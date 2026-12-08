# Contributing to Longarm

Thanks for your interest! Bug reports, ideas and pull requests are welcome.

## Before you start

- For anything bigger than a small fix, open an issue first so we can agree on
  the approach. The architecture is described in [docs/design.md](docs/design.md).
- Security issues: see [SECURITY.md](SECURITY.md), not the issue tracker.

## Development setup

- Go ≥ 1.27.3 (with the default `GOTOOLCHAIN=auto` an older Go downloads it).
- Node.js (20.19+ / 22.12+) for the web UI (`web/`; pnpm comes through
  `npx`, at the version of `web/package.json`'s `packageManager`).
- Optional: `buf` + `protoc-gen-go` + `protoc-gen-go-grpc` for `proto/`.

## Building

One command builds the whole system, the same on Windows, macOS and Linux,
in CI, in the releases and in the hub image:

```sh
go run ./build                         # the web UI, then every binary under cmd/ into bin/
go run ./build web                     # only the web UI (web/ -> internal/webui/dist)
go run ./build longarm longarm-hub     # these binaries (+ the web UI when one embeds it)
go run ./build -os linux -arch arm64   # cross-compiled, into bin/linux-arm64/
go run ./build -skip-web               # embed what internal/webui/dist holds
go run ./build -version 1.2.3 -o out   # a version linked in, another output directory
go run ./build -check-web              # build nothing: fail unless internal/webui/dist holds a real build
```

The binaries get the releases' flags (`.goreleaser.yaml`: `CGO_ENABLED=0`,
`-trimpath`, `-s -w`, the tray with `-tags production`) and the same
link-time settings from `LONGARM_UPDATE_PUBKEY`, `LONGARM_DEFAULT_HUB`,
`LONGARM_DEFAULT_HUB_CA` and `LONGARM_REPO_URL`. Windows-only commands
(`longarm-tray`, `longarm-update`, `longarm-msihelper`) are built by default
for Windows only; name `longarm-tray` to build the native macOS / Linux tray
(cgo, see docs/usage.md). Every step is printed with its command; a failing
one stops the build and is named. A web build must leave a real one in
`internal/webui/dist`: a non-empty `index.html` whose local files
(`/assets/...`) are all there - else it fails, as does `-check-web`.

GoReleaser (`packaging/build.sh`, `packaging/build.ps1`) doesn't build the
web UI: its before hook only runs `go run ./build -check-web`, so run
`go run ./build web` before a local snapshot. In CI the UI is built by a job
without secrets and handed to the jobs that sign (docs/ci-cd.md).

The built web UI is not committed: `internal/webui/dist` holds only a
placeholder page (go:embed needs a file there), so `go build ./...`,
`go vet ./...` and `go test ./...` work without node - the hub and the tray
then serve that placeholder; tests that need the real UI build it first in
CI (`go run ./build web`) or skip.

## Testing

```sh
go test ./...                     # unit + end-to-end tests (a few minutes)
go vet ./...
```

The end-to-end tests in `e2e/` start real hubs, workers and clients on
loopback; they need no root or administrator rights. Tests that install
services or MSIs, change firewall rules, use a live tailnet or a browser are
opt-in (`LONGARM_SERVICE_TEST=1`, `LONGARM_MSI_TEST=1`,
`LONGARM_PLAYWRIGHT=1`, … - see the test files) and never run in CI.

Overrides that must never work in a shipped binary sit behind the
`testhooks` build tag: the e2e harness builds the `longarmd` it starts with
`-tags testhooks`, releases and `go build` don't (so far
`LONGARM_TEST_MEM_MAX_GB`, a simulated Hyper-V Dynamic Memory ceiling).
Prebuilt binaries for `LONGARM_E2E_BIN_DIR` need the tag too.

After changing:

- `proto/`: `buf generate` and commit the generated code;
- `web/`: `cd web && pnpm test`; `go run ./build web` to see it in the hub
  and the tray (the build is not committed).

## Pull requests

- Keep changes focused; add tests (an end-to-end test for user-visible
  behaviour) and update [docs/usage.md](docs/usage.md) or the README.
- CI must pass: gofmt, `go vet`, cross-compilation for
  windows/linux/darwin × amd64/arm64, shellcheck, actionlint, the tests on
  Linux, Windows and macOS, and `scripts/privacy-check.sh`.
- Don't put real hostnames, IP addresses, user names or keys in code, tests or
  docs: use `example.com`, RFC 5737 addresses (`192.0.2.x`, `198.51.100.x`,
  `203.0.113.x`), `100.64.0.x` for tailnet addresses and names like
  `worker-1` / `alice`.
- By contributing you agree that your contribution is licensed under the
  [MIT License](LICENSE).
