# StateStore

Concept: [State and memory](../concepts/memory.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: StateStore
```

One connection to a Redis or PostgreSQL server, or an S3-compatible object store, that holds the state of its namespace's agents: sessions, long-term memory, and knowledge on either server, asynchronous runs on PostgreSQL, and [artifacts](#artifacts) on S3. Agents need no field: an Agent with a session-enabled interface uses the store serving `sessions`. Unlike a ToolProvider, the operator connects to the store itself, to check it before any data lands.

```yaml
apiVersion: crewkube.com/v1beta1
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
| `spec.type` | string, required | `redis`: Redis, or a server with the same commands. `postgresql`: PostgreSQL 16 or later. `s3`: an S3-compatible object store. |
| `spec.url` | string, required | `redis://host:port`, or `rediss://` for TLS; `postgresql://host:port/database`, with parameters such as `?sslmode=require`; `https://host/bucket` (or `http://`), with `?region=` when the store needs one (default `us-east-1`). No user or password in the URL. Use the Service's full name, such as `redis.data.svc`: the operator and the gates resolve it from their own namespaces. |
| `spec.username` | string | The Redis ACL user, default `default`; the PostgreSQL role, required; the S3 access key ID, required. |
| `spec.credentialRef` | `{name, key}`, required | The user's password; for S3 the secret access key. The Secret must list `statestore/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.serves` | list, required | The state the store holds: `sessions`, `memory` (long-term memory and knowledge), `runs` (PostgreSQL only), `artifacts` (S3, and only it). |
| `spec.presignedURLs` | bool | S3: callers download artifacts from a presigned URL the gate redirects to, instead of through the gate. The store must be reachable from the callers. |
| `status.serves` | list | The purposes it holds: those of `spec.serves` that no older StateStore claims. |
| `status.vectorSearch` | bool | PostgreSQL: the [pgvector](https://github.com/pgvector/pgvector) extension (`vector`) is installed in the database, in a schema the role may use, so the store can hold [vector memories](agentmemory.md). The database owner installs it once: `CREATE EXTENSION vector;`. Redis: the credential may use the Query Engine. |
| `status.lastChecked` | time | When the operator last checked the store. |
| `status.conditions` | list | `Ready`. |

## Checks

The operator checks a store when it or its Secret changes, and every 10 minutes, so a credential widened later is noticed. `Ready` is `False` with:

| Reason | Meaning |
|---|---|
| `StoreConflict` | An older StateStore of the namespace serves the same purpose. It keeps serving; nothing switches silently. |
| `StoreNotIsolated` | Redis: the credential can read or write keys outside `crewkube:<namespace>:`, run `KEYS` or `SCAN`, which list every namespace's keys, or run `FT._LIST`, `FT.DICT*`, or `FT.CONFIG`, which name every namespace's indexes or are shared by all. PostgreSQL: the role is a superuser, bypasses row security, may read or write all data, may create schemas, or can use another `crewkube_` schema. S3: the access key can read or write objects outside `<namespace>/`, or list the whole bucket. |
| `StoreAccessDenied` | The credential cannot write under `crewkube:<namespace>:` (S3: `<namespace>/`, or cannot list or delete there), or the password is wrong. PostgreSQL: the schema `crewkube_<namespace>` does not exist, or the role lacks `USAGE` and `CREATE` on it. |
| `StoreUnsuitable` | Redis serving `memory`: the server has no Query Engine (Redis 8 or later has it built in). |
| `StoreUnreachable` | The server does not answer. |
| `SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing` | The credential cannot be used. |

Give each namespace its own Redis user, limited to its key prefix and without commands that see other keys:

```text
ACL SETUSER crewkube-support on >PASSWORD resetkeys ~crewkube:support:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan
```

For `memory`, Redis 8 or later also lets the user search with its Query Engine, without the commands that see other namespaces' indexes or share data between them:

```text
ACL SETUSER crewkube-support on >PASSWORD resetkeys ~crewkube:support:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan +@search -ft._list -ft.dictadd -ft.dictdel -ft.dictdump -ft.config
```

The gates keep each memory's and knowledge's records as hashes under `crewkube:<namespace>:memory:<name>:` and `crewkube:<namespace>:knowledge:<name>:`, with one index each; they create the indexes themselves under random names, kept in `crewkube:<namespace>:indexes`, because Redis tells anyone whether an index of a given name exists, and Redis deletes a record when it expires. Records are only as durable as the server: run it with persistence (AOF or RDB) and `maxmemory-policy noeviction`, which the operator cannot check without administrative commands. Valkey's search module differs, so a Valkey store serves sessions only.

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

### Artifacts

An `s3` store serving `artifacts` keeps the files runs write ([HTTP API](http-api.md#artifacts)), under `<namespace>/<agent>/<run ID>/<name>` in its bucket. Any S3-compatible store works: AWS S3, Ceph, Garage, SeaweedFS, and others. Give each namespace its own access key, allowed only its prefix, for example on AWS:

```json
{"Version": "2012-10-17", "Statement": [
  {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
   "Resource": "arn:aws:s3:::agents/support/*"},
  {"Effect": "Allow", "Action": "s3:ListBucket", "Resource": "arn:aws:s3:::agents",
   "Condition": {"StringLike": {"s3:prefix": "support/*"}}}]}
```

The operator deletes the namespace's artifacts 7 days after they were written, at its check every 10 minutes, so the bucket needs no lifecycle rule. The gates hold the access key; runners never see it.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/statestore.md"
