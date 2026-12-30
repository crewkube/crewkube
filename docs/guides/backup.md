# Back up and restore

CrewKube keeps state in three places. Back up each the way it is meant to be kept, and restore in the order below.

!!! info "What you need"

    Access to the cluster's resources and Secrets, and to the namespaces' [StateStores](../reference/statestore.md): `pg_dump` for PostgreSQL, the backup of your Redis operator or provider, and the bucket's versioning for S3.

| What | Where | How to keep it |
|---|---|---|
| Your resources: Agents, Skills, ModelProviders, ToolProviders, StateStores, AgentPolicies, Flows, and the other kinds | The Kubernetes API | In Git, applied by Argo CD, Flux, or `kubectl apply`. What the operator generates from them (Deployments, Services, ConfigMaps, NetworkPolicies, gateways) needs no backup: the operator creates it again. |
| Secrets the resources name: model keys, store credentials | The Kubernetes API | The way you keep other Secrets, for example External Secrets or Sealed Secrets. Never plain in Git. |
| Conversations, memory, knowledge, runs, and artifacts | The namespace's [StateStores](../reference/statestore.md) | The store's own backup, below. |

Without a StateStore for runs, asynchronous runs are [AgentRun](../reference/agentrun.md) objects with their payloads in status. A cluster backup such as an etcd snapshot or Velero keeps them; GitOps does not, since nobody writes them by hand. Synchronous runs are never stored.

## PostgreSQL

Each namespace has its own schema, `crewkube_<namespace>` with `-` written as `_`, holding its sessions, runs, memory, and knowledge. Dump one namespace with `pg_dump` as the database owner:

```bash
pg_dump -U crewkube -d crewkube -n crewkube_support -Fc -f support.dump
```

The dump keeps the tables, the migration version the gates check (`crewkube_migrations`), the role's grants, and the vector columns. Use your usual tool for whole-database backups and point-in-time recovery, such as CloudNativePG backups, pgBackRest, or your provider's snapshots.

To restore, create the namespace's role first if it is gone (with the password in the StateStore's Secret), then restore as the owner:

```bash
pg_restore -U crewkube -d crewkube support.dump
```

The gates use the restored tables at once: there is nothing to restart.

## Redis

Run Redis with persistence (AOF or RDB; [StateStore](../reference/statestore.md)), and back up its files as your Redis operator or provider documents. The search index definitions are saved with the data, and Redis rebuilds the indexes when it loads them. A Redis store holds the keys of many namespaces under `crewkube:<namespace>:`, so a restore is for the whole server.

## Artifacts

Artifacts are objects under `<namespace>/` in the S3 bucket. Use the bucket's versioning or replication. Each artifact records when it was written: one older than 7 days is not served, restored or not.

## Restore order

1. The stores: restore PostgreSQL, Redis, and the bucket.
2. CrewKube: [install](../getting-started/install.md) the same version.
3. The Secrets.
4. Your resources from Git: StateStores and ModelProviders first, then the rest. An Agent whose store is not ready yet waits (`SessionStoreUnavailable`, `MemoryStoreUnavailable`, or `RunStoreUnavailable`) and rolls out once it is.

Runs that were running when the backup was taken come back as they were stored. Their Pods are gone, so they are marked `Interrupted`; on PostgreSQL, a run with a checkpoint can be resumed (`POST /v1/runs/{id}:resume`).
