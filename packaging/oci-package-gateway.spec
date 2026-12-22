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

# Preserve the exact bytes of the binaries that GitHub uploads separately.
%global __os_install_post %{nil}
%global _build_id_links none

%description
Gateway serves signed Linux package repository snapshots from an OCI registry.
The ocipkg command publishes prepared repository trees.

%install
install -Dm755 %{SOURCE0} %{buildroot}%{_bindir}/gateway
install -Dm755 %{SOURCE1} %{buildroot}%{_bindir}/ocipkg
install -Dm644 %{SOURCE2} %{buildroot}%{_docdir}/%{name}/config.example.yaml
install -Dm644 %{SOURCE3} %{buildroot}%{_licensedir}/%{name}/LICENSE

%files
%{_bindir}/gateway
%{_bindir}/ocipkg
%doc %{_docdir}/%{name}/config.example.yaml
%license %{_licensedir}/%{name}/LICENSE
