// Package agent implements the agent registry: registration, credential
// issuance and rotation, status transitions and capability metadata.
package agent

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

// Agent is the registry view of an agent.
type Agent struct {
	ID           uuid.UUID      `json:"agent_id"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Provider     string         `json:"provider"`
	Model        string         `json:"model"`
	Runtime      string         `json:"runtime"`
	Role         string         `json:"role"`
	Status       string         `json:"status"`
	WorkspaceID  uuid.UUID      `json:"workspace_id"`
	Workspace    string         `json:"workspace_name,omitempty"`
	Capabilities []string       `json:"capabilities"`
	Metadata     map[string]any `json:"metadata"`
	CreatedAt    time.Time      `json:"created_at"`
	LastSeenAt   *time.Time     `json:"last_seen_at,omitempty"`
	ActiveTasks  int            `json:"active_tasks"`
	ActiveLocks  int            `json:"active_locks"`
}

// Service is the agent registry module.
type Service struct {
	db  *pgxpool.Pool
	bus *event.Bus
}

// New builds the agent service.
func New(db *pgxpool.Pool, bus *event.Bus) *Service { return &Service{db: db, bus: bus} }

// ValidStatus reports whether status is one the registry accepts.
func ValidStatus(s string) bool {
	switch s {
	case "ONLINE", "IDLE", "BUSY", "OFFLINE", "DISABLED":
		return true
	}
	return false
}

// Register creates an agent and returns the one-time plaintext credential.
// Verification derives identity from that credential only; a client-supplied
// agent_id is never trusted.
func (s *Service) Register(ctx context.Context, p *auth.Principal, wsID uuid.UUID, in RegisterInput) (*Agent, string, error) {
	if !p.Can(auth.PermAgentManage) {
		return nil, "", apperr.Forbidden("missing permission: agent.manage")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 120 {
		return nil, "", apperr.Validation("agent name is required (max 120 chars)")
	}
	if in.Provider == "" {
		return nil, "", apperr.Validation("provider is required")
	}
	role := in.Role
	if role == "" {
		role = auth.AgentRoleDeveloper
	}
	if _, ok := auth.AgentRolePermissions[role]; !ok {
		return nil, "", apperr.Validation("invalid agent role")
	}
	meta := in.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	metaRaw, err := json.Marshal(meta)
	if err != nil {
		return nil, "", apperr.Validation("metadata must be valid JSON")
	}
	plain, prefix, hash, err := auth.NewAPIKey("agent")
	if err != nil {
		return nil, "", err
	}
	a := &Agent{
		ID: uuid.New(), Name: in.Name, Description: strings.TrimSpace(in.Description), Provider: in.Provider,
		Model: in.Model, Runtime: in.Runtime, Role: role, Status: "ONLINE", WorkspaceID: wsID,
		Capabilities: in.Capabilities, Metadata: meta,
	}
	if a.Capabilities == nil {
		a.Capabilities = []string{}
	}
	err = dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO agents (id, workspace_id, name, description, provider, model, runtime, role, status, metadata, last_seen_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'ONLINE',$9,now()) RETURNING created_at`,
			a.ID, wsID, a.Name, a.Description, a.Provider, a.Model, a.Runtime, a.Role, metaRaw).Scan(&a.CreatedAt); err != nil {
			if isUnique(err) {
				return apperr.Conflict("an agent with this name already exists in the workspace")
			}
			return err
		}
		for _, c := range a.Capabilities {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO agent_capabilities (agent_id, capability) VALUES ($1,$2)
				ON CONFLICT DO NOTHING`, a.ID, c); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agent_api_keys (id, agent_id, key_prefix, key_hash, expires_at)
			VALUES ($1,$2,$3,$4,$5)`, uuid.New(), a.ID, prefix, hash, in.KeyExpiresAt); err != nil {
			return err
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: wsID, Type: event.AgentRegistered, AggregateType: "agent",
			AggregateID: a.ID, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"agent_id": a.ID, "name": a.Name, "provider": a.Provider, "role": a.Role}})
	})
	if err != nil {
		return nil, "", err
	}
	return a, plain, nil
}

// RegisterInput captures agent creation fields.
type RegisterInput struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Provider     string         `json:"provider"`
	Model        string         `json:"model"`
	Runtime      string         `json:"runtime"`
	Role         string         `json:"role"`
	Capabilities []string       `json:"capabilities"`
	Metadata     map[string]any `json:"metadata"`
	KeyExpiresAt *time.Time     `json:"key_expires_at"`
}

