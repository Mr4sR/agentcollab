// Package auth: identity, sessions and authorization.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/dbtx"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Principal is the authenticated caller of a request or an MCP tool call.
// Field names are stable JSON keys consumed by the dashboard.
type Principal struct {
	Kind         string    `json:"kind"`
	UserID       uuid.UUID `json:"user_id,omitempty"`
	AgentID      uuid.UUID `json:"agent_id,omitempty"`
	WorkspaceID  uuid.UUID `json:"workspace_id,omitempty"`
	OrgID        uuid.UUID `json:"org_id,omitempty"`
	RoleKey      string    `json:"role_key"`
	Permissions  []string  `json:"permissions"`
	IsSuperAdmin bool      `json:"is_super_admin"`
	SessionID    uuid.UUID `json:"-"`
	APIKeyID     uuid.UUID `json:"-"`
	Name         string    `json:"name"`
	Email        string    `json:"email,omitempty"`
	AgentStatus  string    `json:"agent_status,omitempty"`
}

// IsUser reports whether the principal is a human user.
func (p *Principal) IsUser() bool { return p != nil && p.Kind == "user" }

// IsAgent reports whether the principal is a registered agent.
func (p *Principal) IsAgent() bool { return p != nil && p.Kind == "agent" }

// Can checks the principal's permission set.
func (p *Principal) Can(perm string) bool {
	if p == nil {
		return false
	}
	if p.IsSuperAdmin {
		return true
	}
	return HasPermission(p.Permissions, perm)
}

// Require returns a forbidden error when the permission is missing.
func (p *Principal) Require(perm string) error {
	if !p.Can(perm) {
		return apperr.Forbidden("missing permission: " + perm)
	}
	return nil
}

// Session is a browser session row.
type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	CSRFToken string
	ExpiresAt time.Time
}

// Service provides authentication and authorization primitives.
type Service struct {
	db        *pgxpool.Pool
	redis     *redis.Client
	sessionTL time.Duration
	remember  time.Duration
	// now is injectable for tests.
	now func() time.Time
}

// NewService builds the auth service.
func NewService(db *pgxpool.Pool, r *redis.Client, sessionTTL, rememberTTL time.Duration) *Service {
	return &Service{db: db, redis: r, sessionTL: sessionTTL, remember: rememberTTL, now: time.Now}
}

// ---------------------------------------------------------------------------
// Login / sessions

// UserRecord is the subset of a user row needed to authenticate.
type UserRecord struct {
	ID           uuid.UUID
	Email        string
	Username     string
	FullName     string
	PasswordHash string
	IsActive     bool
	IsSuperAdmin bool
	LockedUntil  *time.Time
	Failed       int
}

// ErrInvalidCredentials is deliberately indistinguishable for unknown users
// and wrong passwords.
var ErrInvalidCredentials = errors.New("invalid credentials")

