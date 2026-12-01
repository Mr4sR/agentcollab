// Package locking implements the distributed resource lock manager: exclusive,
// shared and optimistic locks, lease TTL with heartbeats, monotonically
// increasing fencing tokens and the write boundary that rejects stale writers.
//
// Correctness model:
//   - PostgreSQL is the authority. Each acquisition locks the resource row
//     (SELECT ... FOR UPDATE), so concurrent acquisitions for one resource
//     serialize and can never both observe "no lock".
//   - Redis mirrors lease state via Lua scripts so fast path checks and
//     heartbeats are atomic across instances, and so expired leases disappear
//     even if the API process dies.
//   - Every acquisition consumes the resource's next fencing token. Writes
//     must present the token of a live lock; a newer token invalidates every
//     older holder.
package locking

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/dbtx"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/event"
	"agentcollab/internal/redisx"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Lock is an active or historical resource lock.
type Lock struct {
	ID           uuid.UUID  `json:"lock_id"`
	ResourceID   uuid.UUID  `json:"resource_id"`
	ResourceKey  string     `json:"resource_key"`
	ResourceType string     `json:"resource_type"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	OwnerAgentID uuid.UUID  `json:"owner_agent_id"`
	OwnerName    string     `json:"owner_name"`
	LockType     string     `json:"lock_type"`
	Status       string     `json:"status"`
	FencingToken int64      `json:"fencing_token"`
	AcquiredAt   time.Time  `json:"acquired_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	HeartbeatAt  time.Time  `json:"heartbeat_at"`
	ReleasedAt   *time.Time `json:"released_at,omitempty"`
	RemainingMS  int64      `json:"remaining_ms"`
	ResourceVer  int64      `json:"resource_version"`
}

// ConflictRaiser records a conflict row. Implemented by the conflict service;
// declared here so the locking module does not depend on it.
type ConflictRaiser interface {
	RaiseTx(ctx context.Context, tx pgx.Tx, in ConflictInput) (uuid.UUID, error)
}

// ConflictInput is the minimum a module must supply to record a conflict.
type ConflictInput struct {
	WorkspaceID uuid.UUID
	Type        string
	Severity    string
	Title       string
	Description string
	ResourceID  uuid.UUID
	TaskID      uuid.UUID
	ActorKind   string
	ActorID     uuid.UUID
	Metadata    map[string]any
}

// Service is the lock manager.
type Service struct {
	db         *pgxpool.Pool
	redis      *redisx.Client
	bus        *event.Bus
	audit      *audit.Writer
	conflicts  ConflictRaiser
	log        *slog.Logger
	defaultTTL time.Duration
}

// New builds the lock service.
func New(db *pgxpool.Pool, r *redisx.Client, bus *event.Bus, aw *audit.Writer, cr ConflictRaiser, log *slog.Logger, defaultTTL time.Duration) *Service {
	return &Service{db: db, redis: r, bus: bus, audit: aw, conflicts: cr, log: log, defaultTTL: defaultTTL}
}

// AcquireInput requests a lock.
type AcquireInput struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	ResourceKey string    `json:"resource_key"`
	ResourceType string   `json:"resource_type"`
	LockType    string    `json:"lock_type"`
	TTLSeconds  int       `json:"ttl_seconds"`
	Note        string    `json:"note"`
}

