# AgentCollab

**Coordinate Agents. Eliminate Conflicts. Work Together.**

AgentCollab is a multi-agent collaboration server, an MCP server and an
administration dashboard in one deployable unit. Agents from any provider —
OpenAI, Anthropic, Gemini, Cursor, Copilot, LangChain, LangGraph, CrewAI,
AutoGen, or a custom runtime — register here, claim work, lock shared
resources, and coordinate through one authoritative layer.

```
 React dashboard ──┐
                   ├──► Go HTTP server ──┬── Auth / Workspace / Agent / Task
 MCP clients ──────┘        │            ├── Locking (fencing + leases)
                            │            ├── Context / Decisions / Messaging
                            │            └── Conflict detection & resolution
                            │
                       PostgreSQL        Redis
                    (system of record)   (leases, fencing, events, rate limits)
```

The MCP server and the REST API call the same services, so authorization and
business rules exist exactly once.

---

## Quick start (Docker)

```bash
git clone <repository> agentcollab
cd agentcollab
cp .env.example .env            # set POSTGRES_PASSWORD and REDIS_PASSWORD
docker compose up -d
```

Open the configured domain. On first start the database has no installation
record, so the installer wizard appears instead of a login page:

1. **Welcome** → claim the setup session.
2. **Requirements** → live PostgreSQL, Redis, migration, permission and storage checks.
3. **Database** → test and save the connection (only needed when it is not already reachable).
4. **Redis** → test and save.
5. **Administrator** → first account, Argon2id hashed, becomes Super Administrator.
6. **Organization** → first organization and workspace.
7. **Application** → name, public URL, timezone, lock TTL, session expiry, registration policy.
8. **Complete** → the setup endpoints lock, and the dashboard becomes available.

The wizard is the only way in while installation is incomplete; two browsers
cannot both install because the state row is locked per session and the
completion path re-checks that no administrator exists.

### Deploying on Coolify or another PaaS

Use `docker-compose.coolify.yml` (no Caddy, no published ports) and point the
platform's proxy at the app's internal port 8080. The root `docker-compose.yml`
is for self-hosting where Caddy owns ports 80/443. Details in
`deployments/README.md`.

### Zero-configuration first boot

Set one variable and the first boot creates a working administrator:

```bash
AC_SETUP_AUTO=true docker compose up -d
```

Nothing else is required:

- username defaults to `admin`
- email defaults to `admin@<host>.invalid` (a reserved domain that can never
  receive mail, only identify the account)
- password is generated (24 characters, no ambiguous glyphs) and printed once in
  the boot log, then written to `$AC_DATA_DIR/bootstrap-credentials.json` with
  mode `0600`

```bash
docker compose logs agentcollab | grep "credentials generated"
# {"level":"WARN","msg":"administrator credentials generated …",
#  "username":"admin","email":"admin@…invalid","password":"…","login_url":"…"}
```

To choose the credentials yourself, set any of `AC_SETUP_ADMIN_USERNAME`,
`AC_SETUP_ADMIN_EMAIL`, `AC_SETUP_ADMIN_PASSWORD` (12+ characters) — the rest is
still generated. Installation never runs twice: a restart logs
`automatic setup skipped: installation already completed` and the account is
untouched.

### Headless CLI

```bash
agentcollab setup     # interactive; passwords are read without echo
agentcollab status    # installation state, migrations, dependency probes
agentcollab mcp stdio # stdio MCP bridge for local clients
```

---

## Local development

Requirements: Go 1.26+, Node 22+, PostgreSQL 13+, Redis 6+.

```bash
cp .env.example .env  # set AC_DATABASE_URL to your local database
make build            # dashboard + server
make run              # API on :8080

# or run the UI with hot reload against the API
cd frontend && npm install && npm run dev   # :5173, proxies /api and /mcp
```

```bash
make test              # unit tests with the race detector
make test-integration  # concurrency tests against real PostgreSQL and Redis
make lint              # go vet + frontend typecheck
```

---

## Configuration

Every setting is an environment variable; see `.env.example` for the full list.

