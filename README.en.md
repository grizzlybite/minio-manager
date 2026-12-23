# minio-manager

[Русский](README.md) · **English** · [Download](https://github.com/grizzlybite/minio-manager/releases/latest) · [Quick start](#quick-start) · [Example YAML](configs/example.yaml) · [Kubernetes Job](docs/kubernetes.md)

`minio-manager` prepares buckets, users and IAM policies on an existing MinIO cluster before an application deploys. Describe the resources in YAML and run the CLI in a CI/CD pipeline or a Kubernetes Job. Use `plan` to review changes and `apply` to make them.

For example, an upload service needs to write files to `app-data`, while a reporting service only needs read access. Keep the permissions alongside your application manifests so you can review both in one pull request and grant access before either service starts.

## Features

| Task | What the CLI does |
|---|---|
| Configure buckets | Create buckets, set quotas, tags, versioning and object expiration. Enable Object Lock at creation time |
| Manage access | Create and update IAM policies, assign them to users, enable or disable accounts and rotate passwords |
| Load configuration | Read YAML from a file, Consul KV or Vault KV v2. Resolve secrets from environment variables or Vault |
| Review changes | Report YAML errors with field names and line numbers. Compare the desired configuration with one or more MinIO clusters |
| Import existing resources | Export the current configuration to YAML with `import` |
| Track ownership | Optionally store managed resource names in MinIO. Deleting managed resources requires `--prune` |

## Quick start

**1. Install the CLI.** Download a [release archive](https://github.com/grizzlybite/minio-manager/releases/latest) for Linux, macOS or Windows. Extract it, add the directory containing the executable to your `PATH` and run the commands below from the directory containing `configs/`. If your archive lacks that directory, save the [minimal example](configs/minimal.yaml) as `configs/minimal.yaml`.

To build from source, install Make and Go 1.26.12, run `make build` from the repository root and add `bin/` to your `PATH`. You can also [build a Docker image](docs/docker.md).

**2. Validate the configuration.** The [minimal example](configs/minimal.yaml) defines one versioned bucket with a 10 GiB quota.

```yaml
buckets:
  - name: demo-data
    versioning: true
    quota_gb: 10
```

Local validation requires neither cluster access nor secret values.

```sh
minio-manager version
minio-manager validate --config configs/minimal.yaml
```

**3. Select a test cluster.** Set these environment variables.

| Variable | Value |
|---|---|
| `MINIO_ENDPOINT` | S3 API endpoint, for example `https://minio.example.com:9000` |
| `MINIO_ACCESS_KEY` | Access key for the account managing MinIO |
| `MINIO_SECRET_KEY` | Secret key for that account |

```sh
minio-manager plan --config configs/minimal.yaml
```

On an empty cluster the plan lists one new bucket.

```text
Plan:
  Buckets:
    + demo-data
```

**4. Apply the configuration and check again.** By default the CLI also creates a state bucket and records `demo-data` in `minio-manager-state/default.json`. On a shared cluster, review [ownership settings](#state-and-shared-clusters) first.

```sh
minio-manager apply --config configs/minimal.yaml
minio-manager plan --config configs/minimal.yaml --detailed-exitcode
```

If nothing has changed since the first run, the second plan prints `(no changes)` and exits with code `0`.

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
