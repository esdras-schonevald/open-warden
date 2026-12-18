#!/usr/bin/env bash
# Create a local zypper repository for the built RPM.
#
# Usage: packaging/local-repo.sh [version] [repo-dir]
# Then:
#   sudo zypper addrepo file://<repo-dir>/x86_64 warden-local
#   sudo zypper refresh
#   sudo zypper install warden
set -euo pipefail

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
VERSION="${1:-0.19.1}"
REPO="${2:-$ROOT/dist/repo}"
ARCH_DIR="$REPO/x86_64"
RPM="$ROOT/dist/warden-${VERSION}-0.x86_64.rpm"

if [ ! -f "$RPM" ]; then
  echo "missing $RPM; run packaging/build-rpm.sh $VERSION first" >&2
  exit 1
fi
mkdir -p "$ARCH_DIR"
# Keep only the target RPM in the local repository so updates do not
# accumulate obsolete versions and stale repodata.
find "$ARCH_DIR" -maxdepth 1 -type f -name 'warden-*.rpm' ! -name "warden-${VERSION}-0.x86_64.rpm" -delete
rm -rf "$ARCH_DIR/repodata"
cp -f "$RPM" "$ARCH_DIR/"

if command -v createrepo_c >/dev/null 2>&1; then
  createrepo_c "$ARCH_DIR"
else
  if ! command -v docker >/dev/null 2>&1; then
    echo "install createrepo_c (sudo zypper install createrepo_c) or docker" >&2
    exit 1
  fi
  echo "==> generating repodata in a Tumbleweed container"
  docker run --rm -v "$ARCH_DIR:/repo" opensuse/tumbleweed bash -lc \
    'zypper -n install createrepo_c >/dev/null && createrepo_c /repo'
  # Keep the generated files owned by the caller when possible.
  docker run --rm -v "$ARCH_DIR:/repo" --entrypoint /bin/chown \
    opensuse/tumbleweed -R "$(id -u):$(id -g)" /repo
fi

cat > "$REPO/warden-local.repo" <<EOF
[warden-local]
name=Warden local
enabled=1
autorefresh=1
baseurl=file://$ARCH_DIR
type=rpm-md
gpgcheck=0
EOF

cat <<EOF
Local repository ready: $ARCH_DIR

  sudo cp $REPO/warden-local.repo /etc/zypp/repos.d/
  sudo zypper refresh
  sudo zypper install warden
  warden tui -m deepseek-flash --budget 2.00

The RPM is unsigned; the repo sets gpgcheck=0. For a public, signed
repository use packaging/obs (OBS signs the package).
EOF
