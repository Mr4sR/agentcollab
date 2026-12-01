package app

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/auth"
	"agentcollab/internal/dashboard"
	"agentcollab/internal/httpapi"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// registerRoutes installs dashboard, audit, reporting and user administration
// endpoints. Module CRUD lives in httpapi.Modules; these are the aggregates and
// administrative actions the dashboard needs.
func (a *App) registerRoutes(r *httpapi.Router) {
	mods := &httpapi.Modules{
		Workspace: a.Workspace, Agent: a.Agents, Task: a.Tasks, Lock: a.Locks,
		Context: a.Context, Message: a.Messages, Conflict: a.Conflicts,
	}
	mods.Register(r)

	r.Authed("GET /api/v1/dashboard/overview", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		out, err := a.Dash.Overview(req.Context(), p)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, out)
	})

	r.Perm("GET /api/v1/audit-logs", auth.PermAuditRead, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		limit, offset := httpapi.PageParams(req)
		out, total, err := a.Dash.AuditList(req.Context(), p, req.URL.Query().Get("action"), limit, offset)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"audit_logs": out, "total": total})
	})

	r.Authed("GET /api/v1/reports/trends", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := a.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		out, err := a.Dash.Overview(req.Context(), p)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"workspaces": ids, "completion": out.Completion,
			"conflicts": out.ConflictTrend, "activity": out.Activity})
	})

	// Password resets: the caller must hold user.manage to mint one, and the
	// token exchange is public because the holder has no session yet.
	r.Perm("POST /api/v1/users/{id}/password-reset", auth.PermUserManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := uuid.Parse(req.PathValue("id"))
		if err != nil {
			httpapi.WriteErr(w, apperr.Validation("invalid user id"))
			return
		}
		var body struct {
			TTLHours int `json:"ttl_hours"`
		}
		_ = httpapi.Decode(w, req, &body)
		ttl := time.Hour
		if body.TTLHours > 0 && body.TTLHours <= 24 {
			ttl = time.Duration(body.TTLHours) * time.Hour
		}
		token, resetID, expires, err := a.Auth.CreatePasswordReset(req.Context(), p.UserID, id, ttl)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		a.Audit.Record(req.Context(), httpapi.AuditEntry(req, p, "user.password_reset_issued", "user", id.String(),
			map[string]any{"reset_id": resetID, "expires_at": expires}))
		httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"reset_token": token, "expires_at": expires,
			"notice": "hand this token to the user over a secure channel; it is shown once"})
	})
	r.Authed("GET /api/v1/auth/password-resets", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		if !p.IsUser() {
			httpapi.WriteErr(w, apperr.Forbidden("password resets are tracked for user accounts"))
			return
		}
		out, err := a.Auth.ListPasswordResets(req.Context(), p.UserID, 10)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"password_resets": out})
	})

	// Users and roles administration.
	r.Perm("GET /api/v1/users", auth.PermUserManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		rows, err := a.DB.Pool.Query(req.Context(), `SELECT u.id, u.email, u.username, u.full_name, u.is_active,
			u.is_super_admin, u.last_login_at, u.created_at,
			COALESCE((SELECT r.key FROM roles r JOIN workspace_members wm ON wm.role_id=r.id
				WHERE wm.user_id=u.id ORDER BY r.rank DESC LIMIT 1), 'viewer')
			FROM users u WHERE u.deleted_at IS NULL ORDER BY u.created_at`)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id uuid.UUID
			var email, username, fullName, role string
			var active, super bool
			var lastLogin any
			var created any
			if err := rows.Scan(&id, &email, &username, &fullName, &active, &super, &lastLogin, &created, &role); err != nil {
				httpapi.WriteErr(w, err)
				return
			}
			out = append(out, map[string]any{"id": id, "email": email, "username": username, "full_name": fullName,
				"is_active": active, "is_super_admin": super, "last_login_at": lastLogin, "created_at": created, "role": role})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"users": out})
	})

	r.Perm("POST /api/v1/users", auth.PermUserManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			Email    string `json:"email"`
			Username string `json:"username"`
			FullName string `json:"full_name"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := httpapi.Decode(w, req, &body); err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			httpapi.WriteErr(w, apperr.Validation(err.Error()))
			return
		}
		role := body.Role
		if role == "" {
			role = auth.RoleDeveloper
		}
		if _, ok := auth.RolePermissions[role]; !ok {
			httpapi.WriteErr(w, apperr.Validation("unknown role"))
			return
		}
		id := uuid.New()
		var orgID uuid.UUID
		_ = a.DB.Pool.QueryRow(req.Context(), `SELECT organization_id FROM organization_members WHERE user_id=$1
			UNION SELECT w.organization_id FROM workspace_members wm JOIN workspaces w ON w.id=wm.workspace_id
			WHERE wm.user_id=$1 LIMIT 1`, p.UserID).Scan(&orgID)
		if orgID == uuid.Nil {
			httpapi.WriteErr(w, apperr.Validation("cannot determine organization for the new user"))
			return
		}
		err = a.DB.InTx(req.Context(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(req.Context(), `INSERT INTO users (id, email, username, full_name, password_hash)
				VALUES ($1,$2,$3,$4,$5)`, id, body.Email, body.Username, body.FullName, hash); err != nil {
				return apperr.Conflict("email or username already exists")
			}
			if _, err := tx.Exec(req.Context(), `INSERT INTO organization_members (organization_id, user_id, role_id)
				SELECT $1,$2,id FROM roles WHERE key=$3`, orgID, id, role); err != nil {
				return err
			}
			var wsID uuid.UUID
			if err := tx.QueryRow(req.Context(), `SELECT id FROM workspaces WHERE organization_id=$1
				ORDER BY created_at LIMIT 1`, orgID).Scan(&wsID); err == nil {
				_, err = tx.Exec(req.Context(), `INSERT INTO workspace_members (workspace_id, user_id, role_id)
					SELECT $1,$2,id FROM roles WHERE key=$3`, wsID, id, role)
				return err
			}
			return nil
		})
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		a.Audit.Record(req.Context(), httpapi.AuditEntry(req, p, "user.create", "user", id.String(),
			map[string]any{"email": body.Email, "role": role}))
		httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"user": map[string]any{"id": id, "email": body.Email,
			"username": body.Username, "role": role}})
	})

	r.Perm("GET /api/v1/roles", auth.PermWorkspaceRead, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		out := []map[string]any{}
		for _, key := range []string{auth.RoleSuperAdmin, auth.RoleOrgAdmin, auth.RoleWorkspaceAdmin,
			auth.RoleDeveloper, auth.RoleReviewer, auth.RoleViewer} {
			out = append(out, map[string]any{"key": key, "permissions": auth.RolePermissions[key]})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"roles": out, "agent_roles": []map[string]any{
			{"key": auth.AgentRoleCoordinator, "permissions": auth.AgentRolePermissions[auth.AgentRoleCoordinator]},
			{"key": auth.AgentRoleDeveloper, "permissions": auth.AgentRolePermissions[auth.AgentRoleDeveloper]},
			{"key": auth.AgentRoleReviewer, "permissions": auth.AgentRolePermissions[auth.AgentRoleReviewer]},
		}})
	})

	// API keys for users.
	r.Authed("GET /api/v1/api-keys", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		if !p.IsUser() {
			httpapi.WriteErr(w, apperr.Forbidden("user API keys are managed by users"))
			return
		}
		rows, err := a.DB.Pool.Query(req.Context(), `SELECT id, name, key_prefix, created_at, last_used_at, revoked_at
			FROM api_keys WHERE user_id=$1 ORDER BY created_at DESC`, p.UserID)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id uuid.UUID
			var name, prefix string
			var created, lastUsed, revoked any
			if err := rows.Scan(&id, &name, &prefix, &created, &lastUsed, &revoked); err != nil {
				httpapi.WriteErr(w, err)
				return
			}
			out = append(out, map[string]any{"id": id, "name": name, "prefix": prefix,
				"created_at": created, "last_used_at": lastUsed, "revoked_at": revoked})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"api_keys": out})
	})
	r.Authed("POST /api/v1/api-keys", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		if !p.IsUser() {
			httpapi.WriteErr(w, apperr.Forbidden("user API keys are managed by users"))
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := httpapi.Decode(w, req, &body); err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		if body.Name == "" {
			body.Name = "API key"
		}
		plain, prefix, id, err := a.Auth.CreateUserKey(req.Context(), p.UserID, body.Name, nil, nil)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		a.Audit.Record(req.Context(), httpapi.AuditEntry(req, p, "api_key.create", "api_key", id.String(), map[string]any{"name": body.Name}))
		httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"id": id, "prefix": prefix, "api_key": plain,
			"notice": "store this key now; it cannot be retrieved again"})
	})
	r.Authed("DELETE /api/v1/api-keys/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := uuid.Parse(req.PathValue("id"))
		if err != nil {
			httpapi.WriteErr(w, apperr.Validation("invalid api key id"))
			return
		}
		res, err := a.DB.Pool.Exec(req.Context(), `UPDATE api_keys SET revoked_at=now()
			WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, p.UserID)
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		if res.RowsAffected() == 0 {
			httpapi.WriteErr(w, apperr.NotFound("api key not found"))
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"revoked": true})
	})

	// Lock sweeping / maintenance endpoints.
	r.Perm("POST /api/v1/maintenance/sweep-locks", auth.PermLockManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		n, err := a.Locks.SweepExpired(req.Context())
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"expired": n})
	})
	r.Perm("POST /api/v1/maintenance/detect-conflicts", auth.PermConflictResolve, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		n, err := a.Conflicts.DetectDuplicateClaims(req.Context())
		if err != nil {
			httpapi.WriteErr(w, err)
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"conflicts_raised": n})
	})

	_ = strconv.Itoa
	_ = dashboard.Stats{}
	_ = context.Background
}
