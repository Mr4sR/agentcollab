package httpapi

import (
	"errors"
	"net/http"

	"agentcollab/internal/agent"
	"agentcollab/internal/apperr"
	"agentcollab/internal/auth"
	"agentcollab/internal/conflict"
	"agentcollab/internal/ctxstore"
	"agentcollab/internal/locking"
	"agentcollab/internal/messaging"
	"agentcollab/internal/task"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
)

// Modules carries the service layer for HTTP route registration.
type Modules struct {
	Workspace *workspace.Service
	Agent     *agent.Service
	Task      *task.Service
	Lock      *locking.Service
	Context   *ctxstore.Service
	Message   *messaging.Service
	Conflict  *conflict.Service
}

// Register installs every module's REST endpoints. The MCP server calls the
// same services, so authorisation and business rules exist exactly once.
func (m *Modules) Register(r *Router) {
	// Workspaces
	r.Authed("GET /api/v1/workspaces", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		out, err := m.Workspace.List(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"workspaces": out})
	})
	r.Authed("POST /api/v1/workspaces", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			OrganizationID string `json:"organization_id"`
			Name           string `json:"name"`
			Slug           string `json:"slug"`
			Description    string `json:"description"`
			FirstWorkspace string `json:"first_workspace_name"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		if body.OrganizationID == "" {
			writeErr(w, apperr.Validation("organization_id is required"))
			return
		}
		org, err := parseUUID(body.OrganizationID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid organization_id"))
			return
		}
		ws, err := m.Workspace.CreateWorkspace(req.Context(), p, org, body.Name, body.Slug, body.Description)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"workspace": ws})
	})
	r.Authed("GET /api/v1/organizations", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		out, err := m.Workspace.ListOrganizations(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"organizations": out})
	})
	r.Authed("GET /api/v1/workspaces/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, id, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Workspace.Get(req.Context(), p, id)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"workspace": out})
	})
	r.Authed("PUT /api/v1/workspaces/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, id, auth.PermWorkspaceManage); err != nil {
			writeErr(w, err)
			return
		}
		var body struct {
			Name        *string `json:"name"`
			Description *string `json:"description"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Workspace.Update(req.Context(), p, id, body.Name, body.Description)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"workspace": out})
	})

	// Agents
	r.Authed("GET /api/v1/agents", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		q := req.URL.Query()
		limit, offset := pageParams(req)
		out, total, err := m.Agent.List(req.Context(), ids, q.Get("status"), q.Get("provider"), q.Get("search"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"agents": out, "total": total})
	})
	r.Authed("POST /api/v1/agents", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID string         `json:"workspace_id"`
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Provider    string         `json:"provider"`
			Model       string         `json:"model"`
			Runtime     string         `json:"runtime"`
			Role        string         `json:"role"`
			Capabilities []string      `json:"capabilities"`
			Metadata    map[string]any `json:"metadata"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermAgentManage); err != nil {
			writeErr(w, err)
			return
		}
		a, plain, err := m.Agent.Register(req.Context(), p, wsID, agent.RegisterInput{
			Name: body.Name, Description: body.Description, Provider: body.Provider, Model: body.Model,
			Runtime: body.Runtime, Role: body.Role, Capabilities: body.Capabilities, Metadata: body.Metadata,
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		// The plaintext key is returned exactly once.
		writeJSON(w, http.StatusCreated, map[string]any{"agent": a, "api_key": plain,
			"notice": "store this API key now; it cannot be retrieved again"})
	})
	r.Authed("GET /api/v1/agents/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid agent id"))
			return
		}
		a, err := m.Agent.Get(req.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, a.WorkspaceID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		act, err := m.Agent.Activity(req.Context(), id, 25)
		if err != nil {
			writeErr(w, err)
			return
		}
		history, _, err := m.Task.List(req.Context(), task.Filter{WorkspaceIDs: []uuid.UUID{a.WorkspaceID}, AgentID: &id, Limit: 20})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"agent": a, "activity": act, "tasks": history})
	})
	r.Authed("PUT /api/v1/agents/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid agent id"))
			return
		}
		var body struct {
			Description  *string        `json:"description"`
			Capabilities []string       `json:"capabilities"`
			Metadata     map[string]any `json:"metadata"`
			Status       string         `json:"status"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		if body.Status != "" {
			if _, err := m.Agent.UpdateStatus(req.Context(), p, id, body.Status); err != nil {
				writeErr(w, err)
				return
			}
		}
		out, err := m.Agent.UpdateMetadata(req.Context(), p, id, body.Description, body.Capabilities, body.Metadata)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"agent": out})
	})
	r.Authed("POST /api/v1/agents/{id}/rotate-key", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid agent id"))
			return
		}
		plain, err := m.Agent.RotateKey(req.Context(), p, id)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"api_key": plain,
			"notice": "previous keys were revoked; store this key now"})
	})
	r.Authed("DELETE /api/v1/agents/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid agent id"))
			return
		}
		if err := m.Agent.Delete(req.Context(), p, id); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	})

	// Tasks
	r.Authed("GET /api/v1/tasks", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		q := req.URL.Query()
		limit, offset := pageParams(req)
		f := task.Filter{WorkspaceIDs: ids, Status: q.Get("status"), Search: q.Get("search"), Limit: limit, Offset: offset}
		if v := q.Get("priority"); v != "" {
			f.Priority = atoiDefault(v, 0)
		}
		if v := q.Get("agent_id"); v != "" {
			if id, err := parseUUID(v); err == nil {
				f.AgentID = &id
			}
		}
		out, total, err := m.Task.List(req.Context(), f)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tasks": out, "total": total})
	})
	r.Authed("POST /api/v1/tasks", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID  string   `json:"workspace_id"`
			Title        string   `json:"title"`
			Description  string   `json:"description"`
			Priority     int      `json:"priority"`
			Status       string   `json:"status"`
			AssignedTo   *string  `json:"assigned_agent_id"`
			DueDate      *string  `json:"due_date"`
			Dependencies []string `json:"dependencies"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermTaskManage); err != nil {
			writeErr(w, err)
			return
		}
		in := task.CreateInput{WorkspaceID: wsID, Title: body.Title, Description: body.Description,
			Priority: body.Priority, Status: body.Status}
		if body.AssignedTo != nil {
			id, err := parseUUID(*body.AssignedTo)
			if err != nil {
				writeErr(w, apperr.Validation("invalid assigned_agent_id"))
				return
			}
			in.AssignedTo = &id
		}
		if body.DueDate != nil {
			t, err := parseTime(*body.DueDate)
			if err != nil {
				writeErr(w, apperr.Validation("invalid due_date; use RFC3339"))
				return
			}
			in.DueDate = &t
		}
		for _, d := range body.Dependencies {
			id, err := parseUUID(d)
			if err != nil {
				writeErr(w, apperr.Validation("invalid dependency id"))
				return
			}
			in.Dependencies = append(in.Dependencies, id)
		}
		out, err := m.Task.Create(req.Context(), p, in)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"task": out})
	})
	r.Authed("GET /api/v1/tasks/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid task id"))
			return
		}
		out, err := m.Task.Get(req.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, out.WorkspaceID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		hist, err := m.Task.History(req.Context(), id, 100)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": out, "history": hist})
	})
	r.Authed("PUT /api/v1/tasks/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid task id"))
			return
		}
		var body struct {
			Title       *string `json:"title"`
			Description *string `json:"description"`
			Priority    *int    `json:"priority"`
			Status      *string `json:"status"`
			AssignedTo  *string `json:"assigned_agent_id"`
			ClaimedBy   *string `json:"claimed_by_agent_id"`
			DueDate     *string `json:"due_date"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Task.Update(req.Context(), p, id, task.UpdateInput{
			Title: body.Title, Description: body.Description, Priority: body.Priority, Status: body.Status,
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": out})
	})
	r.Agent("POST /api/v1/tasks/{id}/claim", auth.PermTaskManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid task id"))
			return
		}
		out, err := m.Task.Claim(req.Context(), p, id, req.URL.Query().Get("note"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": out})
	})
	r.Authed("POST /api/v1/tasks/{id}/release", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid task id"))
			return
		}
		var body struct {
			Note string `json:"note"`
		}
		_ = decodeBody(w, req, &body)
		out, err := m.Task.Release(req.Context(), p, id, body.Note)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": out})
	})
	r.Authed("POST /api/v1/tasks/{id}/handover", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid task id"))
			return
		}
		var body struct {
			ToAgentID string `json:"to_agent_id"`
			Note      string `json:"note"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		to, err := parseUUID(body.ToAgentID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid to_agent_id"))
			return
		}
		out, err := m.Task.Handover(req.Context(), p, id, to, body.Note)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": out})
	})

	// Locks
	r.Authed("GET /api/v1/locks", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		limit, offset := pageParams(req)
		q := req.URL.Query()
		out, total, err := m.Lock.List(req.Context(), ids, q.Get("status"), q.Get("lock_type"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"locks": out, "total": total})
	})
	r.Authed("POST /api/v1/locks", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID  string `json:"workspace_id"`
			ResourceKey  string `json:"resource_key"`
			ResourceType string `json:"resource_type"`
			LockType     string `json:"lock_type"`
			TTLSeconds   int    `json:"ttl_seconds"`
			Note         string `json:"note"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		// Agents act inside their own workspace; an omitted id defaults to it.
		wsID := p.WorkspaceID
		if body.WorkspaceID != "" {
			parsed, err := parseUUID(body.WorkspaceID)
			if err != nil {
				writeErr(w, apperr.Validation("invalid workspace_id"))
				return
			}
			wsID = parsed
		}
		out, err := m.Lock.Acquire(req.Context(), p, locking.AcquireInput{WorkspaceID: wsID,
			ResourceKey: body.ResourceKey, ResourceType: body.ResourceType, LockType: body.LockType,
			TTLSeconds: body.TTLSeconds, Note: body.Note})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"lock": out})
	})
	r.Authed("GET /api/v1/locks/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid lock id"))
			return
		}
		out, err := m.Lock.Get(req.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, out.WorkspaceID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lock": out})
	})
	r.Authed("DELETE /api/v1/locks/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid lock id"))
			return
		}
		if p.IsAgent() {
			if err := m.Lock.Release(req.Context(), p, id, req.URL.Query().Get("reason")); err != nil {
				writeErr(w, err)
				return
			}
		} else {
			if err := m.Lock.ForceRelease(req.Context(), p, id, req.URL.Query().Get("reason")); err != nil {
				writeErr(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"released": true})
	})
	r.Agent("POST /api/v1/locks/{id}/heartbeat", auth.PermLockManage, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid lock id"))
			return
		}
		var body struct {
			ExtendSeconds int `json:"extend_seconds"`
		}
		_ = decodeBody(w, req, &body)
		out, err := m.Lock.Heartbeat(req.Context(), p, id, body.ExtendSeconds)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lock": out})
	})

	// Resource writes: the write boundary that validates fencing tokens and
	// versions. Agents commit through here after acquiring a lock.
	r.Agent("POST /api/v1/writes", auth.PermWorkspaceWrite, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID     string `json:"workspace_id"`
			ResourceKey     string `json:"resource_key"`
			FencingToken    int64  `json:"fencing_token"`
			ExpectedVersion int64  `json:"expected_version"`
			Note            string `json:"note"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID := p.WorkspaceID
		if body.WorkspaceID != "" {
			parsed, err := parseUUID(body.WorkspaceID)
			if err != nil {
				writeErr(w, apperr.Validation("invalid workspace_id"))
				return
			}
			wsID = parsed
		}
		out, err := m.Lock.ValidateWrite(req.Context(), p, wsID, body.ResourceKey, body.FencingToken, body.ExpectedVersion, body.Note)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"write": out})
	})
	r.Authed("GET /api/v1/resources/history", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		wsID, err := parseUUID(req.URL.Query().Get("workspace_id"))
		if err != nil {
			wsID = p.WorkspaceID
		}
		key := req.URL.Query().Get("resource_key")
		if key == "" {
			writeErr(w, apperr.Validation("resource_key is required"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Lock.ResourceHistory(req.Context(), wsID, key, 100)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})

	// Contexts
	r.Authed("GET /api/v1/contexts", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		limit, offset := pageParams(req)
		q := req.URL.Query()
		out, total, err := m.Context.List(req.Context(), ids, q.Get("type"), q.Get("search"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"contexts": out, "total": total})
	})
	r.Authed("POST /api/v1/contexts", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			Key         string `json:"key"`
			Type        string `json:"type"`
			Value       string `json:"value"`
			ExpectedVersion *int `json:"expected_version"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermContextWrite); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Context.Write(req.Context(), p, ctxstore.WriteInput{WorkspaceID: wsID, Key: body.Key,
			Type: body.Type, Value: body.Value, ExpectedVersion: body.ExpectedVersion})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"context": out})
	})
	r.Authed("GET /api/v1/contexts/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		work := req.URL.Query().Get("workspace_id")
		key := req.URL.Query().Get("key")
		wsID, err := parseUUID(work)
		if err != nil || key == "" {
			writeErr(w, apperr.Validation("workspace_id and key are required"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Context.Get(req.Context(), wsID, key)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"context": out})
	})
	r.Authed("PUT /api/v1/contexts/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			Key         string `json:"key"`
			Type        string `json:"type"`
			Value       string `json:"value"`
			ExpectedVersion *int `json:"expected_version"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermContextWrite); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Context.Write(req.Context(), p, ctxstore.WriteInput{WorkspaceID: wsID, Key: body.Key,
			Type: body.Type, Value: body.Value, ExpectedVersion: body.ExpectedVersion})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"context": out})
	})

	// Decisions
	r.Authed("GET /api/v1/decisions", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		limit, offset := pageParams(req)
		out, total, err := m.Context.Decisions(req.Context(), ids, req.URL.Query().Get("status"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"decisions": out, "total": total})
	})
	r.Authed("POST /api/v1/decisions", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID string   `json:"workspace_id"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Rationale   string   `json:"rationale"`
			Affected    []string `json:"affected_resources"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermDecisionManage); err != nil {
			writeErr(w, err)
			return
		}
		out, err := m.Context.ProposeDecision(req.Context(), p, wsID, body.Title, body.Description, body.Rationale, body.Affected)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"decision": out})
	})
	r.Authed("GET /api/v1/decisions/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid decision id"))
			return
		}
		out, err := m.Context.GetDecision(req.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	for _, action := range []struct{ path string; approve bool }{{"approve", true}, {"reject", false}} {
		action := action
		r.Authed("POST /api/v1/decisions/{id}/"+action.path, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
			id, err := parseUUID(pathParam(req, "id"))
			if err != nil {
				writeErr(w, apperr.Validation("invalid decision id"))
				return
			}
			var body struct {
				Comment string `json:"comment"`
			}
			_ = decodeBody(w, req, &body)
			out, err := m.Context.ApproveOrReject(req.Context(), p, id, action.approve, body.Comment)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"decision": out})
		})
	}

	// Messages
	r.Authed("GET /api/v1/messages", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		limit, offset := pageParams(req)
		q := req.URL.Query()
		lq := messaging.ListQuery{WorkspaceIDs: ids, Type: q.Get("type"), Limit: limit, Offset: offset}
		if v := q.Get("task_id"); v != "" {
			if id, err := parseUUID(v); err == nil {
				lq.TaskID = &id
			}
		}
		if p.IsAgent() {
			lq.AgentID = &p.AgentID
		}
		out, total, err := m.Message.List(req.Context(), lq)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": out, "total": total})
	})
	r.Authed("POST /api/v1/messages", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		var body struct {
			WorkspaceID string         `json:"workspace_id"`
			Recipient   *string        `json:"recipient_agent_id"`
			TaskID      *string        `json:"task_id"`
			Type        string         `json:"message_type"`
			Content     string         `json:"content"`
			Metadata    map[string]any `json:"metadata"`
			Broadcast   bool           `json:"broadcast"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, err)
			return
		}
		wsID, err := parseUUID(body.WorkspaceID)
		if err != nil {
			writeErr(w, apperr.Validation("invalid workspace_id"))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, wsID, auth.PermMessageSend); err != nil {
			writeErr(w, err)
			return
		}
		in := messaging.SendInput{WorkspaceID: wsID, Type: body.Type, Content: body.Content, Metadata: body.Metadata, Broadcast: body.Broadcast}
		if body.Recipient != nil {
			id, err := parseUUID(*body.Recipient)
			if err != nil {
				writeErr(w, apperr.Validation("invalid recipient_agent_id"))
				return
			}
			in.Recipient = &id
		}
		if body.TaskID != nil {
			id, err := parseUUID(*body.TaskID)
			if err != nil {
				writeErr(w, apperr.Validation("invalid task_id"))
				return
			}
			in.TaskID = &id
		}
		out, err := m.Message.Send(req.Context(), p, in)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"message": out})
	})

	// Conflicts
	r.Authed("GET /api/v1/conflicts", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		ids, err := m.Workspace.AccessibleIDs(req.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		limit, offset := pageParams(req)
		q := req.URL.Query()
		out, total, err := m.Conflict.List(req.Context(), ids, q.Get("status"), q.Get("severity"), q.Get("type"), limit, offset)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"conflicts": out, "total": total})
	})
	r.Authed("GET /api/v1/conflicts/{id}", func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		id, err := parseUUID(pathParam(req, "id"))
		if err != nil {
			writeErr(w, apperr.Validation("invalid conflict id"))
			return
		}
		out, err := m.Conflict.Detail(req.Context(), id, uuidNil)
		if err != nil {
			writeErr(w, err)
			return
		}
		// Detail is fetched by id; the workspace check keeps the response scoped
		// even though the service lookup itself is id-based.
		c, ok := out["conflict"].(*conflict.Conflict)
		if !ok || c == nil {
			writeErr(w, apperr.Internal(errors.New("conflict payload missing")))
			return
		}
		if err := m.Workspace.EnsureAccess(req.Context(), p, c.WorkspaceID, auth.PermWorkspaceRead); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	for _, action := range []string{"resolve", "escalate"} {
		action := action
		r.Authed("POST /api/v1/conflicts/{id}/"+action, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
			id, err := parseUUID(pathParam(req, "id"))
			if err != nil {
				writeErr(w, apperr.Validation("invalid conflict id"))
				return
			}
			var body struct {
				Strategy      string         `json:"strategy"`
				Notes         string         `json:"notes"`
				RequiresHuman bool           `json:"requires_human_approval"`
				Metadata      map[string]any `json:"metadata"`
			}
			_ = decodeBody(w, req, &body)
			// Resolve the owning workspace and prove access before mutating.
			existing, err := m.Conflict.Get(req.Context(), id, uuidNil)
			if err != nil {
				writeErr(w, err)
				return
			}
			if err := m.Workspace.EnsureAccess(req.Context(), p, existing.WorkspaceID, auth.PermConflictResolve); err != nil {
				writeErr(w, err)
				return
			}
			if action == "resolve" {
				out, err := m.Conflict.Resolve(req.Context(), p, id, existing.WorkspaceID, conflict.ResolveInput{
					Strategy: body.Strategy, Notes: body.Notes, RequiresHuman: body.RequiresHuman, Metadata: body.Metadata})
				if err != nil {
					writeErr(w, err)
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"conflict": out})
				return
			}
			out, err := m.Conflict.Escalate(req.Context(), p, id, existing.WorkspaceID, body.Notes)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"conflict": out})
		})
	}
}

