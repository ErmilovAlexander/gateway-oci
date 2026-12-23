Name:           oci-package-gateway
Version:        %{gateway_version}
Release:        %{gateway_release}
Summary:        Native APT and DNF gateway for OCI registries
License:        Apache-2.0
Requires:       ca-certificates
Requires:       gnupg2
Requires:       systemd
Source0:        gateway
Source1:        ocipkg
Source2:        config.example.yaml
Source3:        LICENSE
Source4:        auto-index.example.yaml
Source5:        ocipkg-gateway.service
Source6:        ocipkg.sysusers
Source7:        ocipkg.tmpfiles
Source8:        80-ocipkg-gateway.preset
Source9:        gateway.env.example
Source10:       ocipkg-harbor.list.example
Source11:       ocipkg-harbor.repo.example

# Preserve the exact bytes of the binaries that GitHub uploads separately.
%global __os_install_post %{nil}
%global _build_id_links none

%description
Gateway serves signed package indexes and fetches RPM and DEB files
on demand from an OCI registry. The ocipkg command publishes packages
with metadata or prepared repository snapshots.

%install
install -Dm755 %{SOURCE0} %{buildroot}%{_bindir}/gateway
install -Dm755 %{SOURCE1} %{buildroot}%{_bindir}/ocipkg
install -Dm644 %{SOURCE2} %{buildroot}%{_docdir}/%{name}/config.example.yaml
install -Dm644 %{SOURCE3} %{buildroot}%{_licensedir}/%{name}/LICENSE
install -Dm644 %{SOURCE4} %{buildroot}%{_docdir}/%{name}/auto-index.example.yaml
install -Dm644 %{SOURCE4} %{buildroot}%{_sysconfdir}/ocipkg/auto-index.example.yaml
install -Dm644 %{SOURCE2} %{buildroot}%{_sysconfdir}/ocipkg/snapshot.example.yaml
install -Dm644 %{SOURCE9} %{buildroot}%{_sysconfdir}/ocipkg/gateway.env.example
install -Dm644 %{SOURCE10} %{buildroot}%{_sysconfdir}/ocipkg/ocipkg-harbor.list.example
install -Dm644 %{SOURCE11} %{buildroot}%{_sysconfdir}/ocipkg/ocipkg-harbor.repo.example
install -Dm644 %{SOURCE5} %{buildroot}%{_prefix}/lib/systemd/system/ocipkg-gateway.service
install -Dm644 %{SOURCE6} %{buildroot}%{_prefix}/lib/sysusers.d/ocipkg.conf
install -Dm644 %{SOURCE7} %{buildroot}%{_prefix}/lib/tmpfiles.d/ocipkg.conf
install -Dm644 %{SOURCE8} %{buildroot}%{_prefix}/lib/systemd/system-preset/80-ocipkg-gateway.preset
install -d %{buildroot}%{_localstatedir}/lib/rpm-state/%{name}

%post
systemd-sysusers %{_prefix}/lib/sysusers.d/ocipkg.conf || exit 1
systemd-tmpfiles --create %{_prefix}/lib/tmpfiles.d/ocipkg.conf || exit 1

unit=ocipkg-gateway.service
preset_applied=%{_localstatedir}/lib/rpm-state/%{name}/preset-applied
if [ ! -e "$preset_applied" ]; then
    if systemctl --root=/ preset "$unit" >/dev/null; then
        touch "$preset_applied"
    fi
fi

if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || :
    if [ "$1" -eq 1 ] && systemctl --quiet is-enabled "$unit"; then
        systemctl start "$unit" || :
    fi
fi

if [ ! -s /etc/ocipkg/gateway.yaml ]; then
    printf '%s\n' 'Create /etc/ocipkg/gateway.yaml from an example before starting ocipkg-gateway.service.'
fi
printf '%s\n' 'Gateway, APT and DNF configuration examples are in /etc/ocipkg/.' \
    'Run gateway --help for setup and client instructions.'

%preun
if [ "$1" -eq 0 ]; then
    if [ -d /run/systemd/system ]; then
        systemctl stop ocipkg-gateway.service || :
    fi
    systemctl --root=/ disable ocipkg-gateway.service >/dev/null 2>&1 || :
fi

%postun
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || :
    if [ "$1" -ge 1 ]; then
        systemctl try-restart ocipkg-gateway.service || :
    fi
fi

%files
%{_bindir}/gateway
%{_bindir}/ocipkg
%doc %{_docdir}/%{name}/config.example.yaml
%doc %{_docdir}/%{name}/auto-index.example.yaml
%license %{_licensedir}/%{name}/LICENSE
%dir %{_sysconfdir}/ocipkg
%{_sysconfdir}/ocipkg/*.example*
%{_prefix}/lib/systemd/system/ocipkg-gateway.service
%{_prefix}/lib/sysusers.d/ocipkg.conf
%{_prefix}/lib/tmpfiles.d/ocipkg.conf
%{_prefix}/lib/systemd/system-preset/80-ocipkg-gateway.preset
%dir %{_localstatedir}/lib/rpm-state/%{name}
%ghost %{_localstatedir}/lib/rpm-state/%{name}/preset-applied
