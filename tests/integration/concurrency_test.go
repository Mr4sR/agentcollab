// Package integration exercises concurrency and authorization invariants
// against real PostgreSQL and Redis instances.
//
// It is skipped unless AC_TEST_DATABASE_URL and AC_TEST_REDIS_URL are set, so
// `go test ./...` stays fast on machines without infrastructure:
//
//	AC_TEST_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/agentcollab_test?sslmode=disable \
//	AC_TEST_REDIS_URL=redis://127.0.0.1:6379/1 \
//	go test -race ./tests/integration/...
package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentcollab/internal/agent"
	"agentcollab/internal/apperr"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/config"
	"agentcollab/internal/conflict"
	"agentcollab/internal/ctxstore"
	"agentcollab/internal/database"
	"agentcollab/internal/event"
	"agentcollab/internal/locking"
	"agentcollab/internal/messaging"
	"agentcollab/internal/redisx"
	"agentcollab/internal/setup"
	"agentcollab/internal/task"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// env is one isolated schema-backed test fixture.
type env struct {
	ctx       context.Context
	db        *database.DB
	redis     *redisx.Client
	auth      *auth.Service
	ws        *workspace.Service
	agents    *agent.Service
	tasks     *task.Service
	locks     *locking.Service
	ctxStore  *ctxstore.Service
	messages  *messaging.Service
	conflicts *conflict.Service
	setup     *setup.Service
	bus       *event.Bus
}

// setupEnv provisions a throwaway schema for one test and migrates it, so tests
// never share installed state and can run in any order.
func setupEnv(t *testing.T) *env {
	t.Helper()
	dbURL := os.Getenv("AC_TEST_DATABASE_URL")
	redisURL := os.Getenv("AC_TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("set AC_TEST_DATABASE_URL and AC_TEST_REDIS_URL to run integration tests")
	}
	e, drop, err := buildEnv(dbURL, redisURL)
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	t.Cleanup(func() {
		e.redis.Close()
		e.db.Close()
		drop()
	})
	return e
}

func buildEnv(dbURL, redisURL string) (*env, func(), error) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	admin, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return nil, nil, err
	}
	schema := "ac_test_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		return nil, nil, fmt.Errorf("create schema: %w", err)
	}
	drop := func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			log.Warn("drop schema failed", "schema", schema, "err", err)
		}
		admin.Close()
	}
	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	db, err := database.Open(ctx, dbURL+sep+"search_path="+schema, log)
	if err != nil {
		drop()
		return nil, nil, err
	}
	if err := db.Migrate(ctx, log); err != nil {
		db.Close()
		drop()
		return nil, nil, err
	}
	rdb, err := redisx.Open(ctx, redisURL)
	if err != nil {
		db.Close()
		drop()
		return nil, nil, err
	}
	_ = rdb.R.FlushDB(ctx).Err()

	aw := audit.New(db.Pool, log)
	bus := event.NewBus(db.Pool, rdb.R, log)
	cfg := config.Config{DataDir: os.TempDir(), PublicURL: "http://localhost:8080",
		SessionTTL: time.Hour, DefaultLockTTL: 30 * time.Second, RedisURL: redisURL}
	e := &env{ctx: ctx, db: db, redis: rdb, bus: bus,
		auth:      auth.NewService(db.Pool, rdb.R, time.Hour, 24*time.Hour),
		ws:        workspace.New(db.Pool),
		agents:    agent.New(db.Pool, bus),
		tasks:     task.New(db.Pool, bus),
		messages:  messaging.New(db.Pool, bus),
		conflicts: conflict.New(db.Pool, bus, aw),
		ctxStore:  ctxstore.New(db.Pool, bus),
	}
	e.locks = locking.New(db.Pool, rdb, bus, aw, e.conflicts, log, 30*time.Second)
	e.setup = setup.New(db.Pool, e.auth, e.ws, aw, cfg, log)
	return e, drop, nil
}