// Login verifies credentials and creates a session. The returned token is the
// raw cookie value; only its hash is persisted.
func (s *Service) Login(ctx context.Context, login, password, ip, ua string, remember bool) (*Session, string, *Principal, error) {
	login = strings.TrimSpace(login)
	if login == "" || password == "" {
		return nil, "", nil, ErrInvalidCredentials
	}
	var u UserRecord
	var locked sqlNullTime
	err := s.db.QueryRow(ctx, `SELECT id, email, username, full_name, password_hash, is_active, is_super_admin,
		locked_until, failed_attempts FROM users
		WHERE deleted_at IS NULL AND (lower(email)=lower($1) OR lower(username)=lower($1))`, login).
		Scan(&u.ID, &u.Email, &u.Username, &u.FullName, &u.PasswordHash, &u.IsActive, &u.IsSuperAdmin, &locked, &u.Failed)
	if errors.Is(err, pgx.ErrNoRows) {
		// Constant-ish work: derive a dummy hash so timing does not reveal
		// whether the account exists.
		_, _ = VerifyPassword(password, "$argon2id$v=19$m=65536,t=3,p=2$YWJjZGVmZ2hpamtsbW5vcA$YWJjZGVmZ2hpamtsbW5vcGFiY2RlZmdoaWprbG1ub3BhYg")
		return nil, "", nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", nil, err
	}
	now := s.now()
	if locked.Valid && locked.Time.After(now) {
		return nil, "", nil, apperr.New(http.StatusLocked, apperr.CodeForbidden, "account temporarily locked", nil)
	}
	if !u.IsActive {
		return nil, "", nil, ErrInvalidCredentials
	}
	ok, err := VerifyPassword(password, u.PasswordHash)
	if err != nil || !ok {
		_, _ = s.db.Exec(ctx, `UPDATE users SET failed_attempts = failed_attempts + 1,
			locked_until = CASE WHEN failed_attempts + 1 >= 8 THEN now() + interval '15 minutes' ELSE locked_until END
			WHERE id=$1`, u.ID)
		return nil, "", nil, ErrInvalidCredentials
	}
	if _, err := s.db.Exec(ctx, `UPDATE users SET failed_attempts=0, locked_until=NULL, last_login_at=now() WHERE id=$1`, u.ID); err != nil {
		return nil, "", nil, err
	}

	ttl := s.sessionTL
	if remember {
		ttl = s.remember
	}
	token, err := RandomToken(32)
	if err != nil {
		return nil, "", nil, err
	}
	csrf, err := RandomToken(24)
	if err != nil {
		return nil, "", nil, err
	}
	sess := &Session{ID: uuid.New(), UserID: u.ID, CSRFToken: csrf, ExpiresAt: now.Add(ttl)}
	if _, err := s.db.Exec(ctx, `INSERT INTO user_sessions (id, user_id, token_hash, csrf_token, ip, user_agent, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, sess.ID, u.ID, HashToken(token), csrf, ip, ua, sess.ExpiresAt); err != nil {
		return nil, "", nil, err
	}
	p, err := s.principalForUser(ctx, u.ID, sess.ID)
	if err != nil {
		return nil, "", nil, err
	}
	return sess, token, p, nil
}

// SessionByToken resolves a cookie token to a live session and principal.
func (s *Service) SessionByToken(ctx context.Context, token string) (*Session, *Principal, error) {
	if token == "" {
		return nil, nil, apperr.Unauthorized("missing session")
	}
	var sess Session
	var revoked sqlNullTime
	err := s.db.QueryRow(ctx, `SELECT id, user_id, csrf_token, expires_at, revoked_at FROM user_sessions
		WHERE token_hash=$1`, HashToken(token)).Scan(&sess.ID, &sess.UserID, &sess.CSRFToken, &sess.ExpiresAt, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, apperr.Unauthorized("invalid session")
	}
	if err != nil {
		return nil, nil, err
	}
	if revoked.Valid || s.now().After(sess.ExpiresAt) {
		return nil, nil, apperr.Unauthorized("session expired")
	}
	p, err := s.principalForUser(ctx, sess.UserID, sess.ID)
	if err != nil {
		return nil, nil, err
	}
	return &sess, p, nil
}

// TouchSession records last-seen activity. Expiry is absolute per session, so
// "remember me" is expressed by a longer initial TTL rather than sliding renewal.
func (s *Service) TouchSession(ctx context.Context, id uuid.UUID) {
	_, _ = s.db.Exec(ctx, `UPDATE user_sessions SET last_seen_at=now() WHERE id=$1`, id)
}

// Logout revokes one session.
func (s *Service) Logout(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE token_hash=$1`, HashToken(token))
	return err
}

// RevokeAllSessions revokes every session of a user except keepID.
func (s *Service) RevokeAllSessions(ctx context.Context, userID, keepID uuid.UUID) error {
	_, err := s.db.Exec(ctx, `UPDATE user_sessions SET revoked_at=now()
		WHERE user_id=$1 AND revoked_at IS NULL AND id <> $2`, userID, keepID)
	return err
}

