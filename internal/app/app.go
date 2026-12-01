// Package app wires every module into one running application. It exists so
// cmd/server stays a thin main and so integration tests can construct the exact
// production graph against a test database.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agentcollab/internal/agent"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/config"
	"agentcollab/internal/conflict"
	"agentcollab/internal/ctxstore"
	"agentcollab/internal/dashboard"
	"agentcollab/internal/database"
	"agentcollab/internal/event"
	"agentcollab/internal/httpapi"
	"agentcollab/internal/locking"
	"agentcollab/internal/mcpserver"
	"agentcollab/internal/messaging"
	"agentcollab/internal/metrics"
	"agentcollab/internal/redisx"
	"agentcollab/internal/setup"
	"agentcollab/internal/task"
	"agentcollab/internal/workspace"

)

// App is a fully constructed AgentCollab instance.
type App struct {
	Config config.Config
	Log    *slog.Logger

	DB    *database.DB
	Redis *redisx.Client

	Auth      *auth.Service
	Audit     *audit.Writer
	Bus       *event.Bus
	Workspace *workspace.Service
	Agents    *agent.Service
	Tasks     *task.Service
	Locks     *locking.Service
	Context   *ctxstore.Service
	Messages  *messaging.Service
	Conflicts *conflict.Service
	Dash      *dashboard.Service
	Setup     *setup.Service
	MCP       *mcpserver.Server
	HTTP      *httpapi.Server

	// Metrics is the Prometheus registry served at /api/v1/metrics.
	Metrics *metrics.Registry
}

// New builds the application, connects dependencies and runs migrations.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	a := &App{Config: cfg, Log: log, Metrics: metrics.New()}
	if cfg.DatabaseURL == "" {
		// The sentinel lets main distinguish "not installed yet" (serve the
		// wizard) from a genuine dependency failure.
		return nil, fmt.Errorf("%w: open the installation wizard and save the connection, or set AC_DATABASE_URL",
			ErrNotConfigured)
	}
	db, err := database.Open(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return nil, err
	}
	a.DB = db
	if err := db.Migrate(ctx, log); err != nil {
		db.Close()
		return nil, err
	}
	rdb, err := redisx.Open(ctx, cfg.RedisURL)
	if err != nil {
		db.Close()
		return nil, err
	}
	a.Redis = rdb

	a.Auth = auth.NewService(db.Pool, rdb.R, cfg.SessionTTL, cfg.RememberTTL)
	a.Audit = audit.New(db.Pool, log)
	a.Bus = event.NewBus(db.Pool, rdb.R, log)
	a.Workspace = workspace.New(db.Pool)
	a.Agents = agent.New(db.Pool, a.Bus)
	a.Tasks = task.New(db.Pool, a.Bus)
	a.Messages = messaging.New(db.Pool, a.Bus)
	a.Conflicts = conflict.New(db.Pool, a.Bus, a.Audit)
	a.Locks = locking.New(db.Pool, rdb, a.Bus, a.Audit, a.Conflicts, log, cfg.DefaultLockTTL)
	a.Context = ctxstore.New(db.Pool, a.Bus)
	a.Dash = dashboard.New(db.Pool, a.Workspace, a.Agents, a.Tasks, a.Locks, a.Conflicts, a.Bus, a.Audit,
		rdb.Health, db.Health, cfg.PublicURL, setup.Version)
	a.Setup = setup.New(db.Pool, a.Auth, a.Workspace, a.Audit, cfg, log)

	a.MCP = mcpserver.New(mcpserver.Deps{
		Log: log, Auth: a.Auth, Workspace: a.Workspace, Agents: a.Agents, Tasks: a.Tasks,
		Locks: a.Locks, Context: a.Context, Messages: a.Messages, Conflicts: a.Conflicts,
		Events: a.Bus, Version: setup.Version,
	})

	// Event bridge: Redis pubsub -> SSE subscribers. One goroutine per app, so
	// dashboard streams do not each hold a Redis connection.
	a.startEventBridge(ctx)

	a.HTTP = httpapi.New(httpapi.Deps{
		Log: log, Auth: a.Auth, Setup: a.Setup, Secure: cfg.SecureCookies,
		CORSOrigins: cfg.CORSOrigins, PublicURL: cfg.PublicURL, MaxBody: cfg.MaxBodyBytes,
		MCPHandler: a.MCP.HTTPHandler(),
		Ready:      a.ready,
		System:     a.SystemStatus,
		Metrics:    a.renderMetrics,
		OnRequest:   a.countRequest,
		Events: func(ctx context.Context, p *auth.Principal, limit int) (any, error) {
			ids, err := a.Workspace.AccessibleIDs(ctx, p)
			if err != nil {
				return nil, err
			}
			if len(ids) == 0 {
				return []event.Event{}, nil
			}
			return a.Bus.Recent(ctx, &ids[0], limit)
		},
		WorkspaceIDs: a.Workspace.AccessibleIDs,
		Subscribe:    a.subscribe,
		RegisterModuleRoutes: func(r *httpapi.Router) {
			a.registerRoutes(r)
		},
		StaticDir: frontendDir(),
	})
	_ = httpapi.MountSPA
	return a, nil
}

