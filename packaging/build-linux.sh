#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 || ! $1 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ || ! $2 =~ ^[1-9][0-9]*$ ]]; then
    echo "Usage: $0 MAJOR.MINOR.PATCH BUILD_NUMBER" >&2
    exit 2
fi

version=$1
release=$2
name=oci-package-gateway
cd "$(dirname "$0")/.."
output="$PWD/dist"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

mkdir -p "$output"
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0
go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$output/gateway" ./cmd/gateway
go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$output/ocipkg" ./cmd/ocipkg

staging="$work/deb"
mkdir -p "$staging/DEBIAN"
install -Dm755 "$output/gateway" "$staging/usr/bin/gateway"
install -Dm755 "$output/ocipkg" "$staging/usr/bin/ocipkg"
install -Dm644 config/example.yaml "$staging/usr/share/doc/$name/config.example.yaml"
install -Dm644 config/auto-index.example.yaml "$staging/usr/share/doc/$name/auto-index.example.yaml"
install -Dm644 LICENSE "$staging/usr/share/doc/$name/copyright"
install -Dm644 config/auto-index.example.yaml "$staging/etc/ocipkg/auto-index.example.yaml"
install -m644 config/example.yaml "$staging/etc/ocipkg/snapshot.example.yaml"
install -m644 config/ocipkg-harbor.{list,repo}.example "$staging/etc/ocipkg/"
install -m644 packaging/systemd/gateway.env.example "$staging/etc/ocipkg/gateway.env.example"
install -Dm644 packaging/systemd/ocipkg-gateway.service "$staging/usr/lib/systemd/system/ocipkg-gateway.service"
install -Dm644 packaging/systemd/ocipkg.sysusers "$staging/usr/lib/sysusers.d/ocipkg.conf"
install -Dm644 packaging/systemd/ocipkg.tmpfiles "$staging/usr/lib/tmpfiles.d/ocipkg.conf"
install -m755 packaging/debian/{postinst,prerm,postrm} "$staging/DEBIAN/"
cat > "$staging/DEBIAN/control" <<EOF
Package: $name
Version: $version-$release
Section: net
Priority: optional
Architecture: amd64
Maintainer: OCI Package Gateway contributors <ErmilovAlexander@users.noreply.github.com>
Depends: ca-certificates, gnupg, init-system-helpers, systemd
Description: Native APT and DNF gateway for OCI registries
 Gateway serves signed package indexes and fetches RPM and DEB files
 on demand from an OCI registry. The ocipkg command publishes packages
 with metadata or prepared repository snapshots.
EOF
printf -v deb '%s_%s-%s_amd64.deb' "$name" "$version" "$release"
dpkg-deb --root-owner-group --build "$staging" "$output/$deb"

rpmroot="$work/rpm"
mkdir -p "$rpmroot"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS}
install -m755 "$output/gateway" "$output/ocipkg" "$rpmroot/SOURCES/"
install -m644 config/example.yaml "$rpmroot/SOURCES/config.example.yaml"
install -m644 config/auto-index.example.yaml "$rpmroot/SOURCES/auto-index.example.yaml"
install -m644 config/ocipkg-harbor.{list,repo}.example "$rpmroot/SOURCES/"
install -m644 LICENSE "$rpmroot/SOURCES/LICENSE"
install -m644 packaging/systemd/* "$rpmroot/SOURCES/"
rpmbuild -bb --target x86_64 \
    --define "_topdir $rpmroot" \
    --define "gateway_version $version" \
    --define "gateway_release $release" \
    packaging/oci-package-gateway.spec
rpm="$name-$version-$release.x86_64.rpm"
install -m644 "$rpmroot/RPMS/x86_64/$rpm" "$output/$rpm"

cd "$output"
sha256sum gateway ocipkg "$deb" "$rpm" > SHA256SUMS
