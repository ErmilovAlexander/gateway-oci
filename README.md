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

[Build Linux packages](https://github.com/ErmilovAlexander/gateway-oci/actions/workflows/build.yml) собирает пакеты при push в рабочие ветки и при push релизных тегов. Ветка `main` исключена из сборки. В разделе **Artifacts** успешного запуска доступен архив `gateway-oci-linux-amd64` с файлами `gateway`, `ocipkg`, DEB, RPM и `SHA256SUMS`. Обычные сборки используют номер запуска Actions в версии пакета. Push тега вида `v1.0.0` задаёт версию пакетов из тега и публикует эти файлы в [GitHub Releases](https://github.com/ErmilovAlexander/gateway-oci/releases) после проверки установки. Проверьте скачанные файлы командой `sha256sum -c SHA256SUMS`. Для запуска бинарников напрямую выполните `chmod +x gateway ocipkg`.

На Debian или Ubuntu установите пакет через `sudo apt install ./oci-package-gateway_*_amd64.deb`. На Rocky Linux или другом совместимом дистрибутиве используйте `sudo dnf install ./oci-package-gateway-*.x86_64.rpm`. Оба пакета устанавливают `/usr/bin/gateway`, `/usr/bin/ocipkg` и пример конфигурации в `/usr/share/doc/oci-package-gateway/`. Создайте рабочую конфигурацию из примера и передайте её через `gateway -config /путь/к/config.yaml`.

## Подготовка дерева репозитория

- **APT.** В корне располагаются `pool/` и `dists/<suite>/`. Сгенерируйте `Packages` через `apt-ftparchive packages` или `dpkg-scanpackages`. Поле `Filename` должно указывать путь к пакету от корня дерева. Создайте `Release` с размерами и SHA-256 индексов. Подпишите его как `InRelease` либо подготовьте пару `Release` и `Release.gpg`. Для `Packages`, `Packages.gz` и `Packages.xz` Gateway автоматически выдаёт ссылки `by-hash/SHA256` и `by-hash/SHA512`. Объявите `Acquire-By-Hash: yes` при создании `Release`.
- **DNF.** Разместите подписанные RPM и результат `createrepo_c` в одном дереве. Например, для URL с `el9/$basearch/` подготовьте `el9/x86_64/Packages/` и `el9/x86_64/repodata/`. Подпишите `repomd.xml` отделённой подписью `repomd.xml.asc`. Относительные пути из метаданных сохраняются при публикации.

Готовые примеры сборки, индексации и подписи есть в сценариях для [DEB](tests/e2e/apt.sh) и [RPM](tests/e2e/rpm.sh). Приватные ключи подписи остаются на стороне сборки. Перед установкой администратор доставляет клиенту публичные ключи и сверяет их отпечатки по доверенному каналу.

## Подключение на Linux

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

## Хранение и проверка

OCI-манифест снимка имеет тип `application/vnd.ocipkg.apt.index.v1` или `application/vnd.ocipkg.rpm.index.v1`. Каждый файл представляет собой слой с SHA-256 исходных байтов, размером и относительным путём в аннотации `org.opencontainers.image.title`. Манифест публикуется после загрузки слоёв. Дайджест манифеста однозначно задаёт дерево, а воспроизводимая повторная публикация использует тот же тег.

Перед выдачей Gateway проверяет весь файл по размеру и SHA-256, используя временный файл на диске. HTTP Range и ETag работают поверх проверенной копии. Настройте `server.stagingDir`, лимит размера и число параллельных скачиваний под доступное место. Лимит OCI-манифеста составляет 4 МиБ.

```sh
go test ./...
pwsh -File tests/e2e/run.ps1
```

Сквозной тест использует Docker Compose, локальный OCI Distribution Registry, чистые Debian 12 и Rocky Linux 9. Он создаёт подписанные пакеты с зависимостями, публикует снимки и устанавливает пакеты штатными APT и DNF через Gateway.

Следующий этап ТЗ включает приём отдельных пакетов, их обнаружение в Harbor, автоматическую генерацию и переключение снимков с удержанием старых ссылок и проверку клиентских прав через Harbor. В текущем срезе сборка индексов выполняется отдельно, а доступ клиентов проверяет локальная конфигурация Basic Gateway. Совместимость с управлением артефактами и retention конкретной версии Harbor проверяется отдельно.
