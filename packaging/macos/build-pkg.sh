#!/bin/sh
# Build the macOS installer for one architecture: longarm-darwin-<arch>.pkg,
# a flat distribution package that installs longarm and longarmd into
# /usr/local/bin (scripts/postinstall: firewall, optional unattended join,
# restart of an installed LaunchDaemon).
#
#   VERSION=1.2.3 ARCH=arm64 BINDIR=dir-with-longarm-and-longarmd OUT=longarm-darwin-arm64.pkg \
#   [APP=path/to/Longarm.app] \
#   [PKG_IDENTITY="Developer ID Installer: Your Name (TEAMID)" [KEYCHAIN=path]] \
#   sh packaging/macos/build-pkg.sh
#
# The binaries in BINDIR are packaged as they are: sign them first (Developer
# ID Application, hardened runtime, secure timestamp). The release does that,
# and notarizes and staples the package: .github/scripts/macos-sign.sh. Without
# PKG_IDENTITY the package is unsigned (MDM-managed Macs refuse it).
# Needs a Mac (pkgbuild, productbuild).
set -eu
# the payload's modes are installed as they are (also on /usr/local/bin):
# never inherit a caller's umask 077
umask 022
here=$(cd "$(dirname "$0")" && pwd)
: "${VERSION:?set VERSION}" "${ARCH:?set ARCH (amd64 or arm64)}" "${BINDIR:?set BINDIR}" "${OUT:?set OUT}"
case $ARCH in
amd64) host=x86_64 ;;
arm64) host=arm64 ;;
*)
	echo "build-pkg.sh: ARCH must be amd64 or arm64" >&2
	exit 2
	;;
esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
root="$work/root"
mkdir -p "$root/usr/local/bin" "$root/usr/local/share/longarm"
chmod 0755 "$root" "$root/usr" "$root/usr/local" "$root/usr/local/bin" "$root/usr/local/share" "$root/usr/local/share/longarm"
for b in longarm longarmd; do
	cp "$BINDIR/$b" "$root/usr/local/bin/$b"
	chmod 0755 "$root/usr/local/bin/$b"
done
cp "$here/com.longarm.longarmd.plist.example" "$root/usr/local/share/longarm/"
chmod 0644 "$root/usr/local/share/longarm/com.longarm.longarmd.plist.example"
# the license and the third-party notices (internal/notices)
cp "$here/../../LICENSE" "$root/usr/local/share/longarm/LICENSE"
cp "$here/../../internal/notices/THIRD_PARTY_NOTICES.txt" "$root/usr/local/share/longarm/THIRD_PARTY_NOTICES.txt"
chmod 0644 "$root/usr/local/share/longarm/LICENSE" "$root/usr/local/share/longarm/THIRD_PARTY_NOTICES.txt"
mkdir -p "$work/scripts"
cp "$here/scripts/postinstall" "$work/scripts/postinstall"
chmod 0755 "$work/scripts/postinstall"
# root:wheel, whoever builds it
pkgbuild --root "$root" --identifier com.longarm.pkg --version "$VERSION" \
	--ownership recommended --scripts "$work/scripts" --install-location / \
	"$work/longarm-component.pkg"
# APP (optional): the tray, Longarm.app (built and signed by
# .github/scripts/macos-tray-app.sh, macos-sign.sh) - a component of its
# own installed at /Applications, so the payload never describes
# /Applications itself (root:admin; --ownership would make it root:wheel);
# com.longarm.pkg's postinstall starts it at login
trayref='' traypkg=''
if [ -n "${APP:-}" ]; then
	mkdir "$work/approot"
	ditto "$APP" "$work/approot/Longarm.app"
	# not relocatable: the installer would otherwise update a copy of
	# com.longarm.tray it finds elsewhere on the disk instead
	pkgbuild --analyze --root "$work/approot" "$work/component.plist" >/dev/null
	i=0
	while /usr/libexec/PlistBuddy -c "Print :$i" "$work/component.plist" >/dev/null 2>&1; do
		/usr/libexec/PlistBuddy -c "Delete :$i:BundleIsRelocatable" "$work/component.plist" >/dev/null 2>&1 || true
		/usr/libexec/PlistBuddy -c "Add :$i:BundleIsRelocatable bool false" "$work/component.plist"
		i=$((i + 1))
	done
	pkgbuild --root "$work/approot" --component-plist "$work/component.plist" \
		--identifier com.longarm.tray.pkg --version "$VERSION" \
		--ownership recommended --install-location /Applications \
		"$work/longarm-tray.pkg"
	trayref='    <pkg-ref id="com.longarm.tray.pkg" />'
	traypkg="  <pkg-ref id=\"com.longarm.tray.pkg\" version=\"$VERSION\" onConclusion=\"none\">longarm-tray.pkg</pkg-ref>"
fi
sed -e "s/@VERSION@/$VERSION/g" -e "s/@HOSTARCH@/$host/g" \
	-e "s|^@TRAYREF@\$|$trayref|" -e "s|^@TRAYPKG@\$|$traypkg|" \
	"$here/distribution.xml" >"$work/distribution.xml"
set -- --distribution "$work/distribution.xml" --package-path "$work"
if [ -n "${PKG_IDENTITY:-}" ]; then
	set -- "$@" --sign "$PKG_IDENTITY" --timestamp
	if [ -n "${KEYCHAIN:-}" ]; then set -- "$@" --keychain "$KEYCHAIN"; fi
fi
productbuild "$@" "$OUT"
if [ -z "${PKG_IDENTITY:-}" ]; then
	echo "build-pkg.sh: $OUT is NOT signed (no PKG_IDENTITY)" >&2
fi
echo "built $OUT"
