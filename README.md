# Universal OCI Package Gateway

Gateway публикует нативные HTTPS-репозитории APT и DNF поверх OCI Registry. На Linux-машине достаточно настроить адрес репозитория и доверенный ключ. Gateway читает индексы и исходные файлы пакетов из Harbor по OCI digest.

```text
Сборка пакетов → подписанное дерево APT или RPM → ocipkg publish → Harbor
APT / DNF      → Gateway по HTTPS             → Harbor через ORAS Go
```

## Запуск

Требуется Go 1.26 или новее. Создайте проект в Harbor и учётные записи, которым разрешены публикация и чтение OCI-артефактов в этом проекте. Скопируйте [пример конфигурации](config/example.yaml) в `config.local.yaml` и заполните адрес Harbor и пути OCI-репозиториев. Для публикации задайте переменные с учётными данными издателя. Для запуска Gateway используйте отдельную учётную запись с доступом на чтение.

```sh
go build -o bin/ocipkg ./cmd/ocipkg
go build -o bin/gateway ./cmd/gateway

bin/ocipkg publish -config config.local.yaml -repo debian -dir /path/to/apt-tree
bin/ocipkg publish -config config.local.yaml -repo rocky -dir /path/to/rpm-tree
```

На Windows используйте имена исполняемых файлов с расширением `.exe`. Публикатор возвращает JSON с полями `repository`, `tag` и `digest`. Укажите полученный `digest` в поле `snapshot` соответствующего репозитория. Примените новые значения перезапуском Gateway. Назначайте OCI-тегам `snapshot-*` политику удержания на всё время доступности снимка.

```sh
bin/gateway -config config.local.yaml
```

Локальная проверка процесса доступна по `/healthz`. `/readyz` проверяет, что Gateway смог загрузить и валидировать манифесты настроенных снимков. После успешного чтения неподвижные манифесты остаются в памяти.

Настройте сертификат и ключ в `server.tlsCertFile` и `server.tlsKeyFile` либо завершайте TLS на доверенном ingress. При `access: basic` задайте пароль в указанной переменной окружения. Basic проверяется отдельно для каждого репозитория перед загрузкой индекса или пакета. `access: public` разрешает чтение всем клиентам. Указывайте его только для данных, предназначенных для публичного доступа.

## Артефакты GitHub Actions

