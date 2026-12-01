// Package ctxstore implements the shared context store and the decision
// registry: versioned key/value knowledge that agents must consult before they
// change shared behaviour.
package ctxstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/dbtx"
	"agentcollab/internal/auth"
	"agentcollab/internal/event"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Context types accepted by the store.
var contextTypes = map[string]bool{
	"PROJECT_OVERVIEW": true, "TECHNICAL_DECISION": true, "ARCHITECTURE": true, "TASK_CONTEXT": true,
	"KNOWN_ISSUE": true, "API_CONTRACT": true, "PROJECT_POLICY": true, "GENERAL_NOTE": true,
}

// Context is one shared knowledge entry.
type Context struct {
	ID          uuid.UUID  `json:"context_id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Key         string     `json:"key"`
	Type        string     `json:"type"`
	Value       string     `json:"value"`
	Version     int        `json:"version"`
	CreatedBy   string     `json:"created_by"`
	UpdatedBy   string     `json:"updated_by"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Service is the context and decision module.
type Service struct {
	db  *pgxpool.Pool
	bus *event.Bus
}

// New builds the context service.
func New(db *pgxpool.Pool, bus *event.Bus) *Service { return &Service{db: db, bus: bus} }

// WriteInput upserts a context entry.
type WriteInput struct {
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Key         string     `json:"key"`
	Type        string     `json:"type"`
	Value       string     `json:"value"`
	ExpectedVersion *int   `json:"expected_version"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

// Write creates or updates a context entry. When expected_version is supplied a
// concurrent update is rejected with VERSION_CONFLICT instead of overwriting.
func (s *Service) Write(ctx context.Context, p *auth.Principal, in WriteInput) (*Context, error) {
	if err := p.Require(auth.PermContextWrite); err != nil {
		return nil, err
	}
	in.Key = strings.TrimSpace(in.Key)
	if in.Key == "" || len(in.Key) > 200 {
		return nil, apperr.Validation("context key is required (max 200 chars)")
	}
	if len(in.Value) > 100_000 {
		return nil, apperr.Validation("context value exceeds 100KB")
	}
	if in.Type == "" {
		in.Type = "GENERAL_NOTE"
	}
	if !contextTypes[in.Type] {
		return nil, apperr.Validation("invalid context type")
	}
	ws := in.WorkspaceID
	if ws == uuid.Nil {
		ws = p.WorkspaceID
	}
	if p.IsAgent() && ws != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only write context in their own workspace")
	}
	var out *Context
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id uuid.UUID
		var version int
		err := tx.QueryRow(ctx, `SELECT id, version FROM contexts WHERE workspace_id=$1 AND key=$2 FOR UPDATE`,
			ws, in.Key).Scan(&id, &version)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			id = uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO contexts (id, workspace_id, key, type, value, version,
				created_by_kind, created_by_id, updated_by_kind, updated_by_id, expires_at)
				VALUES ($1,$2,$3,$4,$5,1,$6,$7,$6,$7,$8)`,
				id, ws, in.Key, in.Type, in.Value, actorKind(p), actorID(p), in.ExpiresAt); err != nil {
				return err
			}
			version = 1
		case err != nil:
			return err
		default:
			if in.ExpectedVersion != nil && *in.ExpectedVersion != version {
				return apperr.New(409, apperr.CodeVersionConflict, "context was modified since it was read",
					map[string]any{"current_version": version, "expected_version": *in.ExpectedVersion})
			}
			version++
			if _, err := tx.Exec(ctx, `UPDATE contexts SET type=$2, value=$3, version=$4, updated_by_kind=$5,
				updated_by_id=$6, expires_at=$7, updated_at=now() WHERE id=$1`,
				id, in.Type, in.Value, version, actorKind(p), actorID(p), in.ExpiresAt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO context_versions (id, context_id, version, value, actor_kind, actor_id)
			VALUES ($1,$2,$3,$4,$5,$6)`, uuid.New(), id, version, in.Value, actorKind(p), actorID(p)); err != nil {
			return err
		}
		if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.ContextUpdated, AggregateType: "context",
			AggregateID: id, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"context_id": id, "key": in.Key, "version": version, "type": in.Type}}); err != nil {
			return err
		}
		out, err = loadContext(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get reads one context entry by key.
func (s *Service) Get(ctx context.Context, ws uuid.UUID, key string) (*Context, error) {
	var c Context
	var expires *time.Time
	err := s.db.QueryRow(ctx, `SELECT id, workspace_id, key, type, value, version, created_by_kind, updated_by_kind,
		expires_at, created_at, updated_at FROM contexts WHERE workspace_id=$1 AND key=$2`, ws, key).
		Scan(&c.ID, &c.WorkspaceID, &c.Key, &c.Type, &c.Value, &c.Version, &c.CreatedBy, &c.UpdatedBy,
			&expires, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("context key not found")
	}
	if err != nil {
		return nil, err
	}
	if expires != nil && time.Now().After(*expires) {
		return nil, apperr.NotFound("context key expired")
	}
	c.ExpiresAt = expires
	return &c, nil
}

// List returns entries for the given workspaces.
func (s *Service) List(ctx context.Context, wsIDs []uuid.UUID, typ, search string, limit, offset int) ([]Context, int, error) {
	if len(wsIDs) == 0 {
		return []Context{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{wsIDs}
	where := `workspace_id = ANY($1) AND (expires_at IS NULL OR expires_at > now())`
	if typ != "" {
		args = append(args, typ)
		where += ` AND type=$` + itoa(len(args))
	}
	if search != "" {
		args = append(args, "%"+search+"%")
		where += ` AND (key ILIKE $` + itoa(len(args)) + ` OR value ILIKE $` + itoa(len(args)) + `)`
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM contexts WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, `SELECT id, workspace_id, key, type, value, version, created_by_kind, updated_by_kind,
		expires_at, created_at, updated_at FROM contexts WHERE `+where+`
		ORDER BY updated_at DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Context{}
	for rows.Next() {
		var c Context
		var exp *time.Time
		if err := rows.Scan(&c.ID, &c.WorkspaceID, &c.Key, &c.Type, &c.Value, &c.Version, &c.CreatedBy,
			&c.UpdatedBy, &exp, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, 0, err
		}
		c.ExpiresAt = exp
		out = append(out, c)
	}
	return out, total, rows.Err()
}

// History returns prior versions of an entry.
func (s *Service) History(ctx context.Context, ws uuid.UUID, key string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.db.Query(ctx, `SELECT cv.version, cv.value, cv.actor_kind, cv.actor_id, cv.created_at
		FROM context_versions cv JOIN contexts c ON c.id=cv.context_id
		WHERE c.workspace_id=$1 AND c.key=$2 ORDER BY cv.version DESC LIMIT $3`, ws, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var v int
		var val, kind string
		var actor uuid.UUID
		var at time.Time
		if err := rows.Scan(&v, &val, &kind, &actor, &at); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"version": v, "value": val, "actor_kind": kind, "actor_id": actor, "at": at})
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Decisions

// Decision is one architectural or policy decision.
type Decision struct {
	ID                uuid.UUID  `json:"decision_id"`
	WorkspaceID       uuid.UUID  `json:"workspace_id"`
	Title             string     `json:"title"`
	Description       string     `json:"description"`
	Rationale         string     `json:"rationale"`
	Status            string     `json:"status"`
	ProposedByKind    string     `json:"proposed_by_kind"`
	ProposedByID      uuid.UUID  `json:"proposed_by_id"`
	AffectedResources []string   `json:"affected_resources"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// ProposeDecision registers a new decision.
func (s *Service) ProposeDecision(ctx context.Context, p *auth.Principal, ws uuid.UUID, title, description, rationale string, affected []string) (*Decision, error) {
	if err := p.Require(auth.PermDecisionManage); err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, apperr.Validation("decision title is required")
	}
	if ws == uuid.Nil {
		ws = p.WorkspaceID
	}
	if p.IsAgent() && ws != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only propose decisions in their own workspace")
	}
	if affected == nil {
		affected = []string{}
	}
	d := &Decision{ID: uuid.New(), WorkspaceID: ws, Title: title, Description: strings.TrimSpace(description),
		Rationale: strings.TrimSpace(rationale), Status: "PROPOSED", ProposedByKind: actorKind(p), ProposedByID: actorID(p),
		AffectedResources: affected}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO decisions (id, workspace_id, title, description, rationale,
			proposed_by_kind, proposed_by_id, affected_resources) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			RETURNING created_at, updated_at`, d.ID, ws, d.Title, d.Description, d.Rationale,
			d.ProposedByKind, d.ProposedByID, d.AffectedResources).Scan(&d.CreatedAt, &d.UpdatedAt); err != nil {
			return err
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.DecisionProposed, AggregateType: "decision",
			AggregateID: d.ID, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"decision_id": d.ID, "title": d.Title}})
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// ApproveOrReject transitions a decision and records the approval row.
func (s *Service) ApproveOrReject(ctx context.Context, p *auth.Principal, id uuid.UUID, approve bool, comment string) (*Decision, error) {
	if err := p.Require(auth.PermDecisionManage); err != nil {
		return nil, err
	}
	target := "REJECTED"
	action := "REJECT"
	if approve {
		target = "APPROVED"
		action = "APPROVE"
	}
	var d *Decision
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ws uuid.UUID
		var status string
		if err := tx.QueryRow(ctx, `SELECT workspace_id, status FROM decisions WHERE id=$1 FOR UPDATE`, id).Scan(&ws, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("decision not found")
			}
			return err
		}
		if status == "SUPERSEDED" {
			return apperr.Conflict("decision has been superseded")
		}
		if status == target {
			return apperr.Conflict("decision already " + strings.ToLower(target))
		}
		if _, err := tx.Exec(ctx, `UPDATE decisions SET status=$2, updated_at=now() WHERE id=$1`, id, target); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO decision_approvals (id, decision_id, actor_kind, actor_id, action, comment)
			VALUES ($1,$2,$3,$4,$5,$6)`, uuid.New(), id, actorKind(p), actorID(p), action, comment); err != nil {
			return err
		}
		if approve {
			if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.DecisionApproved, AggregateType: "decision",
				AggregateID: id, ActorKind: actorKind(p), ActorID: actorID(p),
				Payload: map[string]any{"decision_id": id, "comment": comment}}); err != nil {
				return err
			}
		}
		var err error
		d, err = loadDecision(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// Decisions lists decisions for workspaces.
func (s *Service) Decisions(ctx context.Context, wsIDs []uuid.UUID, status string, limit, offset int) ([]Decision, int, error) {
	if len(wsIDs) == 0 {
		return []Decision{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{wsIDs}
	where := `workspace_id = ANY($1)`
	if status != "" {
		args = append(args, status)
		where += ` AND status=$` + itoa(len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM decisions WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, `SELECT id, workspace_id, title, description, rationale, status, proposed_by_kind,
		proposed_by_id, affected_resources, created_at, updated_at FROM decisions WHERE `+where+`
		ORDER BY created_at DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Decision{}
	for rows.Next() {
		var d Decision
		var affected []string
		if err := rows.Scan(&d.ID, &d.WorkspaceID, &d.Title, &d.Description, &d.Rationale, &d.Status,
			&d.ProposedByKind, &d.ProposedByID, &affected, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, 0, err
		}
		if affected == nil {
			affected = []string{}
		}
		d.AffectedResources = affected
		out = append(out, d)
	}
	return out, total, rows.Err()
}

