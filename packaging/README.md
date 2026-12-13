# Packaging

## AppImage (Phase A)

Build a self-contained AppImage plus a portable tarball:

```bash
./packaging/build-appimage.sh 0.13.3 2.5.1
```

Artifacts:

```
dist/Warden-0.13.3-x86_64.AppImage
dist/Warden-0.13.3-x86_64.tar.gz
```

The script downloads the pinned engine tarball and `appimagetool`/its runtime
(on demand), builds the Go binary, and sets up:

```
/usr/bin/open-warden              (inside the AppDir)
/usr/lib/warden/opencode          (bundled engine)
AppRun                            (PATH + isolated engine DB)
```

Install for the current user:

```bash
chmod +x dist/Warden-0.13.3-x86_64.AppImage
mkdir -p ~/.local/bin
mv dist/Warden-0.13.3-x86_64.AppImage ~/.local/bin/warden
warden tui -m deepseek-flash --budget 2.00
```

The AppRun sets `OPENCODE_DB` to
`${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db` when the caller
does not provide one, keeping the engine session database separate from a
standalone engine install. The tarball has no FUSE dependency:

```bash
tar xzf dist/Warden-0.13.3-x86_64.tar.gz
./Warden-0.13.3-x86_64/bin/warden tui -m deepseek-flash
```

The release workflow builds and attaches both artifacts to the GitHub release.
`APPIMAGETOOL` and `APPIMAGE_EXTRACT_AND_RUN=1` are supported for restricted
build environments.

## RPM / zypper (Phase B)

Next phase: an openSUSE RPM with the engine at `/usr/libexec/warden`, a
`/usr/bin/warden` wrapper and an OBS `home:` repository so that
`sudo zypper install warden` works after a one-time `zypper addrepo`. The RPM
payload is the same AppDir content; Go modules must be vendored for the OBS
build.
