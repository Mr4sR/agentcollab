// Package messaging implements workspace messaging, task discussions and
// notifications. Messages not addressed to one agent are broadcast.
package messaging

import (
	"context"
	"encoding/json"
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

// Message is one workspace message.
type Message struct {
	ID              uuid.UUID      `json:"message_id"`
	WorkspaceID     uuid.UUID      `json:"workspace_id"`
	SenderAgentID   *uuid.UUID     `json:"sender_agent_id,omitempty"`
	SenderName      string         `json:"sender_name"`
	RecipientAgent  *uuid.UUID     `json:"recipient_agent_id,omitempty"`
	RecipientName   string         `json:"recipient_name,omitempty"`
	TaskID          *uuid.UUID     `json:"task_id,omitempty"`
	Type            string         `json:"message_type"`
	Content         string         `json:"content"`
	Metadata        map[string]any `json:"metadata"`
	ReadAt          *time.Time     `json:"read_at,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}

var messageTypes = map[string]bool{
	"DIRECT": true, "BROADCAST": true, "TASK_DISCUSSION": true, "SYSTEM_NOTIFICATION": true,
	"CONFLICT_NOTIFICATION": true, "HANDOVER_NOTIFICATION": true,
}

// Service is the messaging module.
type Service struct {
	db  *pgxpool.Pool
	bus *event.Bus
}

// New builds the messaging service.
func New(db *pgxpool.Pool, bus *event.Bus) *Service { return &Service{db: db, bus: bus} }

// SendInput is a message creation request.
type SendInput struct {
	WorkspaceID uuid.UUID      `json:"workspace_id"`
	Recipient   *uuid.UUID     `json:"recipient_agent_id"`
	TaskID      *uuid.UUID     `json:"task_id"`
	Type        string         `json:"message_type"`
	Content     string         `json:"content"`
	Metadata    map[string]any `json:"metadata"`
	Broadcast   bool           `json:"broadcast"`
}

// Send stores a message. A recipient must belong to the same workspace, which
// prevents cross-workspace messaging by ID guessing.
func (s *Service) Send(ctx context.Context, p *auth.Principal, in SendInput) (*Message, error) {
	if err := p.Require(auth.PermMessageSend); err != nil {
		return nil, err
	}
	in.Content = strings.TrimSpace(in.Content)
	if in.Content == "" {
		return nil, apperr.Validation("message content is required")
	}
	if len(in.Content) > 20_000 {
		return nil, apperr.Validation("message exceeds 20KB")
	}
	ws := in.WorkspaceID
	if ws == uuid.Nil {
		ws = p.WorkspaceID
	}
	if ws == uuid.Nil {
		return nil, apperr.Validation("workspace_id is required")
	}
	if p.IsAgent() && ws != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only message within their own workspace")
	}
	typ := strings.ToUpper(in.Type)
	if typ == "" {
		typ = "BROADCAST"
	}
	if in.Broadcast {
		typ = "BROADCAST"
		in.Recipient = nil
	} else if in.Recipient == nil && typ == "DIRECT" {
		return nil, apperr.Validation("DIRECT messages require a recipient_agent_id")
	}
	if !messageTypes[typ] {
		return nil, apperr.Validation("invalid message type")
	}
	// A recipient outside the workspace would leak message metadata across the
	// isolation boundary, so membership is verified before the insert.
	if in.Recipient != nil {
		var sameWorkspace bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE id=$1 AND workspace_id=$2 AND deleted_at IS NULL)`,
			*in.Recipient, ws).Scan(&sameWorkspace); err != nil {
			return nil, err
		}
		if !sameWorkspace {
			return nil, apperr.Validation("recipient_agent_id is not an agent in this workspace")
		}
	}
	if in.TaskID != nil {
		var sameWorkspace bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=$1 AND workspace_id=$2 AND deleted_at IS NULL)`,
			*in.TaskID, ws).Scan(&sameWorkspace); err != nil {
			return nil, err
		}
		if !sameWorkspace {
			return nil, apperr.Validation("task_id is not a task in this workspace")
		}
	}
	m := &Message{ID: uuid.New(), WorkspaceID: ws, Type: typ, Content: in.Content,
		RecipientAgent: in.Recipient, TaskID: in.TaskID, Metadata: in.Metadata}
	if m.Metadata == nil {
		m.Metadata = map[string]any{}
	}
	if p.IsAgent() {
		m.SenderAgentID = &p.AgentID
		m.SenderName = p.Name
	} else {
		m.SenderName = p.Name
	}
	meta, _ := json.Marshal(m.Metadata)
	if err := s.insert(ctx, p, m, meta); err != nil {
		return nil, err
	}
	return m, nil
}

// insert writes the message and its event atomically.
func (s *Service) insert(ctx context.Context, p *auth.Principal, m *Message, meta []byte) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO messages (id, workspace_id, sender_agent_id, sender_user_id, recipient_agent_id,
		task_id, message_type, content, metadata) VALUES ($1,$2,$3,NULLIF($4,'00000000-0000-0000-0000-000000000000'::uuid),
		$5,$6,$7,$8,$9)`,
		m.ID, m.WorkspaceID, m.SenderAgentID, userID(p), m.RecipientAgent, m.TaskID, m.Type, m.Content, meta); err != nil {
		return err
	}
	if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: m.WorkspaceID, Type: event.MessageCreated,
		AggregateType: "message", AggregateID: m.ID, ActorKind: actorKind(p), ActorID: actorID(p),
		Payload: map[string]any{"message_id": m.ID, "message_type": m.Type, "recipient_agent_id": m.RecipientAgent,
			"sender_agent_id": m.SenderAgentID, "content": truncate(m.Content, 280)}}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	m.CreatedAt = time.Now()
	return nil
}

