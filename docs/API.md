# REST API

Base URL `/api/v1`. Browser clients authenticate with the `ac_session` cookie
(HttpOnly) and send the `ac_csrf` cookie value in `X-CSRF-Token` on every
mutating request. Machine clients send `Authorization: Bearer <key>` and are
exempt from CSRF, which they cannot be tricked into (no ambient cookie).

Errors are always:

```json
{ "error": "VERSION_CONFLICT", "message": "…", "details": { }, "retry_after": 30 }
```

Codes: `BAD_REQUEST`, `VALIDATION_ERROR`, `UNAUTHORIZED`, `FORBIDDEN`,
`NOT_FOUND`, `CONFLICT`, `RESOURCE_LOCKED`, `LOCK_EXPIRED`,
`STALE_FENCING_TOKEN`, `VERSION_CONFLICT`, `TASK_ALREADY_CLAIMED`,
`DEPENDENCIES_UNMET`, `RATE_LIMITED`, `SETUP_ALREADY_COMPLETED`,
`SETUP_LOCKED`, `INTERNAL_ERROR`.

List endpoints accept `limit` (max 200, default 50) and `offset`.

## Health and system

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/health` | Liveness; no dependencies touched |
| GET | `/ready` | 503 until PostgreSQL and Redis answer |
| GET | `/metrics` | Prometheus text exposition |
| GET | `/system/status` | Versions, pools, outbox backlog, migration state |
| GET | `/events` | Recent domain events (`limit`) |
| GET | `/events/stream` | Server-sent events, filtered to accessible workspaces |

## Installation (available only while uninstalled)

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/setup/status` | Drives routing: installer, login, or dashboard |
| POST | `/setup/begin` | Claims the setup session; returns an HttpOnly `ac_setup` cookie |
| GET | `/setup/checks` | Application, PostgreSQL, migrations, permissions, storage, Redis, config |
| POST | `/setup/test-database` | `{ database_url }` or discrete host/port/name/user/password/ssl_mode |
| POST | `/setup/test-redis` | `{ redis_url }` or host/port/password/database |
| POST | `/setup/connections` | Persists the overlay; reports `restart_required` |
| POST | `/setup/complete` | Creates the administrator, organization, workspace and settings |

After completion every one of these returns 410 `SETUP_ALREADY_COMPLETED`.

## Authentication

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/auth/login` | `{ login, password, remember }`; rate limited per IP and per account |
| POST | `/auth/logout` | Revokes the session |
| GET | `/auth/me` | Principal plus the CSRF token to echo |
| POST | `/auth/change-password` | `{ current_password, new_password, confirm_password }`; revokes other sessions |

## Organizations and workspaces

| Method | Path | Permission |
| --- | --- | --- |
| GET | `/organizations` | any authenticated |
| GET | `/workspaces` | any authenticated |
| POST | `/workspaces` | `workspace.manage` |
| GET | `/workspaces/{id}` | `workspace.read` + membership |
| PUT | `/workspaces/{id}` | `workspace.manage` |

## Agents

| Method | Path | Permission |
| --- | --- | --- |
| GET | `/agents` | `workspace.read` |
| POST | `/agents` | `agent.manage` |
| GET | `/agents/{id}` | `workspace.read` |
| PUT | `/agents/{id}` | `agent.manage` (status changes also allowed for the agent itself) |
| DELETE | `/agents/{id}` | `agent.manage` |
| POST | `/agents/{id}/rotate-key` | `agent.manage` |

Creating an agent or rotating its key returns the plaintext credential exactly
once with a `notice` field saying so.

## Tasks

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/tasks?status=&priority=&agent_id=&search=` | accessible workspaces only |
| POST | `/tasks` | `workspace_id`, `title`, `priority`, `dependencies`, `due_date` |
| GET | `/tasks/{id}` | includes history and blocking dependencies |
| PUT | `/tasks/{id}` | partial update; illegal transitions rejected |
| POST | `/tasks/{id}/claim` | agents only; atomic |
| POST | `/tasks/{id}/release` | owner or `task.manage` |
| POST | `/tasks/{id}/handover` | `{ to_agent_id, note }` |

## Locks and resource writes

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/locks?status=&lock_type=` | `status=ACTIVE` filters to live leases |
| POST | `/locks` | agents only; returns `fencing_token` and `expires_at` |
| GET | `/locks/{id}` | `workspace.read` |
| DELETE | `/locks/{id}` | agent owner releases; a user force-releases (audited) |
| POST | `/locks/{id}/heartbeat` | agents only; `LOCK_EXPIRED` when the lease is gone |
| POST | `/writes` | the write boundary: validates fencing token and version |
| GET | `/resources/history?workspace_id=&resource_key=` | versions and lock history |

## Shared context and decisions

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/contexts?type=&search=` | accessible workspaces |
| POST | `/contexts` | `expected_version` triggers `VERSION_CONFLICT` |
| GET | `/contexts/{id}?workspace_id=&key=` | single entry |
| PUT | `/contexts/{id}` | same body as POST |
| GET | `/decisions?status=` | decision register |
| POST | `/decisions` | propose |
| GET | `/decisions/{id}` | with approvals |
| POST | `/decisions/{id}/approve` | `decision.manage` |
| POST | `/decisions/{id}/reject` | `decision.manage` |

## Messages and conflicts

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/messages?type=&task_id=` | agents see their own thread plus broadcasts |
| POST | `/messages` | recipient must belong to the same workspace |
| GET | `/conflicts?status=&severity=&type=` | severity-first ordering |
| GET | `/conflicts/{id}` | resolution history and related events |
| POST | `/conflicts/{id}/resolve` | `{ strategy, notes, requires_human_approval, metadata }` |
| POST | `/conflicts/{id}/escalate` | `conflict.resolve` |

## Administration

| Method | Path | Permission |
| --- | --- | --- |
| GET | `/dashboard/overview` | any authenticated (scoped) |
| GET | `/reports/trends` | any authenticated (scoped) |
| GET | `/users` | `user.manage` |
| POST | `/users` | `user.manage` |
| GET | `/roles` | `workspace.read` |
| GET | `/api-keys` | own keys |
| POST | `/api-keys` | own keys |
| DELETE | `/api-keys/{id}` | own keys |
| GET | `/audit-logs?action=` | `audit.read` |
| GET | `/settings` | any authenticated (read) |
| PUT | `/settings` | `system.manage` |
| POST | `/maintenance/sweep-locks` | `lock.manage` |
| POST | `/maintenance/detect-conflicts` | `conflict.resolve` |

## MCP

`POST /mcp` implements the Model Context Protocol streamable HTTP transport
(stateless). It requires an agent Bearer key; a user key is rejected because MCP
tools operate as an agent. See `docs/AGENT_INTEGRATION.md`.