// Acquire grants a lock or returns RESOURCE_LOCKED with the current owner and a
// retry hint. Only agents hold locks: ownership must map to an authenticated
// agent identity.
func (s *Service) Acquire(ctx context.Context, p *auth.Principal, in AcquireInput) (*Lock, error) {
	if !p.IsAgent() {
		return nil, apperr.Forbidden("resource locks are held by registered agents")
	}
	if err := p.Require(auth.PermLockManage); err != nil {
		return nil, err
	}
	in.ResourceKey = strings.TrimSpace(in.ResourceKey)
	if in.ResourceKey == "" {
		return nil, apperr.Validation("resource_key is required")
	}
	if len(in.ResourceKey) > 400 {
		return nil, apperr.Validation("resource_key too long")
	}
	if in.ResourceType == "" {
		in.ResourceType = "file"
	}
	switch in.LockType {
	case "EXCLUSIVE", "SHARED", "OPTIMISTIC":
	case "":
		in.LockType = "EXCLUSIVE"
	default:
		return nil, apperr.Validation("lock_type must be EXCLUSIVE, SHARED or OPTIMISTIC")
	}
	ttl := time.Duration(in.TTLSeconds) * time.Second
	if in.TTLSeconds == 0 {
		ttl = s.defaultTTL
	}
	if ttl < 5*time.Second || ttl > 24*time.Hour {
		return nil, apperr.Validation("ttl_seconds must be between 5 and 86400")
	}
	ws := in.WorkspaceID
	if ws == uuid.Nil {
		ws = p.WorkspaceID
	}
	if ws != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only lock resources in their own workspace")
	}

	var out *Lock
	var redisKey string
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		res, err := upsertResource(ctx, tx, ws, in.ResourceKey, in.ResourceType, true)
		if err != nil {
			return err
		}
		now := time.Now()
		// Expire stale rows first so they cannot block a legitimate holder.
		if err := expireStale(ctx, tx, res.ID, now); err != nil {
			return err
		}
		blocking, err := findBlocking(ctx, tx, res.ID, in.LockType, p.AgentID, now)
		if err != nil {
			return err
		}
		if blocking != nil {
			retry := int(time.Until(blocking.ExpiresAt).Seconds())
			if retry < 1 {
				retry = 1
			}
			return apperr.New(409, apperr.CodeResourceLocked, "resource is locked by another agent", map[string]any{
				"resource_key":    in.ResourceKey,
				"resource_id":     res.ID,
				"owner_agent_id":  blocking.OwnerAgentID,
				"owner_name":      blocking.OwnerName,
				"lock_type":       blocking.LockType,
				"lock_id":         blocking.ID,
				"expires_at":      blocking.ExpiresAt,
			}).WithRetry(retry)
		}
		token, err := allocFencing(ctx, tx, res.ID)
		if err != nil {
			return err
		}
		lockID := uuid.New()
		expires := now.Add(ttl)
		redisKey = "ac:lock:" + res.ID.String()
		if in.LockType == "EXCLUSIVE" {
			ok, err := s.redis.TryExclusive(ctx, redisKey, fencingValue(lockID, token), ttl)
			if err != nil {
				return err
			}
			if !ok {
				// A live Redis lease newer than our token: treat as busy.
				return apperr.New(409, apperr.CodeResourceLocked, "resource is locked by another agent", map[string]any{
					"resource_key": in.ResourceKey, "resource_id": res.ID,
				}).WithRetry(5)
			}
			_ = s.redis.ObserveFencing(ctx, res.ID.String(), token)
		} else if in.LockType == "SHARED" {
			if _, err := s.redis.AddShared(ctx, redisKey, fencingValue(lockID, token), ttl); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO resource_locks (id, workspace_id, resource_id, owner_agent_id, lock_type,
			fencing_token, status, acquired_at, expires_at, heartbeat_at)
			VALUES ($1,$2,$3,$4,$5,$6,'ACTIVE',$7,$8,$7)`,
			lockID, ws, res.ID, p.AgentID, in.LockType, token, now, expires); err != nil {
			return err
		}
		out, err = loadLock(ctx, tx, lockID)
		if err != nil {
			return err
		}
		if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.ResourceLocked, AggregateType: "resource",
			AggregateID: res.ID, ActorKind: "agent", ActorID: p.AgentID,
			Payload: map[string]any{"lock_id": lockID, "resource_key": in.ResourceKey, "lock_type": in.LockType,
				"fencing_token": token, "owner_agent_id": p.AgentID, "expires_at": expires}}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Entry{WorkspaceID: ws, ActorKind: "agent", ActorID: p.AgentID,
			Action: "lock.acquire", TargetType: "resource", TargetID: in.ResourceKey,
			Detail: map[string]any{"lock_id": lockID, "lock_type": in.LockType, "fencing_token": token, "ttl_seconds": int(ttl.Seconds())}})
	})
	if err != nil {
		// If the DB write failed after Redis granted the lease, drop it so the
		// resource does not appear busy for a full TTL.
		if redisKey != "" && !errors.Is(err, context.Canceled) {
			var ae *apperr.Error
			if !errors.As(err, &ae) {
				_ = s.dropRedisLease(context.WithoutCancel(ctx), redisKey, p.AgentID)
			}
		}
		return nil, err
	}
	return out, nil
}

// Release frees a lock the caller owns.
func (s *Service) Release(ctx context.Context, p *auth.Principal, lockID uuid.UUID, note string) error {
	if !p.IsAgent() {
		return apperr.Forbidden("only the owning agent may release a lock")
	}
	var resID uuid.UUID
	var token int64
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var owner uuid.UUID
		var status string
		if err := tx.QueryRow(ctx, `SELECT resource_id, owner_agent_id, status, fencing_token FROM resource_locks
			WHERE id=$1 FOR UPDATE`, lockID).Scan(&resID, &owner, &status, &token); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("lock not found")
			}
			return err
		}
		var ws uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id FROM resources WHERE id=$1`, resID).Scan(&ws); err != nil {
			return err
		}
		if owner != p.AgentID {
			return apperr.Forbidden("lock is owned by another agent")
		}
		if ws != p.WorkspaceID {
			return apperr.Forbidden("lock belongs to another workspace")
		}
		if status != "ACTIVE" {
			return apperr.Conflict("lock is not active")
		}
		if _, err := tx.Exec(ctx, `UPDATE resource_locks SET status='RELEASED', released_at=now(), release_reason=$2
			WHERE id=$1`, lockID, truncate(note, 200)); err != nil {
			return err
		}
		_, _ = s.redis.ReleaseIfOwned(ctx, "ac:lock:"+resID.String(), fencingValue(lockID, token))
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: ws, Type: event.ResourceUnlocked, AggregateType: "resource",
			AggregateID: resID, ActorKind: "agent", ActorID: p.AgentID,
			Payload: map[string]any{"lock_id": lockID, "fencing_token": token}})
	})
	if err != nil {
		return err
	}
	return nil
}