// ListQuery filters message history.
type ListQuery struct {
	WorkspaceIDs []uuid.UUID
	AgentID      *uuid.UUID
	TaskID       *uuid.UUID
	UnreadFor    *uuid.UUID
	Type         string
	Limit        int
	Offset       int
}

// List returns messages visible to the caller.
func (s *Service) List(ctx context.Context, q ListQuery) ([]Message, int, error) {
	if len(q.WorkspaceIDs) == 0 {
		return []Message{}, 0, nil
	}
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	args := []any{q.WorkspaceIDs}
	where := `m.workspace_id = ANY($1)`
	if q.AgentID != nil {
		args = append(args, *q.AgentID)
		i := itoa(len(args))
		where += ` AND (m.sender_agent_id=$` + i + ` OR m.recipient_agent_id=$` + i + ` OR m.message_type IN ('BROADCAST','SYSTEM_NOTIFICATION'))`
	}
	if q.TaskID != nil {
		args = append(args, *q.TaskID)
		where += ` AND m.task_id=$` + itoa(len(args))
	}
	if q.UnreadFor != nil {
		args = append(args, *q.UnreadFor)
		i := itoa(len(args))
		where += ` AND m.recipient_agent_id=$` + i + ` AND m.read_at IS NULL`
	}
	if q.Type != "" {
		args = append(args, q.Type)
		where += ` AND m.message_type=$` + itoa(len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM messages m WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, q.Limit, q.Offset)
	rows, err := s.db.Query(ctx, `SELECT m.id, m.workspace_id, m.sender_agent_id, COALESCE(sa.name,''),
		m.recipient_agent_id, COALESCE(ra.name,''), m.task_id, m.message_type, m.content, m.metadata, m.read_at, m.created_at
		FROM messages m
		LEFT JOIN agents sa ON sa.id=m.sender_agent_id
		LEFT JOIN agents ra ON ra.id=m.recipient_agent_id
		WHERE `+where+` ORDER BY m.created_at DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		var meta []byte
		if err := rows.Scan(&m.ID, &m.WorkspaceID, &m.SenderAgentID, &m.SenderName, &m.RecipientAgent,
			&m.RecipientName, &m.TaskID, &m.Type, &m.Content, &meta, &m.ReadAt, &m.CreatedAt); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(meta, &m.Metadata)
		if m.Metadata == nil {
			m.Metadata = map[string]any{}
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// MarkRead marks a direct message read for the calling agent.
func (s *Service) MarkRead(ctx context.Context, p *auth.Principal, id uuid.UUID) error {
	if !p.IsAgent() {
		return apperr.Forbidden("read receipts are tracked for agents")
	}
	res, err := s.db.Exec(ctx, `UPDATE messages SET read_at=now() WHERE id=$1 AND recipient_agent_id=$2 AND read_at IS NULL`,
		id, p.AgentID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return apperr.NotFound("message not found or already read")
	}
	return nil
}

// Notify drops a system notification into a workspace (used by conflict and
// handover flows).
func (s *Service) Notify(ctx context.Context, ws uuid.UUID, typ, content string, meta map[string]any) error {
	if !messageTypes[typ] {
		typ = "SYSTEM_NOTIFICATION"
	}
	raw, _ := json.Marshal(meta)
	m := &Message{ID: uuid.New(), WorkspaceID: ws, Type: typ, Content: content, Metadata: meta}
	return dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO messages (id, workspace_id, message_type, content, metadata)
			VALUES ($1,$2,$3,$4,$5)`, m.ID, ws, typ, content, raw); err != nil {
			return err
		}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.MessageCreated, AggregateType: "message",
			AggregateID: m.ID, ActorKind: "system",
			Payload: map[string]any{"message_id": m.ID, "message_type": typ, "content": truncate(content, 280)}})
	})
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

func userID(p *auth.Principal) uuid.UUID {
	if p != nil && p.IsUser() {
		return p.UserID
	}
	return uuid.Nil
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
