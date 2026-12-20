# Packaging

## AppImage (Phase A)

Build a self-contained AppImage plus a portable tarball:

```bash
./packaging/build-appimage.sh 0.24.0 2.5.1
```

Artifacts:

```
dist/Warden-0.24.0-x86_64.AppImage
dist/Warden-0.24.0-x86_64.tar.gz
```

The script downloads the pinned engine tarball and `appimagetool`/its runtime
(on demand), builds the Go binary, and sets up:

```
/usr/libexec/warden/open-warden   (inside the AppDir)
/usr/lib/warden/opencode          (bundled engine)
AppRun                            (PATH + isolated engine DB)
```

Install for the current user:

```bash
chmod +x dist/Warden-0.24.0-x86_64.AppImage
mkdir -p ~/.local/bin
mv dist/Warden-0.24.0-x86_64.AppImage ~/.local/bin/warden
warden tui -m deepseek-flash --budget 2.00
```

The AppRun sets `OPENCODE_DB` to
`${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db` when the caller
does not provide one, keeping the engine session database separate from a
standalone engine install. The tarball has no FUSE dependency:

```bash
tar xzf dist/Warden-0.24.0-x86_64.tar.gz
./Warden-0.24.0-x86_64/bin/warden tui -m deepseek-flash
```

The release workflow builds and attaches both artifacts to the GitHub release.
`APPIMAGETOOL` and `APPIMAGE_EXTRACT_AND_RUN=1` are supported for restricted
build environments.

## RPM / zypper (Phase B)

`packaging/build-rpm.sh` builds an openSUSE RPM from a prebuilt Go binary and
the pinned engine:

```bash
./packaging/build-rpm.sh 0.24.0 2.5.1
# dist/warden-0.24.0-0.x86_64.rpm
```

The RPM installs `/usr/bin/warden` (wrapper), `/usr/libexec/warden/open-warden`
and `/usr/libexec/warden/opencode`, with the same isolated engine DB as the
AppImage. It is tested in a Tumbleweed container:

```bash
sudo zypper --no-gpg-checks install ./warden-0.24.0-0.x86_64.rpm
```

Or create a local `zypper` repository (no sudo needed to build it) and install
by name:

```bash
./packaging/local-repo.sh 0.24.0
sudo cp dist/repo/warden-local.repo /etc/zypp/repos.d/
sudo zypper refresh
sudo zypper install warden
```

The generated repo sets `gpgcheck=0` because the locally built RPM is unsigned.
The local repo and build scripts keep only the target version, pruning older
RPM/AppImage/tarball artifacts from `dist/` and `dist/repo/x86_64`.
Verified in a Tumbleweed container with `zypper install warden`.

For `sudo zypper install warden` by name, publish the OBS package described in
[`obs/README.md`](obs/README.md). The OBS recipe repackages the portable
tarball and does not need a Go toolchain in the build worker.