// GetDecision loads one decision with approvals.
func (s *Service) GetDecision(ctx context.Context, id uuid.UUID) (map[string]any, error) {
	d, err := loadDecision(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT action, actor_kind, actor_id, comment, created_at FROM decision_approvals
		WHERE decision_id=$1 ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	approvals := []map[string]any{}
	for rows.Next() {
		var action, kind, comment string
		var actor uuid.UUID
		var at time.Time
		if err := rows.Scan(&action, &kind, &actor, &comment, &at); err != nil {
			return nil, err
		}
		approvals = append(approvals, map[string]any{"action": action, "actor_kind": kind, "actor_id": actor,
			"comment": comment, "at": at})
	}
	return map[string]any{"decision": d, "approvals": approvals}, rows.Err()
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadDecision(ctx context.Context, q rowQuerier, id uuid.UUID) (*Decision, error) {
	var d Decision
	var affected []string
	err := q.QueryRow(ctx, `SELECT id, workspace_id, title, description, rationale, status, proposed_by_kind,
		proposed_by_id, affected_resources, created_at, updated_at FROM decisions WHERE id=$1`, id).
		Scan(&d.ID, &d.WorkspaceID, &d.Title, &d.Description, &d.Rationale, &d.Status, &d.ProposedByKind,
			&d.ProposedByID, &affected, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("decision not found")
	}
	if err != nil {
		return nil, err
	}
	if affected == nil {
		affected = []string{}
	}
	d.AffectedResources = affected
	return &d, nil
}

func loadContext(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Context, error) {
	var c Context
	var exp *time.Time
	if err := tx.QueryRow(ctx, `SELECT id, workspace_id, key, type, value, version, created_by_kind, updated_by_kind,
		expires_at, created_at, updated_at FROM contexts WHERE id=$1`, id).
		Scan(&c.ID, &c.WorkspaceID, &c.Key, &c.Type, &c.Value, &c.Version, &c.CreatedBy, &c.UpdatedBy,
			&exp, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.ExpiresAt = exp
	return &c, nil
}

// MarshalJSON ensures an empty affected list serialises as [].
func (d Decision) MarshalJSON() ([]byte, error) {
	type alias Decision
	a := alias(d)
	if a.AffectedResources == nil {
		a.AffectedResources = []string{}
	}
	return json.Marshal(a)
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
