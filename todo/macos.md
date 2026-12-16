# todo: macOS workers and clients

The pkg installs the tray as `/Applications/Longarm.app` (built on the
release's macOS runner: `.github/scripts/macos-tray-app.sh`, signed by
`macos-sign.sh`) and starts it at login (`/Library/LaunchAgents/com.longarm.tray.plist`,
postinstall). Left:

## Longarm.app does not update itself

Self-update (`internal/update/apply.go`) swaps `longarm-tray` only next to
longarmd; on a Mac the tray lives in the app bundle, so a self-updated
worker runs a newer longarm/longarmd than its tray until the next pkg. The
app has to be replaced whole (its signature covers the bundle), e.g. by
installing the release's pkg (`installer -pkg`, root: longarmd as a
LaunchDaemon could), and the tray's "Update to" banner is Windows-only
(`cmd/longarm-tray/update.go`).

## install.sh installs no tray

The hub's `install.sh` (`internal/hub/install.go`) downloads the bare
`longarm`/`longarmd` on darwin; only the pkg has Longarm.app. As root it could
install the pkg instead (also the right way for the firewall exception and
the desktop agent).

## Icons

The app has no `.icns` (Finder and System Settings show a generic icon) and
the menu bar icon is the coloured `tray.IconPNG`, not a template image that
follows a light or dark menu bar.

## No uninstall

Nothing removes `/Applications/Longarm.app`, the LaunchAgents
(`com.longarm.tray`, `com.longarm.desktop-agent`) or the LaunchDaemon on a
Mac (todo/install-scripts.md: uninstall.sh for Linux/macOS).

## The tray ignores SIGTERM on macOS

On a real Mac the tray (Longarm.app) kept running for over 10 s after
launchd's bootout and pkill's SIGTERM, though it calls `app.Quit()` when
its context ends on SIGTERM (`cmd/longarm-tray/main.go`,
`shell_wails.go`): likely Wails' Quit called off the main thread does not
end the Cocoa run loop. postinstall kills it after 5 s; a clean quit
(dispatch Quit to the main thread) would let it save what it keeps.
