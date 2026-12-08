# Longarm - notes for coding agents

Start with README.md (what Longarm is), CONTRIBUTING.md (setup, tests,
pull requests) and docs/design.md; docs/usage.md is the user reference.
Write code like the surrounding code: its comment density, naming and
idioms.

## Follow-ups: todo/

`todo/` holds known follow-ups that were left out of a change on purpose -
one file per area, one section per item (todo/README.md). Look there before
working on an area; delete an item in the pull request that finishes it;
add one when you leave something undone deliberately (not only in the
pull request description).

## The tray: no terminals people don't need

The tray is for people who never open a terminal. A tray action whose
result is a window of its own - the remote desktop viewer, a browser page,
an installer - starts without any terminal or console window
(`tray.RunWindowed`), and its failure comes back to the tray as a message
it shows, never as text in a console that flashes and closes. A terminal
opens only when the terminal is what the user asked for (attach, ssh).
New tray actions follow this; a test asserts which ones may open one
(internal/tray/tray_test.go).

## Releasing

Every merge to `main` publishes a dev build; release candidates and
releases come from tags. The `longarm-release` skill
(.claude/skills/longarm-release) and docs/ci-cd.md "Release channels" have
the details.

## Building

`go run ./build` builds everything - the web UI, then every binary under
`cmd/` into `bin/` - the same way locally and in CI (`go run ./build web`:
only the UI; `go run ./build longarm-hub`, `-os linux -arch arm64`,
`-skip-web`: CONTRIBUTING.md). The built web UI (`internal/webui/dist`) is
not committed: only its `placeholder.html` is, so `go build` / `go test`
work without node and serve that placeholder in its place.

## Generated files

- `proto/longarm/v1/*.pb.go`: `buf generate` after changing a `.proto`.

## Parallel work on Longarm workers

Independent parts of a change can run as Claude Code jobs on workers
(`longarm run <worker> --repo . -- claude -p ...` with an `--allowedTools`
allowlist): write the spec and any shared interfaces first and commit
them, give each job its own files, and have it finish with
`git bundle create <its worktree>/<name>.bundle <base>..HEAD` - a job
can't write outside its worktree. Fetch the bundle with `longarm get`,
merge, then build and test everything together.
