# todo: macOS workers and clients

## No tray on macOS

`cmd/longarm-tray` builds for darwin with cgo (`shell_wails.go`,
`internal/tray/os_darwin.go`), but no release ships it: `.goreleaser.yaml`
builds the tray for Windows only, `packaging/macos/build-pkg.sh` packages
only `longarm` and `longarmd`, and the hub's `install.sh` installs those two
(`internal/hub/install.go`). A Mac therefore has no menu-bar entry, unlike
docs/design.md §11.2 ("one package installs longarm, longarmd and
longarm-tray"). Missing: a darwin tray build on a macOS runner (cgo, Wails),
signed and notarized like the CLI binaries, in the pkg as an app bundle with
a LaunchAgent (or a login item) that starts it at login.

## longarmd as a LaunchAgent

`longarmd service install` on darwin writes a LaunchDaemon
(`internal/platform/darwin/darwin.go`): it runs outside the login session,
so it can't capture the screen (`longarm desktop`: todo/remote-desktop.md)
and a tray couldn't talk to a desktop it can't see. A user-session mode
like Windows' `longarmd session-mode` (`sessionmode_other.go` refuses on
darwin) would write a LaunchAgent in `~/Library/LaunchAgents` instead.
