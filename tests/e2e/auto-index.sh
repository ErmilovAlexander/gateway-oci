#!/bin/sh
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get -o Acquire::Retries=3 update
apt-get -o Acquire::Retries=3 install -y --no-install-recommends \
    apt-utils ca-certificates createrepo-c curl gnupg rpm

rpmkeys --import /fixtures/rpm-key.asc
export GNUPGHOME
GNUPGHOME=$(mktemp -d)
gpg --batch --passphrase '' --quick-generate-key 'OCI automatic index smoke' rsa2048 sign 1d
key=$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1=="fpr" {print $10; exit}')
gpg --export "$key" > /fixtures/apt-key.gpg
gpg --armor --export "$key" >> /fixtures/rpm-key.asc

cat > /fixtures/auto.yaml <<EOF
server:
  listen: "127.0.0.1:8080"
  tlsCertFile: /fixtures/gateway.crt
  tlsKeyFile: /fixtures/gateway.key
registries:
  test:
    endpoint: http://127.0.0.1:5000
repositories:
  debian:
    format: apt
    registry: test
    ociPath: smoke/auto-debian
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_APT_PASSWORD
    autoIndex:
      distribution: bookworm
      architecture: amd64
      gpgHome: $GNUPGHOME
      signingKey: $key
      interval: 1s
  rocky:
    format: rpm
    registry: test
    ociPath: smoke/auto-rocky
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_RPM_PASSWORD
    autoIndex:
      distribution: el9
      architecture: x86_64
      gpgHome: $GNUPGHOME
      signingKey: $key
      interval: 1s
EOF

/work/ocipkg-linux push -config /fixtures/auto.yaml -repo debian \
    /fixtures/deb/pool/main/ocipkg-smoke-deb-dependency_1.0-1_all.deb
/work/ocipkg-linux push -config /fixtures/auto.yaml -repo rocky \
    /fixtures/rpm/el9/x86_64/Packages/ocipkg-smoke-rpm-dependency-1.0-1.noarch.rpm

/work/gateway-linux -config /fixtures/auto.yaml &
pid=$!
trap 'kill "$pid" 2>/dev/null || true' EXIT
gateway_get() {
    curl --cacert /fixtures/gateway.crt -fsS --user smoke:gateway-test "$@"
}
gateway_get --retry 20 --retry-delay 1 --retry-connrefused https://127.0.0.1:8080/readyz
index=https://127.0.0.1:8080/apt/debian/dists/bookworm/main/binary-amd64
gateway_get "$index/Packages.gz" -o /tmp/original.gz
previous=$(sha256sum < /tmp/original.gz | cut -d ' ' -f 1)
if gzip -dc /tmp/original.gz | grep -q '^Package: ocipkg-smoke-deb$'; then
    echo 'APT unexpectedly exposed the main package before publication' >&2
    exit 1
fi

/work/ocipkg-linux push -harbor http://127.0.0.1:5000 -oci-path smoke/auto-debian \
    /fixtures/deb/pool/main/ocipkg-smoke-deb_1.0-1_all.deb
rpm_file=/fixtures/rpm/el9/x86_64/Packages/ocipkg-smoke-rpm-1.0-1.noarch.rpm
new_packages=$(mktemp -d)
cp "$rpm_file" "$new_packages/"
HARBOR_ENDPOINT=http://127.0.0.1:5000 HARBOR_OCI_PATH=smoke/auto-rocky \
    /work/ocipkg-linux push -dir "$new_packages" "$rpm_file"
rpm_digest=$(sha256sum < "$rpm_file" | cut -d ' ' -f 1)
rpm_url="https://127.0.0.1:8080/rpm/rocky/el9/x86_64/Packages/$rpm_digest/$(basename "$rpm_file")"

ready=no
for _ in $(seq 1 30); do
    if gateway_get "$index/Packages" | grep -q '^Package: ocipkg-smoke-deb$' &&
        gateway_get "$rpm_url" -o /tmp/updated.rpm; then
        ready=yes
        break
    fi
    sleep 1
done
test "$ready" = yes
cmp "$rpm_file" /tmp/updated.rpm
gateway_get "$index/by-hash/SHA256/$previous" -o /tmp/historical.gz
cmp /tmp/original.gz /tmp/historical.gz
touch /fixtures/auto-ready
wait "$pid"