// Close releases pools and stops background work.
func (a *App) Close() {
	if a.Redis != nil {
		_ = a.Redis.Close()
	}
	if a.DB != nil {
		a.DB.Close()
	}
}

// Run starts background workers and the lock sweeper until ctx is cancelled.
func (a *App) Run(ctx context.Context) {
	go a.Bus.Run(ctx)
	go a.Locks.RunSweeper(ctx, 5*time.Second)
	go a.cleanupSessions(ctx)
}

// countRequest feeds the HTTP counters and error rate.
func (a *App) countRequest(status int) {
	a.Metrics.Counter("agentcollab_http_requests_total", "HTTP requests served").Add(1)
	if status >= 500 {
		a.Metrics.Counter("agentcollab_http_errors_total", "HTTP 5xx responses").Add(1)
	} else if status >= 400 {
		a.Metrics.Counter("agentcollab_http_client_errors_total", "HTTP 4xx responses").Add(1)
	}
}

// renderMetrics refreshes the live gauges and returns the exposition text.
func (a *App) renderMetrics(ctx context.Context) string {
	var agents, activeTasks, activeLocks, openConflicts, unpublished int
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM agents WHERE deleted_at IS NULL`).Scan(&agents)
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE deleted_at IS NULL AND status NOT IN ('COMPLETED','CANCELLED')`).Scan(&activeTasks)
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM resource_locks WHERE status='ACTIVE' AND expires_at > now()`).Scan(&activeLocks)
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM conflicts WHERE status IN ('OPEN','INVESTIGATING','ESCALATED')`).Scan(&openConflicts)
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE published_at IS NULL`).Scan(&unpublished)
	stats := a.DB.Pool.Stat()

	a.Metrics.Gauge("agentcollab_agents_total", "Registered agents", float64(agents))
	a.Metrics.Gauge("agentcollab_tasks_active", "Tasks not completed or cancelled", float64(activeTasks))
	a.Metrics.Gauge("agentcollab_locks_active", "Live resource leases", float64(activeLocks))
	a.Metrics.Gauge("agentcollab_conflicts_open", "Open conflicts", float64(openConflicts))
	a.Metrics.Gauge("agentcollab_events_unpublished", "Outbox rows awaiting dispatch", float64(unpublished))
	a.Metrics.Gauge("agentcollab_db_connections_acquired", "Acquired PostgreSQL connections", float64(stats.AcquiredConns()))
	a.Metrics.Gauge("agentcollab_db_connections_idle", "Idle PostgreSQL connections", float64(stats.IdleConns()))
	return a.Metrics.Render()
}

// ready reports whether the app can serve traffic.
func (a *App) ready(ctx context.Context) error {
	if err := a.DB.Health(ctx); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	if err := a.Redis.Health(ctx); err != nil {
		return fmt.Errorf("redis: %w", err)
	}
	return nil
}

// SystemStatus is the monitoring payload for the dashboard.
func (a *App) SystemStatus(ctx context.Context) (map[string]any, error) {
	health := map[string]any{}
	if err := a.DB.Health(ctx); err != nil {
		health["database"] = map[string]any{"status": "unavailable", "error": err.Error()}
	} else {
		stats := a.DB.Pool.Stat()
		health["database"] = map[string]any{"status": "connected", "total_conns": stats.TotalConns(),
			"idle_conns": stats.IdleConns(), "acquired": stats.AcquiredConns()}
	}
	if err := a.Redis.Health(ctx); err != nil {
		health["redis"] = map[string]any{"status": "unavailable"}
	} else {
		health["redis"] = map[string]any{"status": "connected"}
	}
	health["mcp"] = map[string]any{"status": "available", "transport": "streamable_http", "endpoint": strings.TrimRight(a.Config.PublicURL, "/") + "/mcp"}
	installed, pending, err := a.DB.MigrationStatus(ctx)
	if err != nil {
		health["migrations"] = map[string]any{"status": "unknown"}
	} else {
		health["migrations"] = map[string]any{"status": "ok", "applied": len(installed), "pending": pending}
	}
	var events int64
	_ = a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE published_at IS NULL`).Scan(&events)
	out := map[string]any{
		"version":        setup.Version,
		"public_url":     a.Config.PublicURL,
		"health":         health,
		"outbox_pending": events,
	}
	st, err := a.Setup.Status(ctx, "")
	if err == nil {
		out["installed"] = st.Installed
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Real-time fan-out

type subscriber struct {
	ch   chan httpapi.EventEnvelope
	once sync.Once
}


// hub is the in-process fan-out registry.
type hub struct {
	mu   sync.RWMutex
	subs map[*subscriber]struct{}
}

func (h *hub) add(s *subscriber) {
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
}

func (h *hub) remove(s *subscriber) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
}

