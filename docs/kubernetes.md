# Запуск перед деплоем

Job читает YAML из Consul и применяет его перед запуском приложения.
Для этого примера достаточно одного Secret с именем `minio-manager` в пространстве имён Job. Отдельный ConfigMap не требуется.

```mermaid
flowchart LR
   V["Vault"] --> E["External Secrets Operator"]
   E --> S["Secret minio-manager"]
   S -->|envFrom| J["Job"]
   C["Consul KV"] -->|YAML| J
   J -->|apply| M["MinIO"]
```

## 1. Подготовьте Secret

| Ключ | Пример или назначение |
|---|---|
| `SPRING_CLOUD_CONSUL_URL` | `http://consul-server.consul.svc.cluster.local:8500` |
| `CONSUL_PATH_TO_EMDR` | `config/emdr/minio-manager`. Если документ находится в самом ключе `config`, укажите `config` |
| `CONSUL_HTTP_TOKEN` или `CONSUL_TOKEN` | Токен чтения при использовании ACL |
| `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY` | Подключение менеджера к MinIO |
| `EMDR_BACKEND_PASSWORD` | Пароль пользователя приложения |

Имена переменных адреса и ключа можно менять в `args`. Ключи подключения к MinIO и пароль пользователя можно переименовать в ссылках `env://` внутри YAML. Дополнительная переменная `SPRING_CLOUD_CONSUL_HOST` не требуется, если есть полный URL.

## 2. Задайте Job

Замените образ на опубликованную [сборку](docker.md).
External Secrets Operator должен создать Secret до запуска Pod.
В `CONSUL_PATH_TO_EMDR` укажите полный ключ с YAML, включая имя записи.

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: minio-manager
spec:
  backoffLimit: 1
  template:
    spec:
      restartPolicy: Never
      terminationGracePeriodSeconds: 90
      containers:
        - name: minio-manager
          image: registry.example.com/team/minio-manager:qa-redos8
          envFrom:
            - secretRef:
                name: minio-manager
          args:
            - apply
            - --consul-addr=$(SPRING_CLOUD_CONSUL_URL)
            - --consul-key=$(CONSUL_PATH_TO_EMDR)
```

## 3. Сохраните YAML в указанном ключе Consul

Пример выдаёт пользователю право читать объекты с известными именами.
Для просмотра списка объектов добавьте `s3:ListBucket` по [образцу](../configs/example.yaml).

```yaml
state:
  enabled: false
minio:
  endpoint: minio.storage.svc.cluster.local:9000
  access_key: env://MINIO_ACCESS_KEY
  secret_key: env://MINIO_SECRET_KEY
users:
  - name: emdr-backend
    password: env://EMDR_BACKEND_PASSWORD
buckets:
  - name: emdr-documents
    access:
      - policy: emdr-read-documents
        users: [emdr-backend]
policies:
  - name: emdr-read-documents
    statements:
      - effect: Allow
        actions: [s3:GetObject]
        resources: ["arn:aws:s3:::emdr-documents/*"]
```

## 4. Проверьте перед деплоем

При первом запуске замените `apply` в аргументах новой Job на `plan`.
Проверьте конечный адрес, имена и назначения. При выключенном state режим
`allow` обновляет совпадающие имена. Прямые назначения, отсутствующие в YAML,
снимаются. Для общего кластера рассмотрите [managed-only](configuration.md#существующие-ресурсы).

После обновления секрета дождитесь синхронизации и запускайте новую Job.
В режиме без state и с `allow` она применит пароль из окружения нового Pod.
При включённом state используйте `--rotate-password emdr-backend` для явной
ротации. Дождитесь успешного завершения Job до запуска приложения.

## 5. Запустите Job перед синхронизацией в Argo CD

Чтобы Argo CD подготовил бакеты до обновления приложения, добавьте две аннотации в `metadata` самой Job из шага 2. Сохраните её имя и блок `spec`.

```yaml
metadata:
  name: minio-manager
  annotations:
    argocd.argoproj.io/hook: PreSync
    argocd.argoproj.io/hook-delete-policy: BeforeHookCreation
```

При полной синхронизации Argo CD удалит предыдущую Job с тем же именем и запустит новую. Если `apply` завершится с ошибкой, Argo CD остановит синхронизацию до обновления приложения. При выборочной синхронизации хуки не запускаются.

До запуска `PreSync` подготовьте пространство имён, ключ с YAML в Consul и актуальный Secret. Если External Secrets Operator получает новый манифест только на этапе `Sync` того же приложения, Job может прочитать прежний пароль или не найти Secret. В таком случае синхронизируйте секреты заранее, например в отдельном приложении Argo CD.

Подробнее о [фазах синхронизации и хуках Argo CD](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-waves/).
