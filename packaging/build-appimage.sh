#!/usr/bin/env bash
# Build a self-contained AppImage (and a portable tarball fallback) for Warden.
#
# Usage: packaging/build-appimage.sh [version] [engine-version]
#   version         default: git describe --tags --always (leading v removed)
#   engine-version  default: 2.5.1
#
# Requirements: go, curl, tar, mksquashfs (squashfs-tools); appimagetool is
# downloaded on demand. Set APPIMAGETOOL=/path/to/appimagetool to override.
set -euo pipefail

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
VERSION="${1:-$(git -C "$ROOT" describe --tags --always 2>/dev/null || echo dev)}"
VERSION="${VERSION#v}"
ENGINE_VERSION="${2:-2.5.1}"
ARCH="x86_64"
ENGINE_ARCH="x64"
TMP="${TMPDIR:-/tmp}/warden-appimage"
DIST="$ROOT/dist"
APPDIR="$TMP/Warden.AppDir"
OUT="$DIST/Warden-${VERSION}-${ARCH}.AppImage"
TARBALL="$DIST/Warden-${VERSION}-${ARCH}.tar.gz"

mkdir -p "$TMP" "$DIST"
rm -rf "$APPDIR"
mkdir -p "$APPDIR/usr/libexec/warden" "$APPDIR/usr/lib/warden"

echo "==> building warden $VERSION"
CGO_ENABLED=0 go -C "$ROOT" build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o "$APPDIR/usr/libexec/warden/open-warden" ./cmd/open-warden

ENGINE_TGZ="$TMP/cli-linux-${ENGINE_ARCH}-${ENGINE_VERSION}.tgz"
if [ ! -f "$ENGINE_TGZ" ]; then
  echo "==> downloading engine $ENGINE_VERSION"
  curl -fsSL "https://registry.npmjs.org/@opencode/cli-linux-${ENGINE_ARCH}/-/cli-linux-${ENGINE_ARCH}-${ENGINE_VERSION}.tgz" -o "$ENGINE_TGZ"
fi
tar xzf "$ENGINE_TGZ" -C "$TMP" package/bin/opencode
cp "$TMP/package/bin/opencode" "$APPDIR/usr/lib/warden/opencode"
chmod 0755 "$APPDIR/usr/lib/warden/opencode"

cp "$ROOT/packaging/appimage/AppRun" "$APPDIR/AppRun"
chmod 0755 "$APPDIR/AppRun"
cp "$ROOT/packaging/appimage/warden.desktop" "$APPDIR/warden.desktop"
cp "$ROOT/packaging/appimage/warden.png" "$APPDIR/warden.png"
cp "$ROOT/README.md" "$APPDIR/README.md"
cp "$ROOT/LICENSE" "$APPDIR/LICENSE"

# Portable tarball fallback (works without FUSE).
STAGE="$TMP/Warden-${VERSION}-${ARCH}"
rm -rf "$STAGE"
mkdir -p "$STAGE/bin" "$STAGE/libexec/warden"
cp "$APPDIR/usr/libexec/warden/open-warden" "$STAGE/libexec/warden/open-warden"
cp "$APPDIR/usr/lib/warden/opencode" "$STAGE/libexec/warden/opencode"
cp "$ROOT/README.md" "$STAGE/README.md"
cp "$ROOT/LICENSE" "$STAGE/LICENSE"
cat > "$STAGE/bin/warden" <<'WRAP'
#!/bin/sh
HERE="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
PATH="$HERE/libexec/warden:$PATH"
export PATH
if [ -z "${OPENCODE_DB:-}" ]; then
  OPENCODE_DB="${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db"
  export OPENCODE_DB
  mkdir -p "$(dirname "$OPENCODE_DB")" 2>/dev/null || true
fi
exec "$HERE/libexec/warden/open-warden" "$@"
WRAP
chmod 0755 "$STAGE/bin/warden"
tar -C "$TMP" -czf "$TARBALL" "Warden-${VERSION}-${ARCH}"
echo "==> tarball: $TARBALL"

APPIMAGETOOL="${APPIMAGETOOL:-$TMP/appimagetool-${ARCH}.AppImage}"
if [ ! -x "$APPIMAGETOOL" ]; then
  echo "==> downloading appimagetool"
  curl -fsSL "https://github.com/AppImage/appimagetool/releases/download/continuous/appimagetool-${ARCH}.AppImage" -o "$APPIMAGETOOL"
  chmod +x "$APPIMAGETOOL"
fi
RUNTIME="$TMP/runtime-${ARCH}"
if [ ! -f "$RUNTIME" ]; then
  echo "==> downloading AppImage runtime"
  curl -fsSL "https://github.com/AppImage/type2-runtime/releases/download/continuous/runtime-${ARCH}" -o "$RUNTIME"
fi
echo "==> building AppImage"
APPIMAGE_EXTRACT_AND_RUN=1 "$APPIMAGETOOL" -n --no-check-permissions --runtime-file "$RUNTIME" "$APPDIR" "$OUT"
chmod +x "$OUT"
# Keep only the newly built portable artifacts in dist/.
find "$DIST" -maxdepth 1 -type f \( -name "Warden-*-${ARCH}.AppImage" -o -name "Warden-*-${ARCH}.tar.gz" \) \
  ! -name "$(basename "$OUT")" ! -name "$(basename "$TARBALL")" -delete
echo "==> AppImage: $OUT ($(du -h "$OUT" | cut -f1))"