// Heartbeat extends a live lease. A heartbeat from an expired or superseded
// holder fails with LOCK_EXPIRED so the caller can re-acquire.
func (s *Service) Heartbeat(ctx context.Context, p *auth.Principal, lockID uuid.UUID, extendSeconds int) (*Lock, error) {
	if !p.IsAgent() {
		return nil, apperr.Forbidden("only the owning agent may renew a lock")
	}
	extend := time.Duration(extendSeconds) * time.Second
	if extendSeconds == 0 {
		extend = s.defaultTTL
	}
	if extend < 5*time.Second || extend > 24*time.Hour {
		return nil, apperr.Validation("extend_seconds must be between 5 and 86400")
	}
	var out *Lock
	var resID uuid.UUID
	var token int64
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var owner uuid.UUID
		var status string
		var lockType string
		var expires time.Time
		if err := tx.QueryRow(ctx, `SELECT resource_id, owner_agent_id, status, fencing_token, lock_type, expires_at
			FROM resource_locks WHERE id=$1 FOR UPDATE`, lockID).
			Scan(&resID, &owner, &status, &token, &lockType, &expires); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("lock not found")
			}
			return err
		}
		if owner != p.AgentID {
			return apperr.Forbidden("lock is owned by another agent")
		}
		now := time.Now()
		if status != "ACTIVE" || now.After(expires) {
			if status == "ACTIVE" {
				_, _ = tx.Exec(ctx, `UPDATE resource_locks SET status='EXPIRED', released_at=now(), release_reason='lease expired'
					WHERE id=$1`, lockID)
			}
			return apperr.New(409, apperr.CodeLockExpired, "lock expired; re-acquire before continuing", nil)
		}
		// Reject heartbeats from a holder superseded by a newer token.
		var maxToken int64
		_ = tx.QueryRow(ctx, `SELECT COALESCE(max(fencing_token),0) FROM resource_locks
			WHERE resource_id=$1 AND status='ACTIVE' AND id <> $2`, resID, lockID).Scan(&maxToken)
		if maxToken > token {
			return apperr.New(409, apperr.CodeStaleFencing, "a newer lock superseded this fencing token", map[string]any{
				"fencing_token": token, "newest_token": maxToken,
			})
		}
		expires = now.Add(extend)
		if _, err := tx.Exec(ctx, `UPDATE resource_locks SET expires_at=$2, heartbeat_at=$3 WHERE id=$1`, lockID, expires, now); err != nil {
			return err
		}
		lockTypeVal := lockType
		if lockTypeVal == "EXCLUSIVE" {
			ok, err := s.redis.RenewExtends(ctx, "ac:lock:"+resID.String(), fencingValue(lockID, token), extend)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.New(409, apperr.CodeLockExpired, "redis lease no longer held; re-acquire", nil)
			}
		} else if lockTypeVal == "SHARED" {
			if _, err := s.redis.AddShared(ctx, "ac:lock:"+resID.String(), fencingValue(lockID, token), extend); err != nil {
				return err
			}
		}
		var ws uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id FROM resources WHERE id=$1`, resID).Scan(&ws); err != nil {
			return err
		}
		loaded, lerr := loadLock(ctx, tx, lockID)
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

// ForceRelease is an administrative override. It is always audited.
func (s *Service) ForceRelease(ctx context.Context, p *auth.Principal, lockID uuid.UUID, reason string) error {
	if !p.Can(auth.PermLockManage) {
		return apperr.Forbidden("missing permission: lock.manage")
	}
	if p.IsAgent() {
		return apperr.Forbidden("agents cannot force-release locks")
	}
	var ws uuid.UUID
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var resID uuid.UUID
		var owner uuid.UUID
		var token int64
		var status string
		if err := tx.QueryRow(ctx, `SELECT resource_id, owner_agent_id, fencing_token, status, workspace_id
			FROM resource_locks WHERE id=$1 FOR UPDATE`, lockID).Scan(&resID, &owner, &token, &status, &ws); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("lock not found")
			}
			return err
		}
		if status != "ACTIVE" {
			return apperr.Conflict("lock is not active")
		}
		if _, err := tx.Exec(ctx, `UPDATE resource_locks SET status='FORCE_RELEASED', released_at=now(), release_reason=$2
			WHERE id=$1`, lockID, truncate(reason, 200)); err != nil {
			return err
		}
		_, _ = s.redis.ReleaseIfOwned(ctx, "ac:lock:"+resID.String(), fencingValue(lockID, token))
		return s.audit.RecordTx(ctx, tx, audit.Entry{WorkspaceID: ws, ActorKind: "user", ActorID: p.UserID,
			Action: "lock.force_release", TargetType: "lock", TargetID: lockID.String(),
			Detail: map[string]any{"owner_agent_id": owner, "fencing_token": token, "reason": reason}})
	})
	return err
}

// Get loads one lock.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*Lock, error) {
	var l Lock
	err := s.db.QueryRow(ctx, lockSelect+` WHERE l.id=$1`, id).Scan(lockCols(&l)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("lock not found")
	}
	if err != nil {
		return nil, err
	}
	finishLock(&l)
	return &l, nil
}

// List returns locks for workspaces with optional status/resource filters.
func (s *Service) List(ctx context.Context, wsIDs []uuid.UUID, status, lockType string, limit, offset int) ([]Lock, int, error) {
	if len(wsIDs) == 0 {
		return []Lock{}, 0, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{wsIDs}
	where := `l.workspace_id = ANY($1)`
	if status == "ACTIVE" {
		where += ` AND l.status='ACTIVE' AND l.expires_at > now()`
	} else if status != "" {
		args = append(args, status)
		where += ` AND l.status=$` + itoa(len(args))
	}
	if lockType != "" {
		args = append(args, lockType)
		where += ` AND l.lock_type=$` + itoa(len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM resource_locks l WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(ctx, lockSelect+` WHERE `+where+`
		ORDER BY (l.status='ACTIVE') DESC, l.expires_at ASC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Lock{}
	for rows.Next() {
		var l Lock
		if err := rows.Scan(lockCols(&l)...); err != nil {
			return nil, 0, err
		}
		finishLock(&l)
		out = append(out, l)
	}
	return out, total, rows.Err()
}

