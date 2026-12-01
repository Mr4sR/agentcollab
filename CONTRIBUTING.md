# Contributing

Thanks for helping make multi-agent collaboration less fragile.

## Before you start

- Open an issue for anything larger than a bug fix, so the design can be
  discussed before code exists.
- Install the toolchain from `PANDUAN.md` §2 (Go 1.26+, Node 22+).
- Run `make build`, `make lint`, `make test` once to confirm a green baseline.

## What we look for

**Correctness at the concurrency boundaries.** Locks, claims, version checks and
event dispatch are the reason this project exists. A change to
`internal/locking`, `internal/task` or `internal/event` needs a test that would
fail without it — ideally a race-sensitive one under `-race`.

**One rule, one place.** Business rules live in the service layer. REST handlers
and MCP tools must call the same service function; never re-implement a
permission check or a validation in a transport.

**Workspace isolation is not optional.** Every query that returns tenant data
filters by the caller's accessible workspace IDs. If you add a query, add the
filter and, where relevant, a test proving cross-workspace access fails.

**No last-write-wins by default.** Conflicts are resolved by an explicit,
recorded strategy. Do not add silent overwrites.

## Pull requests

1. Branch from `main`, keep the diff focused.
2. Include tests: unit tests for logic, integration tests for anything touching
   PostgreSQL, Redis, locking or authorization.
3. Update docs when behaviour or configuration changes (`README.md`,
   `docs/API.md`, `docs/AGENT_INTEGRATION.md`, `PANDUAN.md`).
4. Make sure `make lint`, `make test` and `make test-integration` pass locally.
5. Write a commit message that states the change and why: `fix(locking): reject
   heartbeats from superseded tokens`.

## Reporting security issues

Do not open a public issue. Use GitHub's private vulnerability reporting on the
repository, or email the maintainer listed in `SECURITY.md`.

## Code style

- Go: `gofmt`, `go vet`, explicit constructor injection, no global state.
- TypeScript: strict mode, no `any` in new code, TanStack Query for server state.
- Comments explain *why* (an invariant, a race, a trade-off), not what the next
  line does.