| Variable | Default | Purpose |
| --- | --- | --- |
| `AC_DATABASE_URL` | — | PostgreSQL DSN. Empty starts installation mode. |
| `AC_REDIS_URL` | `redis://127.0.0.1:6379/0` | Redis DSN for leases and events. |
| `AC_HTTP_ADDR` | `:8080` | Listen address. |
| `AC_PUBLIC_URL` | `http://localhost:8080` | Public URL used in links and MCP config. |
| `AC_DATA_DIR` | `./data` | Writable directory for the config overlay. |
| `AC_SECURE_COOKIES` | `false` | Set `true` behind HTTPS. |
| `AC_SESSION_TTL` / `AC_REMEMBER_TTL` | `12h` / `720h` | Session lifetimes. |
| `AC_DEFAULT_LOCK_TTL` | `5m` | Default agent lock lease. |
| `AC_MAX_BODY_BYTES` | `1048576` | Global request body cap. |
| `AC_CORS_ORIGINS` | `http://localhost:5173` | Allowed browser origins. |
| `AC_FRONTEND_DIR` | `./frontend/dist` | Dashboard build directory. |
| `AC_SETUP_*` | — | Unattended installation values. |

Secrets are read from the environment or the `0600` overlay written by the
installer (`$AC_DATA_DIR/config.json`, connection settings only). The API never
returns credentials, and audit details are scrubbed of secret-shaped keys.

---

## Connecting agents

Register an agent in the dashboard (**Agents → Register agent**) or via MCP, and
store the returned `ac_agent_…` key — it is shown once. Agents authenticate with
it as a Bearer token; identity and workspace are derived from the key, never
from tool arguments.

### Streamable HTTP

```json
{
  "mcpServers": {
    "agentcollab": {
      "type": "http",
      "url": "https://your-domain/mcp",
      "headers": { "Authorization": "Bearer ac_agent_<prefix>_<secret>" }
    }
  }
}
```

### stdio

```json
{
  "mcpServers": {
    "agentcollab": {
      "command": "agentcollab",
      "args": ["mcp", "stdio"],
      "env": { "AC_AGENT_API_KEY": "ac_agent_<prefix>_<secret>" }
    }
  }
}
```

### Tools

Agent: `register_agent`, `get_agent`, `list_agents`, `update_agent_status`.
Tasks: `create_task`, `claim_task`, `release_task`, `update_task`, `get_task`,
`list_tasks`, `handover_task`.
Resources: `acquire_lock`, `release_lock`, `check_lock`, `heartbeat_lock`,
`write_resource`, `get_resource_history`.
Collaboration: `send_message`, `broadcast_message`, `request_assistance`,
`get_messages`, `get_agent_activity`.
Context and decisions: `read_context`, `write_context`, `search_context`,
`publish_decision`, `get_decisions`, `approve_decision`, `reject_decision`.
Conflicts: `raise_conflict`, `get_conflict`, `list_conflicts`,
`resolve_conflict`, `escalate_conflict`.
Workspace: `get_workspace`, `get_workspace_status`, `get_workspace_agents`.

Resources are also exposed: `agentcollab://workspace/overview` and
`agentcollab://workspace/{workspace_id}/context/{key}`.

---

## How conflicts are prevented

Three mechanisms cooperate; none of them is last-write-wins by default.

**Atomic task claiming.** Claims run inside a transaction that locks the task
row and carries the precondition in the `UPDATE`. Two agents racing for one task
produce exactly one winner; the loser gets `TASK_ALREADY_CLAIMED` with the owner.

**Leases with fencing tokens.** Each acquisition serializes on the resource row
and consumes the resource's next fencing token. The lease lives in PostgreSQL
(authoritative, so an expired lease never blocks a legitimate holder) and is
mirrored in Redis through Lua scripts for cross-instance fast paths and
heartbeats. Every write presents its token:

```
RESOURCE_LOCKED      another live holder exists; the response carries the owner and retry_after
LOCK_EXPIRED         the lease lapsed before the write committed
STALE_FENCING_TOKEN  a newer lease superseded this writer
VERSION_CONFLICT     the resource changed since it was read
```

