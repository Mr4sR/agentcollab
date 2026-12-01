# Deployment

## Coolify (PaaS)

Coolify runs its own Traefik proxy, so use `docker-compose.coolify.yml`, **not**
the root compose file: the root one starts Caddy and binds ports 80/443, which
collides with Traefik on the same host.

Create the resource as **Docker Compose** from the Git repository, then set:

| Field | Value |
| --- | --- |
| Build strategy | Compose |
| Base directory | `/` |
| Docker Compose location | `/docker-compose.coolify.yml` |

Add a domain for the **agentcollab** service at internal port `8080`
(e.g. `https://collab.example.com:8080`). Coolify generates
`SERVICE_PASSWORD_64_POSTGRESDB`, `SERVICE_PASSWORD_REDISDB` and
`SERVICE_URL_AGENTCOLLAB_8080`; the compose file wires them into
`AC_DATABASE_URL`, `AC_REDIS_URL`, `AC_PUBLIC_URL` and `AC_CORS_ORIGINS`.

Override `AC_PUBLIC_URL` and `AC_CORS_ORIGINS` under Environment Variables if you
use a different hostname, and keep `AC_SECURE_COOKIES=true` because Traefik
terminates TLS. Trailing slashes are stripped automatically, so
`https://collab.example.com/` is fine.

First boot: set `AC_SETUP_AUTO=true` under Environment Variables and the
administrator is created automatically (see below). Without it, open the
generated domain and complete the installer.

### Automatic administrator on Coolify

Compose passes a container only the variables its `environment:` lists, so the
Coolify compose file forwards every `AC_SETUP_*` key explicitly. Set
`AC_SETUP_AUTO=true` and deploy; the boot log then contains the credentials:

```
administrator credentials generated — sign in and change the password
  username=admin email=admin@<host>.invalid password=<24 chars>
  saved_to=/app/data/bootstrap-credentials.json
```

Retrieve them with `docker compose logs` (or the Coolify log view) and from
`/app/data/bootstrap-credentials.json` inside the app volume. A password you set
in `AC_SETUP_ADMIN_PASSWORD` is honoured only if it has at least 12 characters;
a shorter or empty value is replaced by a generated one so a stale variable can
never block the first boot. The PostgreSQL and Redis containers are not published; Coolify only
routes the app's port 8080.

**Build must not depend on committed artifacts.** `frontend/dist` is gitignored,
so the Dockerfile builds the dashboard in its own stage and copies it from
there. CI builds the image on every pull request for exactly this reason.

## Topology

```
Internet ──► Caddy (TLS, :80/:443) ──► agentcollab (:8080, internal network)
                                            │
                                            ├──► postgres (:5432, internal only)
                                            └──► redis    (:6379, internal only)
```

Only Caddy publishes ports. PostgreSQL and Redis stay on an internal Docker
network with no host bindings, so they are unreachable from outside the host.

## First deployment

```bash
git clone <repository> agentcollab && cd agentcollab
cp .env.example .env
```

Edit `.env`:

```bash
POSTGRES_PASSWORD=$(openssl rand -base64 32)
REDIS_PASSWORD=$(openssl rand -base64 32)
AC_DOMAIN=collab.example.com
AC_PUBLIC_URL=https://collab.example.com
AC_SECURE_COOKIES=true
ACME_EMAIL=ops@example.com
```

```bash
docker compose up -d --build
docker compose logs -f agentcollab
```

Migrations run on start. Open `https://collab.example.com` and complete the
installer. For unattended provisioning set the `AC_SETUP_*` variables (including
`AC_SETUP_AUTO=true`) before starting.

## Verifying a deployment

```bash
curl -fsS https://collab.example.com/api/v1/health
curl -fsS https://collab.example.com/api/v1/ready
docker compose exec agentcollab /usr/local/bin/agentcollab status
```

`/api/v1/ready` returns 503 until both PostgreSQL and Redis answer, which is what
the container health check and any load balancer should gate on. Prometheus
scrapes `/api/v1/metrics`.

## Operations

| Task | Command |
| --- | --- |
| Follow logs | `docker compose logs -f agentcollab` |
| Restart the app only | `docker compose restart agentcollab` |
| Apply new migrations | re-deploy: migrations run on start |
| Backup the database | `docker compose exec postgres pg_dump -U $POSTGRES_USER $POSTGRES_DB > backup.sql` |
| Restore | `cat backup.sql \| docker compose exec -T postgres psql -U $POSTGRES_USER -d $POSTGRES_DB` |
| Inspect installation state | `docker compose exec agentcollab agentcollab status` |

Back up `postgres-data` **and** the `app-data` volume (it holds the installer's
connection overlay when environment variables are not used). Redis holds leases,
fencing counters and the event fan-out: it is reconstructible, but losing it
while agents hold locks requires those agents to re-acquire.

## Scaling

The server is stateless except for its pools: run several replicas behind Caddy
or a load balancer and point them at the same PostgreSQL and Redis. Correctness
does not depend on a single instance because lock acquisition serializes on the
resource row in PostgreSQL and leases are mirrored in Redis.

Do **not** run more than one installer. Complete installation before scaling
out; the setup lock refuses concurrent sessions by design.

## Hardening checklist

- [ ] `AC_SECURE_COOKIES=true` (required behind TLS)
- [ ] `AC_CORS_ORIGINS` lists only your dashboard origin
- [ ] `AC_PUBLIC_URL` matches the real external URL (used in MCP config output)
- [ ] PostgreSQL and Redis reachable only from the internal network
- [ ] TLS terminated at Caddy with automatic certificates
- [ ] `AC_SETUP_ADMIN_PASSWORD` unset after installation, or the auto-setup
      variables removed entirely
- [ ] Database backups scheduled and a restore rehearsed
- [ ] Log shipping configured (`AC_LOG_LEVEL=info` emits JSON to stdout)

## Upgrading

```bash
git pull
docker compose build agentcollab
docker compose up -d agentcollab
```

Migrations are additive and applied transactionally under an advisory lock; a
failing migration aborts the start with the version name in the log, and the
previous image remains runnable.

## Troubleshooting

**The wizard appears although the database is populated.** The database
connection is not reaching the right database, or `installation_state` was
cleared by hand. Check `agentcollab status` — it prints applied/pending
migrations and both probes.

**`/api/v1/ready` stays 503.** Redis is unreachable. Redis is a hard dependency
for leases; the server refuses traffic rather than issuing locks it cannot
verify. Check `docker compose logs redis` and the password in `AC_REDIS_URL`.

**Agents receive `RESOURCE_LOCKED` after a crash.** The lease has not expired
yet. Wait for the TTL, or force-release from **Active Locks** as an
administrator — the action is audited.

**A write fails with `STALE_FENCING_TOKEN`.** The agent's lease was superseded
by a newer holder. The agent must re-acquire the lock and re-read the resource;
this is the protection working, not a bug.
