%global _binary_payload w22.xzdio
%{!?warden_version: %global warden_version 0.23.0}
Name:           warden
Version:        %{warden_version}
Release:        0
Summary:        Guarded, budgeted coding-agent execution
License:        GPL-3.0-only
URL:            https://github.com/esdras-schonevald/open-warden
Source0:        open-warden
Source1:        opencode
Source2:        warden-wrapper.sh
Source3:        README.md
Source4:        LICENSE
Source5:        warden.desktop
Source6:        warden.png
Source7:        ENGINE-NOTICE
BuildArch:      x86_64
Requires:       git
Requires:       ripgrep
Requires:       curl
Requires:       ca-certificates
Requires:       bash
Requires:       openssh-clients
AutoReqProv:    yes

%description
open-warden runs guarded, budgeted coding agents on top of an embedded
inference engine. It adds proactive rate limiting, per-run cost ceilings,
fallback routing, subagent policy, an interactive TUI and token-economy
compaction. The engine is bundled and kept as an internal implementation detail.

%prep
# Binary payload assembled by packaging/build-rpm.sh.

%build
# Nothing to build.

%install
install -Dm0755 %{SOURCE0} %{buildroot}%{_libexecdir}/warden/open-warden
install -Dm0755 %{SOURCE2} %{buildroot}%{_bindir}/warden
install -Dm0755 %{SOURCE1} %{buildroot}%{_libexecdir}/warden/opencode
install -Dm0644 %{SOURCE5} %{buildroot}%{_datadir}/applications/warden.desktop
install -Dm0644 %{SOURCE6} %{buildroot}%{_datadir}/icons/hicolor/256x256/apps/warden.png
install -Dm0644 %{SOURCE3} %{buildroot}%{_docdir}/%{name}/README.md
install -Dm0644 %{SOURCE4} %{buildroot}%{_docdir}/%{name}/LICENSE
install -Dm0644 %{SOURCE7} %{buildroot}%{_docdir}/%{name}/ENGINE-NOTICE

%files
%{_bindir}/warden
%{_libexecdir}/warden/open-warden
%{_libexecdir}/warden/opencode
%{_datadir}/applications/warden.desktop
%{_datadir}/icons/hicolor/256x256/apps/warden.png
%doc %{_docdir}/%{name}/README.md
%doc %{_docdir}/%{name}/ENGINE-NOTICE
%license %{_docdir}/%{name}/LICENSE