[Build Linux packages](https://github.com/ErmilovAlexander/gateway-oci/actions/workflows/build.yml) собирает пакеты при push в рабочие ветки и при push релизных тегов. Ветка `main` исключена из сборки. В разделе **Artifacts** успешного запуска доступен архив `gateway-oci-linux-amd64` с файлами `gateway`, `ocipkg`, DEB, RPM и `SHA256SUMS`. Обычные сборки используют номер запуска Actions в версии пакета. Тег вида `v1.0.3` даёт пакетам версию `1.0.3-1`. Тег `v1.0.3-2` даёт пакетам версию `1.0.3-2`, а бинарники показывают `1.0.3`. После проверки установки файлы публикуются в [GitHub Releases](https://github.com/ErmilovAlexander/gateway-oci/releases). Проверьте скачанные файлы командой `sha256sum -c SHA256SUMS`. Для запуска бинарников напрямую выполните `chmod +x gateway ocipkg`.

## Установка и запуск сервиса

На Debian или Ubuntu установите пакет через `sudo apt install ./oci-package-gateway_*_amd64.deb`. На Rocky Linux используйте `sudo dnf install ./oci-package-gateway-*.x86_64.rpm`. Начиная с версии 1.0.2, оба пакета устанавливают `ocipkg-gateway.service` и создают системного пользователя `ocipkg`. По умолчанию сервис включается в автозапуск. systemd пропускает запуск, пока `/etc/ocipkg/gateway.yaml` отсутствует или пуст.

Для автоиндексации на новом хосте создайте рабочий конфиг и файл окружения из примеров.

```bash
sudo install -m 0640 -o root -g ocipkg /etc/ocipkg/auto-index.example.yaml /etc/ocipkg/gateway.yaml
sudo install -m 0600 /etc/ocipkg/gateway.env.example /etc/ocipkg/gateway.env
sudoedit /etc/ocipkg/gateway.yaml /etc/ocipkg/gateway.env
```

Для готовых снимков используйте `/etc/ocipkg/snapshot.example.yaml`. В YAML укажите адрес Harbor, OCI-пути и CA при необходимости. В `gateway.env` задайте `HARBOR_USERNAME` и `HARBOR_PASSWORD` для учётной записи с правом Pull. Если репозиторий использует Basic, добавьте его пароль в этот же файл. Файл читает systemd с правами root. TLS-ключ, если он задан в YAML, должен быть доступен пользователю `ocipkg`.

В режиме `autoIndex` задайте `signingKey` отпечатком ключа из `/var/lib/ocipkg/gnupg`. Существующий ключ перенесите в этот каталог, чтобы клиенты продолжили доверять каталогу. Для нового стенда создайте ключ от имени сервиса и передайте его публичную часть клиентам.

```bash
sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --batch --passphrase '' \
  --quick-generate-key 'OCI Package Gateway' rsa3072 sign 0
sudo -u ocipkg gpg --homedir /var/lib/ocipkg/gnupg --fingerprint --list-secret-keys
```

```bash
sudo systemctl enable --now ocipkg-gateway.service
sudo systemctl status ocipkg-gateway.service
curl -fsS http://127.0.0.1:8080/readyz
```

Команды `gateway` и `ocipkg` без флага `-config` используют `/etc/ocipkg/gateway.yaml`. После изменения настроек выполните `sudo systemctl restart ocipkg-gateway`. Журнал доступен через `sudo journalctl -u ocipkg-gateway -f`.

Если сервис ранее создавали вручную в `/etc/systemd/system/ocipkg-gateway.service`, systemd использует этот файл в первую очередь. После переноса конфига, ключа и сертификата сохраните ручной юнит под другим именем и переключитесь на пакетный через `sudo systemctl daemon-reload`, `sudo systemctl reenable ocipkg-gateway` и `sudo systemctl restart ocipkg-gateway`.

## Подготовка дерева репозитория

- **APT.** В корне располагаются `pool/` и `dists/<suite>/`. Сгенерируйте `Packages` через `apt-ftparchive packages` или `dpkg-scanpackages`. Поле `Filename` должно указывать путь к пакету от корня дерева. Создайте `Release` с размерами и SHA-256 индексов. Подпишите его как `InRelease` либо подготовьте пару `Release` и `Release.gpg`. Для `Packages`, `Packages.gz` и `Packages.xz` Gateway автоматически выдаёт ссылки `by-hash/SHA256` и `by-hash/SHA512`. Объявите `Acquire-By-Hash: yes` при создании `Release`.
- **DNF.** Разместите подписанные RPM и результат `createrepo_c` в одном дереве. Например, для URL с `el9/$basearch/` подготовьте `el9/x86_64/Packages/` и `el9/x86_64/repodata/`. Подпишите `repomd.xml` отделённой подписью `repomd.xml.asc`. Относительные пути из метаданных сохраняются при публикации.

Готовые примеры сборки, индексации и подписи есть в сценариях для [DEB](tests/e2e/apt.sh) и [RPM](tests/e2e/rpm.sh). Приватные ключи подписи остаются на стороне сборки. Перед установкой администратор доставляет клиенту публичные ключи и сверяет их отпечатки по доверенному каналу.

## Автоиндексация отдельных пакетов из Harbor

В режиме `autoIndex` Gateway читает отдельные OCI-артефакты пакетов и формирует локальные подписанные индексы. Один раз задайте путь Harbor, формат, дистрибутив, архитектуру и ключ подписи по [примеру конфигурации](config/auto-index.example.yaml). Путь клиента выбирает набор ОС. Например, `/apt/debian` обслуживает APT для Bookworm, а `/rpm/rocky/el9/x86_64/` — DNF для EL9 x86‑64. Пакеты `all` и `noarch` входят в соответствующий набор. Gateway проверяет архитектуру и не пытается определять дистрибутив по заголовкам HTTP.

На хосте Gateway нужны `gpg`, ключ подписи индекса в указанном `gpgHome` и права Pull в Harbor. Передайте клиентам публичный ключ подписи индекса. Для публикации DEB установите `apt-ftparchive` из пакета `apt-utils`. Для публикации RPM установите `createrepo_c` и `rpmkeys` и импортируйте доверенные ключи поставщиков RPM в RPM keyring издателя. Издатель проверяет исходную подпись RPM. На клиентах DNF проверяет подпись индекса и подписи устанавливаемых RPM.

Издатель загружает оригинальные пакеты командой `ocipkg push` с правами Pull и Push. Укажите каталог через `-dir`, список путей или оба источника. Gateway и издатель используют отдельные учётные записи. [Подготовка пакетов и публикация через аргументы, окружение и YAML](docs/PUBLISHING.md)

```sh
ocipkg push -config config.local.yaml -repo rocky -dir ./packages/rpm
ocipkg push -config config.local.yaml -repo debian ./packages/*.deb
gateway -config config.local.yaml
```

При публикации `ocipkg push` извлекает метаданные пакета и сохраняет их отдельным OCI-слоем рядом с оригинальным файлом. При запуске и обновлении Gateway запрашивает у Harbor теги, манифесты и метаданные новых записей. По умолчанию проверка выполняется раз в минуту. Gateway подписывает собранные индексы и сохраняет предыдущее поколение при сбое обновления. Старые пути по хешу и URL пакетов доступны в пределах двух предыдущих поколений, пока соответствующие OCI-слои хранятся в Harbor. В рабочем каталоге хранятся индексы и временные файлы текущих загрузок.

После `dnf --refresh makecache` или `apt update` ищите пакеты через `dnf search` или `apt search`. Для поиска используются метаданные. При `dnf install` или `apt install` пакетный менеджер выбирает версии и зависимости и запрашивает нужные файлы. Gateway загружает оригинальные RPM и DEB из Harbor только по запросам этих файлов. Зависимости могут поступать из Harbor и других включённых репозиториев.

Конфигурации с `snapshot: sha256:…` продолжают обслуживать готовые деревья, загруженные через `ocipkg publish`. Для автоматической индексации публикуйте отдельные пакеты через `ocipkg push`. Пакеты из предыдущей версии `ocipkg push` нужно опубликовать повторно, чтобы добавить отдельный слой метаданных.

## Подключение на Linux

Начиная с v1.0.3, DEB и RPM кладут в `/etc/ocipkg/` готовые примеры для локального Gateway на `127.0.0.1:8080`. Команды экспорта публичного ключа и подключения клиента доступны в `gateway --help` и `gateway help`.

| Система | Пример в пакете | Путь после подключения |
|---|---|---|
| Debian 12 amd64 | `/etc/ocipkg/ocipkg-harbor.list.example` | `/etc/apt/sources.list.d/ocipkg-harbor.list` |
| Rocky Linux 9 | `/etc/ocipkg/ocipkg-harbor.repo.example` | `/etc/yum.repos.d/ocipkg-harbor.repo` |

Для APT используйте публичный ключ подписи индекса в `/usr/share/keyrings/ocipkg-harbor.gpg`. Для DNF поместите его в `/etc/pki/rpm-gpg/OCIPKG-LOCAL`. Пример DNF также указывает штатный ключ Rocky Linux для подписей RPM. Перед копированием примера на другой хост измените URL на HTTPS-адрес Gateway. Подставьте имя репозитория и дистрибутив из вашего `gateway.yaml`, если они отличаются от примера.

Добавьте источник APT в `/etc/apt/sources.list.d/company.list`.

```text
deb [signed-by=/usr/share/keyrings/company-apt.gpg] https://packages.example.com/apt/debian bookworm main
```

Для приватного APT-репозитория поместите `machine https://packages.example.com/apt/debian`, `login apt-reader` и `password <пароль>` в отдельные строки файла в `/etc/apt/auth.conf.d/` с правами `0600`. Затем выполните `sudo apt update` и `sudo apt install <пакет>`.

Добавьте репозиторий DNF в `/etc/yum.repos.d/company.repo`.

```ini
[company]
name=Company packages
baseurl=https://packages.example.com/rpm/rocky/el9/$basearch/
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/COMPANY-RPM-GPG-KEY
```

Для приватного DNF-репозитория добавьте параметры `username` и `password` в этот файл и ограничьте его права до `0600`. Затем выполните `sudo dnf makecache` и `sudo dnf install <пакет>`.

Если на Rocky Linux остался `ocipkg-nginx` от стенда со снимком, перенесите настройки на ключ автоиндексации перед первым обновлением метаданных. [Переход на автоиндексацию на Rocky Linux 9](docs/TESTING.md#переход-на-автоиндексацию-на-rocky-linux-9)

## Хранение и проверка

OCI-манифест снимка имеет тип `application/vnd.ocipkg.apt.index.v1` или `application/vnd.ocipkg.rpm.index.v1`. Каждый файл представляет собой слой с SHA-256 исходных байтов, размером и относительным путём в аннотации `org.opencontainers.image.title`. Манифест публикуется после загрузки слоёв. Дайджест манифеста однозначно задаёт дерево, а воспроизводимая повторная публикация использует тот же тег.

Перед выдачей Gateway проверяет весь файл по размеру и SHA-256, используя временный файл на диске. HTTP Range и ETag работают поверх проверенной копии. Настройте `server.stagingDir`, лимит размера и число параллельных скачиваний под доступное место. Лимит OCI-манифеста составляет 4 МиБ.

```sh
go test ./...
pwsh -File tests/e2e/run.ps1
pwsh -File tests/e2e/run.ps1 -AutoIndex
```

Сквозной тест использует Docker Compose, локальный OCI Distribution Registry, чистые Debian 12 и Rocky Linux 9. Он создаёт подписанные пакеты с зависимостями, публикует снимки и устанавливает пакеты штатными APT и DNF через Gateway.

[Инструкция по проверке с Harbor](docs/TESTING.md) содержит команды для релизных бинарников, установки через APT и DNF и диагностики ошибок.

В режиме `-AutoIndex` тест сначала публикует зависимости как отдельные OCI-артефакты, затем добавляет основные пакеты, проверяет обновление индексов без перезапуска и запускает APT и DNF. Доступ клиентов по-прежнему проверяет локальная конфигурация Basic Gateway. Автоиндексы и ограниченная история хранятся на ВМ Gateway.