// Check reports the current lock holders for a resource without acquiring.
func (s *Service) Check(ctx context.Context, wsID uuid.UUID, resourceKey string) (map[string]any, error) {
	var resID uuid.UUID
	var version int64
	err := s.db.QueryRow(ctx, `SELECT id, current_version FROM resources WHERE workspace_id=$1 AND resource_key=$2`,
		wsID, resourceKey).Scan(&resID, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{"resource_key": resourceKey, "locked": false, "holders": []Lock{}, "resource_version": 0}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, lockSelect+` WHERE l.resource_id=$1 AND l.status='ACTIVE' AND l.expires_at > now()`,
		resID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	holders := []Lock{}
	for rows.Next() {
		var l Lock
		if err := rows.Scan(lockCols(&l)...); err != nil {
			return nil, err
		}
		finishLock(&l)
		holders = append(holders, l)
	}
	return map[string]any{
		"resource_key": resourceKey, "resource_id": resID, "locked": len(holders) > 0,
		"holders": holders, "resource_version": version,
	}, rows.Err()
}

// WriteResult is returned by ValidateWrite.
type WriteResult struct {
	ResourceID   uuid.UUID `json:"resource_id"`
	Version      int64     `json:"version"`
	FencingToken int64     `json:"fencing_token"`
}

// ValidateWrite is the write boundary: a mutation of a locked resource must
// present the fencing token of a live exclusive lock and, when versioning is in
// play, the version it based its change on. Expired holders and stale tokens are
// rejected, so a slow writer can never clobber a newer change.
func (s *Service) ValidateWrite(ctx context.Context, p *auth.Principal, wsID uuid.UUID, resourceKey string, fencingToken, expectedVersion int64, note string) (*WriteResult, error) {
	if !p.IsAgent() {
		return nil, apperr.Forbidden("resource writes are performed by agents holding a lock")
	}
	if err := p.Require(auth.PermWorkspaceWrite); err != nil {
		return nil, err
	}
	if wsID == uuid.Nil {
		wsID = p.WorkspaceID
	}
	if wsID != p.WorkspaceID {
		return nil, apperr.Forbidden("agents may only write in their own workspace")
	}
	var out WriteResult
	var conflictReason string
	var writeResourceID uuid.UUID
	var writeVersion int64
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var resID uuid.UUID
		var version int64
		err := tx.QueryRow(ctx, `SELECT id, current_version FROM resources
			WHERE workspace_id=$1 AND resource_key=$2 FOR UPDATE`, wsID, resourceKey).Scan(&resID, &version)
		writeResourceID, writeVersion = resID, version
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("resource not found; acquire a lock first")
		}
		if err != nil {
			return err
		}
		var lockStatus string
		var lockType string
		var expires time.Time
		var owner uuid.UUID
		err = tx.QueryRow(ctx, `SELECT status, lock_type, expires_at, owner_agent_id FROM resource_locks
			WHERE resource_id=$1 AND fencing_token=$2 ORDER BY acquired_at DESC LIMIT 1`, resID, fencingToken).
			Scan(&lockStatus, &lockType, &expires, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			reason := "fencing token does not belong to any lock on this resource"
			conflictReason = reason
			return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, reason)
		}
		if err != nil {
			return err
		}
		if owner != p.AgentID {
			reason := "fencing token belongs to another agent"
			conflictReason = reason
			return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, reason)
		}
		// A newer token on this resource means this writer was superseded, which
		// is a distinct condition from a plain lease expiry.
		var newest int64
		_ = tx.QueryRow(ctx, `SELECT COALESCE(max(fencing_token),0) FROM resource_locks WHERE resource_id=$1`, resID).Scan(&newest)
		if newest > fencingToken {
			reason := "a newer fencing token was issued for this resource"
			conflictReason = reason
			return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, reason)
		}
		if lockStatus != "ACTIVE" || time.Now().After(expires) {
			if lockStatus == "ACTIVE" {
				_, _ = tx.Exec(ctx, `UPDATE resource_locks SET status='EXPIRED', released_at=now(), release_reason='lease expired'
					WHERE resource_id=$1 AND fencing_token=$2 AND status='ACTIVE'`, resID, fencingToken)
			}
			conflictReason = "lock lease expired"
			return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, "lock lease expired")
		}
		if lockType == "SHARED" {
			return apperr.New(409, apperr.CodeResourceLocked, "shared locks cannot write; acquire an exclusive lock", nil)
		}
		if lockType != "OPTIMISTIC" {
			maxTok, err := s.redis.MaxObservedFencing(ctx, resID.String())
			if err == nil && maxTok > fencingToken {
				reason := "a newer fencing token was issued for this resource"
				conflictReason = reason
				return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, reason)
			}
		}
		if expectedVersion >= 0 && expectedVersion != version {
			reason := "resource version changed since it was read"
			conflictReason = reason
			return s.staleWrite(ctx, tx, wsID, resID, p, fencingToken, expectedVersion, version, reason)
		}
		newVersion := version + 1
		if _, err := tx.Exec(ctx, `UPDATE resources SET current_version=$2, updated_at=now() WHERE id=$1`, resID, newVersion); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO resource_versions (id, resource_id, version, fencing_token, note, actor_kind, actor_id)
			VALUES ($1,$2,$3,$4,$5,'agent',$6)`, uuid.New(), resID, newVersion, fencingToken, truncate(note, 500), p.AgentID); err != nil {
			return err
		}
		out = WriteResult{ResourceID: resID, Version: newVersion, FencingToken: fencingToken}
		return s.bus.Emit(ctx, tx, event.Event{WorkspaceID: wsID, Type: event.ResourceModified, AggregateType: "resource",
			AggregateID: resID, ActorKind: "agent", ActorID: p.AgentID,
			Payload: map[string]any{"resource_key": resourceKey, "version": newVersion, "fencing_token": fencingToken}})
	})
	if err != nil {
		// The transaction rolled back; record the conflict separately so the
		// rejection itself is auditable.
		if conflictReason != "" && writeResourceID != uuid.Nil {
			s.recordStaleConflict(context.WithoutCancel(ctx), wsID, writeResourceID, p, fencingToken, expectedVersion, writeVersion, conflictReason)
		}
		return nil, err
	}
	return &out, nil
}

// staleWrite builds the typed rejection for a write that lost the lease or the
// version race. It records nothing itself: the surrounding transaction is about
// to roll back, so the conflict row is written separately by recordStaleConflict
// once that rollback has happened.
func (s *Service) staleWrite(_ context.Context, _ pgx.Tx, ws, resID uuid.UUID, p *auth.Principal, token, expected, current int64, reason string) error {
	code := apperr.CodeStaleFencing
	msg := "stale fencing token: another agent holds a newer lease"
	switch {
	case strings.Contains(reason, "version"):
		code = apperr.CodeVersionConflict
		msg = "version conflict: the resource changed since it was read"
	case strings.Contains(reason, "lease expired"):
		code = apperr.CodeLockExpired
		msg = "lock expired before the write was committed"
	}
	details := map[string]any{"fencing_token": token, "current_version": current, "expected_version": expected, "reason": reason}
	return apperr.New(409, code, msg, details)
}

// recordStaleConflict persists a conflict for a rejected write in its own
// transaction, so the audit trail survives the rejected write's rollback.
func (s *Service) recordStaleConflict(ctx context.Context, ws, resID uuid.UUID, p *auth.Principal, token, expected, current int64, reason string) {
	if s.conflicts == nil {
		return
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		_, err := s.conflicts.RaiseTx(ctx, tx, ConflictInput{
			WorkspaceID: ws, Type: "VERSION_CONFLICT", Severity: "HIGH",
			Title: "Stale write rejected", Description: reason,
			ResourceID: resID, ActorKind: "agent", ActorID: p.AgentID,
			Metadata: map[string]any{"fencing_token": token, "expected_version": expected, "current_version": current},
		})
		return err
	})
	if err != nil {
		s.log.Warn("could not record stale-write conflict", "err", err)
	}
}

// ResourceHistory returns version history with the locks that produced it.
func (s *Service) ResourceHistory(ctx context.Context, wsID uuid.UUID, resourceKey string, limit int) (map[string]any, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var resID uuid.UUID
	var version int64
	err := s.db.QueryRow(ctx, `SELECT id, current_version FROM resources WHERE workspace_id=$1 AND resource_key=$2`,
		wsID, resourceKey).Scan(&resID, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{"resource_key": resourceKey, "versions": []any{}, "locks": []any{}}, nil
	}
	if err != nil {
		return nil, err
	}
	vrows, err := s.db.Query(ctx, `SELECT version, fencing_token, note, actor_kind, actor_id, created_at
		FROM resource_versions WHERE resource_id=$1 ORDER BY version DESC LIMIT $2`, resID, limit)
	if err != nil {
		return nil, err
	}
	defer vrows.Close()
	versions := []map[string]any{}
	for vrows.Next() {
		var v int64
		var tok *int64
		var note, kind string
		var actor uuid.UUID
		var at time.Time
		if err := vrows.Scan(&v, &tok, &note, &kind, &actor, &at); err != nil {
			return nil, err
		}
		versions = append(versions, map[string]any{"version": v, "fencing_token": tok, "note": note,
			"actor_kind": kind, "actor_id": actor, "at": at})
	}
	lrows, err := s.db.Query(ctx, lockSelect+` WHERE l.resource_id=$1 ORDER BY l.acquired_at DESC LIMIT $2`, resID, limit)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	locks := []Lock{}
	for lrows.Next() {
		var l Lock
		if err := lrows.Scan(lockCols(&l)...); err != nil {
			return nil, err
		}
		finishLock(&l)
		locks = append(locks, l)
	}
	return map[string]any{"resource_id": resID, "resource_key": resourceKey, "current_version": version,
		"versions": versions, "locks": locks}, nil
}

// SweepExpired marks expired leases and emits resource.lock_expired. It runs on
// a ticker from the server, and also opportunistically during acquisitions.
func (s *Service) SweepExpired(ctx context.Context) (int, error) {
	var expired []struct {
		id      uuid.UUID
		resID   uuid.UUID
		ws      uuid.UUID
		owner   uuid.UUID
		token   int64
		resKey  string
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT l.id, l.resource_id, l.workspace_id, l.owner_agent_id, l.fencing_token, r.resource_key
			FROM resource_locks l JOIN resources r ON r.id=l.resource_id
			WHERE l.status='ACTIVE' AND l.expires_at <= now() FOR UPDATE OF l SKIP LOCKED`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e struct {
				id     uuid.UUID
				resID  uuid.UUID
				ws     uuid.UUID
				owner  uuid.UUID
				token  int64
				resKey string
			}
			if err := rows.Scan(&e.id, &e.resID, &e.ws, &e.owner, &e.token, &e.resKey); err != nil {
				return err
			}
			expired = append(expired, e)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, e := range expired {
			if _, err := tx.Exec(ctx, `UPDATE resource_locks SET status='EXPIRED', released_at=now(), release_reason='lease expired'
				WHERE id=$1`, e.id); err != nil {
				return err
			}
			if err := s.bus.Emit(ctx, tx, event.Event{WorkspaceID: e.ws, Type: event.ResourceLockExpired,
				AggregateType: "resource", AggregateID: e.resID, ActorKind: "system",
				Payload: map[string]any{"lock_id": e.id, "resource_key": e.resKey, "fencing_token": e.token,
					"owner_agent_id": e.owner}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, e := range expired {
		_, _ = s.redis.ReleaseIfOwned(ctx, "ac:lock:"+e.resID.String(), fencingValue(e.id, e.token))
	}
	if len(expired) > 0 {
		s.log.Info("expired resource locks", "count", len(expired))
	}
	return len(expired), nil
}

// RunSweeper expires leases periodically until ctx is cancelled.
func (s *Service) RunSweeper(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 5 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.SweepExpired(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.log.Warn("lock sweeper failed", "err", err)
			}
		}
	}
}