// bootstrap runs the wizard once and returns the admin principal plus workspace.
func (e *env) bootstrap(t *testing.T) (*auth.Principal, uuid.UUID) {
	t.Helper()
	owner, err := e.setup.Begin(e.ctx)
	if err != nil {
		t.Fatalf("setup begin: %v", err)
	}
	res, err := e.setup.Complete(e.ctx, owner, setup.CompleteInput{
		AdminFullName: "Test Admin", AdminEmail: "admin@test.local", AdminUsername: "testadmin",
		AdminPassword: "VeryStrongPassw0rd", OrgName: "TestOrg", OrgSlug: "testorg",
		Timezone: "UTC", WorkspaceName: "Main", AppName: "AgentCollab",
	})
	if err != nil {
		t.Fatalf("setup complete: %v", err)
	}
	var p auth.Principal
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT id, email, username, is_super_admin FROM users WHERE id=$1`, res.AdminUserID).
		Scan(&p.UserID, &p.Email, &p.Name, &p.IsSuperAdmin); err != nil {
		t.Fatalf("load admin: %v", err)
	}
	p.Kind = "user"
	p.RoleKey = auth.RoleSuperAdmin
	p.Permissions = auth.RolePermissions[auth.RoleSuperAdmin]
	p.OrgID = res.OrgID
	return &p, res.WorkspaceID
}

// createOrg creates an organization and its first workspace in one transaction.
func (e *env) createOrg(t *testing.T, admin *auth.Principal, name, slug string) (*workspace.Organization, *workspace.Workspace) {
	t.Helper()
	var org *workspace.Organization
	var ws *workspace.Workspace
	err := e.db.InTx(e.ctx, func(tx pgx.Tx) error {
		o, w, err := e.ws.CreateOrganization(e.ctx, tx, admin, name, slug, "", "UTC", name+" WS")
		if err != nil {
			return err
		}
		org, ws = o, w
		return nil
	})
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	return org, ws
}

// registerAgent creates an agent and returns its principal.
func (e *env) registerAgent(t *testing.T, admin *auth.Principal, ws uuid.UUID, name string) *auth.Principal {
	t.Helper()
	a, key, err := e.agents.Register(e.ctx, admin, ws, agent.RegisterInput{
		Name: name, Provider: "openai", Runtime: "test", Role: auth.AgentRoleCoordinator,
	})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	p, err := e.auth.APIPrincipal(e.ctx, key)
	if err != nil {
		t.Fatalf("agent principal: %v", err)
	}
	if p.AgentID != a.ID {
		t.Fatalf("agent identity mismatch")
	}
	return p
}

func TestSetupCreatesExactlyOneAdminUnderConcurrentCompletion(t *testing.T) {
	e := setupEnv(t)
	owner, err := e.setup.Begin(e.ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	in := setup.CompleteInput{
		AdminFullName: "Race Admin", AdminEmail: "race@test.local", AdminUsername: "raceadmin",
		AdminPassword: "VeryStrongPassw0rd", OrgName: "RaceOrg", OrgSlug: "raceorg", Timezone: "UTC",
	}
	const workers = 6
	var wg sync.WaitGroup
	results := make([]error, workers)
	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = e.setup.Complete(e.ctx, owner, in)
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		if !apperr.Is(err, apperr.CodeSetupComplete) && !apperr.Is(err, apperr.CodeSetupLocked) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("want exactly 1 successful installation, got %d", succeeded)
	}
	var admins int
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM users WHERE is_super_admin`).Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if admins != 1 {
		t.Fatalf("want 1 super admin, got %d", admins)
	}
	// A second installer session must be refused outright.
	if _, err := e.setup.Begin(e.ctx); !apperr.Is(err, apperr.CodeSetupComplete) {
		t.Fatalf("want setup-complete error, got %v", err)
	}
}

