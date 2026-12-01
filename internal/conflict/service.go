// Package conflict implements conflict detection, the resolution workflow and
// escalation. Detection sources: stale fencing tokens and version mismatches
// (raised by the lock manager), duplicate task claims, and explicit agent
// reports.
package conflict

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/dbtx"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/event"
	"agentcollab/internal/locking"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Conflict is a detected disagreement over shared state.
type Conflict struct {
	ID             uuid.UUID      `json:"conflict_id"`
	WorkspaceID    uuid.UUID      `json:"workspace_id"`
	Type           string         `json:"conflict_type"`
	Severity       string         `json:"severity"`
	Status         string         `json:"status"`
	ResourceID     *uuid.UUID     `json:"resource_id,omitempty"`
	ResourceKey    string         `json:"resource_key,omitempty"`
	TaskID         *uuid.UUID     `json:"task_id,omitempty"`
	Title          string         `json:"title"`
	Description    string         `json:"description"`
	DetectedByKind string         `json:"detected_by_kind"`
	DetectedByID   *uuid.UUID     `json:"detected_by_id,omitempty"`
	ReviewerID     *uuid.UUID     `json:"assigned_reviewer_user_id,omitempty"`
	Resolution     string         `json:"resolution_summary,omitempty"`
	Metadata       map[string]any `json:"metadata"`
	DetectedAt     time.Time      `json:"detected_at"`
	ResolvedAt     *time.Time     `json:"resolved_at,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

var conflictTypes = map[string]bool{
	"RESOURCE_CONFLICT": true, "TASK_CONFLICT": true, "DATA_CONFLICT": true, "VERSION_CONFLICT": true,
	"DECISION_CONFLICT": true, "OWNERSHIP_CONFLICT": true, "PERMISSION_CONFLICT": true,
}

var severities = map[string]bool{"LOW": true, "MEDIUM": true, "HIGH": true, "CRITICAL": true}

// Service is the conflict module.
type Service struct {
	db    *pgxpool.Pool
	bus   *event.Bus
	audit *audit.Writer
}

// New builds the conflict service.
func New(db *pgxpool.Pool, bus *event.Bus, aw *audit.Writer) *Service {
	return &Service{db: db, bus: bus, audit: aw}
}

// RaiseInput is an explicit conflict report from an agent or user.
type RaiseInput struct {
	WorkspaceID uuid.UUID      `json:"workspace_id"`
	Type        string         `json:"conflict_type"`
	Severity    string         `json:"severity"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	ResourceKey string         `json:"resource_key,omitempty"`
	TaskID      *uuid.UUID     `json:"task_id,omitempty"`
	Metadata    map[string]any `json:"metadata"`
}

// Raise records a conflict outside a transaction.
func (s *Service) Raise(ctx context.Context, p *auth.Principal, in RaiseInput) (*Conflict, error) {
	var id uuid.UUID
	var ws uuid.UUID
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var resID uuid.UUID
		if in.ResourceKey != "" {
			w := in.WorkspaceID
			if w == uuid.Nil {
				w = p.WorkspaceID
			}
			_ = tx.QueryRow(ctx, `SELECT id FROM resources WHERE workspace_id=$1 AND resource_key=$2`, w, in.ResourceKey).Scan(&resID)
		}
		var err error
		id, err = s.RaiseTx(ctx, tx, locking.ConflictInput{
			WorkspaceID: in.WorkspaceID, Type: in.Type, Severity: in.Severity, Title: in.Title,
			Description: in.Description, ResourceID: resID, TaskID: deref(in.TaskID),
			ActorKind: actorKind(p), ActorID: actorID(p), Metadata: in.Metadata,
		})
		if err != nil {
			return err
		}
		ws = in.WorkspaceID
		if ws == uuid.Nil {
			ws = p.WorkspaceID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id, ws)
}