// principalForUser loads role, permissions and organization context.
func (s *Service) principalForUser(ctx context.Context, userID, sessionID uuid.UUID) (*Principal, error) {
	var p Principal
	var active bool
	err := s.db.QueryRow(ctx, `SELECT id, email, username, full_name, is_super_admin, is_active FROM users
		WHERE id=$1 AND deleted_at IS NULL`, userID).
		Scan(&p.UserID, &p.Email, &p.Name, &p.Name, &p.IsSuperAdmin, &active)
	if errors.Is(err, pgx.ErrNoRows) || !active {
		return nil, apperr.Unauthorized("user disabled")
	}
	if err != nil {
		return nil, err
	}
	p.Kind = "user"
	p.SessionID = sessionID

	// Highest role: direct workspace memberships and organization memberships.
	rows, err := s.db.Query(ctx, `
		SELECT r.key, r.rank FROM roles r
		JOIN (
			SELECT role_id FROM workspace_members WHERE user_id=$1
			UNION
			SELECT role_id FROM organization_members WHERE user_id=$1
		) m ON m.role_id = r.id
		ORDER BY r.rank DESC LIMIT 1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&p.RoleKey, new(int)); err != nil {
			return nil, err
		}
	}
	if p.RoleKey == "" {
		p.RoleKey = RoleViewer
	}
	if p.IsSuperAdmin {
		p.RoleKey = RoleSuperAdmin
	}
	p.Permissions = s.permissionsForRole(ctx, p.RoleKey)

	_ = s.db.QueryRow(ctx, `SELECT organization_id FROM organization_members WHERE user_id=$1
		ORDER BY created_at LIMIT 1`, userID).Scan(&p.OrgID)
	// Fall back to any organization the user can see through workspaces.
	if p.OrgID == uuid.Nil {
		_ = s.db.QueryRow(ctx, `SELECT w.organization_id FROM workspace_members wm
			JOIN workspaces w ON w.id=wm.workspace_id WHERE wm.user_id=$1 LIMIT 1`, userID).Scan(&p.OrgID)
	}
	return &p, nil
}

// permissionsForRole resolves the database role matrix, falling back to the
// static mirror when the role has no explicit rows (should not happen).
func (s *Service) permissionsForRole(ctx context.Context, role string) []string {
	rows, err := s.db.Query(ctx, `SELECT rp.permission_key FROM role_permissions rp
		JOIN roles r ON r.id=rp.role_id WHERE r.key=$1`, role)
	if err != nil {
		return RolePermissions[role]
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err == nil {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return RolePermissions[role]
	}
	return out
}

// APIPrincipal resolves a bearer API key to an agent or user principal.
func (s *Service) APIPrincipal(ctx context.Context, token string) (*Principal, error) {
	kind, _, ok := ParseAPIKey(token)
	if !ok {
		return nil, apperr.Unauthorized("malformed api key")
	}
	hash := HashToken(token)
	if kind == "agent" {
		var p Principal
		var status string
		err := s.db.QueryRow(ctx, `SELECT a.id, a.workspace_id, a.name, a.role, a.status, k.id
			FROM agent_api_keys k JOIN agents a ON a.id=k.agent_id
			WHERE k.key_hash=$1 AND k.revoked_at IS NULL AND a.deleted_at IS NULL
			  AND (k.expires_at IS NULL OR k.expires_at > now())`, hash).
			Scan(&p.AgentID, &p.WorkspaceID, &p.Name, &p.RoleKey, &status, &p.APIKeyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.Unauthorized("invalid api key")
		}
		if err != nil {
			return nil, err
		}
		if status == "DISABLED" {
			return nil, apperr.Forbidden("agent disabled")
		}
		p.Kind = "agent"
		p.AgentStatus = status
		p.Permissions = AgentRolePermissions[p.RoleKey]
		if len(p.Permissions) == 0 {
			p.Permissions = AgentRolePermissions[AgentRoleDeveloper]
		}
		_ = s.db.QueryRow(ctx, `SELECT w.organization_id FROM workspaces w WHERE w.id=$1`, p.WorkspaceID).Scan(&p.OrgID)
		_, _ = s.db.Exec(ctx, `UPDATE agent_api_keys SET last_used_at=now() WHERE id=$1`, p.APIKeyID)
		_, _ = s.db.Exec(ctx, `UPDATE agents SET last_seen_at=now(),
			status = CASE WHEN status='OFFLINE' THEN 'ONLINE' ELSE status END WHERE id=$1`, p.AgentID)
		return &p, nil
	}

	var p Principal
	var userID uuid.UUID
	var status string
	err := s.db.QueryRow(ctx, `SELECT k.id, k.user_id, u.email, u.username, u.is_super_admin, u.is_active
		FROM api_keys k JOIN users u ON u.id=k.user_id
		WHERE k.key_hash=$1 AND k.revoked_at IS NULL AND u.deleted_at IS NULL
		  AND (k.expires_at IS NULL OR k.expires_at > now())`, hash).
		Scan(&p.APIKeyID, &userID, &p.Email, &p.Name, &p.IsSuperAdmin, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.Unauthorized("invalid api key")
	}
	if err != nil {
		return nil, err
	}
	if !boolFromString(status) {
		return nil, apperr.Unauthorized("user disabled")
	}
	p.Kind = "user"
	p.UserID = userID
	if p.IsSuperAdmin {
		p.RoleKey = RoleSuperAdmin
	} else {
		_ = s.db.QueryRow(ctx, `SELECT r.key FROM roles r
			JOIN (SELECT role_id FROM workspace_members WHERE user_id=$1
			      UNION SELECT role_id FROM organization_members WHERE user_id=$1) m ON m.role_id=r.id
			ORDER BY r.rank DESC LIMIT 1`, userID).Scan(&p.RoleKey)
		if p.RoleKey == "" {
			p.RoleKey = RoleViewer
		}
	}
	p.Permissions = s.permissionsForRole(ctx, p.RoleKey)
	_, _ = s.db.Exec(ctx, `UPDATE api_keys SET last_used_at=now() WHERE id=$1`, p.APIKeyID)
	_ = s.db.QueryRow(ctx, `SELECT organization_id FROM organization_members WHERE user_id=$1 LIMIT 1`, userID).Scan(&p.OrgID)
	return &p, nil
}

// CanAccessWorkspace enforces workspace isolation for users and agents.
func (s *Service) CanAccessWorkspace(ctx context.Context, p *Principal, workspaceID uuid.UUID) (bool, error) {
	if p == nil {
		return false, nil
	}
	if p.IsSuperAdmin {
		return true, nil
	}
	if p.IsAgent() {
		return p.WorkspaceID == workspaceID, nil
	}
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM workspace_members wm WHERE wm.workspace_id=$1 AND wm.user_id=$2
		UNION ALL
		SELECT 1 FROM workspaces w JOIN organization_members om ON om.organization_id=w.organization_id
		WHERE w.id=$1 AND om.user_id=$2 AND om.role_id IN
			(SELECT id FROM roles WHERE key IN ('org_admin','super_admin'))
	)`, workspaceID, p.UserID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// AccessibleWorkspaceIDs returns workspace IDs the principal may read.
func (s *Service) AccessibleWorkspaceIDs(ctx context.Context, p *Principal) ([]uuid.UUID, error) {
	if p != nil && p.IsSuperAdmin {
		rows, err := s.db.Query(ctx, `SELECT id FROM workspaces WHERE deleted_at IS NULL`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	}
	if p == nil {
		return nil, nil
	}
	if p.IsAgent() {
		return []uuid.UUID{p.WorkspaceID}, nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT DISTINCT w.id FROM workspaces w
		LEFT JOIN workspace_members wm ON wm.workspace_id=w.id AND wm.user_id=$1
		LEFT JOIN organization_members om ON om.organization_id=w.organization_id AND om.user_id=$1
		LEFT JOIN roles r ON r.id=om.role_id
		WHERE w.deleted_at IS NULL AND (wm.user_id IS NOT NULL OR r.key IN ('org_admin','super_admin'))`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RateLimit increments a fixed window counter and reports whether the request
// is allowed. A Redis outage degrades to allow-with-log rather than lockout.
func (s *Service) RateLimit(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	pipe := s.redis.TxPipeline()
	incr := pipe.Incr(ctx, "ac:rl:"+key)
	pipe.ExpireNX(ctx, "ac:rl:"+key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return true, err
	}
	return incr.Val() <= limit, nil
}

// ChangePassword verifies the current password, stores a new Argon2id hash and
// revokes all other sessions.
func (s *Service) ChangePassword(ctx context.Context, userID, keepSession uuid.UUID, current, next string) error {
	var hash string
	if err := s.db.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1 AND deleted_at IS NULL`, userID).Scan(&hash); err != nil {
		return apperr.NotFound("user not found")
	}
	ok, err := VerifyPassword(current, hash)
	if err != nil || !ok {
		return apperr.Unauthorized("current password is incorrect")
	}
	if len(next) < 12 {
		return apperr.Validation("new password must be at least 12 characters")
	}
	if next == current {
		return apperr.Validation("new password must differ from the current password")
	}
	nh, err := HashPassword(next)
	if err != nil {
		return apperr.Validation(err.Error())
	}
	if _, err := s.db.Exec(ctx, `UPDATE users SET password_hash=$1, password_changed_at=now(), updated_at=now() WHERE id=$2`, nh, userID); err != nil {
		return err
	}
	return s.RevokeAllSessions(ctx, userID, keepSession)
}

// CreateUserKey issues a scoped personal API key.
func (s *Service) CreateUserKey(ctx context.Context, userID uuid.UUID, name string, scopes []string, expires *time.Time) (plain, prefix string, id uuid.UUID, err error) {
	plain, prefix, hash, err := NewAPIKey("user")
	if err != nil {
		return "", "", uuid.Nil, err
	}
	id = uuid.New()
	if _, err = s.db.Exec(ctx, `INSERT INTO api_keys (id, user_id, name, key_prefix, key_hash, scopes, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, userID, name, prefix, hash, scopes, expires); err != nil {
		return "", "", uuid.Nil, err
	}
	return plain, prefix, id, nil
}

// CreatePasswordReset mints a one-time reset token for a user. Callers must hold
// user.manage; the token is stored as a hash and returned exactly once.
func (s *Service) CreatePasswordReset(ctx context.Context, admin uuid.UUID, userID uuid.UUID, ttl time.Duration) (string, uuid.UUID, time.Time, error) {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NULL)`, userID).Scan(&exists); err != nil {
		return "", uuid.Nil, time.Time{}, err
	}
	if !exists {
		return "", uuid.Nil, time.Time{}, apperr.NotFound("user not found")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		ttl = time.Hour
	}
	token, err := RandomToken(32)
	if err != nil {
		return "", uuid.Nil, time.Time{}, err
	}
	id := uuid.New()
	expires := s.now().Add(ttl)
	if _, err := s.db.Exec(ctx, `INSERT INTO password_resets (id, user_id, token_hash, expires_at, created_by)
		VALUES ($1,$2,$3,$4,NULLIF($5,'00000000-0000-0000-0000-000000000000'::uuid))`,
		id, userID, HashToken(token), expires, admin); err != nil {
		return "", uuid.Nil, time.Time{}, err
	}
	// Only the newest token should work.
	if _, err := s.db.Exec(ctx, `UPDATE password_resets SET used_at=now()
		WHERE user_id=$1 AND id <> $2 AND used_at IS NULL`, userID, id); err != nil {
		return "", uuid.Nil, time.Time{}, err
	}
	return token, id, expires, nil
}

// ConsumePasswordReset sets a new password from a one-time token, revokes every
// session and invalidates any other outstanding token.
func (s *Service) ConsumePasswordReset(ctx context.Context, token, newPassword string) error {
	if token == "" {
		return apperr.Unauthorized("reset token is required")
	}
	if len(newPassword) < 12 {
		return apperr.Validation("new password must be at least 12 characters")
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return apperr.Validation(err.Error())
	}
	var resetID, userID uuid.UUID
	err = s.db.QueryRow(ctx, `SELECT id, user_id FROM password_resets
		WHERE token_hash=$1 AND used_at IS NULL AND expires_at > now() FOR UPDATE`, HashToken(token)).
		Scan(&resetID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.Validation("reset token is invalid or expired")
	}
	if err != nil {
		return err
	}
	return dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$2, failed_attempts=0, locked_until=NULL,
			password_changed_at=now(), updated_at=now() WHERE id=$1`, userID, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE password_resets SET used_at=now()
			WHERE user_id=$1 AND used_at IS NULL`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
		return err
	})
}

// ListPasswordResets reports recent reset activity for the security view.
func (s *Service) ListPasswordResets(ctx context.Context, userID uuid.UUID, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.Query(ctx, `SELECT id, expires_at, used_at, created_at FROM password_resets
		WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var exp time.Time
		var used *time.Time
		var created time.Time
		if err := rows.Scan(&id, &exp, &used, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "expires_at": exp, "used_at": used, "created_at": created})
	}
	return out, rows.Err()
}

// CountActiveSuperAdmins reports how many enabled super administrators exist.
func (s *Service) CountActiveSuperAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_super_admin AND is_active AND deleted_at IS NULL`).Scan(&n)
	return n, err
}

// sqlNullTime scans a nullable timestamptz.
type sqlNullTime struct {
	Time  time.Time
	Valid bool
}

func (n *sqlNullTime) Scan(v any) error {
	if v == nil {
		n.Valid = false
		return nil
	}
	switch t := v.(type) {
	case time.Time:
		n.Time, n.Valid = t, true
		return nil
	default:
		return fmt.Errorf("cannot scan %T into time", v)
	}
}

func boolFromString(s string) bool { return s == "true" || s == "t" || s == "1" }