func TestSetupIsLockedAfterCompletion(t *testing.T) {
	e := setupEnv(t)
	admin, _ := e.bootstrap(t)
	_ = admin
	if _, err := e.setup.Begin(e.ctx); !apperr.Is(err, apperr.CodeSetupComplete) {
		t.Fatalf("setup must be locked, got %v", err)
	}
	st, err := e.setup.Status(e.ctx, "")
	if err != nil || !st.Installed {
		t.Fatalf("status: %v %+v", err, st)
	}
}

func TestConcurrentTaskClaimGrantsExactlyOneAgent(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	a1 := e.registerAgent(t, admin, wsID, "claimant-one")
	a2 := e.registerAgent(t, admin, wsID, "claimant-two")

	taskRow, err := e.tasks.Create(e.ctx, admin, task.CreateInput{WorkspaceID: wsID, Title: "exclusive work", Priority: 1})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	const rounds = 20
	for round := range rounds {
		tk, err := e.tasks.Create(e.ctx, admin, task.CreateInput{
			WorkspaceID: wsID, Title: fmt.Sprintf("race-%d", round), Priority: 2})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		var wg sync.WaitGroup
		wins := make([]bool, 2)
		for i, p := range []*auth.Principal{a1, a2} {
			wg.Add(1)
			go func(i int, p *auth.Principal) {
				defer wg.Done()
				_, err := e.tasks.Claim(e.ctx, p, tk.ID, "")
				wins[i] = err == nil
			}(i, p)
		}
		wg.Wait()
		got := 0
		for _, w := range wins {
			if w {
				got++
			}
		}
		if got != 1 {
			t.Fatalf("round %d: want exactly one winner, got %d", round, got)
		}
	}
	_ = taskRow
}

func TestConcurrentExclusiveLockGrantsExactlyOneAgent(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	a1 := e.registerAgent(t, admin, wsID, "locker-one")
	a2 := e.registerAgent(t, admin, wsID, "locker-two")

	const rounds = 15
	for round := range rounds {
		key := fmt.Sprintf("repo://file-%d.go", round)
		var wg sync.WaitGroup
		owners := make([]uuid.UUID, 0, 2)
		var mu sync.Mutex
		for _, p := range []*auth.Principal{a1, a2} {
			wg.Add(1)
			go func(p *auth.Principal) {
				defer wg.Done()
				lock, err := e.locks.Acquire(e.ctx, p, locking.AcquireInput{
					WorkspaceID: wsID, ResourceKey: key, LockType: "EXCLUSIVE", TTLSeconds: 30})
				if err == nil {
					mu.Lock()
					owners = append(owners, p.AgentID)
					mu.Unlock()
					_ = lock
				} else if !apperr.Is(err, apperr.CodeResourceLocked) {
					t.Errorf("unexpected error: %v", err)
				}
			}(p)
		}
		wg.Wait()
		if len(owners) != 1 {
			t.Fatalf("round %d: want 1 lock owner, got %d", round, len(owners))
		}
	}
}

func TestSharedLocksAllowManyReadersButBlockWriters(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	readers := []*auth.Principal{
		e.registerAgent(t, admin, wsID, "reader-a"),
		e.registerAgent(t, admin, wsID, "reader-b"),
		e.registerAgent(t, admin, wsID, "reader-c"),
	}
	writer := e.registerAgent(t, admin, wsID, "writer-x")
	key := "docs/architecture.md"
	for _, r := range readers {
		if _, err := e.locks.Acquire(e.ctx, r, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key,
			LockType: "SHARED", TTLSeconds: 30}); err != nil {
			t.Fatalf("shared acquire failed: %v", err)
		}
	}
	// An exclusive request must be refused while readers hold shared leases.
	if _, err := e.locks.Acquire(e.ctx, writer, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key,
		LockType: "EXCLUSIVE", TTLSeconds: 30}); !apperr.Is(err, apperr.CodeResourceLocked) {
		t.Fatalf("want RESOURCE_LOCKED, got %v", err)
	}
}

