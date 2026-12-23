# minio-manager

[Русский](README.md) · **English** · [Quick start](#quick-start) · [Example YAML](configs/example.yaml) · [Kubernetes Job](docs/kubernetes.md)

`minio-manager` is a GitOps CLI for managing MinIO buckets, users and IAM policies with YAML manifests.

## Features

- Create buckets with optional Object Lock.
- Configure quotas, tags, versioning and object expiration.
- Manage users, passwords and access permissions.
- Load YAML from a file, Consul KV or Vault KV v2.
- Read secrets from environment variables and Vault.
- Validate YAML and report errors with field names and line numbers.
- Preview and apply changes across one or more clusters.
- Export existing resources to YAML.
- Track resource ownership with [state](#state-and-shared-clusters).

## Quick start

**Prebuilt binary.** Download the [archive for your platform](https://github.com/grizzlybite/minio-manager/releases/latest) and the [minimal configuration](https://raw.githubusercontent.com/grizzlybite/minio-manager/main/configs/minimal.yaml). Extract the archive, add the executable directory to your `PATH` and save the configuration as `configs/minimal.yaml`.

**Build from source** (Go 1.26.12 and Make). The repository includes the minimal configuration.

```sh
git clone https://github.com/grizzlybite/minio-manager.git
cd minio-manager
make build
export PATH="$PWD/bin:$PATH"
```

**First run.** Validate the configuration offline.

```sh
minio-manager validate --config configs/minimal.yaml
```

Set `MINIO_ENDPOINT` (the S3 API endpoint), `MINIO_ACCESS_KEY` and `MINIO_SECRET_KEY` in your environment. Review the plan against a test cluster.

```sh
minio-manager plan --config configs/minimal.yaml
```

On an empty cluster, `apply` creates the `demo-data` bucket with versioning enabled and a 10 GiB quota. By default, the CLI also creates a [state bucket](#state-and-shared-clusters).

```sh
minio-manager apply --config configs/minimal.yaml
minio-manager plan --config configs/minimal.yaml --detailed-exitcode
```

If nothing has changed, the second plan prints `(no changes)` and exits with code `0`.

## Who can access a bucket?

The [full example](configs/example.yaml) lists policy assignments under each bucket's `access` field. The `policies` section defines permissions. The `users` section defines accounts and references their secrets.

```yaml
buckets:
  - name: app-data
    access:
      - policy: readwrite-app-data
        users: [alice]
      - policy: readonly-app-data
        users: [bob]
```

| Bucket | User | Permissions and settings |
|---|---|---|
| `app-data` | `alice` | List, read, write and delete objects |
| `app-data` | `bob` | List and read objects |
| `app-logs` | No assignments | Current objects expire after 30 days |

Set `MINIO_ALICE_PASSWORD` and `MINIO_BOB_PASSWORD` before running `plan` or `apply` with this file. On an empty cluster, the example creates two buckets, two users and two policies. It records their names in `minio-manager-state/backend.json`.

## GitOps and CI/CD

Run `validate` in CI and review `plan` against the target cluster before deployment. Each `apply` reads the configuration and queries MinIO again. Use the same YAML revision, cluster and flags that you used for the plan.

In the [Argo CD example](docs/kubernetes.md), a Kubernetes Job runs before the application update. It reads YAML from Consul and loads credentials from a Secret via `envFrom`.

```mermaid
flowchart LR
    G[Git] --> A[Argo CD]
    A -->|PreSync| J["Job: minio-manager apply"]
    C[Consul KV] -->|YAML| J
    V[Vault] --> E[External Secrets Operator] --> S[Kubernetes Secret]
    S -->|envFrom| J
    J -->|Configures| M[MinIO]
    J -->|Success| D[Deploy application]
```

The Secret must exist before the Job starts. If `apply` fails, Argo CD stops the sync before updating the application.

The CLI checks for drift once per run. Schedule `plan --detailed-exitcode` to detect manual changes between deployments.

| Exit code | Result |
|---|---|
| `0` | No planned changes |
| `1` | Error |
| `2` | Changes planned |
| `130` | Interrupted by a signal |

The plan goes to stdout. By default, the CLI writes JSON logs to stderr. After applying the full example to an empty cluster, expect a summary like this one.

```json
{"time":"2026-12-22T22:25:08.379720661Z","level":"INFO","msg":"apply complete: 6 created, 0 updated, 0 deleted, 0 failed, 0 warnings in 2.716s"}
```

## Why use minio-manager if you already use Terraform?

Several applications can share a MinIO cluster. The platform team provisions the cluster while each application team updates permissions with its own releases. Terraform can manage the infrastructure, and each application pipeline can run `minio-manager` with a single binary and a YAML file.

If you already review bucket and policy changes alongside infrastructure changes in Terraform, it makes sense to keep them there. Give each resource one owner. If both tools manage the same policy, one may undo changes made by the other.

## State and shared clusters

**State is a JSON object in the same MinIO cluster.** Its default location is `s3://minio-manager-state/default.json`. It lists the buckets, users and policies the CLI created or adopted. It contains no passwords, secret keys or IAM policy documents. Each new Pod reads the object from MinIO, so you do not need a PVC for state.

**When is it created?** With state enabled, `plan` only reads the object. On the first write, `apply` creates the state bucket if missing and enables versioning on the new bucket. It leaves existing bucket settings unchanged. The CLI writes state only when the list of managed resources changes. Updating a quota alone creates no new state version.

**Who has access?** The CLI uses the same MinIO credentials it uses to manage resources. MinIO policies determine access. Permissions on `app-data` alone grant no access to state. Check for policies covering all buckets and restrict write access to the Job's account. Tampering with the list can cause the CLI to update another team’s resources or delete them when run with `--prune`.

Use a separate `state.path` for each configuration. This example selects `s3://minio-manager-state/teams/emdr/prod.json`.

```yaml
state:
  enabled: true
  bucket: minio-manager-state
  path: teams/emdr/prod.json
```

Separate paths alone provide no access control. Run one `apply` at a time. See the [sample JSON, permissions and recovery guide](docs/state.md) (in Russian).

### Disabling state

Set `state.enabled: false` to skip reading and writing state. Any existing state object stays in MinIO.

| Behavior | State enabled (default) | State disabled |
|---|---|---|
| Default mode for existing resources | `managed-only` | `allow` |
| Updates by name | Only resources tracked in this state | `allow` can overwrite other teams' resources |
| Existing user passwords | Explicit rotation with `--rotate-password` | `allow` writes passwords on every run. The plan may return `2` even if passwords are unchanged |
| `--adopt` and `--prune` | Available | Unavailable |

Review `plan --adopt` before taking ownership. The same `apply --adopt` run may also update those resources. Set `management.existing_resources` to `create-only` to skip updates or `fail-on-conflict` to stop on conflicting settings.

> **Review access before applying.** Omitting `users[].enabled` defaults to `true` even for previously disabled accounts. Direct policy assignments combine `users[].policies` and `buckets[].access`. Removing the last assignment of a policy to a user can revoke that policy without `--prune`.

## Documentation

The detailed guides are in Russian.

- [Configuration reference](docs/configuration.md) and [JSON Schema](schemas/minio-manager.schema.json)
- [CLI and exit codes](docs/cli.md)
- [Docker](docs/docker.md) and [Kubernetes](docs/kubernetes.md)
- [Ownership and recovery](docs/state.md), [security](docs/security.md) and [troubleshooting](docs/troubleshooting.md)
- [Architecture](docs/architecture.md) and [development](docs/development.md)

## License

[GNU Affero General Public License](LICENSE), version 3 or any later version at your option (`AGPL-3.0-or-later`). Release archives include [third-party notices](THIRD_PARTY_NOTICES.txt). Source code is available under the corresponding [release tag](https://github.com/grizzlybite/minio-manager/releases).
