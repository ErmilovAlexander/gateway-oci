# Проверка Universal OCI Package Gateway в режиме снимков

Цель проверки — установить пакеты и их зависимости штатными APT и DNF через Gateway. На стороне Linux-клиента достаточно настроить адрес репозитория, доверие к HTTPS, публичный ключ подписи и доступ к репозиторию.

```text
Подготовленные подписанные DEB и RPM → ocipkg publish → Harbor
APT / DNF → HTTPS Gateway → OCI-манифест и файлы из Harbor
```

В инструкции используется релиз [1.0.3-2 для Linux x86-64](https://github.com/ErmilovAlexander/gateway-oci/releases/tag/v1.0.3-2). Каждый репозиторий публикуется как готовое подписанное дерево. Gateway открывает конкретный снимок по OCI digest из конфигурации. Доступ клиентов в примере проверяется через Basic на Gateway. У Gateway и издателя отдельные учётные данные Harbor. Для публикации отдельных пакетов используйте [режим автоматической индексации](../README.md#автоиндексация-отдельных-пакетов-из-harbor).

## Установка и проверка на Linux без Docker

Gateway запускается как обычный Linux-процесс. Если у вас уже есть Harbor, Linux-машина для Gateway и клиенты Debian или Rocky Linux, используйте этот сценарий. Для проверки одного формата достаточно одного репозитория и соответствующего клиента.

Для постоянного запуска установите пакет v1.0.3 или новее. Пакетный юнит читает `/etc/ocipkg/gateway.yaml`; шаги ниже позволяют отдельно проверить Gateway с конфигом в текущей папке. [Установка и запуск сервиса](../README.md#установка-и-запуск-сервиса)

1. Скачайте пакет Gateway из релиза. На Debian или Ubuntu установите DEB, а на Rocky Linux — RPM. Выберите команду для своей ОС.

   ```bash
   sudo apt install ./oci-package-gateway_1.0.3-2_amd64.deb
   ```

   ```bash
   sudo dnf install ./oci-package-gateway-1.0.3-2.x86_64.rpm
   ```

   В обоих случаях доступны команды `gateway` и `ocipkg`. Можно также скачать одноимённые бинарники, выполнить `chmod +x gateway ocipkg` и запускать их напрямую.

2. Скопируйте пример и укажите адрес Harbor, OCI-путь репозитория и учётные данные через переменные окружения. Если проверяете только DEB, удалите блок `rocky` из `repositories`. Для проверки только RPM удалите блок `debian`.

   ```bash
   cp /etc/ocipkg/snapshot.example.yaml ./gateway.yaml
   ```

   Укажите доступный клиентам HTTPS-адрес. Для прямого HTTPS задайте `server.listen` (например, `":8443"`), `server.tlsCertFile` и `server.tlsKeyFile`. Используйте сертификат для имени, по которому клиенты обращаются к Gateway. Для запуска из отдельных бинарников возьмите [пример конфигурации из исходников](../config/example.yaml).

3. Опубликуйте подписанное дерево репозитория командой `ocipkg`. Используйте учётную запись издателя Harbor. Ниже пример для APT. Для RPM укажите `-repo rocky` и корень RPM-репозитория. Подготовить индексы из отдельных пакетов можно на Linux штатными инструментами. [Подготовка дерева репозитория](../README.md#подготовка-дерева-репозитория)

   ```bash
   ocipkg publish -config ./gateway.yaml -repo debian -dir /path/to/signed-apt-tree
   ```

   Перенесите возвращённое поле `digest` в `snapshot` соответствующего репозитория. Для запуска Gateway задайте `HARBOR_USERNAME` и `HARBOR_PASSWORD` для учётной записи с правом Pull, а для доступа клиентов задайте пароль в переменной из поля `passwordEnv` репозитория.

4. Запустите Gateway на Linux.

   ```bash
   gateway -config ./gateway.yaml
   ```

   С клиентской машины проверьте `/readyz` по настроенному HTTPS-адресу. Ожидается HTTP `200`. Затем [добавьте источник APT или DNF](#7-настройка-apt-и-dnf-на-отдельных-linux-машинах), подставьте имя опубликованного пакета и выполните `apt update` и `apt install` либо `dnf makecache` и `dnf install`. На клиенте используются штатный менеджер пакетов, адрес Gateway и доверенные ключи.

## 1. Автоматический тест без Harbor

Из корня исходников запустите существующий сквозной тест. Нужны Go 1.26 или новее, PowerShell 7 и работающий Docker с Compose и Linux-контейнерами. На Windows подходит Docker Desktop. Команды выполняются в PowerShell.

```powershell
go test ./...
pwsh -File tests/e2e/run.ps1
```

Если Go отсутствует в `PATH`, передайте полный путь к нему через параметр `-Go`. Тест собирает временные тестовые бинарники и поднимает изолированный OCI Distribution Registry. В чистых контейнерах Debian 12 и Rocky Linux 9 он создаёт подписанные репозитории и устанавливает тестовые пакеты по HTTPS. Контейнеры удаляются при завершении.

Результат считается успешным при коде выхода `0` и установке обеих пар пакетов.

| Клиент | Запрошенный пакет | Автоматически установленная зависимость |
|---|---|---|
| Debian 12, APT | `ocipkg-smoke-deb` | `ocipkg-smoke-deb-dependency` |
| Rocky Linux 9, DNF | `ocipkg-smoke-rpm` | `ocipkg-smoke-rpm-dependency` |

Этот прогон подтверждает совместимость клиентов с Gateway и базовым OCI API. Docker здесь поднимает временный registry и чистые тестовые системы.

## 2. Подготовка контейнерного теста с Harbor

Разделы 2–6 описывают необязательный стенд, который автоматически создаёт тестовые DEB и RPM и устанавливает их в чистых контейнерах.

Используйте тестовую машину с нативным Linux x86-64 и Docker Engine. Установите Bash, GitHub CLI, Git, `curl`, `jq` и доверенные корневые сертификаты. Понадобится доступ через `sudo` к файлам, которые создают контейнеры. Docker-клиенты в этой инструкции используют `--network host`, чтобы подключаться к `127.0.0.1` тестовой машины. Для Docker Desktop используйте проверку из раздела 1. [Документация Docker](https://docs.docker.com/engine/network/drivers/host/)

В Harbor создайте приватный проект `ocipkg-test` и два project robot account.

| Учётная запись | Минимальные права в тестовом проекте |
|---|---|
| Издатель снимков | Pull Repository и Push Repository |
| Gateway | Pull Repository |

Запишите полные имена роботов и сохраните секреты. Для адреса registry используйте HTTPS-адрес Harbor без пути, например `https://harbor.example.com`. Если Harbor использует внутренний CA, заранее подготовьте доверенный PEM-файл этого CA. [Настройка robot accounts в Harbor](https://goharbor.io/docs/2.14.0/working-with-projects/project-configuration/create-robot-accounts/)

### Получите файлы из GitHub Releases

Войдите в GitHub CLI под учётной записью с доступом к приватному репозиторию. Все команды разделов 2–6 выполняйте в одном терминале Bash, чтобы сохранить переменные.

```bash
gh auth status
REPO=ErmilovAlexander/gateway-oci
LAB=$(mktemp -d)
mkdir -p "$LAB/release" "$LAB/fixtures"

gh release download v1.0.3-2 --repo "$REPO" --dir "$LAB/release" \
  --pattern gateway --pattern ocipkg --pattern '*.deb' --pattern '*.rpm' \
  --pattern SHA256SUMS

(cd "$LAB/release" && sha256sum -c SHA256SUMS)
chmod +x "$LAB/release/gateway" "$LAB/release/ocipkg"
"$LAB/release/gateway" -h
```

Ожидайте четыре строки `OK` при проверке сумм. Эти файлы собраны в GitHub Actions. [Скачать через GitHub CLI](https://cli.github.com/manual/gh_release_download) · [Релизный прогон](https://github.com/ErmilovAlexander/gateway-oci/actions/runs/51052887853)

Чтобы отдельно проверить установщик самого Gateway на Debian или Ubuntu, выполните команды на чистой машине или VM с загруженными файлами из того же релиза.

```bash
sudo apt install "$LAB/release/oci-package-gateway_1.0.3-2_amd64.deb"
dpkg-query -W oci-package-gateway
cmp /usr/bin/gateway "$LAB/release/gateway"
cmp /usr/bin/ocipkg "$LAB/release/ocipkg"
```

Для RPM выполните отдельную проверку в чистом контейнере Rocky Linux 9.

```bash
docker run --rm --mount "type=bind,source=$LAB/release,target=/release,readonly" \
  rockylinux:9 bash -euc '
    dnf -y install /release/oci-package-gateway-1.0.3-2.x86_64.rpm
    rpm -q oci-package-gateway
    for binary in gateway ocipkg; do
      test "$(sha256sum < "/usr/bin/$binary")" = "$(sha256sum < "/release/$binary")"
    done
    /usr/bin/gateway -h
  '
```

Оба пакета должны установить `/usr/bin/gateway`, `/usr/bin/ocipkg` и пример конфигурации `/usr/share/doc/oci-package-gateway/config.example.yaml`. Для сквозного теста ниже используются отдельные бинарники из релиза, поэтому установка DEB или RPM на хосте необязательна.

## 3. Подготовьте подписанные DEB и RPM

Возьмите тестовые сценарии из того же тега и запустите режим `build`.

```bash
gh repo clone "$REPO" "$LAB/source" -- --branch v1.0.3-2 --single-branch
SCRIPTS="$LAB/source/tests/e2e"
FIXTURES="$LAB/fixtures"

docker run --rm \
  --mount "type=bind,source=$SCRIPTS,target=/scripts,readonly" \
  --mount "type=bind,source=$FIXTURES,target=/fixtures" \
  debian:bookworm-slim sh /scripts/apt.sh build

docker run --rm \
  --mount "type=bind,source=$SCRIPTS,target=/scripts,readonly" \
  --mount "type=bind,source=$FIXTURES,target=/fixtures" \
  rockylinux:9 sh /scripts/rpm.sh build

test -s "$FIXTURES/deb/dists/bookworm/InRelease"
test -s "$FIXTURES/rpm/el9/x86_64/repodata/repomd.xml.asc"
test -s "$FIXTURES/apt-key.gpg"
test -s "$FIXTURES/rpm-key.asc"
sudo chown "$(id -u):$(id -g)" "$FIXTURES/gateway.key"
chmod 0600 "$FIXTURES/gateway.key"
```

Сценарии создают по два пакета для каждого формата. Один пакет требует второй. Для проверки на одном хосте они также создают HTTPS-сертификат для `127.0.0.1` и тестовые ключи подписи. Используйте эти ключи, сертификат и Basic-пароль только в этом стенде. Срок действия сертификата и ключей подписи — один день.

## 4. Опубликуйте снимки в Harbor

Задайте адрес Harbor и сформируйте конфигурацию. Если у Harbor частный CA, вручную добавьте `caFile: /абсолютный/путь/к/harbor-ca.pem` в блок `registries.harbor` рядом с `endpoint` до запуска `ocipkg publish`.

```bash
read -r -p 'HTTPS-адрес Harbor: ' HARBOR_URL
mkdir -p "$LAB/staging"
CONFIG="$LAB/gateway.yaml"

cat > "$CONFIG" <<EOF
server:
  listen: "127.0.0.1:8080"
  tlsCertFile: "$FIXTURES/gateway.crt"
  tlsKeyFile: "$FIXTURES/gateway.key"
  stagingDir: "$LAB/staging"
registries:
  harbor:
    endpoint: "$HARBOR_URL"
    usernameEnv: HARBOR_USERNAME
    passwordEnv: HARBOR_PASSWORD
repositories:
  debian:
    format: apt
    registry: harbor
    ociPath: ocipkg-test/apt/bookworm
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_APT_PASSWORD
    snapshot: "APT_DIGEST"
  rocky:
    format: rpm
    registry: harbor
    ociPath: ocipkg-test/rpm/el9
    access: basic
    basicUser: smoke
    passwordEnv: SMOKE_RPM_PASSWORD
    snapshot: "RPM_DIGEST"
EOF

read -r -p 'Полное имя Harbor-робота для публикации: ' HARBOR_USERNAME
read -r -s -p 'Секрет робота для публикации: ' HARBOR_PASSWORD
printf '\n'
export HARBOR_USERNAME HARBOR_PASSWORD

"$LAB/release/ocipkg" publish -config "$CONFIG" \
  -repo debian -dir "$FIXTURES/deb" > "$LAB/apt.json"
"$LAB/release/ocipkg" publish -config "$CONFIG" \
  -repo rocky -dir "$FIXTURES/rpm" > "$LAB/rpm.json"

jq '{repository, tag, digest}' "$LAB/apt.json" "$LAB/rpm.json"
```

Каждая команда публикации должна вернуть `repository`, тег `snapshot-...` и `digest` вида `sha256:...`. В интерфейсе Harbor проверьте наличие двух репозиториев и соответствие тегов и digest. Используйте в конфигурации именно digest **OCI-манифеста** из ответа `ocipkg`.

```bash
apt_digest=$(jq -er '.digest | select(test("^sha256:[0-9a-f]{64}$"))' "$LAB/apt.json") &&
rpm_digest=$(jq -er '.digest | select(test("^sha256:[0-9a-f]{64}$"))' "$LAB/rpm.json") &&
sed -i -e "s|APT_DIGEST|$apt_digest|" -e "s|RPM_DIGEST|$rpm_digest|" "$CONFIG"
```

Если команда завершилась ошибкой, исправьте публикацию перед следующим шагом. Повторный `ocipkg publish` для того же неизменённого дерева должен вернуть тот же тег и digest.

## 5. Запустите Gateway и установите пакеты

Переключите процесс на отдельную учётную запись Harbor для чтения. Фиксированный пароль `gateway-test` нужен штатным тестовым сценариям. Конфигурация этого стенда слушает только loopback.

```bash
read -r -p 'Полное имя Harbor-робота для чтения: ' HARBOR_USERNAME
read -r -s -p 'Секрет робота для чтения: ' HARBOR_PASSWORD
printf '\n'
export HARBOR_USERNAME HARBOR_PASSWORD
export SMOKE_APT_PASSWORD=gateway-test SMOKE_RPM_PASSWORD=gateway-test
export OCIPKG_LISTEN=127.0.0.1:8080

start_gateway() {
  "$LAB/release/gateway" -config "$CONFIG" >> "$LAB/gateway.log" 2>&1 &
  GATEWAY_PID=$!
}

BASE=https://127.0.0.1:8080
gateway_curl() {
  curl --cacert "$FIXTURES/gateway.crt" "$@"
}

start_gateway
gateway_curl --retry 5 --retry-delay 1 --retry-connrefused \
  -fsS -o /dev/null -w 'healthz %{http_code}\n' "$BASE/healthz"
gateway_curl -fsS -o /dev/null -w 'readyz %{http_code}\n' "$BASE/readyz"
```

Обе проверки должны вернуть `200`. `/healthz` проверяет процесс. `/readyz` на холодном старте проверяет загрузку манифестов обоих снимков. Фактическое чтение файлов проверяется скачиванием и установкой.

```bash
docker run --rm --network host \
  --mount "type=bind,source=$SCRIPTS,target=/scripts,readonly" \
  --mount "type=bind,source=$FIXTURES,target=/fixtures,readonly" \
  debian:bookworm-slim sh /scripts/apt.sh install

docker run --rm --network host \
  --mount "type=bind,source=$SCRIPTS,target=/scripts,readonly" \
  --mount "type=bind,source=$FIXTURES,target=/fixtures,readonly" \
  rockylinux:9 sh /scripts/rpm.sh install
```

Оба контейнера должны завершиться с кодом `0`. APT проверяет подпись `InRelease` и ставит `ocipkg-smoke-deb` с зависимостью. DNF проверяет подписи `repomd.xml` и RPM и ставит `ocipkg-smoke-rpm` с зависимостью. Сценарии отключают сторонние пакетные источники на время установки и проверяют содержимое установленного пакета. Для протокола сохраните вывод обеих команд и digest снимков.

## 6. Проверьте ошибки доступа, байты и перезапуск

### Доступ и адреса

```bash
RELEASE_PATH=/apt/debian/dists/bookworm/InRelease
DEB_PATH=/apt/debian/pool/main/ocipkg-smoke-deb_1.0-1_all.deb
RPM_PATH=/rpm/rocky/el9/x86_64/Packages/ocipkg-smoke-rpm-1.0-1.noarch.rpm

gateway_curl -sS -o /dev/null -w 'Без пароля: %{http_code}\n' "$BASE$RELEASE_PATH"
gateway_curl -sS --user smoke:wrong -o /dev/null \
  -w 'Неверный пароль: %{http_code}\n' "$BASE$DEB_PATH"
gateway_curl -sS --user smoke:gateway-test -o /dev/null \
  -w 'Несуществующий путь: %{http_code}\n' "$BASE/apt/debian/missing.file"
```

Ожидаемые ответы по порядку — `401`, `401` и `404`.

### Исходные байты, by-hash и Range

```bash
gateway_curl -fsS --user smoke:gateway-test \
  "$BASE$DEB_PATH" -o "$LAB/from-gateway.deb"
gateway_curl -fsS --user smoke:gateway-test \
  "$BASE$RPM_PATH" -o "$LAB/from-gateway.rpm"
cmp "$FIXTURES/deb/pool/main/ocipkg-smoke-deb_1.0-1_all.deb" "$LAB/from-gateway.deb"
cmp "$FIXTURES/rpm/el9/x86_64/Packages/ocipkg-smoke-rpm-1.0-1.noarch.rpm" "$LAB/from-gateway.rpm"

index="$FIXTURES/deb/dists/bookworm/main/binary-amd64/Packages.gz"
index_sha=$(sha256sum < "$index" | cut -d ' ' -f1)
gateway_curl -fsS --user smoke:gateway-test \
  "$BASE/apt/debian/dists/bookworm/main/binary-amd64/by-hash/SHA256/$index_sha" \
  -o "$LAB/packages-by-hash.gz"
cmp "$index" "$LAB/packages-by-hash.gz"

gateway_curl -fsS --user smoke:gateway-test --range 0-15 \
  -D "$LAB/range.headers" -o "$LAB/range.part" "$BASE$DEB_PATH"
grep -Ei '^HTTP/[^ ]+ 206|^Content-Range: bytes 0-15/|^ETag:' "$LAB/range.headers"
head -c 16 "$LAB/from-gateway.deb" | cmp - "$LAB/range.part"
```

`cmp` должен завершиться без вывода с кодом `0`. При Range проверьте статус `206`, заголовок `Content-Range` и наличие `ETag`. Для проверки отказа на повреждённом blob выполните `go test ./internal/gateway -run TestPrivateSnapshotReads -v` в исходниках. Тест имитирует изменённые байты и проверяет, что Gateway отвечает `502` без выдачи повреждённого файла.

### Повторный холодный старт

```bash
kill "$GATEWAY_PID"
wait "$GATEWAY_PID" || true
start_gateway
gateway_curl --retry 5 --retry-delay 1 --retry-connrefused \
  -fsS -o /dev/null -w 'readyz %{http_code}\n' "$BASE/readyz"
gateway_curl -fsS --user smoke:gateway-test \
  "$BASE$DEB_PATH" -o "$LAB/after-restart.deb"
cmp "$LAB/from-gateway.deb" "$LAB/after-restart.deb"
```

Ожидайте `200` и те же байты после старта. Повторная публикация пакетов для этого теста не требуется. После проверки остановите Gateway и уберите из текущего сеанса учётные данные.

```bash
kill "$GATEWAY_PID"
wait "$GATEWAY_PID" || true
unset HARBOR_USERNAME HARBOR_PASSWORD SMOKE_APT_PASSWORD SMOKE_RPM_PASSWORD OCIPKG_LISTEN
```

В каталоге `$LAB` остаются протоколы и тестовые ключи. Пока снимки используются, храните их теги под политикой удержания Harbor. [Garbage Collection в Harbor](https://goharbor.io/docs/2.14.0/administration/garbage-collection/)

## 7. Настройка APT и DNF на отдельных Linux-машинах

Для сетевой проверки настройте Gateway или ingress на доступном DNS-имени, например `packages.example.com`. Установите HTTPS-сертификат на это имя, доставьте клиентам доверенную цепочку CA и публичные ключи подписи, проверенные по отпечатку. Замените тестовый Basic-пароль отдельным секретом. Эти шаги выполняются на тестовых машинах, подключённых к сети Gateway.

На Debian 12 установите публичный ключ APT как `/usr/share/keyrings/company-ocipkg.gpg`. Добавьте строку в `/etc/apt/sources.list.d/company-ocipkg.list`.

```text
deb [signed-by=/usr/share/keyrings/company-ocipkg.gpg] https://packages.example.com/apt/debian bookworm main
```

Для приватного источника добавьте `machine https://packages.example.com/apt/debian`, `login <имя>` и `password <секрет>` отдельными строками в `/etc/apt/auth.conf.d/company-ocipkg.conf` с правами `0600`. Выполните `sudo apt update`, `apt-cache policy ocipkg-smoke-deb` и `sudo apt install ocipkg-smoke-deb`. В выводе `apt-cache policy` проверьте URL Gateway. [APT auth.conf](https://manpages.debian.org/bookworm/apt/apt_auth.conf.5.en.html)

На Rocky Linux 9 установите публичный ключ RPM как `/etc/pki/rpm-gpg/COMPANY-OCIPKG`. Создайте `/etc/yum.repos.d/company-ocipkg.repo` с правами `0600`.

```ini
[company-ocipkg]
name=Company OCI packages
baseurl=https://packages.example.com/rpm/rocky/el9/$basearch/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/COMPANY-OCIPKG
username=<имя>
password=<секрет>
```

Выполните `sudo dnf --disablerepo='*' --enablerepo=company-ocipkg makecache --refresh` и `sudo dnf --disablerepo='*' --enablerepo=company-ocipkg install ocipkg-smoke-rpm`. При импорте ключа сопоставьте отпечаток с тем, который вы получили по доверенному каналу. Если проверяете собственные пакеты, подставьте имена пакетов, путь к ключу, suite, компонент и RPM baseurl из своих снимков. [Настройки репозитория DNF](https://dnf.readthedocs.io/en/latest/conf_ref.html)

## Диагностика

| Симптом | Что проверить |
|---|---|
| Gateway не стартует | `tail -n 50 "$LAB/gateway.log"`. Проверьте доступ к TLS-ключу, порт, YAML и обязательные переменные окружения. |
| `ocipkg publish` возвращает `401` или `403` | Полное имя robot account, секрет, срок его действия и права издателя Pull/Push в нужном проекте. |
| Вывод содержит `x509: certificate signed by unknown authority` | При установке связи с Harbor проверьте `registries.harbor.caFile`. Для клиентского HTTPS проверьте CA Gateway и DNS-имя в сертификате. |
| `/readyz` возвращает `503` | Проверьте адрес Harbor, право Pull, `ociPath` и оба digest манифестов. Сопоставьте их с Harbor. |
| Репозиторий возвращает `401` | Проверьте Basic-пару Gateway, путь в APT `auth.conf` и поля `username`/`password` в DNF. Учётные данные Harbor используются процессом Gateway. |
| Клиент получает `404` | Сверьте имя репозитория, Debian suite/компонент или DNF `$basearch` и путь файла в индексе. |
| `NO_PUBKEY`, просроченный ключ или ошибка GPG | Проверьте отпечаток, срок действия и наличие публичного ключа. Для стенда с истёкшими ключами создайте новые тестовые деревья и опубликуйте новые снимки. |
| `Bad GPG signature` для `ocipkg-nginx` после запуска автоиндексации | Отключите старую запись репозитория и подключите ключ, которым Gateway подписывает новый каталог. [Переход на автоиндексацию на Rocky Linux 9](#переход-на-автоиндексацию-на-rocky-linux-9) |
| `Hash Sum mismatch` или проверка checksum RPM падает | Проверьте, что подписанные индексы сгенерированы вместе с теми файлами, которые вошли в снимок. После смены снимка обновите метаданные клиента. |
| Gateway возвращает `502` при скачивании | Проверьте, что OCI-манифест и его слои доступны в Harbor. Сопоставьте digest из журнала с артефактом и проверьте правила retention. |
| `download staging unavailable` | Проверьте права на `server.stagingDir` и свободное место. Файл проверяется по SHA-256 во временном каталоге до передачи клиенту. |

Для приёмки сохраните версию Harbor, ОС клиента, digest каждого активного снимка, результат `/readyz`, вывод установки и результаты отрицательных HTTP-проверок. Прохождение этих шагов подтверждает установку DEB и RPM из вашего Harbor через Gateway. Отдельный сквозной тест автоиндексации запускается командой `pwsh -File tests/e2e/run.ps1 -AutoIndex`.

## Переход на автоиндексацию на Rocky Linux 9

При переходе на Gateway v1.0.1 в режиме `autoIndex` старый репозиторий `ocipkg-nginx` может обращаться к тому же URL с ключом прежнего снимка. В таком случае DNF сообщает `repomd.xml GPG signature verification error: Bad GPG signature`. Убедитесь, что ошибка относится к `ocipkg-nginx`, и оставьте новый Gateway запущенным.

Если старая запись находится в отдельном файле `ocipkg-nginx.repo`, отключите её переименованием. Если файл содержит несколько репозиториев, установите `enabled=0` в секции `[ocipkg-nginx]`.

```bash
sudo mv --backup=numbered /etc/yum.repos.d/ocipkg-nginx.repo \
  /etc/yum.repos.d/ocipkg-nginx.repo.disabled
```

Для стендового архива запустите `bash setup-client.sh` из распакованной папки. Скрипт создаёт `ocipkg-harbor` и устанавливает публичный ключ индекса, созданный при запуске Gateway. При ручной настройке укажите этот же ключ в `gpgkey` вместе с доверенным ключом Rocky Linux для проверки RPM. Оставьте `repo_gpgcheck=1` и `gpgcheck=1`. При запросе импорта ключа метаданных сверьте отпечаток с отпечатком публичного ключа Gateway. [Настройки проверки подписей DNF](https://dnf.readthedocs.io/en/latest/conf_ref.html#repo-gpgcheck)

```bash
sudo dnf --refresh --disablerepo='*' --enablerepo=ocipkg-harbor search nginx
sudo dnf install nginx
```

При установке у пакета `nginx` должен быть указан источник `ocipkg-harbor`. Остальные включённые репозитории могут предоставить зависимости.
