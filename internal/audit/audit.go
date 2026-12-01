// Package audit records every sensitive action in a durable, queryable log.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Writer persists audit entries. Entries written through the transactional
// variant join the caller's transaction so a rolled-back mutation never leaves
// an audit trail claiming it happened.
type Writer struct {
	db  *pgxpool.Pool
	log *slog.Logger
}

// New builds an audit writer.
func New(db *pgxpool.Pool, log *slog.Logger) *Writer { return &Writer{db: db, log: log} }

// Entry is one audited action.
type Entry struct {
	OrganizationID uuid.UUID
	WorkspaceID    uuid.UUID
	ActorKind      string
	ActorID        uuid.UUID
	Action         string
	TargetType     string
	TargetID       string
	IP             string
	UserAgent      string
	Detail         map[string]any
}

// Record writes an entry outside any transaction. Failures are logged, never
// surfaced: an audit outage must not break the request it describes.
func (w *Writer) Record(ctx context.Context, e Entry) {
	if err := w.RecordTx(ctx, nil, e); err != nil {
		w.log.Error("audit write failed", "action", e.Action, "err", err)
	}
}

// RecordTx writes an entry using tx when non-nil, otherwise the pool.
func (w *Writer) RecordTx(ctx context.Context, tx pgx.Tx, e Entry) error {
	detail, err := json.Marshal(sanitize(e.Detail))
	if err != nil {
		return err
	}
	sql := `INSERT INTO audit_logs (organization_id, workspace_id, actor_kind, actor_id, action, target_type, target_id, ip, user_agent, detail)
		VALUES (NULLIF($1,'00000000-0000-0000-0000-000000000000'::uuid), NULLIF($2,'00000000-0000-0000-0000-000000000000'::uuid),
		$3, NULLIF($4,'00000000-0000-0000-0000-000000000000'::uuid), $5, $6, $7, $8, $9, $10)`
	if tx != nil {
		_, err = tx.Exec(ctx, sql, e.OrganizationID, e.WorkspaceID, e.ActorKind, e.ActorID, e.Action, e.TargetType, e.TargetID, e.IP, e.UserAgent, detail)
		return err
	}
	_, err = w.db.Exec(ctx, sql, e.OrganizationID, e.WorkspaceID, e.ActorKind, e.ActorID, e.Action, e.TargetType, e.TargetID, e.IP, e.UserAgent, detail)
	return err
}

// sensitiveKeys are stripped from audit details defensively, in addition to
// callers never passing them.
var sensitiveKeys = map[string]bool{
	"password": true, "current_password": true, "new_password": true,
	"api_key": true, "token": true, "secret": true, "authorization": true,
	"database_url": true, "redis_url": true, "key": true, "credential": true,
}

func sanitize(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sensitiveKeys[normalizeKey(k)] {
			out[k] = "[redacted]"
			continue
		}
		out[k] = v
	}
	return out
}

func normalizeKey(k string) string {
	b := []byte(k)
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
			b[i] = c + ('a' - 'A')
		case c == '-' || c == ' ':
			b[i] = '_'
		}
	}
	return string(b)
}
