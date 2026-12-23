Name:           oci-package-gateway
Version:        %{gateway_version}
Release:        %{gateway_release}
Summary:        Native APT and DNF gateway for OCI registries
License:        Apache-2.0
Requires:       ca-certificates
Source0:        gateway
Source1:        ocipkg
Source2:        config.example.yaml
Source3:        LICENSE
Source4:        auto-index.example.yaml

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

%files
%{_bindir}/gateway
%{_bindir}/ocipkg
%doc %{_docdir}/%{name}/config.example.yaml
%doc %{_docdir}/%{name}/auto-index.example.yaml
%license %{_licensedir}/%{name}/LICENSE
