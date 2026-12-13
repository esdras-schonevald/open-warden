# OBS / zypper

This directory contains the OBS package recipe for `warden` (openSUSE). It
repackages the portable `Warden-<version>-x86_64.tar.gz` release asset, so the
OBS build needs no Go toolchain or network beyond the source service.

## Publish to a home: project

Prerequisites: an openSUSE Build Service account and `osc` configured.

```bash
# Replace <user> with your OBS username.
osc checkout home:<user>
cd home:<user>
osc mkpac warden
cp /path/to/open-warden/packaging/obs/{warden.spec,_service} warden/
cp /path/to/open-warden/packaging/rpm/{warden-wrapper.sh,warden.desktop,warden.png,ENGINE-NOTICE} warden/
cd warden
osc add ./*
osc commit -m "warden 0.13.4"
```

Add `openSUSE_Tumbleweed` (and any other target) to the package repositories in
the OBS web UI, wait for the build, then:

```bash
sudo zypper addrepo https://download.opensuse.org/repositories/home:/<user>/openSUSE_Tumbleweed/home:<user>.repo
sudo zypper refresh
sudo zypper install warden
warden tui -m deepseek-flash --budget 2.00
```

OBS signs the RPM; no `--no-gpg-checks` is needed.

## Local RPM (without OBS)

The GitHub release also carries an unsigned RPM built from the same payload:

```bash
curl -LO https://github.com/esdras-schonevald/open-warden/releases/download/v0.13.4/warden-0.13.4-0.x86_64.rpm
sudo zypper --no-gpg-checks install ./warden-0.13.4-0.x86_64.rpm
warden tui -m deepseek-flash --budget 2.00
```

The `--no-gpg-checks` flag is only needed because this locally built RPM is not
signed; OBS packages are signed.

## Notes

- The package installs `/usr/bin/warden` (wrapper),
  `/usr/libexec/warden/open-warden` and `/usr/libexec/warden/opencode`
  (bundled engine), desktop file and icon.
- The wrapper isolates the engine session DB under
  `${XDG_DATA_HOME:-$HOME/.local/share}/warden/engine/opencode.db`.
- `ExclusiveArch: x86_64` for now; the engine also publishes an arm64 artifact
  and can be added later with `%ifarch`.