// RaiseTx records a conflict inside the caller's transaction, which is how the
// lock manager reports a rejected stale write atomically with the rejection.
// It implements locking.ConflictRaiser.
func (s *Service) RaiseTx(ctx context.Context, tx pgx.Tx, in locking.ConflictInput) (uuid.UUID, error) {
	if in.WorkspaceID == uuid.Nil {
		return uuid.Nil, apperr.Validation("workspace_id is required to record a conflict")
	}
	if in.Type == "" {
		in.Type = "RESOURCE_CONFLICT"
	}
	if !conflictTypes[in.Type] {
		return uuid.Nil, apperr.Validation("invalid conflict type")
	}
	if in.Severity == "" {
		in.Severity = "MEDIUM"
	}
	if !severities[in.Severity] {
		return uuid.Nil, apperr.Validation("invalid severity")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Conflict detected"
	}
	meta, _ := json.Marshal(in.Metadata)
	id := uuid.New()
	var resID, taskID any
	if in.ResourceID != uuid.Nil {
		resID = in.ResourceID
	}
	if in.TaskID != uuid.Nil {
		taskID = in.TaskID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO conflicts (id, workspace_id, conflict_type, severity, status, resource_id, task_id,
		title, description, detected_by_kind, detected_by_id, metadata)
		VALUES ($1,$2,$3,$4,'OPEN',$5,$6,$7,$8,$9,NULLIF($10,'00000000-0000-0000-0000-000000000000'::uuid),$11)`,
		id, in.WorkspaceID, in.Type, in.Severity, resID, taskID, title, in.Description,
		orSystem(in.ActorKind), in.ActorID, meta); err != nil {
		return uuid.Nil, err
	}
	if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: in.WorkspaceID, Type: event.ConflictDetected,
		AggregateType: "conflict", AggregateID: id, ActorKind: orSystem(in.ActorKind), ActorID: in.ActorID,
		Payload: map[string]any{"conflict_id": id, "conflict_type": in.Type, "severity": in.Severity,
			"title": title, "resource_id": in.ResourceID, "task_id": in.TaskID}}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// Get loads a conflict with related events and resolution history.
func (s *Service) Get(ctx context.Context, id, ws uuid.UUID) (*Conflict, error) {
	rows, err := s.db.Query(ctx, conflictSelect+` WHERE c.id=$1`, id)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		rows.Close()
		return nil, apperr.NotFound("conflict not found")
	}
	c, err := scanConflict(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Detail returns the conflict plus its resolution log and related events.
func (s *Service) Detail(ctx context.Context, id, ws uuid.UUID) (map[string]any, error) {
	c, err := s.Get(ctx, id, ws)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT action, strategy, notes, actor_kind, actor_id, created_at
		FROM conflict_resolutions WHERE conflict_id=$1 ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := []map[string]any{}
	for rows.Next() {
		var action, strategy, notes, kind string
		var actor uuid.UUID
		var at time.Time
		if err := rows.Scan(&action, &strategy, &notes, &kind, &actor, &at); err != nil {
			return nil, err
		}
		res = append(res, map[string]any{"action": action, "strategy": strategy, "notes": notes,
			"actor_kind": kind, "actor_id": actor, "at": at})
	}
	events, err := s.bus.Recent(ctx, &c.WorkspaceID, 100)
	if err != nil {
		return nil, err
	}
	related := []event.Event{}
	for _, e := range events {
		if e.AggregateID == id || (c.ResourceID != nil && e.AggregateID == *c.ResourceID) || (c.TaskID != nil && e.AggregateID == *c.TaskID) {
			related = append(related, e)
		}
	}
	return map[string]any{"conflict": c, "resolutions": res, "related_events": related}, rows.Err()
}

// List returns conflicts filtered by workspace and status.
func (s *Service) List(ctx context.Context, wsIDs []uuid.UUID, status, severity, typ string, limit, offset int) ([]Conflict, int, error) {
	if len(wsIDs) == 0 {
		return []Conflict{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{wsIDs}
	where := `c.workspace_id = ANY($1)`
	if status != "" {
		args = append(args, status)
		where += ` AND c.status=$` + itoa(len(args))
	}
	if severity != "" {
		args = append(args, severity)
		where += ` AND c.severity=$` + itoa(len(args))
	}
	if typ != "" {
		args = append(args, typ)
		where += ` AND c.conflict_type=$` + itoa(len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM conflicts c WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, conflictSelect+` WHERE `+where+`
		ORDER BY CASE c.severity WHEN 'CRITICAL' THEN 0 WHEN 'HIGH' THEN 1 WHEN 'MEDIUM' THEN 2 ELSE 3 END,
		c.detected_at DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Conflict{}
	for rows.Next() {
		c, err := scanConflict(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *c)
	}
	return out, total, rows.Err()
}

// AssignReviewer sets the reviewer on a conflict.
func (s *Service) AssignReviewer(ctx context.Context, p *auth.Principal, id, ws, reviewer uuid.UUID) error {
	if err := p.Require(auth.PermConflictResolve); err != nil {
		return err
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NULL AND is_active)`, reviewer).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return apperr.Validation("reviewer is not an active user")
	}
	res, err := s.db.Exec(ctx, `UPDATE conflicts SET assigned_reviewer_user_id=$2, status=CASE WHEN status='OPEN' THEN 'INVESTIGATING' ELSE status END,
		updated_at=now() WHERE id=$1 AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR workspace_id=$3)`, id, reviewer, ws)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return apperr.NotFound("conflict not found")
	}
	s.recordResolution(ctx, id, "ASSIGN_REVIEWER", "", "", p, map[string]any{"reviewer": reviewer})
	return nil
}

// ResolveInput describes a resolution.
type ResolveInput struct {
	Strategy      string         `json:"strategy"`
	Notes         string         `json:"notes"`
	RequiresHuman bool           `json:"requires_human_approval"`
	Metadata      map[string]any `json:"metadata"`
}

// ValidStrategies are the resolution strategies the engine understands. It
// deliberately has no universal last-write-wins: that behaviour is opt-in per
// conflict and always recorded.
var ValidStrategies = map[string]bool{
	"RETRY": true, "REBASE": true, "MERGE": true, "HANDOVER": true,
	"HUMAN_APPROVAL": true, "ACCEPT_OWNER": true, "REJECT_CHANGE": true,
}

// Resolve closes a conflict with a chosen strategy. MERGE is recorded as an
// assertion by the resolver, not a verified source merge: the platform never
// claims to have merged code it did not validate.
func (s *Service) Resolve(ctx context.Context, p *auth.Principal, id, ws uuid.UUID, in ResolveInput) (*Conflict, error) {
	if err := p.Require(auth.PermConflictResolve); err != nil {
		return nil, err
	}
	strategy := strings.ToUpper(strings.TrimSpace(in.Strategy))
	if strategy == "" {
		return nil, apperr.Validation("resolution strategy is required")
	}
	if !ValidStrategies[strategy] {
		return nil, apperr.Validation("unsupported resolution strategy")
	}
	if strategy == "MERGE" {
		v, ok := in.Metadata["verified_files"].([]any)
		if !ok || len(v) == 0 {
			return nil, apperr.Validation("MERGE requires metadata.verified_files listing the validated files")
		}
	}
	status := "RESOLVED"
	if in.RequiresHuman {
		status = "ESCALATED"
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var cur string
		if err := lockConflictForUpdate(ctx, tx, id, ws, &cur); err != nil {
			return err
		}
		if cur == "RESOLVED" || cur == "REJECTED" {
			return apperr.Conflict("conflict already closed")
		}
		if _, err := tx.Exec(ctx, `UPDATE conflicts SET status=$2, resolution_summary=$3, resolved_at=$4, updated_at=now()
			WHERE id=$1`, id, status, truncate(in.Notes+" ["+strategy+"]", 1000), boolTime(status == "RESOLVED")); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO conflict_resolutions (id, conflict_id, action, strategy, notes, actor_kind, actor_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, uuid.New(), id, "RESOLVE", strategy, in.Notes, actorKind(p), actorID(p)); err != nil {
			return err
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.ConflictResolved, AggregateType: "conflict",
			AggregateID: id, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"conflict_id": id, "strategy": strategy, "requires_human": in.RequiresHuman}})
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id, ws)
}

// Escalate raises a conflict to a supervisor/reviewer.
func (s *Service) Escalate(ctx context.Context, p *auth.Principal, id, ws uuid.UUID, note string) (*Conflict, error) {
	if err := p.Require(auth.PermConflictResolve); err != nil {
		return nil, err
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var cur string
		if err := lockConflictForUpdate(ctx, tx, id, ws, &cur); err != nil {
			return err
		}
		if cur == "RESOLVED" || cur == "REJECTED" {
			return apperr.Conflict("conflict already closed")
		}
		if cur == "ESCALATED" {
			return apperr.Conflict("conflict already escalated")
		}
		if _, err := tx.Exec(ctx, `UPDATE conflicts SET status='ESCALATED', updated_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO conflict_resolutions (id, conflict_id, action, notes, actor_kind, actor_id)
			VALUES ($1,$2,'ESCALATE',$3,$4,$5)`, uuid.New(), id, note, actorKind(p), actorID(p))
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id, ws)
}

// Counts returns open conflict counts for the dashboard.
func (s *Service) Counts(ctx context.Context, wsIDs []uuid.UUID) (map[string]int, error) {
	out := map[string]int{"open": 0, "escalated": 0, "critical": 0}
	if len(wsIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT status, severity, count(*) FROM conflicts WHERE workspace_id = ANY($1)
		GROUP BY status, severity`, wsIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status, sev string
		var n int
		if err := rows.Scan(&status, &sev, &n); err != nil {
			return nil, err
		}
		switch status {
		case "OPEN", "INVESTIGATING":
			out["open"] += n
		case "ESCALATED":
			out["escalated"] += n
			out["open"] += n
		}
		if sev == "CRITICAL" && status != "RESOLVED" && status != "REJECTED" {
			out["critical"] += n
		}
	}
	return out, rows.Err()
}

