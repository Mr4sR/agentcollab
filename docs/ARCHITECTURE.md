# Architecture

## Shape

AgentCollab is a modular monolith. Every module owns its tables and exposes a
service with explicit constructor injection; there is no ORM and no global
state. `internal/app` is the only place that knows how the modules fit together
and is reused by tests so they exercise the production graph.

```
                    ┌─────────────────────────────┐
  React dashboard → │  internal/httpapi (REST+SSE)│
  MCP clients    →  │  internal/mcpserver (MCP)   │
                    └──────────────┬──────────────┘
                                   │ identical services, identical rules
   ┌───────────┬───────────┬───────┴────┬───────────┬───────────┬───────────┐
   │ workspace │  agent    │   task     │  locking  │ ctxstore  │ conflict  │
   └───────────┴───────────┴────────────┴───────────┴───────────┴───────────┘
                                   │
                    auth (RBAC) · audit · event (outbox)
                                   │
                        PostgreSQL (truth) · Redis (leases, events)
```

## Why PostgreSQL *and* Redis for locking

Two failure modes drive the design.

*Concurrent acquisition.* Redis alone can decide, but a Redis flush would not
invalidate a lease that a second process believes it holds. PostgreSQL alone
is correct but makes the fast path a row lock per check. So PostgreSQL is
authoritative: `Acquire` opens a transaction, upserts the resource, and takes
`FOR UPDATE` on the resource row. Contenders serialize there, so two agents can
never both observe "no lock" and both insert.

*Stale writers.* A lock that has expired tells you nothing about the version a
slow writer read. Every acquisition consumes the resource's next fencing token
from a row that the preceding line locked, and the write boundary
(`ValidateWrite`) refuses any token that is not the live lease's token for the
caller's own agent. A newer token therefore invalidates every older holder even
after their lock row is gone.

Redis holds the same leases so heartbeats and existence checks are atomic
across instances (`TryExclusive`, `RenewExtends`, `ReleaseIfOwned`, plus a
sorted-set variant for shared readers), and it carries the event fan-out. Redis
being unavailable is a hard error, not a silent bypass: refusing to serve is
safer than issuing locks nobody can verify.

## Shared vs exclusive vs optimistic

| Type | Holders | Blocked by | Blocks |
| --- | --- | --- | --- |
| `EXCLUSIVE` | one | any active lock | any acquisition |
| `SHARED` | many | an active `EXCLUSIVE` | `EXCLUSIVE` acquisition |
| `OPTIMISTIC` | many | nothing | nothing at acquisition; version checked at write |

`OPTIMISTIC` is for resources where the cost of conflict is a retry, not
corruption; it still validates the fencing token and the expected version.

## Events

Domain mutations write an `events` row inside the same transaction as the
mutation (transactional outbox), with an optional unique `idempotency_key` so a
retried request cannot double-publish. A dispatcher claims unpublished rows with
`FOR UPDATE SKIP LOCKED`, marks them published and pushes them to Redis. The
dashboard's SSE endpoint subscribes to that channel, filters events to the
caller's accessible workspaces, and fans out in-process.

Idempotency yields at-least-once delivery: a crash between publish and mark can
duplicate a notification, never lose one — the right trade for a notification
stream, and consumers are told so.

## Authorization

One model, three entry points.

- Users authenticate by session cookie (CSRF-protected) or personal API key.
- Agents authenticate by agent API key; their workspace is bound to the key.
- Both produce an `auth.Principal` carrying `Kind`, `RoleKey`, `Permissions`
  and `IsSuperAdmin`.

`Principal.Require(permission)` is the only gate; REST handlers and MCP tools
both call it, so a tool cannot be more permissive than its endpoint. Workspace
scoping is a second, independent check: services resolve accessible workspace
IDs from the database and every query is filtered by them. Agents are confined
to their bound workspace, and a tool argument naming another workspace is a
`FORBIDDEN` rather than a silent override.

## Conflict lifecycle

```
PREVENT   locks, ownership, dependency checks, permissions
DETECT    version mismatch, superseded fencing token, duplicate claims, agent reports
RESOLVE   RETRY · REBASE · MERGE · HANDOVER · HUMAN_APPROVAL · ACCEPT_OWNER · REJECT_CHANGE
ESCALATE  assign reviewer, notify, request administrator intervention
```

Detection writes a conflict with severity, resource, task and the evidence
(versions and tokens) needed to reason about it. Resolution records the strategy
and the resolver; `MERGE` additionally requires the list of files the resolver
verified, because AgentCollab will not claim to have merged source it has not
inspected. `HUMAN_APPROVAL` moves the conflict to `ESCALATED` rather than
closing it.

## Data model highlights

UUID primary keys; foreign keys on every relation; unique constraints for
identity (`users.email`, `users.username`, `agents(workspace_id, name)`,
`resources(workspace_id, resource_key)`, `contexts(workspace_id, key)`),
idempotency (`events.idempotency_key`) and history such as
`resource_versions(resource_id, version)`. Indexes exist for the dashboard's
access paths: agents by workspace and status, tasks by workspace and status,
active locks by workspace and expiry, events unpublished, audit logs by
organization/workspace/action. Timestamps are `timestamptz`; the API always
serializes UTC and the dashboard renders in the operator's locale.

See `internal/database/migrations/0001_init.sql` for the authoritative schema.

## Deliberate decisions

**Versioned SQL migrations, applied on start.** Serialized by a PostgreSQL
advisory lock, recorded in `schema_migrations`, never auto-synchronized from
structs. A failure aborts startup naming the version.

**Singleton tool registration per request over MCP.** The MCP server is built
per HTTP request (stateless transport), which keeps sessions from leaking agent
identity between callers at the cost of re-registering the tool set — negligible
next to the tool call itself.

**The installer is available only while uninstalled.** Completion is a single
transaction that re-checks the administrator count, so a concurrent installer
cannot produce a second administrator, and afterwards every setup endpoint
returns 410.

**No last-write-wins default.** Overwriting is an explicit resolution strategy
chosen by a human or by an agent that recorded why.