func (h *hub) broadcast(ev httpapi.EventEnvelope) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for s := range h.subs {
		select {
		case s.ch <- ev:
		default:
			// Slow consumer: drop the notification rather than block the bus.
		}
	}
}

var eventHub = &hub{subs: map[*subscriber]struct{}{}}

// startEventBridge pumps Redis events into the local hub.
func (a *App) startEventBridge(ctx context.Context) {
	sub := a.Redis.Subscribe(ctx, event.Channel)
	go func() {
		defer func() { _ = sub.Close() }()
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				var ev event.Event
				if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
					continue
				}
				eventHub.broadcast(httpapi.EventEnvelope{
					WorkspaceID: ev.WorkspaceID.String(), Type: ev.Type,
					AggregateID: ev.AggregateID.String(), ActorKind: ev.ActorKind,
					Payload: ev.Payload, At: ev.CreatedAt,
				})
			}
		}
	}()
}

// subscribe registers an SSE subscriber and returns its channel plus a cancel.
func (a *App) subscribe(ctx context.Context) (<-chan httpapi.EventEnvelope, func()) {
	s := &subscriber{ch: make(chan httpapi.EventEnvelope, 64)}
	eventHub.add(s)
	cancel := func() {
		s.once.Do(func() {
			eventHub.remove(s)
			close(s.ch)
		})
	}
	go func() {
		<-ctx.Done()
		cancel()
	}()
	return s.ch, cancel
}

// cleanupSessions deletes expired sessions hourly.
func (a *App) cleanupSessions(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := a.DB.Pool.Exec(ctx, `DELETE FROM user_sessions WHERE expires_at < now() - interval '7 days'
				OR (revoked_at IS NOT NULL AND revoked_at < now() - interval '7 days')`); err != nil {
				a.Log.Warn("session cleanup failed", "err", err)
			}
		}
	}
}
