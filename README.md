# minio-manager

CLI для подготовки MinIO перед деплоем. Храните бакеты, пользователей, IAM-политики и назначения доступа в одном YAML. Утилита сравнит их с кластером, покажет план и применит изменения. Конфигурацию можно читать из файла, Consul KV или Vault KV v2.

```mermaid
flowchart LR
    Y["YAML"] --> V["validate<br/>проверка полей"]
    V --> P["plan<br/>сравнение"]
    M["MinIO и state"] --> P
    P --> A["apply<br/>изменения"]
    A --> L["JSON в stderr"]
```

Каждая команда самостоятельно загружает конфигурацию. `apply` строит свежий план. Проверяйте, что между просмотром и запуском не изменились YAML, секреты и целевой кластер.

## Первый запуск

**1. Соберите утилиту.** Для локальной сборки нужны Make и Go 1.26.12. [Сборка в Docker](docs/docker.md) не требует Go на рабочей машине.

```sh
make build
bin/minio-manager version
bin/minio-manager validate --config configs/example.yaml
```

Для последней команды достаточно локального файла. Она проверит структуру и ссылки без подключения к MinIO и без чтения значений секретов.

**2. Изучите [пример YAML](configs/example.yaml).** На пустом тестовом кластере он создаст шесть прикладных ресурсов и запишет список их имён в `minio-manager-state/backend.json`.

| Бакет | Пользователь | Политика | Доступ |
|---|---|---|---|
| `app-data` | `alice` | `readwrite-app-data` | Список, чтение, запись и удаление объектов |
| `app-data` | `bob` | `readonly-app-data` | Список и чтение объектов |
| `app-logs` | — | — | Новые назначения не заданы. Срок хранения текущих объектов 30 дней |

**3. Выберите тестовый кластер.** Передайте в окружение `MINIO_ENDPOINT`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`, `MINIO_ALICE_PASSWORD` и `MINIO_BOB_PASSWORD`. Например, адресом может быть `https://minio.example.com:9000`. Для запуска через Job см. [Kubernetes и Consul](docs/kubernetes.md).

```sh
bin/minio-manager validate --online --config configs/example.yaml
bin/minio-manager plan --config configs/example.yaml
```

Ожидаемый план на пустом кластере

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

**4. Примените проверенный конфиг и повторите план.**

```sh
bin/minio-manager apply --config configs/example.yaml
bin/minio-manager plan --config configs/example.yaml --detailed-exitcode
```

Для неизменённого примера ожидаются `(no changes)` и код `0`. Служебный бакет не входит в счётчик прикладных ресурсов. Пример итоговой записи

```json
{"time":"2026-12-22T22:25:08.379720661Z","level":"INFO","msg":"apply complete: 6 created, 0 updated, 0 deleted, 0 failed, 0 warnings in 2.716s"}
```

## Перед первым запуском в общем кластере

> **Важно.** По умолчанию state включён. Для существующих ресурсов с отличиями потребуется проверить владельца. `plan --adopt` покажет, какие ресурсы конфигурация примет под управление. У `apply --adopt` принятие и обновление происходят за один запуск.

| Если вы хотите… | Что выбрать |
|---|---|
| Обновлять только ресурсы собственного state | Оставьте `state.enabled: true` и выделите отдельный `state.path` |
| Синхронизировать пароли из Secret при каждом запуске Job | `state.enabled: false` с режимом `allow`. Возможна перезапись одноимённых пользователей других команд |
| Прерывать запуск при конфликте настроек | `management.existing_resources: fail-on-conflict` |
| Создавать только отсутствующие ресурсы | `management.existing_resources: create-only` |

При переходе на текущую версию проверьте `users[].enabled`. Пропущенное поле означает `true` даже для ранее отключённой учётной записи. Пустой набор назначений активного пользователя снимает прямые политики без `--prune`.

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