// Get loads one agent.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Agent, error) {
	rows, err := s.db.Query(ctx, `SELECT a.id, a.name, a.description, a.provider, a.model, a.runtime, a.role, a.status,
		a.workspace_id, w.name, a.metadata, a.created_at, a.last_seen_at,
		(SELECT count(*) FROM tasks t WHERE t.claimed_by_agent_id=a.id AND t.deleted_at IS NULL AND t.status IN ('CLAIMED','IN_PROGRESS','REVIEW')),
		(SELECT count(*) FROM resource_locks l WHERE l.owner_agent_id=a.id AND l.status='ACTIVE' AND l.expires_at > now()),
		COALESCE((SELECT array_agg(capability ORDER BY capability) FROM agent_capabilities c WHERE c.agent_id=a.id), '{}')
		FROM agents a JOIN workspaces w ON w.id=a.workspace_id
		WHERE a.id=$1 AND a.deleted_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	a, err := scanAgent(rows, false)
	rows.Close()
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, apperr.NotFound("agent not found")
	}
	return a, nil
}

// List returns agents in the given workspaces with optional filters.
func (s *Service) List(ctx context.Context, wsIDs []uuid.UUID, status, provider, search string, limit, offset int) ([]Agent, int, error) {
	if len(wsIDs) == 0 {
		return []Agent{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{wsIDs}
	where := `a.workspace_id = ANY($1) AND a.deleted_at IS NULL`
	if status != "" {
		args = append(args, status)
		where += ` AND a.status=$` + itoa(len(args))
	}
	if provider != "" {
		args = append(args, provider)
		where += ` AND a.provider=$` + itoa(len(args))
	}
	if search != "" {
		args = append(args, "%"+search+"%")
		where += ` AND (a.name ILIKE $` + itoa(len(args)) + ` OR a.description ILIKE $` + itoa(len(args)) + `)`
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM agents a WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, `SELECT a.id, a.name, a.description, a.provider, a.model, a.runtime, a.role, a.status,
		a.workspace_id, w.name, a.metadata, a.created_at, a.last_seen_at,
		(SELECT count(*) FROM tasks t WHERE t.claimed_by_agent_id=a.id AND t.deleted_at IS NULL AND t.status IN ('CLAIMED','IN_PROGRESS','REVIEW')),
		(SELECT count(*) FROM resource_locks l WHERE l.owner_agent_id=a.id AND l.status='ACTIVE' AND l.expires_at > now()),
		COALESCE((SELECT array_agg(capability ORDER BY capability) FROM agent_capabilities c WHERE c.agent_id=a.id), '{}')
		FROM agents a JOIN workspaces w ON w.id=a.workspace_id
		WHERE `+where+` ORDER BY a.last_seen_at DESC NULLS LAST, a.created_at DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Agent{}
	for {
		a, err := scanAgent(rows, false)
		if err != nil {
			return nil, 0, err
		}
		if a == nil {
			break
		}
		out = append(out, *a)
	}
	return out, total, rows.Err()
}

func scanAgent(rows pgx.Rows, list bool) (*Agent, error) {
	if !rows.Next() {
		return nil, rows.Err()
	}
	var a Agent
	var meta []byte
	if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Provider, &a.Model, &a.Runtime, &a.Role, &a.Status,
		&a.WorkspaceID, &a.Workspace, &meta, &a.CreatedAt, &a.LastSeenAt, &a.ActiveTasks, &a.ActiveLocks, &a.Capabilities); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(meta, &a.Metadata)
	if a.Metadata == nil {
		a.Metadata = map[string]any{}
	}
	if a.Capabilities == nil {
		a.Capabilities = []string{}
	}
	return &a, nil
}

