#!/usr/bin/env bash
# macos-tray-app.sh <outdir> <version>
# Builds the tray as Longarm.app for darwin amd64 and arm64 into
# <outdir>/tray-<arch>/Longarm.app, unsigned: macos-sign.sh signs it (with
# TRAY_APPS=<outdir>) and packaging/macos/build-pkg.sh installs it into
# /Applications. The tray's WebView shell needs cgo (Cocoa, WKWebView), so
# this runs on a Mac: release.yml's build-macos-tray (no secrets), macos-pkg.yml.
# Env: LONGARM_DEFAULT_HUB, _CA, LONGARM_REPO_URL, LONGARM_MULTI_HUB,
# LONGARM_UPDATE_PUBKEY - the same -X values as .goreleaser.yaml's tray.
# internal/webui/dist holds the built web UI (the placeholder otherwise).
# Runs with macOS's bash 3.2.
set -euo pipefail
[[ $# -eq 2 ]] || {
	echo "usage: macos-tray-app.sh <outdir> <version>" >&2
	exit 2
}
out=$1 v=$2
repo=$(cd "$(dirname "$0")/../.." && pwd)
command -v clang >/dev/null || {
	echo "macos-tray-app.sh: needs a Mac with the Xcode command line tools" >&2
	exit 1
}
# CFBundleVersion: numbers only (0.1.47-rc.2 -> 0.1.47)
short=${v%%-*}
ld="-s -w -X longarm/internal/version.Version=$v"
ld+=" -X longarm/internal/version.DefaultHub=${LONGARM_DEFAULT_HUB:-}"
ld+=" -X longarm/internal/version.DefaultHubCA=${LONGARM_DEFAULT_HUB_CA:-}"
ld+=" -X longarm/internal/version.RepoURL=${LONGARM_REPO_URL:-}"
ld+=" -X longarm/internal/version.MultiHub=${LONGARM_MULTI_HUB:-}"
ld+=" -X longarm/internal/update.PublicKey=${LONGARM_UPDATE_PUBKEY:-}"
# 11.0: what Go's own linker targets (a higher one only warns about every
# object); the app still says LSMinimumSystemVersion 12.0
export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=11.0
for a in amd64 arm64; do
	case $a in
	amd64) cc="clang -arch x86_64" ;;
	arm64) cc="clang -arch arm64" ;;
	esac
	app=$out/tray-$a/Longarm.app
	rm -rf "$app"
	# no Contents/Resources: an empty one is sealed by the signature but not
	# carried by the installer (the installed app then fails verification)
	mkdir -p "$app/Contents/MacOS"
	(cd "$repo" && GOOS=darwin GOARCH=$a CC=$cc go build -tags production -trimpath \
		-ldflags "$ld" -o "$app/Contents/MacOS/longarm-tray" ./cmd/longarm-tray)
	sed -e "s/@VERSION@/$short/g" "$repo/packaging/macos/Info.plist" >"$app/Contents/Info.plist"
	plutil -lint "$app/Contents/Info.plist" >/dev/null
	lipo -archs "$app/Contents/MacOS/longarm-tray"
	echo "built $app"
done