// ---------------------------------------------------------------------------

func upsertResource(ctx context.Context, tx pgx.Tx, ws uuid.UUID, key, typ string, lock bool) (*struct {
	ID      uuid.UUID
	Version int64
}, error) {
	q := `INSERT INTO resources (id, workspace_id, resource_key, resource_type)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (workspace_id, resource_key) DO UPDATE SET updated_at=now()
		RETURNING id, current_version`
	if lock {
		q = `INSERT INTO resources (id, workspace_id, resource_key, resource_type)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT (workspace_id, resource_key) DO UPDATE SET updated_at=now()
		RETURNING id, current_version`
	}
	var res struct {
		ID      uuid.UUID
		Version int64
	}
	if err := tx.QueryRow(ctx, q, uuid.New(), ws, key, typ).Scan(&res.ID, &res.Version); err != nil {
		return nil, err
	}
	// Serialize on the resource row for the rest of the transaction.
	if _, err := tx.Exec(ctx, `SELECT id FROM resources WHERE id=$1 FOR UPDATE`, res.ID); err != nil {
		return nil, err
	}
	return &res, nil
}

type blockingLock struct {
	ID           uuid.UUID
	OwnerAgentID uuid.UUID
	OwnerName    string
	LockType     string
	ExpiresAt    time.Time
}

