// Package task implements the coordination engine: lifecycle, dependencies,
// atomic claiming, handover and history.
package task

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

// Task is a workspace work item.
type Task struct {
	ID           uuid.UUID   `json:"task_id"`
	WorkspaceID  uuid.UUID   `json:"workspace_id"`
	Title        string      `json:"title"`
	Description  string      `json:"description"`
	Priority     int         `json:"priority"`
	Status       string      `json:"status"`
	AssignedTo   *uuid.UUID  `json:"assigned_agent_id,omitempty"`
	AssignedName string      `json:"assigned_agent_name,omitempty"`
	ClaimedBy    *uuid.UUID  `json:"claimed_by_agent_id,omitempty"`
	ClaimedName  string      `json:"claimed_by_agent_name,omitempty"`
	DueDate      *time.Time  `json:"due_date,omitempty"`
	Dependencies []uuid.UUID `json:"dependencies"`
	BlockedBy    []uuid.UUID `json:"blocked_by_open_dependencies,omitempty"`
	Version      int64       `json:"version"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

var statuses = map[string]bool{
	"BACKLOG": true, "AVAILABLE": true, "CLAIMED": true, "IN_PROGRESS": true,
	"BLOCKED": true, "REVIEW": true, "COMPLETED": true, "CANCELLED": true,
}

// transitions is the allowed state machine. Any actor may move a task to
// CANCELLED; completion requires REVIEW or IN_PROGRESS.
var transitions = map[string][]string{
	"BACKLOG":     {"AVAILABLE", "CLAIMED", "CANCELLED", "BLOCKED"},
	"AVAILABLE":   {"CLAIMED", "CANCELLED", "BLOCKED"},
	"CLAIMED":     {"IN_PROGRESS", "AVAILABLE", "BLOCKED", "CANCELLED", "REVIEW"},
	"IN_PROGRESS": {"REVIEW", "COMPLETED", "BLOCKED", "CANCELLED", "AVAILABLE"},
	"BLOCKED":     {"AVAILABLE", "IN_PROGRESS", "CANCELLED", "BACKLOG"},
	"REVIEW":      {"COMPLETED", "IN_PROGRESS", "CANCELLED"},
	"COMPLETED":   {},
	"CANCELLED":   {},
}

// Service is the task module.
type Service struct {
	db  *pgxpool.Pool
	bus *event.Bus
}

// New builds the task service.
func New(db *pgxpool.Pool, bus *event.Bus) *Service { return &Service{db: db, bus: bus} }

// CreateInput is a task creation request.
type CreateInput struct {
	WorkspaceID  uuid.UUID   `json:"workspace_id"`
	Title        string      `json:"title"`
	Description  string      `json:"description"`
	Priority     int         `json:"priority"`
	Status       string      `json:"status"`
	AssignedTo   *uuid.UUID  `json:"assigned_agent_id"`
	DueDate      *time.Time  `json:"due_date"`
	Dependencies []uuid.UUID `json:"dependencies"`
}

// Create inserts a task. Dependencies must exist in the same workspace and must
// not form a cycle.
func (s *Service) Create(ctx context.Context, p *auth.Principal, in CreateInput) (*Task, error) {
	if err := p.Require(auth.PermTaskManage); err != nil {
		return nil, err
	}
	ws := in.WorkspaceID
	if ws == uuid.Nil {
		ws = p.WorkspaceID
	}
	if ws == uuid.Nil {
		return nil, apperr.Validation("workspace_id is required")
	}
	if p.IsAgent() && ws != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only create tasks in their own workspace")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 200 {
		return nil, apperr.Validation("title is required (max 200 chars)")
	}
	if in.Priority == 0 {
		in.Priority = 3
	}
	if in.Priority < 1 || in.Priority > 5 {
		return nil, apperr.Validation("priority must be between 1 and 5")
	}
	status := strings.ToUpper(in.Status)
	if status == "" {
		status = "AVAILABLE"
	}
	if !statuses[status] {
		return nil, apperr.Validation("invalid task status")
	}
	claimedBy := in.AssignedTo
	if claimedBy != nil && status == "BACKLOG" {
		status = "CLAIMED"
	}
	t := &Task{ID: uuid.New(), WorkspaceID: ws, Title: in.Title, Description: strings.TrimSpace(in.Description),
		Priority: in.Priority, Status: status, AssignedTo: in.AssignedTo, ClaimedBy: claimedBy, DueDate: in.DueDate}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id=$1 AND deleted_at IS NULL)`, ws).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return apperr.NotFound("workspace not found")
		}
		if in.AssignedTo != nil {
			if err := assertAgentInWorkspace(ctx, tx, *in.AssignedTo, ws); err != nil {
				return err
			}
		}
		// Duplicate detection: identical open title in the workspace.
		var dup bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE workspace_id=$1 AND lower(title)=lower($2)
			AND deleted_at IS NULL AND status NOT IN ('COMPLETED','CANCELLED'))`, ws, in.Title).Scan(&dup); err != nil {
			return err
		}
		if dup {
			return apperr.Conflict("an open task with this title already exists in the workspace")
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tasks (id, workspace_id, title, description, priority, status,
			assigned_agent_id, claimed_by_agent_id, created_by_kind, created_by_id, due_date)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING created_at, updated_at`,
			t.ID, ws, t.Title, t.Description, t.Priority, t.Status, t.AssignedTo, t.ClaimedBy,
			actorKind(p), actorID(p), t.DueDate).Scan(&t.CreatedAt, &t.UpdatedAt); err != nil {
			return err
		}
		for _, dep := range in.Dependencies {
			if dep == t.ID {
				return apperr.Validation("a task cannot depend on itself")
			}
			var depWs uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT workspace_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, dep).Scan(&depWs); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.Validation("dependency task not found")
				}
				return err
			}
			if depWs != ws {
				return apperr.Validation("dependency belongs to another workspace")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO task_dependencies (task_id, depends_on_task_id) VALUES ($1,$2)
				ON CONFLICT DO NOTHING`, t.ID, dep); err != nil {
				return err
			}
		}
		if err := s.history(ctx, tx, t.ID, "created", p, "", t.Status, map[string]any{"title": t.Title, "priority": t.Priority}); err != nil {
			return err
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.TaskCreated, AggregateType: "task",
			AggregateID: t.ID, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"task_id": t.ID, "title": t.Title, "status": t.Status, "priority": t.Priority}})
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, t.ID)
}

// Claim atomically assigns an available task to the calling agent. The WHERE
// clause carries the precondition, so two concurrent claims cannot both update
// a row: exactly one gets rows-affected 1.
func (s *Service) Claim(ctx context.Context, p *auth.Principal, taskID uuid.UUID, note string) (*Task, error) {
	if err := p.Require(auth.PermTaskManage); err != nil {
		return nil, err
	}
	if !p.IsAgent() {
		return nil, apperr.Forbidden("tasks are claimed by registered agents")
	}
	var out *Task
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ws uuid.UUID
		var status string
		var claimed *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id, status, claimed_by_agent_id FROM tasks
			WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, taskID).Scan(&ws, &status, &claimed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("task not found")
			}
			return err
		}
		if ws != p.WorkspaceID {
			return apperr.Forbidden("task belongs to another workspace")
		}
		if claimed != nil && *claimed != p.AgentID {
			return apperr.New(409, apperr.CodeTaskTaken, "task already claimed by another agent",
				map[string]any{"task_id": taskID, "owner_agent_id": *claimed})
		}
		if claimed != nil && *claimed == p.AgentID && status != "BACKLOG" {
			return apperr.Conflict("task already claimed by this agent")
		}
		if status != "AVAILABLE" && status != "BACKLOG" {
			return apperr.Conflict("task is not claimable in status " + status)
		}
		blocked, err := openDependencies(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if len(blocked) > 0 {
			return apperr.New(409, apperr.CodeDependency, "task has unmet dependencies",
				map[string]any{"blocked_by": blocked})
		}
		ct, err := tx.Exec(ctx, `UPDATE tasks SET status='CLAIMED', claimed_by_agent_id=$2, assigned_agent_id=COALESCE(assigned_agent_id,$2),
			version=version+1, updated_at=now()
			WHERE id=$1 AND status IN ('AVAILABLE','BACKLOG') AND deleted_at IS NULL`, taskID, p.AgentID)
		if err != nil {
			return err
		}
		if ct.RowsAffected() != 1 {
			return apperr.New(409, apperr.CodeTaskTaken, "task was claimed concurrently", map[string]any{"task_id": taskID})
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_assignments (id, task_id, agent_id, action, note)
			VALUES ($1,$2,$3,'CLAIM',$4)`, uuid.New(), taskID, p.AgentID, note); err != nil {
			return err
		}
		if err := s.history(ctx, tx, taskID, "claimed", p, status, "CLAIMED", nil); err != nil {
			return err
		}
		if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.TaskClaimed, AggregateType: "task",
			AggregateID: taskID, ActorKind: "agent", ActorID: p.AgentID,
			Payload: map[string]any{"task_id": taskID, "agent_id": p.AgentID}}); err != nil {
			return err
		}
		loaded, lerr := loadTask(ctx, tx, taskID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Release returns a claimed task to the pool.
func (s *Service) Release(ctx context.Context, p *auth.Principal, taskID uuid.UUID, note string) (*Task, error) {
	if err := p.Require(auth.PermTaskManage); err != nil {
		return nil, err
	}
	var out *Task
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ws uuid.UUID
		var status string
		var claimed *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id, status, claimed_by_agent_id FROM tasks
			WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, taskID).Scan(&ws, &status, &claimed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("task not found")
			}
			return err
		}
		if p.IsAgent() {
			if ws != p.WorkspaceID {
				return apperr.Forbidden("task belongs to another workspace")
			}
			if claimed == nil || *claimed != p.AgentID {
				return apperr.Forbidden("only the claiming agent or an administrator may release this task")
			}
		}
		if status == "COMPLETED" || status == "CANCELLED" {
			return apperr.Conflict("cannot release a finished task")
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET status='AVAILABLE', claimed_by_agent_id=NULL,
			version=version+1, updated_at=now() WHERE id=$1`, taskID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_assignments (id, task_id, agent_id, action, note)
			VALUES ($1,$2,$3,'RELEASE',$4)`, uuid.New(), taskID, claimed, note); err != nil {
			return err
		}
		if err := s.history(ctx, tx, taskID, "released", p, status, "AVAILABLE", map[string]any{"note": note}); err != nil {
			return err
		}
		loaded, lerr := loadTask(ctx, tx, taskID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Handover transfers ownership atomically to another agent in the workspace.
func (s *Service) Handover(ctx context.Context, p *auth.Principal, taskID, toAgent uuid.UUID, note string) (*Task, error) {
	if err := p.Require(auth.PermTaskManage); err != nil {
		return nil, err
	}
	var out *Task
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ws uuid.UUID
		var status string
		var claimed *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id, status, claimed_by_agent_id FROM tasks
			WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, taskID).Scan(&ws, &status, &claimed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("task not found")
			}
			return err
		}
		if p.IsAgent() && ws != p.WorkspaceID {
			return apperr.Forbidden("task belongs to another workspace")
		}
		if p.IsAgent() && (claimed == nil || *claimed != p.AgentID) {
			return apperr.Forbidden("only the claiming agent may hand over this task")
		}
		if err := assertAgentInWorkspace(ctx, tx, toAgent, ws); err != nil {
			return err
		}
		if status == "COMPLETED" || status == "CANCELLED" {
			return apperr.Conflict("cannot hand over a finished task")
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET claimed_by_agent_id=$2, assigned_agent_id=$2,
			status=CASE WHEN status='REVIEW' THEN 'REVIEW' ELSE 'CLAIMED' END, version=version+1, updated_at=now()
			WHERE id=$1`, taskID, toAgent); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_assignments (id, task_id, agent_id, action, note)
			VALUES ($1,$2,$3,'HANDOVER',$4)`, uuid.New(), taskID, toAgent, note); err != nil {
			return err
		}
		if err := s.history(ctx, tx, taskID, "handed_over", p, status, "CLAIMED",
			map[string]any{"to_agent": toAgent, "note": note}); err != nil {
			return err
		}
		if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.TaskHandedOver, AggregateType: "task",
			AggregateID: taskID, ActorKind: actorKind(p), ActorID: actorID(p),
			Payload: map[string]any{"task_id": taskID, "to_agent": toAgent, "from_agent": claimed}}); err != nil {
			return err
		}
		loaded, lerr := loadTask(ctx, tx, taskID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateInput carries mutable task fields.
type UpdateInput struct {
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	Priority    *int       `json:"priority"`
	Status      *string    `json:"status"`
	AssignedTo  *uuid.UUID `json:"assigned_agent_id"`
	DueDate     *time.Time `json:"due_date"`
	ClaimedBy   *uuid.UUID `json:"claimed_by_agent_id"`
}

// Update applies a partial update, enforcing the status machine.
func (s *Service) Update(ctx context.Context, p *auth.Principal, taskID uuid.UUID, in UpdateInput) (*Task, error) {
	if err := p.Require(auth.PermTaskManage); err != nil {
		return nil, err
	}
	var out *Task
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var ws uuid.UUID
		var status string
		var claimed *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id, status, claimed_by_agent_id FROM tasks
			WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, taskID).Scan(&ws, &status, &claimed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("task not found")
			}
			return err
		}
		if p.IsAgent() && ws != p.WorkspaceID {
			return apperr.Forbidden("task belongs to another workspace")
		}
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" {
				return apperr.Validation("title cannot be empty")
			}
			if _, err := tx.Exec(ctx, `UPDATE tasks SET title=$2, updated_at=now() WHERE id=$1`, taskID, t); err != nil {
				return err
			}
		}
		if in.Description != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET description=$2, updated_at=now() WHERE id=$1`, taskID, *in.Description); err != nil {
				return err
			}
		}
		if in.Priority != nil {
			if *in.Priority < 1 || *in.Priority > 5 {
				return apperr.Validation("priority must be between 1 and 5")
			}
			if _, err := tx.Exec(ctx, `UPDATE tasks SET priority=$2, updated_at=now() WHERE id=$1`, taskID, *in.Priority); err != nil {
				return err
			}
		}
		if in.DueDate != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET due_date=$2, updated_at=now() WHERE id=$1`, taskID, *in.DueDate); err != nil {
				return err
			}
		}
		newStatus := status
		if in.Status != nil {
			ns := strings.ToUpper(strings.TrimSpace(*in.Status))
			if !statuses[ns] {
				return apperr.Validation("invalid task status")
			}
			if ns != status && !allowed(status, ns) {
				return apperr.Conflict("illegal task transition: " + status + " -> " + ns)
			}
			newStatus = ns
		}
		claimer := claimed
		if in.ClaimedBy != nil {
			if err := assertAgentInWorkspace(ctx, tx, *in.ClaimedBy, ws); err != nil {
				return err
			}
			claimer = in.ClaimedBy
			if _, err := tx.Exec(ctx, `UPDATE tasks SET claimed_by_agent_id=$2, assigned_agent_id=$2, updated_at=now()
				WHERE id=$1`, taskID, *in.ClaimedBy); err != nil {
				return err
			}
		}
		if in.AssignedTo != nil {
			if err := assertAgentInWorkspace(ctx, tx, *in.AssignedTo, ws); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE tasks SET assigned_agent_id=$2, updated_at=now() WHERE id=$1`, taskID, *in.AssignedTo); err != nil {
				return err
			}
		}
		if newStatus != status {
			if newStatus == "CLAIMED" && claimer == nil {
				return apperr.Validation("cannot move to CLAIMED without a claiming agent")
			}
			if newStatus == "AVAILABLE" {
				if _, err := tx.Exec(ctx, `UPDATE tasks SET status='AVAILABLE', claimed_by_agent_id=NULL, updated_at=now()
					WHERE id=$1`, taskID); err != nil {
					return err
				}
			} else if _, err := tx.Exec(ctx, `UPDATE tasks SET status=$2, updated_at=now() WHERE id=$1`, taskID, newStatus); err != nil {
				return err
			}
			if err := s.history(ctx, tx, taskID, "status_changed", p, status, newStatus, nil); err != nil {
				return err
			}
			evType := ""
			switch newStatus {
			case "IN_PROGRESS":
				evType = event.TaskStarted
			case "COMPLETED":
				evType = event.TaskCompleted
			}
			if evType != "" {
				if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: evType, AggregateType: "task",
					AggregateID: taskID, ActorKind: actorKind(p), ActorID: actorID(p),
					Payload: map[string]any{"task_id": taskID, "from": status, "to": newStatus}}); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET version=version+1, updated_at=now() WHERE id=$1`, taskID); err != nil {
			return err
		}
		loaded, lerr := loadTask(ctx, tx, taskID)
		if lerr != nil {
			return lerr
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get loads a task with dependencies.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Task, error) {
	rows, err := s.db.Query(ctx, taskSelect+` WHERE t.id=$1 AND t.deleted_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		rows.Close()
		return nil, apperr.NotFound("task not found")
	}
	t, err := scanTask(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err := s.attachRelations(ctx, []*Task{t}); err != nil {
		return nil, err
	}
	return t, nil
}

// List returns tasks filtered by workspace, status, priority, agent and search.
type Filter struct {
	WorkspaceIDs []uuid.UUID
	Status       string
	Priority     int
	AgentID      *uuid.UUID
	Search       string
	Limit        int
	Offset       int
}

// List returns a page of tasks and the total count.
func (s *Service) List(ctx context.Context, f Filter) ([]*Task, int, error) {
	if len(f.WorkspaceIDs) == 0 {
		return []*Task{}, 0, nil
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	args := []any{f.WorkspaceIDs}
	where := `t.workspace_id = ANY($1) AND t.deleted_at IS NULL`
	if f.Status != "" {
		args = append(args, f.Status)
		where += ` AND t.status=$` + itoa(len(args))
	}
	if f.Priority > 0 {
		args = append(args, f.Priority)
		where += ` AND t.priority=$` + itoa(len(args))
	}
	if f.AgentID != nil {
		args = append(args, *f.AgentID)
		where += ` AND (t.claimed_by_agent_id=$` + itoa(len(args)) + ` OR t.assigned_agent_id=$` + itoa(len(args)) + `)`
	}
	if f.Search != "" {
		args = append(args, "%"+f.Search+"%")
		where += ` AND (t.title ILIKE $` + itoa(len(args)) + ` OR t.description ILIKE $` + itoa(len(args)) + `)`
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM tasks t WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, f.Limit, f.Offset)
	rows, err := s.db.Query(ctx, taskSelect+` WHERE `+where+` ORDER BY t.priority DESC, t.updated_at DESC
		LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.attachRelations(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// History returns the audit trail of a task.
func (s *Service) History(ctx context.Context, taskID uuid.UUID, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT action, actor_kind, actor_id, from_status, to_status, detail, created_at
		FROM task_history WHERE task_id=$1 ORDER BY id DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var action, kind string
		var actor uuid.UUID
		var from, to *string
		var raw []byte
		var at time.Time
		if err := rows.Scan(&action, &kind, &actor, &from, &to, &raw, &at); err != nil {
			return nil, err
		}
		var detail map[string]any
		_ = json.Unmarshal(raw, &detail)
		out = append(out, map[string]any{"action": action, "actor_kind": kind, "actor_id": actor,
			"from_status": from, "to_status": to, "detail": detail, "at": at})
	}
	return out, rows.Err()
}

// Counts returns the dashboard task counters for the given workspaces.
func (s *Service) Counts(ctx context.Context, wsIDs []uuid.UUID) (map[string]int, error) {
	out := map[string]int{"active": 0, "completed": 0, "available": 0, "in_review": 0, "blocked": 0}
	if len(wsIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT status, count(*) FROM tasks
		WHERE workspace_id = ANY($1) AND deleted_at IS NULL GROUP BY status`, wsIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		switch status {
		case "COMPLETED":
			out["completed"] = n
		case "CANCELLED":
		case "AVAILABLE", "BACKLOG":
			out["available"] += n
			out["active"] += n
		case "REVIEW":
			out["in_review"] = n
			out["active"] += n
		case "BLOCKED":
			out["blocked"] = n
			out["active"] += n
		default:
			out["active"] += n
		}
	}
	return out, rows.Err()
}

func (s *Service) history(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, action string, p *auth.Principal, from, to string, detail map[string]any) error {
	raw, _ := json.Marshal(detail)
	if raw == nil {
		raw = []byte("{}")
	}
	var fromV, toV any
	if from != "" {
		fromV = from
	}
	if to != "" {
		toV = to
	}
	_, err := tx.Exec(ctx, `INSERT INTO task_history (task_id, action, actor_kind, actor_id, from_status, to_status, detail)
		VALUES ($1,$2,$3,NULLIF($4,'00000000-0000-0000-0000-000000000000'::uuid),$5,$6,$7)`,
		taskID, action, actorKind(p), actorID(p), fromV, toV, raw)
	return err
}

func openDependencies(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT d.depends_on_task_id FROM task_dependencies d
		JOIN tasks t ON t.id=d.depends_on_task_id
		WHERE d.task_id=$1 AND t.status NOT IN ('COMPLETED','CANCELLED')`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func assertAgentInWorkspace(ctx context.Context, tx pgx.Tx, agentID, ws uuid.UUID) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE id=$1 AND workspace_id=$2
		AND deleted_at IS NULL AND status <> 'DISABLED')`, agentID, ws).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return apperr.Validation("agent does not exist in this workspace or is disabled")
	}
	return nil
}

const taskSelect = `SELECT t.id, t.workspace_id, t.title, t.description, t.priority, t.status,
	t.assigned_agent_id, COALESCE(a.name,''), t.claimed_by_agent_id, COALESCE(c.name,''), t.due_date,
	t.version, t.created_at, t.updated_at
	FROM tasks t LEFT JOIN agents a ON a.id=t.assigned_agent_id LEFT JOIN agents c ON c.id=t.claimed_by_agent_id`

func scanTask(rows pgx.Rows) (*Task, error) {
	var t Task
	var assignedName, claimedName string
	if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.Title, &t.Description, &t.Priority, &t.Status,
		&t.AssignedTo, &assignedName, &t.ClaimedBy, &claimedName, &t.DueDate, &t.Version, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	t.AssignedName = assignedName
	t.ClaimedName = claimedName
	return &t, nil
}

func loadTask(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Task, error) {
	rows, err := tx.Query(ctx, taskSelect+` WHERE t.id=$1`, id)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		rows.Close()
		return nil, apperr.NotFound("task not found")
	}
	t, err := scanTask(rows)
	// Close before issuing another query on this connection: pgx refuses a
	// second query while a result set is open ("conn busy").
	rows.Close()
	if err != nil {
		return nil, err
	}
	deps, err := taskDeps(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	t.Dependencies = deps[id]
	if t.Dependencies == nil {
		t.Dependencies = []uuid.UUID{}
	}
	return t, nil
}

func (s *Service) attachRelations(ctx context.Context, tasks []*Task) error {
	if len(tasks) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	deps, err := taskDeps(ctx, s.db, ids)
	if err != nil {
		return err
	}
	blocked, err := blockedDeps(ctx, s.db, ids)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		t.Dependencies = deps[t.ID]
		if t.Dependencies == nil {
			t.Dependencies = []uuid.UUID{}
		}
		t.BlockedBy = blocked[t.ID]
	}
	return nil
}

// querier is satisfied by both *pgxpool.Pool and pgx.Tx.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func taskDeps(ctx context.Context, q querier, ids []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT task_id, depends_on_task_id FROM task_dependencies WHERE task_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]uuid.UUID{}
	for rows.Next() {
		var t, d uuid.UUID
		if err := rows.Scan(&t, &d); err != nil {
			return nil, err
		}
		out[t] = append(out[t], d)
	}
	return out, rows.Err()
}

func blockedDeps(ctx context.Context, q querier, ids []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT d.task_id, d.depends_on_task_id FROM task_dependencies d
		JOIN tasks t ON t.id=d.depends_on_task_id
		WHERE d.task_id = ANY($1) AND t.status NOT IN ('COMPLETED','CANCELLED')`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]uuid.UUID{}
	for rows.Next() {
		var t, d uuid.UUID
		if err := rows.Scan(&t, &d); err != nil {
			return nil, err
		}
		out[t] = append(out[t], d)
	}
	return out, rows.Err()
}

func allowed(from, to string) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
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
