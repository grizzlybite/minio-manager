# minio-manager

**Управление бакетами, пользователями и IAM-политиками MinIO из YAML в GitOps и CI/CD.**

[English](#english) · [Скачать](https://github.com/grizzlybite/minio-manager/releases/latest) · [Быстрый старт](#быстрый-старт) · [Пример YAML](configs/example.yaml) · [Kubernetes Job](docs/kubernetes.md)

Сервис загрузки должен записывать файлы в бакет `app-data`, а сервис отчётов — только читать их. Как выдать обоим нужные права до первого запуска в новом окружении? Опишите бакет и права обеих учётных записей рядом с манифестами приложения. Запустите `minio-manager` в пайплайне или Kubernetes Job перед деплоем. Утилита сравнит YAML с текущим состоянием MinIO и применит запланированные изменения.

В [примере конфигурации](configs/example.yaml) назначения видны прямо у бакета. Разрешения каждой политики определены в `policies`, а учётные записи и ссылки на секреты — в `users`.

```yaml
buckets:
  - name: app-data
    access:
      - policy: readwrite-app-data
        users: [alice]
      - policy: readonly-app-data
        users: [bob]
```

## Как встроить в деплой

```mermaid
flowchart LR
    Y["YAML из Git"] --> V["validate в CI"]
    V --> P["plan перед деплоем"]
    M["MinIO"] --> P
    P -->|После проверки| J["Job с apply"]
    J -->|Обновляет ресурсы| M
    J -->|Успех| D["Деплой приложения"]
```

1. **При проверке изменений** запустите `validate` для локального YAML. Команда укажет поле и строку ошибки. Доступ к MinIO и значения секретов на этом этапе не нужны.
2. **Перед деплоем** запустите `plan` с доступом к целевому кластеру. Если кто-то вручную изменил квоту или назначение политики, вы увидите расхождение с YAML.
3. **После проверки плана** запустите `apply` и дождитесь успешного завершения Job. Команда заново читает конфигурацию и MinIO, поэтому используйте ту же ревизию YAML, тот же кластер и те же флаги.

Сравнение выполняется при каждом запуске. Для регулярной проверки расхождений настройте запуск `plan --detailed-exitcode` по расписанию. Код `0` означает отсутствие запланированных операций, `2` — наличие изменений, `1` — ошибку. План выводится в stdout, журналы по умолчанию идут в stderr в формате JSON.

YAML можно также загрузить из **Consul KV** или **Vault KV v2**. В [примере для Kubernetes](docs/kubernetes.md) Job читает конфигурацию из Consul, а пароли получает из Kubernetes Secret через `envFrom`.

## Почему отдельная утилита, если есть Terraform?

Выбор зависит от того, кто отвечает за ресурсы и когда они должны меняться.

| Сценарий | Как организовать управление |
|---|---|
| Бакеты и права уже описаны в Terraform и проходят ревью вместе с инфраструктурой | Продолжайте управлять ими через Terraform. Второй инструмент для тех же ресурсов усложнит разбор изменений. |
| Команда приложения меняет доступ к хранилищу вместе с релизом | Храните YAML рядом с приложением и запускайте один бинарный файл в пайплайне. Для этого шага не требуется инициализировать Terraform и его провайдеры. |
| Платформенная команда разворачивает MinIO, а команды приложений управляют своими бакетами | Terraform может отвечать за кластер, а `minio-manager` — за выделенные приложениям бакеты, пользователей и политики. |

Назначьте каждому ресурсу одного владельца. Если два инструмента управляют одной политикой, следующий запуск одного из них может отменить изменения другого.

## Быстрый старт

**1. Установите CLI.** Скачайте [готовый архив](https://github.com/grizzlybite/minio-manager/releases/latest) для Linux, macOS или Windows и добавьте бинарник в `PATH`. Для команд ниже нужен [пример YAML](configs/example.yaml) по пути `configs/example.yaml`.

Если вы собираете утилиту из исходников, установите Make и Go 1.26.12 и выполните команды в корне проекта. Также доступна [сборка в Docker](docs/docker.md).

```sh
make build
export PATH="$PWD/bin:$PATH"
```

**2. Проверьте конфигурацию локально.**

```sh
minio-manager version
minio-manager validate --config configs/example.yaml
```

На пустом тестовом кластере пример создаст два бакета, двух пользователей и две политики.

| Бакет | Пользователь | Политика | Результат |
|---|---|---|---|
| `app-data` | `alice` | `readwrite-app-data` | Просмотр списка, чтение, запись и удаление объектов |
| `app-data` | `bob` | `readonly-app-data` | Просмотр списка и чтение объектов |
| `app-logs` | — | — | Правило истечения срока хранения текущих объектов через 30 дней |

**3. Просмотрите план.** Задайте `MINIO_ENDPOINT` (например, `https://minio.example.com:9000`), `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`, `MINIO_ALICE_PASSWORD` и `MINIO_BOB_PASSWORD` в окружении процесса.

```sh
minio-manager validate --online --config configs/example.yaml
minio-manager plan --config configs/example.yaml
```

На пустом кластере план выглядит так.

```text
Plan:
  Policies:
    + readwrite-app-data
    + readonly-app-data
  Buckets:
    + app-data
    + app-logs
  Users:
    + alice
    + bob
```

**4. Примените конфигурацию и повторите проверку.**

```sh
minio-manager apply --config configs/example.yaml
minio-manager plan --config configs/example.yaml --detailed-exitcode
```

При первом успешном запуске итоговая запись будет выглядеть примерно так.

```json
{"time":"2026-12-22T22:25:08.379720661Z","level":"INFO","msg":"apply complete: 6 created, 0 updated, 0 deleted, 0 failed, 0 warnings in 2.716s"}
```

Для неизменённого примера повторный план покажет `(no changes)` и вернёт код `0`. Имена созданных ресурсов сохраняются в `minio-manager-state/backend.json`. Служебный бакет не входит в счётчик прикладных ресурсов.

## Перед запуском в общем кластере

По умолчанию включён `state`. Он хранит имена управляемых ресурсов в самом MinIO, поэтому между запусками Job не нужен локальный диск. Для каждой конфигурации выделите отдельный `state.path`. Выполняйте `apply` последовательно.

| Задача | Настройка или команда |
|---|---|
| Обновлять только ресурсы своего state | Оставьте `state.enabled: true` и режим `managed-only` |
| Принять существующие ресурсы под управление | Проверьте `plan --adopt`. Команда `apply --adopt` может сразу обновить принятые ресурсы |
| Остановиться при конфликте настроек | `management.existing_resources: fail-on-conflict` |
| Создать только отсутствующие ресурсы | `management.existing_resources: create-only` |
| Применять пароли из Secret при каждом запуске Job | `state.enabled: false` и режим `allow`. Возможна перезапись одноимённых пользователей других команд |

> **Важно.** При выключенном state в режиме `allow` пароль записывается при каждом `apply`, поэтому повторный план может вернуть `2`. Пропущенное поле `users[].enabled` означает `true` даже для ранее отключённой учётной записи. Удаление прямого назначения из YAML может снять политику без `--prune`.

## Документация

| Задача | Руководство |
|---|---|
| Разобраться в полях YAML, значениях по умолчанию и сбросах | [Справочник конфигурации](docs/configuration.md) · [JSON Schema](schemas/minio-manager.schema.json) |
| Выбрать источник, просмотреть изменения, импортировать ресурсы | [Команды, флаги, переменные и коды возврата](docs/cli.md) |
| Собрать и запустить образы scratch и РЕД ОС 8 | [Docker](docs/docker.md) |
| Подготовить ресурсы перед деплоем | [Kubernetes Job и External Secrets Operator](docs/kubernetes.md) |
| Перенести state, принять или удалить ресурсы | [Владение и восстановление](docs/state.md) |
| Проверить права и секреты | [Границы управления](docs/security.md) |
| Разобрать предупреждение или частичный сбой | [Диагностика](docs/troubleshooting.md) |
| Изменить код и проверить результат | [Архитектура](docs/architecture.md) · [Разработка и тесты](docs/development.md) |

## Лицензия

minio-manager распространяется на условиях [GNU Affero General Public License](LICENSE)
версии 3 или любой более поздней версии по вашему выбору (`AGPL-3.0-or-later`).
[Лицензии сторонних компонентов](THIRD_PARTY_NOTICES.txt) входят в архивы релизов.
Исходный код каждой версии доступен по соответствующему тегу в
[репозитории проекта](https://github.com/grizzlybite/minio-manager/releases).

## English

**Manage MinIO buckets, users and IAM policies from YAML in GitOps and CI/CD pipelines.**

[Download](https://github.com/grizzlybite/minio-manager/releases/latest) · [Example YAML](configs/example.yaml) · [JSON Schema](schemas/minio-manager.schema.json) · [Kubernetes Job](docs/kubernetes.md)

An upload service needs write access to a bucket. A reporting service only needs to read it. Keep those permissions alongside the application manifests and run `minio-manager` before deploying either service. In the [example configuration](configs/example.yaml), the `access` list on `app-data` shows which policy each user receives. The `policies` section defines the permissions.

### Where it fits in a pipeline

- **On a pull request**, run `validate` against the local YAML. It reports configuration errors with line numbers without connecting to MinIO or resolving secrets.
- **Before deployment**, run `plan` against the target cluster to review changes and spot drift. You can load the YAML from a file, Consul KV or Vault KV v2.
- **After review**, run `apply` as a pipeline step or Kubernetes Job. Deploy the application only after the command succeeds. Each invocation reads the configuration and cluster again, so keep the revision, target and flags consistent.

For periodic drift checks, schedule `plan --detailed-exitcode`. Exit code `0` means no changes, `2` means changes are planned and `1` indicates an error. The plan goes to stdout and JSON logs go to stderr by default.

### Why use minio-manager if you already use Terraform?

If your infrastructure team already manages buckets and policies in Terraform, keeping them there gives each resource one owner. A dedicated CLI is useful when the application team needs to change access as part of a deployment. The pipeline can run a single binary with the application's YAML without initializing Terraform providers in that step.

Both tools can coexist. For example, Terraform can provision the MinIO cluster while `minio-manager` manages application buckets and users. Avoid managing the same resource in both tools, as one may undo changes made by the other.

### Quick start

Download a [release](https://github.com/grizzlybite/minio-manager/releases/latest) and put the executable on your `PATH`, or build from the repository root with `make build` and add `bin/` to your `PATH`. Save the [sample file](configs/example.yaml) as `configs/example.yaml`.

```sh
minio-manager validate --config configs/example.yaml
```

For a test cluster, set `MINIO_ENDPOINT`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`, `MINIO_ALICE_PASSWORD` and `MINIO_BOB_PASSWORD` in the environment. Review the plan before applying it.

```sh
minio-manager plan --config configs/example.yaml
```

On an empty cluster the example creates two buckets, two users and two policies. With the example unchanged, the final command should return `0`.

```sh
minio-manager apply --config configs/example.yaml
minio-manager plan --config configs/example.yaml --detailed-exitcode
```

### Shared clusters

By default, `minio-manager` tracks resource ownership in MinIO. The example uses `minio-manager-state/backend.json`. Give each configuration its own state object and run one `apply` at a time. Review `plan --adopt` before taking ownership of existing resources.

With state disabled, the default `allow` mode can update matching resources owned by other teams and writes passwords on every run. Omitting `enabled` enables a user. Removing a direct policy assignment from YAML can revoke access without `--prune`.

Licensed under [AGPL-3.0-or-later](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.txt).