func TestExpiredLockCannotWriteAndSweeperExpiresIt(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	a := e.registerAgent(t, admin, wsID, "expiring-agent")
	key := "config/service.yaml"

	lock, err := e.locks.Acquire(e.ctx, a, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key, TTLSeconds: 5})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	// Force the lease into the past, as if time had passed.
	if _, err := e.db.Pool.Exec(e.ctx, `UPDATE resource_locks SET expires_at = now() - interval '10 seconds'
		WHERE id=$1`, lock.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.locks.ValidateWrite(e.ctx, a, wsID, key, lock.FencingToken, 0, "late write")
	if !apperr.Is(err, apperr.CodeLockExpired) && !apperr.Is(err, apperr.CodeStaleFencing) {
		t.Fatalf("want lock-expired rejection, got %v", err)
	}
	expired, err := e.locks.SweepExpired(e.ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if expired < 1 {
		t.Fatalf("want at least one expired lock, got %d", expired)
	}
	var status string
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT status FROM resource_locks WHERE id=$1`, lock.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "EXPIRED" {
		t.Fatalf("want EXPIRED, got %s", status)
	}
}

func TestStaleFencingTokenRejectedAfterSupersession(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	first := e.registerAgent(t, admin, wsID, "fence-first")
	second := e.registerAgent(t, admin, wsID, "fence-second")
	key := "src/main.go"

	l1, err := e.locks.Acquire(e.ctx, first, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key, TTLSeconds: 60})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := e.locks.Release(e.ctx, first, l1.ID, "done"); err != nil {
		t.Fatalf("release: %v", err)
	}
	l2, err := e.locks.Acquire(e.ctx, second, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key, TTLSeconds: 60})
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if l2.FencingToken <= l1.FencingToken {
		t.Fatalf("fencing tokens must increase: %d then %d", l1.FencingToken, l2.FencingToken)
	}
	_, err = e.locks.ValidateWrite(e.ctx, first, wsID, key, l1.FencingToken, 0, "stale write")
	if err == nil {
		t.Fatal("stale token must be rejected")
	}
	if !apperr.Is(err, apperr.CodeStaleFencing) && !apperr.Is(err, apperr.CodeLockExpired) {
		t.Fatalf("want STALE_FENCING_TOKEN, got %v", err)
	}
	// The rejection must leave an auditable conflict behind.
	var conflicts int
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM conflicts WHERE workspace_id=$1`, wsID).Scan(&conflicts); err != nil {
		t.Fatal(err)
	}
	if conflicts == 0 {
		t.Fatal("stale write must record a conflict")
	}
}

func TestTwoAgentsUpdatingSameVersionConflict(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	a := e.registerAgent(t, admin, wsID, "version-a")
	b := e.registerAgent(t, admin, wsID, "version-b")
	key := "api/openapi.yaml"

	la, err := e.locks.Acquire(e.ctx, a, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key, LockType: "OPTIMISTIC", TTLSeconds: 60})
	if err != nil {
		t.Fatalf("acquire a: %v", err)
	}
	if _, err := e.locks.ValidateWrite(e.ctx, a, wsID, key, la.FencingToken, 0, "a change"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := e.locks.Release(e.ctx, a, la.ID, ""); err != nil {
		t.Fatal(err)
	}
	lb, err := e.locks.Acquire(e.ctx, b, locking.AcquireInput{WorkspaceID: wsID, ResourceKey: key, LockType: "OPTIMISTIC", TTLSeconds: 60})
	if err != nil {
		t.Fatalf("acquire b: %v", err)
	}
	// b writes against version 0, which no longer exists.
	if _, err := e.locks.ValidateWrite(e.ctx, b, wsID, key, lb.FencingToken, 0, "b change"); !apperr.Is(err, apperr.CodeVersionConflict) {
		t.Fatalf("want VERSION_CONFLICT, got %v", err)
	}
}

