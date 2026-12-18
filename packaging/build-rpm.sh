#!/usr/bin/env bash
# Build the openSUSE RPM for warden from prebuilt binary + bundled engine.
# Usage: packaging/build-rpm.sh [version] [engine-version]
set -euo pipefail

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
VERSION="${1:-$(git -C "$ROOT" describe --tags --always 2>/dev/null || echo dev)}"
VERSION="${VERSION#v}"
ENGINE_VERSION="${2:-2.5.1}"
ARCH="x86_64"
ENGINE_ARCH="x64"
TMP="${TMPDIR:-/tmp}/warden-rpm"
DIST="$ROOT/dist"
TOPDIR="$TMP/rpmbuild"

rm -rf "$TMP"
mkdir -p "$TOPDIR"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS} "$DIST"

echo "==> building open-warden $VERSION"
CGO_ENABLED=0 go -C "$ROOT" build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o "$TOPDIR/SOURCES/open-warden" ./cmd/open-warden

ENGINE_TGZ="$TMP/cli-linux-${ENGINE_ARCH}-${ENGINE_VERSION}.tgz"
echo "==> downloading engine $ENGINE_VERSION"
curl -fsSL "https://registry.npmjs.org/@opencode/cli-linux-${ENGINE_ARCH}/-/cli-linux-${ENGINE_ARCH}-${ENGINE_VERSION}.tgz" -o "$ENGINE_TGZ"
tar xzf "$ENGINE_TGZ" -C "$TMP" package/bin/opencode
cp "$TMP/package/bin/opencode" "$TOPDIR/SOURCES/opencode"
chmod 0755 "$TOPDIR/SOURCES/opencode"

cp "$ROOT/packaging/rpm/warden.spec" "$TOPDIR/SPECS/warden.spec"
cp "$ROOT/packaging/rpm/warden-wrapper.sh" "$TOPDIR/SOURCES/warden-wrapper.sh"
cp "$ROOT/packaging/rpm/warden.desktop" "$TOPDIR/SOURCES/warden.desktop"
cp "$ROOT/packaging/rpm/warden.png" "$TOPDIR/SOURCES/warden.png"
cp "$ROOT/packaging/rpm/ENGINE-NOTICE" "$TOPDIR/SOURCES/ENGINE-NOTICE"
cp "$ROOT/README.md" "$TOPDIR/SOURCES/README.md"
cp "$ROOT/LICENSE" "$TOPDIR/SOURCES/LICENSE"

echo "==> rpmbuild"
rpmbuild -bb --define "_topdir $TOPDIR" --define "warden_version $VERSION" "$TOPDIR/SPECS/warden.spec"
rm -f "$DIST"/warden-*-0.x86_64.rpm
find "$TOPDIR/RPMS" -name '*.rpm' -exec cp -v {} "$DIST/" \;
echo "==> RPMs in $DIST"
ls -lh "$DIST"/warden-*.rpm