func (s *Service) recordResolution(ctx context.Context, id uuid.UUID, action, strategy, notes string, p *auth.Principal, meta map[string]any) {
	_, err := s.db.Exec(ctx, `INSERT INTO conflict_resolutions (id, conflict_id, action, strategy, notes, actor_kind, actor_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, uuid.New(), id, action, strategy, notes, actorKind(p), actorID(p))
	if err != nil {
		s.audit.Record(ctx, audit.Entry{ActorKind: "system", Action: "conflict.history_write_failed",
			TargetType: "conflict", TargetID: id.String(), Detail: map[string]any{"error": err.Error()}})
	}
}

// lockConflictForUpdate locks the conflict row. When ws is the zero UUID the
// caller has already been scoped by accessible-workspace checks, so the row is
// locked by id alone; an explicit workspace still narrows the match.
func lockConflictForUpdate(ctx context.Context, tx pgx.Tx, id, ws uuid.UUID, status *string) error {
	err := tx.QueryRow(ctx, `SELECT status FROM conflicts
		WHERE id=$1 AND ($2 = '00000000-0000-0000-0000-000000000000'::uuid OR workspace_id=$2) FOR UPDATE`,
		id, ws).Scan(status)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound("conflict not found")
	}
	return err
}

const conflictSelect = `SELECT c.id, c.workspace_id, c.conflict_type, c.severity, c.status, c.resource_id,
	COALESCE(r.resource_key,''), c.task_id, c.title, c.description, c.detected_by_kind, c.detected_by_id,
	c.assigned_reviewer_user_id, c.resolution_summary, c.metadata, c.detected_at, c.resolved_at, c.updated_at
	FROM conflicts c LEFT JOIN resources r ON r.id=c.resource_id`

func scanConflict(rows pgx.Rows) (*Conflict, error) {
	var c Conflict
	var meta []byte
	if err := rows.Scan(&c.ID, &c.WorkspaceID, &c.Type, &c.Severity, &c.Status, &c.ResourceID, &c.ResourceKey,
		&c.TaskID, &c.Title, &c.Description, &c.DetectedByKind, &c.DetectedByID, &c.ReviewerID, &c.Resolution,
		&meta, &c.DetectedAt, &c.ResolvedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(meta, &c.Metadata)
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	return &c, nil
}

// DetectDuplicateClaims runs at startup and on demand: it finds tasks where the
// claimed agent and the assignment history disagree, which indicates a race or
// manual edit that bypassed the engine.
func (s *Service) DetectDuplicateClaims(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT t.id, t.workspace_id, t.title FROM tasks t
		WHERE t.deleted_at IS NULL AND t.status IN ('CLAIMED','IN_PROGRESS')
		  AND t.claimed_by_agent_id IS NOT NULL
		  AND EXISTS (SELECT 1 FROM task_assignments a WHERE a.task_id=t.id AND a.agent_id <> t.claimed_by_agent_id
			AND a.action='CLAIM' AND a.created_at > t.updated_at - interval '1 hour')`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type hit struct {
		id, ws uuid.UUID
		t    string
	}
	var hits []hit
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.id, &h.ws, &h.t); err != nil {
			return 0, err
		}
		hits = append(hits, h)
	}
	for _, h := range hits {
		_ = dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			_, err := s.RaiseTx(ctx, tx, locking.ConflictInput{WorkspaceID: h.ws, Type: "OWNERSHIP_CONFLICT",
				Severity: "HIGH", Title: "Multiple claim records for one task", Description: h.t,
				TaskID: h.id, ActorKind: "system", Metadata: map[string]any{"task_id": h.id}})
			return err
		})
	}
	return len(hits), rows.Err()
}

func deref(v *uuid.UUID) uuid.UUID {
	if v == nil {
		return uuid.Nil
	}
	return *v
}

func boolTime(b bool) any {
	if b {
		return time.Now()
	}
	return nil
}

func orSystem(k string) string {
	if k == "" {
		return "system"
	}
	return k
}

func actorKind(p *auth.Principal) string {
	if p == nil {
		return "system"
	}
	return p.Kind
}

func actorID(p *auth.Principal) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	if p.IsAgent() {
		return p.AgentID
	}
	return p.UserID
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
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