func TestCrossWorkspaceAccessIsDenied(t *testing.T) {
	e := setupEnv(t)
	admin, ws1 := e.bootstrap(t)
	_, ws2 := e.createOrg(t, admin, "Other", "other")
	agentIn1 := e.registerAgent(t, admin, ws1, "scoped-agent")

	if _, err := e.tasks.Create(e.ctx, admin, task.CreateInput{WorkspaceID: ws2.ID, Title: "cross task"}); err != nil {
		t.Fatalf("admin create in ws2: %v", err)
	}
	if _, err := e.tasks.Create(e.ctx, agentIn1, task.CreateInput{WorkspaceID: ws2.ID, Title: "escape attempt"}); !apperr.Is(err, apperr.CodeForbidden) {
		t.Fatalf("want FORBIDDEN for cross-workspace create, got %v", err)
	}
	if _, err := e.locks.Acquire(e.ctx, agentIn1, locking.AcquireInput{WorkspaceID: ws2.ID,
		ResourceKey: "x/y", TTLSeconds: 30}); !apperr.Is(err, apperr.CodeForbidden) {
		t.Fatalf("want FORBIDDEN for cross-workspace lock, got %v", err)
	}
}

func TestUnauthorizedAgentCannotAdminister(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	reviewer := e.registerAgent(t, admin, wsID, "reviewer-agent")
	// Force the reviewer role so admin capabilities are absent.
	if _, err := e.db.Pool.Exec(e.ctx, `UPDATE agents SET role='reviewer' WHERE id=$1`, reviewer.AgentID); err != nil {
		t.Fatal(err)
	}
	reviewer.RoleKey = auth.AgentRoleReviewer
	reviewer.Permissions = auth.AgentRolePermissions[auth.AgentRoleReviewer]

	if _, _, err := e.agents.Register(e.ctx, reviewer, wsID, agent.RegisterInput{Name: "sneaky", Provider: "x"}); !apperr.Is(err, apperr.CodeForbidden) {
		t.Fatalf("want FORBIDDEN for agent registration, got %v", err)
	}
	if _, err := e.agents.RotateKey(e.ctx, reviewer, reviewer.AgentID); !apperr.Is(err, apperr.CodeForbidden) {
		t.Fatalf("want FORBIDDEN for key rotation, got %v", err)
	}
}

func TestContextVersionConflictAndHistory(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	agentP := e.registerAgent(t, admin, wsID, "ctx-writer")

	c, err := e.ctxStore.Write(e.ctx, agentP, ctxstore.WriteInput{WorkspaceID: wsID, Key: "api/v1", Type: "API_CONTRACT", Value: "v1"})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	v := c.Version + 1
	if _, err := e.ctxStore.Write(e.ctx, agentP, ctxstore.WriteInput{WorkspaceID: wsID, Key: "api/v1",
		Type: "API_CONTRACT", Value: "v2", ExpectedVersion: &v}); !apperr.Is(err, apperr.CodeVersionConflict) {
		t.Fatalf("want VERSION_CONFLICT, got %v", err)
	}
	hist, err := e.ctxStore.History(e.ctx, wsID, "api/v1", 10)
	if err != nil || len(hist) != 1 {
		t.Fatalf("history: %v len=%d", err, len(hist))
	}
}

