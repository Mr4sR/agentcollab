#!/usr/bin/env bash
# Preflight checks before deploying AgentCollab. Verifies the toolchain, the
# dashboard build, the module graph and (optionally) live dependencies.
#
#   ./scripts/preflight.sh
#   AC_DATABASE_URL=... AC_REDIS_URL=... ./scripts/preflight.sh
set -euo pipefail

fail() { printf '\033[31m✗ %s\033[0m\n' "$1" >&2; exit 1; }
ok()   { printf '\033[32m✓ %s\033[0m\n' "$1"; }
warn() { printf '\033[33m! %s\033[0m\n' "$1"; }

command -v go >/dev/null 2>&1 || fail "go is not installed"
GO_VERSION=$(go env GOVERSION)
ok "toolchain: $GO_VERSION"

command -v node >/dev/null 2>&1 || fail "node is not installed"
ok "node: $(node --version)"

[[ -f go.sum ]] || fail "go.sum missing; run go mod tidy"
go mod verify >/dev/null || fail "module verification failed"
ok "go modules verified"

if [[ ! -f frontend/dist/index.html ]]; then
  warn "dashboard not built; run: cd frontend && npm ci && npm run build"
else
  ok "dashboard build present"
fi

go vet ./... || fail "go vet reported issues"
ok "go vet clean"

if command -v docker >/dev/null 2>&1; then
  ok "docker: $(docker --version | cut -d, -f1)"
else
  warn "docker not found; the compose deployment is unavailable here"
fi

if [[ -n "${AC_DATABASE_URL:-}" ]]; then
  if go run ./cmd/server status 2>&1 | grep -q "database: connected"; then
    ok "database reachable"
  else
    fail "database unreachable: check AC_DATABASE_URL"
  fi
fi

if [[ -n "${AC_REDIS_URL:-}" ]]; then
  if go run ./cmd/server status 2>&1 | grep -q "redis:.*connected"; then
    ok "redis reachable"
  else
    fail "redis unreachable: check AC_REDIS_URL"
  fi
fi

printf '\nPreflight complete. Next: docker compose up -d\n'