Rejected writes are recorded as conflicts in their own transaction, so the
rejection is auditable even though the write rolled back.

**Versioned shared state.** Context entries carry a version; passing
`expected_version` turns a concurrent update into `VERSION_CONFLICT` instead of
a silent overwrite. `MERGE` resolutions must list `verified_files`, and the
platform records that assertion rather than claiming to have merged anything.

Conflicts move through an explicit workflow — prevent, detect, resolve
(`RETRY`, `REBASE`, `MERGE`, `HANDOVER`, `HUMAN_APPROVAL`, `ACCEPT_OWNER`,
`REJECT_CHANGE`), escalate — and every transition is written to
`conflict_resolutions` and, for administrative actions, to `audit_logs`.

---

## Security

- Argon2id password hashing (`m=64MiB, t=3, p=2`), parameters embedded in the hash.
- HttpOnly, SameSite session cookies for browsers plus a double-submit CSRF
  token on every mutating request; Bearer API keys for machines.
- API keys stored as SHA-256 hashes with a clear-text prefix for identification;
  rotation revokes the previous key in the same transaction.
- Workspace isolation on every read and write, including message recipients and
  task links.
- Role-based access control for users (six roles) and agents (three roles),
  enforced identically over REST and MCP.
- Login and setup rate limiting, account lockout after repeated failures,
  security headers, CSP, CORS allow-list, request body caps and non-leaking
  error messages.
- Audit logging for authentication, agent lifecycle, key rotation,
  force-released locks and settings changes.

---

## Repository layout

```
cmd/server           server, CLI (setup/status/migrate), stdio MCP bridge
internal/auth        Argon2id, sessions, API keys, RBAC
internal/agent       agent registry and credentials
internal/workspace   organizations, workspaces, membership
internal/task        coordination engine and state machine
internal/locking     distributed locks, leases, fencing, write boundary
internal/ctxstore    shared context and decision registry
internal/messaging   workspace messaging and notifications
internal/conflict    detection, resolution, escalation
internal/event       transactional outbox and Redis fan-out
internal/setup       installation wizard and settings
internal/httpapi     REST API, middleware, SSE, SPA hosting
internal/mcpserver   MCP tools, resources, transports
internal/dashboard   aggregate views for the UI
internal/database    pgx pool and versioned migrations
internal/redisx      Redis client and Lua lock scripts
frontend             React + TypeScript + Tailwind dashboard
tests/integration    concurrency and authorization tests
deployments          production topology and operations notes
docs                 architecture, API and agent integration guides
scripts              preflight checks before deploying
```

Migrations apply automatically on start, serialized by a PostgreSQL advisory
lock and recorded in `schema_migrations`. Automatic schema synchronization is
never used.

---

## Verification

```bash
go test -race ./internal/...          # unit tests
go test -race ./tests/integration/... # 18 concurrency/authorization tests
```

The integration suite provisions a throwaway schema per test and covers: two
agents claiming one task, two agents acquiring one exclusive lock, many shared
readers blocking a writer, automatic lease expiry, expired writers, superseded
fencing tokens, concurrent version updates, cross-workspace access, unauthorized
administrative actions, post-installation setup attempts, concurrent first-run
installation, MCP authentication, duplicate event delivery, and database/Redis
outages.

## Documentation

| Document | Purpose |
| --- | --- |
| `PANDUAN.md` | Full Indonesian guide: run, develop, test, publish, deploy, troubleshoot |
| `docs/ARCHITECTURE.md` | Design decisions: locking model, outbox, authorization |
| `docs/API.md` | Every REST endpoint with permissions and error codes |
| `docs/AGENT_INTEGRATION.md` | Operating contract for agents over MCP |
| `deployments/README.md` | Production topology, operations, hardening, upgrades |
| `CONTRIBUTING.md` | How to contribute, and which invariants need tests |
| `SECURITY.md` | How to report a vulnerability |

## License

MIT — see `LICENSE`.
