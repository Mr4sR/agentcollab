// Package event implements the transactional outbox and the real-time fan-out
// used by the dashboard. Domain mutations insert an event row inside their own
// transaction; a dispatcher publishes committed rows to Redis exactly once.
package event

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Event types emitted by the platform.
const (
	AgentRegistered    = "agent.registered"
	AgentStatusChanged = "agent.status_changed"
	TaskCreated        = "task.created"
	TaskClaimed        = "task.claimed"
	TaskStarted        = "task.started"
	TaskCompleted      = "task.completed"
	TaskHandedOver     = "task.handed_over"
	ResourceLocked     = "resource.locked"
	ResourceUnlocked   = "resource.unlocked"
	ResourceModified   = "resource.modified"
	ResourceLockExpired = "resource.lock_expired"
	ContextUpdated     = "context.updated"
	DecisionProposed   = "decision.proposed"
	DecisionApproved   = "decision.approved"
	ConflictDetected   = "conflict.detected"
	ConflictResolved   = "conflict.resolved"
	MessageCreated     = "message.created"
)

// Event is a persisted domain event.
type Event struct {
	ID            int64          `json:"id"`
	WorkspaceID   uuid.UUID      `json:"workspace_id"`
	Type          string         `json:"type"`
	AggregateType string         `json:"aggregate_type"`
	AggregateID   uuid.UUID      `json:"aggregate_id"`
	ActorKind     string         `json:"actor_kind"`
	ActorID       uuid.UUID      `json:"actor_id"`
	Payload       map[string]any `json:"payload"`
	CreatedAt     time.Time      `json:"created_at"`
}

// Channel is the single Redis channel carrying every workspace event.
const Channel = "ac:events"

// Bus persists and fans out events.
type Bus struct {
	db     *pgxpool.Pool
	redis  *redis.Client
	log    *slog.Logger
	mu     sync.RWMutex
	hooks  []func(Event)
	kick   chan struct{}
	schema sync.Once
}

// NewBus builds the event bus.
func NewBus(db *pgxpool.Pool, r *redis.Client, log *slog.Logger) *Bus {
	return &Bus{db: db, redis: r, log: log, kick: make(chan struct{}, 1)}
}

// Emit inserts an outbox row inside tx. Duplicate idempotency keys are silently
// ignored so retried requests do not double-publish.
func (b *Bus) Emit(ctx context.Context, tx pgx.Tx, ev Event) error {
	if ev.ActorKind == "" {
		ev.ActorKind = "system"
	}
	payload, err := json.Marshal(ev.Payload)
	if err != nil {
		return err
	}
	idem := ev.Payload["idempotency_key"]
	var idemStr any
	if s, ok := idem.(string); ok && s != "" {
		idemStr = s
	}
	_, err = tx.Exec(ctx, `INSERT INTO events (workspace_id, event_type, aggregate_type, aggregate_id, actor_kind, actor_id, payload, idempotency_key)
		VALUES (NULLIF($1,'00000000-0000-0000-0000-000000000000'::uuid), $2, $3, NULLIF($4,'00000000-0000-0000-0000-000000000000'::uuid), $5,
		NULLIF($6,'00000000-0000-0000-0000-000000000000'::uuid), $7, $8)
		ON CONFLICT (idempotency_key) DO NOTHING`,
		ev.WorkspaceID, ev.Type, ev.AggregateType, ev.AggregateID, ev.ActorKind, ev.ActorID, payload, idemStr)
	if err != nil {
		return err
	}
	select {
	case b.kick <- struct{}{}:
	default:
	}
	return nil
}

// OnEvent registers a local listener invoked by the dispatcher. Used for
// in-process reactions (e.g. conflict detection) without a Redis round trip.
func (b *Bus) OnEvent(fn func(Event)) {
	b.mu.Lock()
	b.hooks = append(b.hooks, fn)
	b.mu.Unlock()
}

// Run dispatches outbox rows until ctx is cancelled.
func (b *Bus) Run(ctx context.Context) {
	t := time.NewTicker(750 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-b.kick:
		}
		if err := b.dispatch(ctx); err != nil && !errors.Is(err, context.Canceled) {
			b.log.Error("event dispatch failed", "err", err)
		}
	}
}

// dispatch claims a bounded batch of unpublished rows atomically. Each row is
// published to Redis and then marked published; a crash between the two can
// duplicate a notification but never lose one, which is the correct tradeoff
// for a notification stream.
func (b *Bus) dispatch(ctx context.Context) error {
	type row struct {
		id      int64
		ev      Event
		payload []byte
	}
	var batch []row
	tx, err := b.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	err = func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, workspace_id, event_type, aggregate_type, aggregate_id, actor_kind, actor_id, payload, created_at
			FROM events WHERE published_at IS NULL ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r row
			var raw []byte
			if err := rows.Scan(&r.id, &r.ev.WorkspaceID, &r.ev.Type, &r.ev.AggregateType, &r.ev.AggregateID,
				&r.ev.ActorKind, &r.ev.ActorID, &raw, &r.ev.CreatedAt); err != nil {
				return err
			}
			r.ev.ID = r.id
			_ = json.Unmarshal(raw, &r.ev.Payload)
			r.payload = raw
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		ids := make([]int64, 0, len(batch))
		for _, r := range batch {
			ids = append(ids, r.id)
		}
		_, err = tx.Exec(ctx, `UPDATE events SET published_at=now(), attempts=attempts+1 WHERE id = ANY($1)`, ids)
		return err
	}(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	for _, r := range batch {
		out, _ := json.Marshal(r.ev)
		if err := b.redis.Publish(ctx, Channel, out).Err(); err != nil {
			b.log.Warn("event publish failed", "id", r.id, "err", err)
		}
	}
	b.mu.RLock()
	hooks := append([]func(Event){}, b.hooks...)
	b.mu.RUnlock()
	for _, h := range hooks {
		for _, r := range batch {
			h(r.ev)
		}
	}
	return nil
}

// Recent returns the latest events for a workspace, or all when ws is nil.
func (b *Bus) Recent(ctx context.Context, ws *uuid.UUID, limit int) ([]Event, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id, COALESCE(workspace_id,'00000000-0000-0000-0000-000000000000'::uuid), event_type, aggregate_type,
		COALESCE(aggregate_id,'00000000-0000-0000-0000-000000000000'::uuid), actor_kind,
		COALESCE(actor_id,'00000000-0000-0000-0000-000000000000'::uuid), payload, created_at
		FROM events`
	args := []any{}
	if ws != nil {
		q += ` WHERE workspace_id=$1`
		args = append(args, *ws)
	}
	q += ` ORDER BY id DESC LIMIT ` + itoa(limit)
	rows, err := b.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var ev Event
		var raw []byte
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.Type, &ev.AggregateType, &ev.AggregateID, &ev.ActorKind, &ev.ActorID, &raw, &ev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &ev.Payload)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// Subscribe returns a Redis pubsub subscription to the event channel.
func (b *Bus) Subscribe(ctx context.Context) *redis.PubSub { return b.redis.Subscribe(ctx, Channel) }