// UpdateStatus transitions an agent. DISABLED requires agent.manage and
// revokes credentials so a disabled agent cannot keep calling MCP.
func (s *Service) UpdateStatus(ctx context.Context, p *auth.Principal, id uuid.UUID, status string) (*Agent, error) {
	status = strings.ToUpper(strings.TrimSpace(status))
	if !ValidStatus(status) {
		return nil, apperr.Validation("invalid agent status")
	}
	if p.IsAgent() && p.AgentID != id && !p.Can(auth.PermAgentManage) {
		return nil, apperr.Forbidden("agents may only update their own status")
	}
	if status == "DISABLED" && !p.Can(auth.PermAgentManage) {
		return nil, apperr.Forbidden("missing permission: agent.manage")
	}
	var ws uuid.UUID
	if err := s.db.QueryRow(ctx, `SELECT workspace_id FROM agents WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&ws); err != nil {
		return nil, apperr.NotFound("agent not found")
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE agents SET status=$2, updated_at=now(),
			last_seen_at = CASE WHEN $2='OFFLINE' THEN last_seen_at ELSE now() END,
			disabled_at = CASE WHEN $2='DISABLED' THEN now() ELSE disabled_at END
			WHERE id=$1 AND deleted_at IS NULL`, id, status); err != nil {
			return err
		}
		if status == "DISABLED" {
			if _, err := tx.Exec(ctx, `UPDATE agent_api_keys SET revoked_at=now() WHERE agent_id=$1 AND revoked_at IS NULL`, id); err != nil {
				return err
			}
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.AgentStatusChanged, AggregateType: "agent",
			AggregateID: id, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"agent_id": id, "status": status}})
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// UpdateMetadata replaces description/capabilities/metadata.
func (s *Service) UpdateMetadata(ctx context.Context, p *auth.Principal, id uuid.UUID, desc *string, caps []string, meta map[string]any) (*Agent, error) {
	if !p.Can(auth.PermAgentManage) {
		return nil, apperr.Forbidden("missing permission: agent.manage")
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if desc != nil {
			if _, err := tx.Exec(ctx, `UPDATE agents SET description=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`, id, *desc); err != nil {
				return err
			}
		}
		if meta != nil {
			raw, err := json.Marshal(meta)
			if err != nil {
				return apperr.Validation("metadata must be valid JSON")
			}
			if _, err := tx.Exec(ctx, `UPDATE agents SET metadata=$2, updated_at=now() WHERE id=$1`, id, raw); err != nil {
				return err
			}
		}
		if caps != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM agent_capabilities WHERE agent_id=$1`, id); err != nil {
				return err
			}
			for _, c := range caps {
				c = strings.TrimSpace(c)
				if c == "" {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO agent_capabilities (agent_id, capability) VALUES ($1,$2)
					ON CONFLICT DO NOTHING`, id, c); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `UPDATE agents SET updated_at=now() WHERE id=$1`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// RotateKey issues a new credential and revokes the previous ones.
func (s *Service) RotateKey(ctx context.Context, p *auth.Principal, id uuid.UUID) (string, error) {
	if !p.Can(auth.PermAgentManage) {
		return "", apperr.Forbidden("missing permission: agent.manage")
	}
	plain, prefix, hash, err := auth.NewAPIKey("agent")
	if err != nil {
		return "", err
	}
	var oldID uuid.UUID
	err = dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM agent_api_keys WHERE agent_id=$1 AND revoked_at IS NULL
			ORDER BY created_at DESC LIMIT 1`, id).Scan(&oldID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_api_keys SET revoked_at=now() WHERE agent_id=$1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		var from any
		if oldID != uuid.Nil {
			from = oldID
		}
		_, err := tx.Exec(ctx, `INSERT INTO agent_api_keys (id, agent_id, key_prefix, key_hash, rotated_from)
			VALUES ($1,$2,$3,$4,$5)`, uuid.New(), id, prefix, hash, from)
		return err
	})
	if err != nil {
		return "", err
	}
	return plain, nil
}

// Delete soft-deletes an agent and revokes credentials.
func (s *Service) Delete(ctx context.Context, p *auth.Principal, id uuid.UUID) error {
	if !p.Can(auth.PermAgentManage) {
		return apperr.Forbidden("missing permission: agent.manage")
	}
	return dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE agents SET deleted_at=now(), status='DISABLED' WHERE id=$1 AND deleted_at IS NULL`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE agent_api_keys SET revoked_at=now() WHERE agent_id=$1 AND revoked_at IS NULL`, id)
		return err
	})
}

// Activity returns recent task and lock activity for an agent.
func (s *Service) Activity(ctx context.Context, id uuid.UUID, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	history := []map[string]any{}
	rows, err := s.db.Query(ctx, `SELECT th.action, th.created_at, t.title, th.task_id
		FROM task_history th JOIN tasks t ON t.id=th.task_id
		WHERE t.claimed_by_agent_id=$1 OR (th.actor_id=$1 AND th.actor_kind='agent')
		ORDER BY th.created_at DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var action, title string
		var at time.Time
		var taskID uuid.UUID
		if err := rows.Scan(&action, &at, &title, &taskID); err != nil {
			return nil, err
		}
		history = append(history, map[string]any{"action": action, "at": at, "task": title, "task_id": taskID})
	}
	events, err := s.bus.Recent(ctx, nil, limit)
	if err != nil {
		return nil, err
	}
	filtered := make([]event.Event, 0, len(events))
	for _, e := range events {
		if e.ActorID == id {
			filtered = append(filtered, e)
		}
	}
	return map[string]any{"history": history, "events": filtered}, rows.Err()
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

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "duplicate key value")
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