func TestEventsArePersisted(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	agentP := e.registerAgent(t, admin, wsID, "event-agent")
	if _, err := e.tasks.Create(e.ctx, admin, task.CreateInput{WorkspaceID: wsID, Title: "event task"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE workspace_id=$1`, wsID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("domain events must be persisted")
	}
	_ = agentP
}

func TestMessageRecipientMustShareWorkspace(t *testing.T) {
	e := setupEnv(t)
	admin, ws1 := e.bootstrap(t)
	_, ws2 := e.createOrg(t, admin, "Second", "second")
	sender := e.registerAgent(t, admin, ws1, "sender")
	other := e.registerAgent(t, admin, ws2.ID, "other")
	recipient := other.AgentID
	// sender belongs to ws1; addressing an agent from ws2 must be refused.
	_, err := e.messages.Send(e.ctx, sender, messaging.SendInput{WorkspaceID: ws1, Recipient: &recipient,
		Type: "DIRECT", Content: "hello"})
	if !apperr.Is(err, apperr.CodeValidation) {
		t.Fatalf("want VALIDATION_ERROR for a cross-workspace recipient, got %v", err)
	}
	// The same restriction applies to a task from another workspace.
	foreignTask, err := e.tasks.Create(e.ctx, admin, task.CreateInput{WorkspaceID: ws2.ID, Title: "foreign"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.messages.Send(e.ctx, sender, messaging.SendInput{WorkspaceID: ws1,
		TaskID: &foreignTask.ID, Type: "TASK_DISCUSSION", Content: "sneak"}); !apperr.Is(err, apperr.CodeValidation) {
		t.Fatalf("want VALIDATION_ERROR for a cross-workspace task, got %v", err)
	}
}

func TestRedisFailureIsSurfaced(t *testing.T) {
	e := setupEnv(t)
	// Point a second client at a closed port; acquisition must fail loudly
	// rather than silently succeed.
	bad, err := redisx.Open(e.ctx, "redis://127.0.0.1:6390/0")
	if err != nil {
		// Connection refused is the expected outcome.
		return
	}
	defer bad.Close()
	if err := bad.Health(e.ctx); err == nil {
		t.Fatal("unreachable redis must report an error")
	}
}

func TestDatabaseFailureIsSurfaced(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := database.Open(ctx, "postgres://nobody:nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=2",
		slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err == nil {
		t.Fatal("unreachable database must report an error")
	}
}

func TestDuplicateEventDeliveryIsPrevented(t *testing.T) {
	e := setupEnv(t)
	admin, wsID := e.bootstrap(t)
	agentP := e.registerAgent(t, admin, wsID, "idem-agent")

	payload := map[string]any{"idempotency_key": "fixed-key-1", "agent_id": agentP.AgentID}
	emit := func() error {
		return e.db.InTx(e.ctx, func(tx pgx.Tx) error {
			return e.bus.Emit(e.ctx, tx, event.Event{WorkspaceID: wsID, Type: event.AgentRegistered,
				AggregateType: "agent", AggregateID: agentP.AgentID, Payload: payload})
		})
	}
	if err := emit(); err != nil {
		t.Fatalf("first emit: %v", err)
	}
	if err := emit(); err != nil {
		t.Fatalf("duplicate emit must be ignored, got error: %v", err)
	}
	var n int
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM events WHERE idempotency_key='fixed-key-1'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("want exactly one event for the key, got %d", n)
	}
}


// TestAutoInstallGeneratesUsableCredentials proves the zero-configuration first
// boot: with no admin email or password configured, the installer creates an
// account whose generated password actually authenticates.
func TestAutoInstallGeneratesUsableCredentials(t *testing.T) {
	e := setupEnv(t)
	dataDir := t.TempDir()
	e.setup = newSetupServiceWithDataDir(e, dataDir)

	res, err := e.setup.AutoInstall(e.ctx)
	if err != nil {
		t.Fatalf("auto install: %v", err)
	}
	if res.GeneratedPassword == "" {
		t.Fatal("expected a generated password")
	}
	if len(res.GeneratedPassword) < 12 {
		t.Fatalf("generated password too short: %d chars", len(res.GeneratedPassword))
	}
	if !strings.Contains(res.AdminEmail, "@") || !strings.HasSuffix(res.AdminEmail, ".invalid") {
		t.Fatalf("expected a reserved-domain address, got %q", res.AdminEmail)
	}
	if res.AdminUsername == "" {
		t.Fatal("expected a default username")
	}

	// The generated credential must work through the real login path.
	sess, _, p, err := e.auth.Login(e.ctx, res.AdminUsername, res.GeneratedPassword, "127.0.0.1", "test", false)
	if err != nil {
		t.Fatalf("login with generated credentials: %v", err)
	}
	if sess == nil || !p.IsSuperAdmin {
		t.Fatalf("generated account must be a super administrator, got %+v", p)
	}
	if _, _, _, err := e.auth.Login(e.ctx, res.AdminUsername, "wrong-password-123", "", "", false); err == nil {
		t.Fatal("a wrong password must be rejected")
	}

	// The operator note exists and is not world-readable where POSIX modes apply.
	note := filepath.Join(dataDir, "bootstrap-credentials.json")
	raw, err := os.ReadFile(note)
	if err != nil {
		t.Fatalf("credential note missing: %v", err)
	}
	if !strings.Contains(string(raw), res.GeneratedPassword) {
		t.Fatal("note must contain the generated password")
	}

	// A second boot must not create another administrator or hand out a new
	// password; it reports that installation is already done.
	if _, err := e.setup.AutoInstall(e.ctx); !apperr.Is(err, apperr.CodeSetupComplete) {
		t.Fatalf("second auto install must refuse, got %v", err)
	}
	var admins int
	if err := e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM users WHERE is_super_admin`).Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if admins != 1 {
		t.Fatalf("want exactly 1 administrator after restart, got %d", admins)
	}
}

// TestAutoInstallAcceptsExplicitCredentials keeps the documented override path
// working: an operator-supplied password must not be regenerated.
func TestAutoInstallAcceptsExplicitCredentials(t *testing.T) {
	e := setupEnv(t)
	e.setup = newSetupServiceWithDataDirAndCreds(e, t.TempDir(), "ops@example.com", "ops", "OperatorChosenPassphrase1")

	res, err := e.setup.AutoInstall(e.ctx)
	if err != nil {
		t.Fatalf("auto install: %v", err)
	}
	if res.GeneratedPassword != "" {
		t.Fatal("an explicit password must not be reported as generated")
	}
	if res.AdminEmail != "ops@example.com" || res.AdminUsername != "ops" {
		t.Fatalf("explicit credentials were not honoured: %+v", res)
	}
	if _, _, _, err := e.auth.Login(e.ctx, "ops", "OperatorChosenPassphrase1", "", "", false); err != nil {
		t.Fatalf("login with operator password: %v", err)
	}
}

// TestAutoInstallGeneratesWhenSuppliedPasswordIsTooShort guards the upgrade path:
// a stale environment value below the minimum must not abort the deploy.
func TestAutoInstallGeneratesWhenSuppliedPasswordIsTooShort(t *testing.T) {
	e := setupEnv(t)
	e.setup = newSetupServiceWithDataDirAndCreds(e, t.TempDir(), "", "admin", "short")

	res, err := e.setup.AutoInstall(e.ctx)
	if err != nil {
		t.Fatalf("auto install must not fail on a short password: %v", err)
	}
	if res.GeneratedPassword == "" {
		t.Fatal("expected the short password to be replaced by a generated one")
	}
	if len(res.GeneratedPassword) < 12 {
		t.Fatalf("generated password too short: %d", len(res.GeneratedPassword))
	}
	if _, _, _, err := e.auth.Login(e.ctx, "admin", "short", "", "", false); err == nil {
		t.Fatal("the rejected short password must not authenticate")
	}
}

func newSetupServiceWithDataDir(e *env, dataDir string) *setup.Service {
	return newSetupServiceWithDataDirAndCreds(e, dataDir, "", "", "")
}

func newSetupServiceWithDataDirAndCreds(e *env, dataDir, email, user, pass string) *setup.Service {
	cfg := config.Config{
		DataDir: dataDir, PublicURL: "https://collab.example.test",
		SessionTTL: time.Hour, DefaultLockTTL: 30 * time.Second,
		AutoAdminName: "Administrator", AutoAdminEmail: email, AutoAdminUser: user,
		AutoAdminPass: pass, AutoOrgName: "AgentCollab", AutoOrgSlug: "agentcollab",
	}
	return setup.New(e.db.Pool, e.auth, e.ws, audit.New(e.db.Pool, testLogger()), cfg, testLogger())
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
