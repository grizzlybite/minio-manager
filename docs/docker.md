# Сборка и запуск контейнера

Выполняйте команды из корня проекта с установленными Make и Docker. Выберите один из двух вариантов. Оба собирают `./cmd/minio-manager` с Go 1.26.12, `CGO_ENABLED=0` и одним набором метаданных версии.

| Команда | Базовый образ | Имя при `TAG=local` | UID:GID |
|---|---|---|---|
| `make docker-build TAG=local` | `scratch` | `minio-manager:local` | `65532:65532` |
| `make docker-build-redos8 TAG=local` | `registry.red-soft.ru/redos8c/ubi-micro:8.0-261222` | `minio-manager:local-redos8` | `10001:0` |

При прямом вызове Docker укажите Dockerfile явно. Контекст сборки для обоих вариантов — корень репозитория.

```sh
docker build -f docker/Dockerfile.redos8 -t minio-manager:local-redos8 .
docker build -f docker/Dockerfile.scratch -t minio-manager:local .
```

## Сборка релиза через GoReleaser

Если в настройках GitHub Actions заданы оба секрета `DOCKERHUB_USERNAME` и `DOCKERHUB_TOKEN`, при выпуске релиза GoReleaser собирает `grizzlybite/minio-manager` на базе РЕД ОС 8 для `linux/amd64` и `linux/arm64`. Образ получает тег из Git (например, `v1.0.0`) и `latest`. Вариант `scratch` по-прежнему доступен через `make docker-build`.

Для локальной проверки нужны Go 1.26.12, GoReleaser с поддержкой `dockers_v2` и Docker Buildx. Выполните из корня проекта в чистом рабочем каталоге без предыдущей сборки в `dist/`.

```sh
goreleaser check
goreleaser release --snapshot
docker run --rm --read-only grizzlybite/minio-manager:latest-amd64 version
```

В режиме `--snapshot` образы остаются локальными. На ARM64 используйте тег `latest-arm64`. GoReleaser передаёт готовый бинарник в [docker/Dockerfile.redos8](https://github.com/grizzlybite/minio-manager/blob/main/docker/Dockerfile.redos8) через этап `goreleaser`. При сборке через Make тот же Dockerfile компилирует приложение из исходников.

## Проверить сборку РЕД ОС

```sh
make docker-build-redos8 TAG=local
docker run --rm --read-only minio-manager:local-redos8 version
docker run --rm --read-only \
  -v "$PWD/configs/example.yaml:/config.yaml:ro" \
  minio-manager:local-redos8 validate --config /config.yaml
```

В образе уже задан `ENTRYPOINT`. После имени образа укажите команду и флаги. Проверка выводит JSON с `configuration valid`. Пользователь контейнера должен иметь право читать смонтированный файл.

## Параметры Make

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `IMAGE` | `minio-manager` | Имя репозитория без тега, можно с адресом реестра |
| `VERSION` | `git describe --tags --always --dirty` или `dev` | Версия внутри бинарника |
| `TAG` | Значение `VERSION` | Базовый тег. Для РЕД ОС автоматически добавляется `-redos8` |
| `COMMIT` | Короткий хеш Git или `none` | Идентификатор исходников в `version` |
| `DATE` | Текущее время UTC | Дата сборки в `version` |

Собрать оба варианта с одинаковой версией можно одной командой. Образы останутся локально.

```sh
make docker-build docker-build-redos8 IMAGE=registry.example.com/team/minio-manager VERSION=dev TAG=qa
```

## Корпоративный центр сертификации

Для РЕД ОС поместите публичные корневые сертификаты в PEM с расширением `.crt` в `docker/redos8/anchors/` и пересоберите образ. На этапе сборки выполняется `update-ca-trust`. Каталог может оставаться пустым. Закрытые ключи туда не помещайте. Вариант `scratch` использует системный набор сертификатов из сборочного образа Alpine.

## Проверить подключение

Используйте сетевое имя MinIO, доступное **из контейнера**. Адрес `localhost` внутри контейнера указывает на его собственное сетевое окружение. Передайте значения через переменные окружения хоста.

```sh
docker run --rm --read-only \
  -v "$PWD/configs/example.yaml:/config.yaml:ro" \
  -e MINIO_ENDPOINT -e MINIO_ACCESS_KEY -e MINIO_SECRET_KEY \
  -e MINIO_ALICE_PASSWORD -e MINIO_BOB_PASSWORD \
  minio-manager:local-redos8 plan --config /config.yaml
```

После проверки плана замените `plan` на `apply`. Для `import` можно перенаправить stdout в файл на хосте. [Все параметры CLI](cli.md)
