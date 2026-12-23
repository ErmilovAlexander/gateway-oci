# Подготовка и публикация пакетов в Harbor

Для режима `autoIndex` публикуйте готовые бинарные `.deb` и `.rpm` через `ocipkg push`. Утилита сама извлекает метаданные и загружает в Harbor исходный пакет и OCI-манифест. Gateway подхватывает новые теги и обновляет каталог APT или DNF.

Команда `ocipkg push` с выбором каталога и прямыми параметрами Harbor доступна в пакетах [1.0.3-2 для Linux x86-64](https://github.com/ErmilovAlexander/gateway-oci/releases/tag/v1.0.3-2).

## 1. Подготовьте пакеты

Берите пакеты из репозиториев для целевого дистрибутива, его выпуска и архитектуры. Размещайте Debian 12 и Rocky Linux 9 в отдельных OCI-путях. При включённых системных репозиториях зависимости могут устанавливаться из них. Для изолированного клиента соберите набор зависимостей под его базовую систему и проверьте установку с включённым только вашим источником.

### DEB для Debian 12

На Debian 12 нужной архитектуры установите `apt-utils` и скачайте пакеты в отдельный каталог. В примере явно перечислены два пакета nginx. `apt download` скачивает указанные файлы, а для заполнения набора зависимостей можно использовать `apt-get --download-only install` в отдельной среде с той же базовой системой.

```bash
sudo apt update
sudo apt install apt-utils
mkdir -p packages/deb
(cd packages/deb && apt download nginx nginx-common)
dpkg-deb -f packages/deb/nginx_*_amd64.deb Package Version Architecture
```

Для собственного проекта со структурой `debian/` установите его зависимости сборки, выполните `dpkg-buildpackage -us -uc -b` из корня проекта и передайте бинарные `.deb` из родительского каталога. `ocipkg` использует `apt-ftparchive` для чтения полей пакета и зависимостей. При автоиндексации Gateway подписывает индекс ключом APT из своей конфигурации.

### RPM для Rocky Linux 9

На Rocky Linux 9 подготовьте подписанные пакеты. Для пакетов из Rocky используйте его штатные репозитории и публичный ключ сборки. `--resolve --alldeps` скачивает зависимости, включая уже установленные на машине издателя. [Документация DNF download](https://dnf-plugins-core.readthedocs.io/en/latest/download.html)

```bash
sudo dnf install dnf-plugins-core createrepo_c rpm
sudo rpmkeys --import /etc/pki/rpm-gpg/RPM-GPG-KEY-Rocky-9
mkdir -p packages/rpm
dnf download --resolve --alldeps --arch=x86_64,noarch --downloaddir ./packages/rpm nginx
rpmkeys --checksig ./packages/rpm/*.rpm
```

Для собственного RPM установите `rpm-build` и `rpm-sign`, соберите бинарный пакет командой `rpmbuild -bb` с вашим spec-файлом и подпишите результат через `rpmsign --addsign`. Импортируйте соответствующий публичный ключ в RPM keyring издателя. Клиентам нужен публичный ключ поставщика RPM и публичный ключ индекса Gateway. При публикации `ocipkg` проверяет подпись RPM и извлекает метаданные через `createrepo_c`. Для репозиториев, которым нужна модульная метаинформация DNF, используйте готовый снимок репозитория с соответствующими метаданными.

## 2. Подготовьте доступ к Harbor

Создайте проект, например `linux-packages`, и робота издателя с правами **Pull Repository** и **Push Repository**. Укажите полный логин робота. Gateway продолжает использовать свою учётную запись с правом чтения. Для внутреннего CA передайте его публичный PEM-сертификат. [Учётные записи роботов Harbor](https://goharbor.io/docs/2.14.0/working-with-projects/project-configuration/create-robot-accounts/)

Целевой `ociPath` должен совпадать с путём в конфиге Gateway. Например, `linux-packages/apt/bookworm/nginx` для DEB и `linux-packages/rpm/el9/nginx` для RPM.

## 3. Опубликуйте файлы

### Вариант A. Адрес Harbor и путь в аргументах

```bash
ocipkg push \
  -harbor https://harbor.example.com \
  -oci-path linux-packages/rpm/el9/nginx \
  -ca-file /path/to/harbor-ca.crt \
  -username 'robot$linux-packages+publisher' \
  -password-file /run/secrets/harbor-publisher \
  -dir ./packages/rpm
```

В файле пароля должна быть одна строка с секретом робота. Ограничьте доступ к файлу правами `0600`. Для публичного доверенного CA параметр `-ca-file` можно опустить.

### Вариант B. Настройки из окружения и список файлов

```bash
export HARBOR_ENDPOINT=https://harbor.example.com
export HARBOR_OCI_PATH=linux-packages/apt/bookworm/nginx
export HARBOR_CA_FILE=/path/to/harbor-ca.crt
export HARBOR_USERNAME='robot$linux-packages+publisher'
read -rsp 'Harbor publisher password: ' HARBOR_PASSWORD
printf '\n'
export HARBOR_PASSWORD

ocipkg push ./packages/deb/nginx_*.deb ./packages/deb/nginx-common_*.deb
unset HARBOR_PASSWORD
```

Для секрета в файле можно задать `HARBOR_PASSWORD_FILE`. Флаг `-password-file` задаёт путь явно. При подключении по аргументам флаги адреса, OCI-пути, CA и имени пользователя имеют приоритет над значениями из окружения.

### Вариант C. Настройки из YAML

Можно использовать существующий `gateway.yaml` или сохранить минимальную конфигурацию издателя в `publisher.yaml`.

```yaml
registries:
  harbor:
    endpoint: https://harbor.example.com
    caFile: /path/to/harbor-ca.crt
    usernameEnv: HARBOR_USERNAME
    passwordEnv: HARBOR_PASSWORD
repositories:
  debian:
    format: apt
    registry: harbor
    ociPath: linux-packages/apt/bookworm/nginx
  rocky:
    format: rpm
    registry: harbor
    ociPath: linux-packages/rpm/el9/nginx
```

Передайте данные издателя в указанных переменных окружения или укажите файл пароля. Затем опубликуйте файлы.

```bash
ocipkg push -config ./publisher.yaml -repo debian -dir ./packages/deb
ocipkg push -config ./publisher.yaml -repo rocky ./packages/rpm/*.rpm
```

В автоматизации путь YAML и имя репозитория можно задать переменными `OCIPKG_CONFIG` и `OCIPKG_REPO`. С флагом `-repo` по умолчанию используется `/etc/ocipkg/gateway.yaml`.

### Как выбираются файлы

- `-dir` рекурсивно выбирает обычные файлы пакетов в каталоге. Можно одновременно перечислить дополнительные файлы после флагов.
- Один вызов публикует пакеты одного формата в один OCI-путь. При выборе YAML-репозитория учитывается его формат. В прямом режиме формат определяется по расширениям, а для смешанного каталога используйте `-format apt` или `-format rpm` и отдельный OCI-путь для каждого вызова.
- Успешная публикация возвращает JSON с полями `tag` и `digest` для каждого файла. При сбое команда завершится с ошибкой. Уже опубликованные пакеты остаются в Harbor. Повторный запуск переиспользует существующие слои и теги с тем же содержимым.

## 4. Проверьте результат

В Harbor откройте нужный репозиторий проекта и проверьте наличие тегов `pkg-…`. После обновления каталога Gateway выполните `sudo apt update` и `apt search nginx` либо `sudo dnf --refresh search nginx`. Для публикации готового дерева с подписанными индексами используйте `ocipkg publish` в [режиме снимков](TESTING.md).

Все параметры доступны через `ocipkg push --help`.
