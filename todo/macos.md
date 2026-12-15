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

## The tray beside the LaunchDaemon

`longarmd service install` on darwin writes a LaunchDaemon
(`internal/platform/darwin/darwin.go`), outside the login session; the
remote desktop gets around that with the desktop agent
(`internal/desktopsvc/darwin.go`, a LaunchAgent). A macOS tray would start
the same way (a LaunchAgent or a login item) and talk to longarmd over its
local API; a user-session worker mode like Windows' `longarmd
session-mode` (`sessionmode_other.go` refuses on darwin) is not needed
for either.
