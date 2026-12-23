#!/bin/sh
set -eu

if [ "$1" = install ]; then
    install -m 0644 /fixtures/apt-key.gpg /usr/share/keyrings/ocipkg-smoke.gpg
    umask 077
    printf 'machine https://127.0.0.1:8080/apt/debian\nlogin smoke\npassword gateway-test\n' \
        > /etc/apt/auth.conf.d/ocipkg-smoke.conf
    printf 'deb [signed-by=/usr/share/keyrings/ocipkg-smoke.gpg] https://127.0.0.1:8080/apt/debian bookworm main\n' \
        > /tmp/ocipkg.list
    set -- -o Dir::Etc::sourcelist=/tmp/ocipkg.list -o Dir::Etc::sourceparts=- \
        -o Acquire::https::CAInfo=/fixtures/gateway.crt -o Acquire::Retries=3
    apt-get "$@" -o Acquire::By-Hash=force update
    LC_ALL=C apt "$@" search '^ocipkg-smoke-deb$' | grep -q '^ocipkg-smoke-deb/'
    apt-get "$@" install -y --no-install-recommends ocipkg-smoke-deb
    dpkg-query -W ocipkg-smoke-deb-dependency
    test "$(cat /usr/share/ocipkg-smoke-deb/value)" = 'installed by APT'
    exit
fi

export DEBIAN_FRONTEND=noninteractive
apt-get -o Acquire::Retries=3 update
apt-get -o Acquire::Retries=3 install -y --no-install-recommends apt-utils gnupg openssl
mkdir -p /fixtures/deb
cd /fixtures/deb
for package in ocipkg-smoke-deb ocipkg-smoke-deb-dependency; do
    dir=$(mktemp -d)
    mkdir -p "$dir/DEBIAN" "$dir/usr/share/$package" pool/main
    {
        printf 'Package: %s\nVersion: 1.0-1\nArchitecture: all\n' "$package"
        printf 'Maintainer: OCI Gateway <smoke@example.invalid>\nDescription: OCI Gateway smoke test\n'
        if [ "$package" = ocipkg-smoke-deb ]; then
            printf 'Depends: ocipkg-smoke-deb-dependency (= 1.0-1)\n'
        fi
    } > "$dir/DEBIAN/control"
    printf 'installed by APT\n' > "$dir/usr/share/$package/value"
    dpkg-deb --root-owner-group --build "$dir" "pool/main/$package"'_1.0-1_all.deb'
done

mkdir -p dists/bookworm/main/binary-amd64
apt-ftparchive packages pool > dists/bookworm/main/binary-amd64/Packages
gzip -k -n -f dists/bookworm/main/binary-amd64/Packages
apt-ftparchive \
    -o APT::FTPArchive::Release::Suite=bookworm \
    -o APT::FTPArchive::Release::Codename=bookworm \
    -o APT::FTPArchive::Release::Architectures=amd64 \
    -o APT::FTPArchive::Release::Components=main \
    -o APT::FTPArchive::Release::Acquire-By-Hash=yes \
    release dists/bookworm > /tmp/ocipkg-release
mv /tmp/ocipkg-release dists/bookworm/Release

export GNUPGHOME
GNUPGHOME=$(mktemp -d)
gpg --batch --passphrase '' --quick-generate-key 'OCI APT smoke <apt@example.invalid>' rsa2048 sign 1d
gpg --batch --yes --output dists/bookworm/InRelease --clearsign dists/bookworm/Release
gpg --export > /fixtures/apt-key.gpg
openssl req -batch -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=127.0.0.1' \
    -addext 'subjectAltName=IP:127.0.0.1' -keyout /fixtures/gateway.key -out /fixtures/gateway.crt
