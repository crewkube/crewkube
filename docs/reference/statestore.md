# StateStore

```yaml
apiVersion: crewkube.com/v1alpha1
kind: StateStore
```

One connection to a Redis or PostgreSQL server that holds the state of its namespace's agents: sessions on either, asynchronous runs on PostgreSQL; long-term memory and knowledge on PostgreSQL. Agents need no field: an Agent with a session-enabled interface uses the store serving `sessions`. Unlike a ToolProvider, the operator connects to the store itself, to check it before any data lands.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: StateStore
metadata:
  name: sessions
  namespace: support
spec:
  type: redis
  url: redis://redis.data.svc:6379
  username: crewkube-support
  credentialRef:
    name: support-redis        # annotated crewkube.com/usable-by: statestore/sessions
    key: password
  serves: [sessions]
```

| Field | Type | Meaning |
|---|---|---|
| `spec.type` | string, required | `redis`: Redis, or a server with the same commands. `postgresql`: PostgreSQL 16 or later. |
| `spec.url` | string, required | `redis://host:port`, or `rediss://` for TLS; `postgresql://host:port/database`, with parameters such as `?sslmode=require`. No user or password in the URL. Use the Service's full name, such as `redis.data.svc`: the operator and the gates resolve it from their own namespaces. |
| `spec.username` | string | The Redis ACL user, default `default`; the PostgreSQL role, required. |
| `spec.credentialRef` | `{name, key}`, required | The user's password. The Secret must list `statestore/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.serves` | list, required | The state the store holds: `sessions`, `runs` and `memory` (PostgreSQL only). |
| `status.serves` | list | The purposes it holds: those of `spec.serves` that no older StateStore claims. |
| `status.vectorSearch` | bool | PostgreSQL: the [pgvector](https://github.com/pgvector/pgvector) extension (`vector`) is installed in the database, in a schema the role may use, so the store can hold [vector memories](agentmemory.md). The database owner installs it once: `CREATE EXTENSION vector;`. |
| `status.lastChecked` | time | When the operator last checked the store. |
| `status.conditions` | list | `Ready`. |

## Checks

The operator checks a store when it or its Secret changes, and every 10 minutes, so a credential widened later is noticed. `Ready` is `False` with:

| Reason | Meaning |
|---|---|
| `StoreConflict` | An older StateStore of the namespace serves the same purpose. It keeps serving; nothing switches silently. |
| `StoreNotIsolated` | Redis: the credential can read or write keys outside `crewkube:<namespace>:`, or run `KEYS` or `SCAN`, which list every namespace's keys. PostgreSQL: the role is a superuser, bypasses row security, may read or write all data, may create schemas, or can use another `crewkube_` schema. |
| `StoreAccessDenied` | The credential cannot write under `crewkube:<namespace>:`, or the password is wrong. PostgreSQL: the schema `crewkube_<namespace>` does not exist, or the role lacks `USAGE` and `CREATE` on it. |
| `StoreUnreachable` | The server does not answer. |
| `SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing` | The credential cannot be used. |

Give each namespace its own Redis user, limited to its key prefix and without commands that see other keys:

```text
ACL SETUSER crewkube-support on >PASSWORD resetkeys ~crewkube:support:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan
```

### PostgreSQL

The database owner creates one schema and one role per namespace; the schema is `crewkube_` and the namespace, with `-` written as `_`. The gates create and migrate their own tables in it (table `crewkube_migrations` records the version) and delete expired sessions every 10 minutes:

```sql
CREATE ROLE crewkube_support LOGIN PASSWORD 'PASSWORD';
CREATE SCHEMA crewkube_support;
GRANT USAGE, CREATE ON SCHEMA crewkube_support TO crewkube_support;
```

### Runs

A PostgreSQL store serving `runs` holds the namespace's new asynchronous runs instead of [AgentRun](agentrun.md) objects: `kubectl get agentruns` no longer shows them, and the gate's HTTP API (`GET /v1/runs`, `kubectl crewkube runs`) is the way to read them. The gates claim queued runs with a conditional update, as with AgentRuns; each gate marks its Pod alive every 30 seconds, and a running run whose Pod was last seen 2 minutes ago is `Interrupted`. Runs are deleted 7 days after they were accepted. Runs of a deleted Agent stay until then. The operator counts queued runs for [OnDemand](../concepts/agent.md#ondemand) agents with the store's credential. Runs already stored as AgentRuns are not moved. Only this store keeps a runner's checkpoints, so only its `Interrupted` runs can be resumed (`POST /v1/runs/{id}:resume`).

There is no in-memory store for development; one Redis or PostgreSQL Pod is enough. Whoever may change a StateStore decides where users' conversations are kept: grant that like access to Secrets. Sessions are not moved when the store changes. `kubectl crewkube user erase` deletes one user's sessions, runs, and memory records from the namespace's stores ([kubectl plugin](kubectl-plugin.md)); on Redis it finds a user's sessions through a set per user under `crewkube:<namespace>:users:`, named by a digest of the user, since the credential may not `SCAN`.