func findBlocking(ctx context.Context, tx pgx.Tx, resID uuid.UUID, want string, self uuid.UUID, now time.Time) (*blockingLock, error) {
	if want == "OPTIMISTIC" {
		return nil, nil
	}
	var b blockingLock
	var q string
	if want == "EXCLUSIVE" {
		q = `SELECT l.id, l.owner_agent_id, a.name, l.lock_type, l.expires_at FROM resource_locks l
			JOIN agents a ON a.id=l.owner_agent_id
			WHERE l.resource_id=$1 AND l.status='ACTIVE' AND l.expires_at > $2 AND l.lock_type IN ('EXCLUSIVE','SHARED')
			ORDER BY l.expires_at DESC LIMIT 1`
	} else {
		q = `SELECT l.id, l.owner_agent_id, a.name, l.lock_type, l.expires_at FROM resource_locks l
			JOIN agents a ON a.id=l.owner_agent_id
			WHERE l.resource_id=$1 AND l.status='ACTIVE' AND l.expires_at > $2 AND l.lock_type='EXCLUSIVE'
			LIMIT 1`
	}
	err := tx.QueryRow(ctx, q, resID, now).Scan(&b.ID, &b.OwnerAgentID, &b.OwnerName, &b.LockType, &b.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func expireStale(ctx context.Context, tx pgx.Tx, resID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE resource_locks SET status='EXPIRED', released_at=$2, release_reason='lease expired'
		WHERE resource_id=$1 AND status='ACTIVE' AND expires_at <= $2`, resID, now)
	return err
}

func allocFencing(ctx context.Context, tx pgx.Tx, resID uuid.UUID) (int64, error) {
	var token int64
	err := tx.QueryRow(ctx, `UPDATE resources SET next_fencing_token=next_fencing_token+1, updated_at=now()
		WHERE id=$1 RETURNING next_fencing_token-1`, resID).Scan(&token)
	return token, err
}

const lockSelect = `SELECT l.id, l.resource_id, r.resource_key, r.resource_type, l.workspace_id, l.owner_agent_id, a.name,
	l.lock_type, l.status, l.fencing_token, l.acquired_at, l.expires_at, l.heartbeat_at, l.released_at, r.current_version
	FROM resource_locks l JOIN resources r ON r.id=l.resource_id JOIN agents a ON a.id=l.owner_agent_id`

func lockCols(l *Lock) []any {
	return []any{&l.ID, &l.ResourceID, &l.ResourceKey, &l.ResourceType, &l.WorkspaceID, &l.OwnerAgentID, &l.OwnerName,
		&l.LockType, &l.Status, &l.FencingToken, &l.AcquiredAt, &l.ExpiresAt, &l.HeartbeatAt, &l.ReleasedAt, &l.ResourceVer}
}

func finishLock(l *Lock) {
	if l.RemainingMS = time.Until(l.ExpiresAt).Milliseconds(); l.RemainingMS < 0 {
		l.RemainingMS = 0
	}
}

func loadLock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Lock, error) {
	var l Lock
	if err := tx.QueryRow(ctx, lockSelect+` WHERE l.id=$1`, id).Scan(lockCols(&l)...); err != nil {
		return nil, err
	}
	finishLock(&l)
	return &l, nil
}

func fencingValue(lockID uuid.UUID, token int64) string {
	return lockID.String() + ":" + itoa64(token)
}

func (s *Service) dropRedisLease(ctx context.Context, key string, agentID uuid.UUID) error {
	// The lease value embeds a lock id we do not have here; safest is to let
	// TTL reclaim it. Log for operators instead of deleting someone else's key.
	s.log.Warn("redis lease left after failed acquisition", "key", key, "agent_id", agentID)
	return nil
}

func itoa(n int) string { return itoa64(int64(n)) }

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// MarshalJSON adds the computed lease fields consistently for logs and MCP.
func (l Lock) MarshalJSON() ([]byte, error) {
	type alias Lock
	return json.Marshal(alias(l))
}
