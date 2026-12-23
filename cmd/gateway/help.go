package main

import (
	"flag"
	"fmt"
)

func printHelp() {
	output := flag.CommandLine.Output()
	fmt.Fprint(output, "Запуск\n  gateway [-config PATH]\n  gateway help\n  gateway --version\n\nПараметры\n")
	flag.PrintDefaults()
	fmt.Fprint(output, setupGuide)
}

const setupGuide = `
Установка из DEB или RPM

Пакет устанавливает ocipkg-gateway.service и примеры в /etc/ocipkg/.
На новом хосте создайте рабочие файлы.

  sudo install -m 0640 -o root -g ocipkg /etc/ocipkg/auto-index.example.yaml /etc/ocipkg/gateway.yaml
  sudo install -m 0600 /etc/ocipkg/gateway.env.example /etc/ocipkg/gateway.env
  sudoedit /etc/ocipkg/gateway.yaml /etc/ocipkg/gateway.env

Укажите в YAML адрес Harbor, OCI-пути и CA Harbor при необходимости.
В gateway.env задайте HARBOR_USERNAME и HARBOR_PASSWORD для чтения из Harbor.
Для готового снимка возьмите snapshot.example.yaml вместо auto-index.example.yaml.

Для autoIndex укажите в signingKey отпечаток ключа подписи каталога.
На новом стенде создайте ключ, если в каталоге сервиса ещё нет ключа подписи.

  sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --batch --passphrase '' --quick-generate-key 'OCI Package Gateway' rsa3072 sign 0
  sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --fingerprint --list-secret-keys

Проверьте запуск.

  sudo systemctl enable --now ocipkg-gateway
  curl -fsS http://127.0.0.1:8080/readyz
  sudo journalctl -u ocipkg-gateway -n 50

Подключение пакетного менеджера на хосте Gateway

Для autoIndex укажите в KEY отпечаток ключа подписи индекса из signingKey.
Для готового снимка установите публичный ключ, которым подписан его индекс.

  KEY='ОТПЕЧАТОК_КЛЮЧА'

APT для Debian 12 amd64

  keyfile=$(mktemp)
  sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --export "$KEY" > "$keyfile" &&
    test -s "$keyfile" && sudo install -D -m 0644 "$keyfile" /usr/share/keyrings/ocipkg-harbor.gpg
  rm -f "$keyfile"
  sudo install -m 0644 /etc/ocipkg/ocipkg-harbor.list.example /etc/apt/sources.list.d/ocipkg-harbor.list
  sudo apt update
  apt search nginx
  sudo apt install nginx

DNF для Rocky Linux 9

  keyfile=$(mktemp)
  sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --armor --export "$KEY" > "$keyfile" &&
    test -s "$keyfile" && sudo install -D -m 0644 "$keyfile" /etc/pki/rpm-gpg/OCIPKG-LOCAL
  rm -f "$keyfile"
  sudo install -m 0644 /etc/ocipkg/ocipkg-harbor.repo.example /etc/yum.repos.d/ocipkg-harbor.repo
  sudo dnf --refresh --repo=ocipkg-harbor search nginx
  sudo dnf install nginx

Для клиента на другой машине укажите в примерах HTTPS-адрес Gateway и
передайте публичный ключ подписи по доверенному каналу.
`
