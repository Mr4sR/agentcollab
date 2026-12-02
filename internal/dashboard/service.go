// Package dashboard builds the aggregate views the UI needs: overview
// counters, charts, system health and audit listings. Aggregation happens in
// SQL so the dashboard never ships unfiltered rows to the browser.
package dashboard

import (
	"context"
	"encoding/json"
	"time"

	"agentcollab/internal/agent"
	"agentcollab/internal/apperr"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/conflict"
	"agentcollab/internal/event"
	"agentcollab/internal/locking"
	"agentcollab/internal/task"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Service assembles dashboard payloads.
type Service struct {
	db        *pgxpool.Pool
	ws        *workspace.Service
	agents    *agent.Service
	tasks     *task.Service
	locks     *locking.Service
	conflicts *conflict.Service
	events    *event.Bus
	audit     *audit.Writer
	cfg       struct {
		DatabaseURL string
		RedisURL    string
		PublicURL   string
		Version     string
	}
	redisHealth func(ctx context.Context) error
	dbHealth    func(ctx context.Context) error
}

// New builds the dashboard service.
func New(db *pgxpool.Pool, ws *workspace.Service, ag *agent.Service, tk *task.Service,
	lk *locking.Service, cf *conflict.Service, bus *event.Bus, aw *audit.Writer,
	redisHealth, dbHealth func(context.Context) error, publicURL, version string) *Service {
	return &Service{db: db, ws: ws, agents: ag, tasks: tk, locks: lk, conflicts: cf, events: bus,
		audit: aw, redisHealth: redisHealth, dbHealth: dbHealth,
		cfg: struct {
			DatabaseURL string
			RedisURL    string
			PublicURL   string
			Version     string
		}{PublicURL: publicURL, Version: version}}
}

// Stats is the overview counter card set.
type Stats struct {
	TotalAgents      int `json:"total_agents"`
	OnlineAgents     int `json:"online_agents"`
	ActiveTasks      int `json:"active_tasks"`
	CompletedTasks   int `json:"completed_tasks"`
	ActiveLocks      int `json:"active_locks"`
	OpenConflicts    int `json:"open_conflicts"`
	UnreadMessages   int `json:"unread_messages"`
	Workspaces       int `json:"workspaces"`
	AgentsByStatus   map[string]int `json:"agents_by_status"`
}

// Overview is the full dashboard payload.
type Overview struct {
	Stats       Stats            `json:"stats"`
	Activity    []SeriesPoint    `json:"agent_activity"`
	Completion  []SeriesPoint    `json:"task_completion"`
	ConflictTrend []SeriesPoint  `json:"conflict_trend"`
	ActiveAgents []agent.Agent   `json:"active_agents"`
	RecentLocks []locking.Lock   `json:"recent_locks"`
	Conflicts   []conflict.Conflict `json:"pending_conflicts"`
	Events      []event.Event    `json:"recent_events"`
	Health      Health           `json:"health"`
}

// SeriesPoint is one bucket of a time series chart.
type SeriesPoint struct {
	Label string `json:"label"`
	Value int    `json:"value"`
}

// Health summarizes dependency status for the dashboard widget.
type Health struct {
	Database  string    `json:"database"`
	Redis     string    `json:"redis"`
	MCP       string    `json:"mcp"`
	UptimeSec int64     `json:"uptime_seconds"`
	CheckedAt time.Time `json:"checked_at"`
}

var startedAt = time.Now()

// Overview builds the dashboard payload for the caller's accessible workspaces.
func (s *Service) Overview(ctx context.Context, p *auth.Principal) (*Overview, error) {
	ids, err := s.ws.AccessibleIDs(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &Overview{
		Activity:      []SeriesPoint{},
		Completion:    []SeriesPoint{},
		ConflictTrend: []SeriesPoint{},
		ActiveAgents:  []agent.Agent{},
		RecentLocks:   []locking.Lock{},
		Conflicts:     []conflict.Conflict{},
		Events:        []event.Event{},
	}
	if len(ids) == 0 {
		out.Stats.AgentsByStatus = map[string]int{}
		out.Health = s.health(ctx)
		return out, nil
	}
	st := &out.Stats
	st.Workspaces = len(ids)
	st.AgentsByStatus = map[string]int{}
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM agents WHERE workspace_id = ANY($1) AND deleted_at IS NULL`, ids).Scan(&st.TotalAgents); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT status, count(*) FROM agents WHERE workspace_id = ANY($1)
		AND deleted_at IS NULL GROUP BY status`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			rows.Close()
			return nil, err
		}
		st.AgentsByStatus[status] = n
	}
	rows.Close()
	st.OnlineAgents = st.AgentsByStatus["ONLINE"] + st.AgentsByStatus["BUSY"] + st.AgentsByStatus["IDLE"]

	taskCounts, err := s.tasks.Counts(ctx, ids)
	if err != nil {
		return nil, err
	}
	st.ActiveTasks = taskCounts["active"]
	st.CompletedTasks = taskCounts["completed"]
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM resource_locks WHERE workspace_id = ANY($1)
		AND status='ACTIVE' AND expires_at > now()`, ids).Scan(&st.ActiveLocks); err != nil {
		return nil, err
	}
	conflictCounts, err := s.conflicts.Counts(ctx, ids)
	if err != nil {
		return nil, err
	}
	st.OpenConflicts = conflictCounts["open"]
	if p.IsAgent() {
		_ = s.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE workspace_id = ANY($1) AND recipient_agent_id=$2
			AND read_at IS NULL`, ids, p.AgentID).Scan(&st.UnreadMessages)
	} else {
		_ = s.db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE workspace_id = ANY($1) AND read_at IS NULL`, ids).Scan(&st.UnreadMessages)
	}

	if out.Activity, err = s.series(ctx, ids, `SELECT to_char(date_trunc('day', created_at), 'MM-DD') AS label, count(*)
		FROM events WHERE workspace_id = ANY($1) AND created_at > now() - interval '14 days'
		AND event_type LIKE 'agent.%' GROUP BY 1 ORDER BY 1`, []any{ids}); err != nil {
		return nil, err
	}
	if out.Completion, err = s.series(ctx, ids, `SELECT to_char(date_trunc('day', updated_at), 'MM-DD') AS label, count(*)
		FROM tasks WHERE workspace_id = ANY($1) AND status='COMPLETED' AND updated_at > now() - interval '14 days'
		GROUP BY 1 ORDER BY 1`, []any{ids}); err != nil {
		return nil, err
	}
	if out.ConflictTrend, err = s.series(ctx, ids, `SELECT to_char(date_trunc('day', detected_at), 'MM-DD') AS label, count(*)
		FROM conflicts WHERE workspace_id = ANY($1) AND detected_at > now() - interval '14 days'
		GROUP BY 1 ORDER BY 1`, []any{ids}); err != nil {
		return nil, err
	}

	active, _, err := s.agents.List(ctx, ids, "", "", "", 8, 0)
	if err != nil {
		return nil, err
	}
	out.ActiveAgents = active
	locks, _, err := s.locks.List(ctx, ids, "ACTIVE", "", 8, 0)
	if err != nil {
		return nil, err
	}
	out.RecentLocks = locks
	conflictsOut, _, err := s.conflicts.List(ctx, ids, "", "", "", 8, 0)
	if err != nil {
		return nil, err
	}
	out.Conflicts = conflictsOut
	wsForEvents := ids[0]
	evs, err := s.events.Recent(ctx, &wsForEvents, 20)
	if err != nil {
		return nil, err
	}
	out.Events = evs
	out.Health = s.health(ctx)
	return out, nil
}

// series runs a (label,count) query.
func (s *Service) series(ctx context.Context, _ []uuid.UUID, q string, args []any) ([]SeriesPoint, error) {
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPoint{}
	for rows.Next() {
		var sp SeriesPoint
		if err := rows.Scan(&sp.Label, &sp.Value); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// health probes both dependencies and reports MCP transport availability.
func (s *Service) health(ctx context.Context) Health {
	h := Health{MCP: "available", CheckedAt: time.Now().UTC(),
		UptimeSec: int64(time.Since(startedAt).Seconds())}
	if err := s.dbHealth(ctx); err != nil {
		h.Database = "unavailable"
	} else {
		h.Database = "connected"
	}
	if err := s.redisHealth(ctx); err != nil {
		h.Redis = "unavailable"
	} else {
		h.Redis = "connected"
	}
	return h
}

// AuditList returns a page of audit entries for accessible workspaces.
func (s *Service) AuditList(ctx context.Context, p *auth.Principal, action string, limit, offset int) ([]map[string]any, int, error) {
	if !p.Can(auth.PermAuditRead) {
		return nil, 0, apperr.Forbidden("missing permission: audit.read")
	}
	ids, err := s.ws.AccessibleIDs(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{ids}
	where := `(workspace_id = ANY($1) OR (workspace_id IS NULL AND $2))`
	args = append(args, p.IsSuperAdmin)
	if action != "" {
		args = append(args, "%"+action+"%")
		where += ` AND action ILIKE $` + itoa(len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, `SELECT id, workspace_id, actor_kind, actor_id, action, target_type, target_id,
		detail, created_at FROM audit_logs WHERE `+where+` ORDER BY id DESC
		LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var wsID *uuid.UUID
		var kind, actionName, targetType, targetID string
		var actor *uuid.UUID
		var detail []byte
		var at time.Time
		if err := rows.Scan(&id, &wsID, &kind, &actor, &actionName, &targetType, &targetID, &detail, &at); err != nil {
			return nil, 0, err
		}
		var d map[string]any
		_ = json.Unmarshal(detail, &d)
		out = append(out, map[string]any{"id": id, "workspace_id": wsID, "actor_kind": kind, "actor_id": actor,
			"action": actionName, "target_type": targetType, "target_id": targetID, "detail": d, "at": at})
	}
	return out, total, rows.Err()
}

func itoa(n int) string {
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

