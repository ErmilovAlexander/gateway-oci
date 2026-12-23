#!/bin/sh
set -eu

if [ "$1" = install ]; then
    cat > /tmp/ocipkg.repo <<'EOF'
[ocipkg]
name=OCI Gateway smoke
baseurl=https://127.0.0.1:8080/rpm/rocky/el9/$basearch/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///fixtures/rpm-key.asc
sslcacert=/fixtures/gateway.crt
username=smoke
password=gateway-test
EOF
    mkdir -p /tmp/ocipkg-yum.repos.d
    mv /tmp/ocipkg.repo /tmp/ocipkg-yum.repos.d/
    dnf -y --setopt=reposdir=/tmp/ocipkg-yum.repos.d --refresh makecache
    LC_ALL=C dnf --setopt=reposdir=/tmp/ocipkg-yum.repos.d search ocipkg-smoke-rpm | grep -q '^ocipkg-smoke-rpm.noarch'
    dnf -y --setopt=reposdir=/tmp/ocipkg-yum.repos.d install ocipkg-smoke-rpm
    rpm -q ocipkg-smoke-rpm-dependency
    test "$(cat /usr/share/ocipkg-smoke-rpm/value)" = 'installed by DNF'
    exit
fi

dnf -y install rpm-build rpm-sign createrepo_c gnupg2
root=/fixtures/rpm/el9/x86_64
mkdir -p "$root/Packages"
topdir=$(mktemp -d)
export GNUPGHOME
GNUPGHOME=$(mktemp -d)
gpg --batch --passphrase '' --quick-generate-key 'OCI RPM smoke <rpm@example.invalid>' rsa2048 sign 1d
gpg --armor --export > /fixtures/rpm-key.asc

for package in ocipkg-smoke-rpm ocipkg-smoke-rpm-dependency; do
    spec="$topdir/$package.spec"
    {
        printf 'Name: %s\nVersion: 1.0\nRelease: 1\nSummary: OCI Gateway smoke test\n' "$package"
        printf 'License: MIT\nBuildArch: noarch\n'
        if [ "$package" = ocipkg-smoke-rpm ]; then
            printf 'Requires: ocipkg-smoke-rpm-dependency = 1.0-1\n'
        fi
        cat <<'EOF'
%description
OCI Gateway smoke test
%install
mkdir -p %{buildroot}/usr/share/%{name}
echo 'installed by DNF' > %{buildroot}/usr/share/%{name}/value
%files
/usr/share/%{name}/value
EOF
    } > "$spec"
    rpmbuild --define "_topdir $topdir" -bb "$spec"
    file="$topdir/RPMS/noarch/$package-1.0-1.noarch.rpm"
    rpmsign --define "_gpg_name rpm@example.invalid" --addsign "$file"
    cp "$file" "$root/Packages/"
done
createrepo_c "$root"
gpg --batch --yes --armor --detach-sign "$root/repodata/repomd.xml"
