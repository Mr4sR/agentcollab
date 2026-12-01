package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/conflict"
	"agentcollab/internal/ctxstore"
	"agentcollab/internal/locking"
	"agentcollab/internal/messaging"
	"agentcollab/internal/task"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// notFound returns a structured NOT_FOUND error for cross-workspace lookups,
// which deliberately does not reveal whether the object exists elsewhere.
func notFound(msg string) error { return apperr.NotFound(msg) }

// marshalResource renders JSON for MCP resource contents.
func marshalResource(v any) (string, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// parseContextURI splits agentcollab://workspace/{ws}/context/{key}.
func parseContextURI(uri string, fallback uuid.UUID) (uuid.UUID, string, error) {
	rest := strings.TrimPrefix(uri, "agentcollab://workspace/")
	parts := strings.SplitN(rest, "/context/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return uuid.Nil, "", apperr.Validation("URI must be agentcollab://workspace/{workspace_id}/context/{key}")
	}
	ws, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, "", apperr.Validation("invalid workspace id in URI")
	}
	if fallback != uuid.Nil && ws != fallback {
		return uuid.Nil, "", apperr.Forbidden("resource belongs to another workspace")
	}
	return ws, parts[1], nil
}

// ---------------------------------------------------------------------------
// Tasks

type createTaskIn struct {
	Title        string   `json:"title" jsonschema:"Short task title, unique among open tasks in the workspace"`
	Description  string   `json:"description,omitempty" jsonschema:"Detailed task description"`
	Priority     int      `json:"priority,omitempty" jsonschema:"1 (highest) to 5 (lowest); default 3"`
	Status       string   `json:"status,omitempty" jsonschema:"Initial status: BACKLOG, AVAILABLE (default), CLAIMED"`
	AssignedTo   string   `json:"assigned_agent_id,omitempty" jsonschema:"Agent UUID to assign; defaults to none"`
	DueDate      string   `json:"due_date,omitempty" jsonschema:"RFC3339 due date"`
	Dependencies []string `json:"dependencies,omitempty" jsonschema:"Task UUIDs that must complete first"`
}

func (t *tools) createTask(ctx context.Context, _ *mcp.CallToolRequest, in createTaskIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	ci := task.CreateInput{WorkspaceID: p.WorkspaceID, Title: in.Title, Description: in.Description,
		Priority: in.Priority, Status: in.Status}
	if in.AssignedTo != "" {
		id, err := uuid.Parse(in.AssignedTo)
		if err != nil {
			return fail(apperr.Validation("invalid assigned_agent_id"))
		}
		ci.AssignedTo = &id
	}
	if in.DueDate != "" {
		ts, err := time.Parse(time.RFC3339, in.DueDate)
		if err != nil {
			return fail(apperr.Validation("due_date must be RFC3339"))
		}
		ci.DueDate = &ts
	}
	for _, d := range in.Dependencies {
		id, err := uuid.Parse(d)
		if err != nil {
			return fail(apperr.Validation("invalid dependency id"))
		}
		ci.Dependencies = append(ci.Dependencies, id)
	}
	out, err := t.deps.Tasks.Create(ctx, p, ci)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "task": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type taskIDIn struct {
	TaskID string `json:"task_id" jsonschema:"Task UUID"`
	Note   string `json:"note,omitempty" jsonschema:"Optional note recorded in task history"`
}

func (t *tools) claimTask(ctx context.Context, _ *mcp.CallToolRequest, in taskIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.TaskID)
	if err != nil {
		return fail(apperr.Validation("invalid task_id"))
	}
	out, err := t.deps.Tasks.Claim(ctx, p, id, in.Note)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "task": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

func (t *tools) releaseTask(ctx context.Context, _ *mcp.CallToolRequest, in taskIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.TaskID)
	if err != nil {
		return fail(apperr.Validation("invalid task_id"))
	}
	out, err := t.deps.Tasks.Release(ctx, p, id, in.Note)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "task": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type updateTaskIn struct {
	TaskID      string `json:"task_id" jsonschema:"Task UUID"`
	Title       string `json:"title,omitempty" jsonschema:"New title"`
	Description string `json:"description,omitempty" jsonschema:"New description"`
	Priority    int    `json:"priority,omitempty" jsonschema:"New priority 1-5"`
	Status      string `json:"status,omitempty" jsonschema:"New status; illegal transitions are rejected"`
}

func (t *tools) updateTask(ctx context.Context, _ *mcp.CallToolRequest, in updateTaskIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.TaskID)
	if err != nil {
		return fail(apperr.Validation("invalid task_id"))
	}
	ui := task.UpdateInput{}
	if in.Title != "" {
		ui.Title = &in.Title
	}
	if in.Description != "" {
		ui.Description = &in.Description
	}
	if in.Priority != 0 {
		ui.Priority = &in.Priority
	}
	if in.Status != "" {
		ui.Status = &in.Status
	}
	out, err := t.deps.Tasks.Update(ctx, p, id, ui)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "task": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

func (t *tools) getTask(ctx context.Context, _ *mcp.CallToolRequest, in taskIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.TaskID)
	if err != nil {
		return fail(apperr.Validation("invalid task_id"))
	}
	out, err := t.deps.Tasks.Get(ctx, id)
	if err != nil {
		return fail(err)
	}
	if out.WorkspaceID != p.WorkspaceID {
		return fail(notFound("task not found in your workspace"))
	}
	history, err := t.deps.Tasks.History(ctx, id, 50)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "task": out, "history": history}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type listTasksIn struct {
	Status   string `json:"status,omitempty" jsonschema:"Filter by status"`
	Priority int    `json:"priority,omitempty" jsonschema:"Filter by priority 1-5"`
	AgentID  string `json:"agent_id,omitempty" jsonschema:"Only tasks claimed by or assigned to this agent"`
	Search   string `json:"search,omitempty" jsonschema:"Substring search in title and description"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Page size, max 200"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Page offset"`
}

func (t *tools) listTasks(ctx context.Context, _ *mcp.CallToolRequest, in listTasksIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	f := task.Filter{WorkspaceIDs: []uuid.UUID{p.WorkspaceID}, Status: in.Status, Priority: in.Priority,
		Search: in.Search, Limit: in.Limit, Offset: in.Offset}
	if in.AgentID != "" {
		id, err := uuid.Parse(in.AgentID)
		if err != nil {
			return fail(apperr.Validation("invalid agent_id"))
		}
		f.AgentID = &id
	}
	out, total, err := t.deps.Tasks.List(ctx, f)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "tasks": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type handoverIn struct {
	TaskID    string `json:"task_id" jsonschema:"Task UUID"`
	ToAgentID string `json:"to_agent_id" jsonschema:"Agent UUID that receives the task"`
	Note      string `json:"note,omitempty" jsonschema:"Handover note for the receiving agent"`
}

func (t *tools) handoverTask(ctx context.Context, _ *mcp.CallToolRequest, in handoverIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	taskID, err := uuid.Parse(in.TaskID)
	if err != nil {
		return fail(apperr.Validation("invalid task_id"))
	}
	to, err := uuid.Parse(in.ToAgentID)
	if err != nil {
		return fail(apperr.Validation("invalid to_agent_id"))
	}
	out, err := t.deps.Tasks.Handover(ctx, p, taskID, to, in.Note)
	if err != nil {
		return fail(err)
	}
	// Notify both parties through the durable message log.
	_ = t.deps.Messages.Notify(ctx, p.WorkspaceID, "HANDOVER_NOTIFICATION",
		"Task handed over: "+out.Title, map[string]any{"task_id": out.ID, "to_agent_id": to, "note": in.Note})
	payload := map[string]any{"success": true, "task": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

// ---------------------------------------------------------------------------
// Locks

type acquireLockIn struct {
	ResourceKey  string `json:"resource_key" jsonschema:"Stable identifier of the resource, for example repo path, file, or record key"`
	ResourceType string `json:"resource_type,omitempty" jsonschema:"Resource category: file, folder, record, api, document, config (default file)"`
	LockType     string `json:"lock_type,omitempty" jsonschema:"EXCLUSIVE (default), SHARED or OPTIMISTIC"`
	TTLSeconds   int    `json:"ttl_seconds,omitempty" jsonschema:"Lease length in seconds, 5-86400; default 300"`
	Note         string `json:"note,omitempty" jsonschema:"Why you need the lock"`
}

func (t *tools) acquireLock(ctx context.Context, _ *mcp.CallToolRequest, in acquireLockIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, err := t.deps.Locks.Acquire(ctx, p, locking.AcquireInput{WorkspaceID: p.WorkspaceID,
		ResourceKey: in.ResourceKey, ResourceType: in.ResourceType, LockType: in.LockType,
		TTLSeconds: in.TTLSeconds, Note: in.Note})
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "lock": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type lockIDIn struct {
	LockID string `json:"lock_id" jsonschema:"Lock UUID returned by acquire_lock"`
	Reason string `json:"reason,omitempty" jsonschema:"Why the lock is released"`
}

func (t *tools) releaseLock(ctx context.Context, _ *mcp.CallToolRequest, in lockIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.LockID)
	if err != nil {
		return fail(apperr.Validation("invalid lock_id"))
	}
	if err := t.deps.Locks.Release(ctx, p, id, in.Reason); err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "released": true}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type checkLockIn struct {
	ResourceKey string `json:"resource_key" jsonschema:"Resource identifier to inspect"`
}

func (t *tools) checkLock(ctx context.Context, _ *mcp.CallToolRequest, in checkLockIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, err := t.deps.Locks.Check(ctx, p.WorkspaceID, in.ResourceKey)
	if err != nil {
		return fail(err)
	}
	out["success"] = true
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

type heartbeatIn struct {
	LockID        string `json:"lock_id" jsonschema:"Lock UUID to renew"`
	ExtendSeconds int    `json:"extend_seconds,omitempty" jsonschema:"New lease length from now, 5-86400; default 300"`
}

func (t *tools) heartbeatLock(ctx context.Context, _ *mcp.CallToolRequest, in heartbeatIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.LockID)
	if err != nil {
		return fail(apperr.Validation("invalid lock_id"))
	}
	out, err := t.deps.Locks.Heartbeat(ctx, p, id, in.ExtendSeconds)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "lock": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type writeResourceIn struct {
	ResourceKey     string `json:"resource_key" jsonschema:"Resource identifier you hold a lock on"`
	FencingToken    int64  `json:"fencing_token" jsonschema:"Fencing token returned by acquire_lock"`
	ExpectedVersion int64  `json:"expected_version" jsonschema:"Resource version you based this change on, from check_lock or a previous write"`
	Note            string `json:"note,omitempty" jsonschema:"What changed"`
}

func (t *tools) writeResource(ctx context.Context, _ *mcp.CallToolRequest, in writeResourceIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	if in.FencingToken == 0 {
		return fail(apperr.Validation("fencing_token is required; acquire a lock first"))
	}
	out, err := t.deps.Locks.ValidateWrite(ctx, p, p.WorkspaceID, in.ResourceKey, in.FencingToken, in.ExpectedVersion, in.Note)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "write": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type resourceKeyIn struct {
	ResourceKey string `json:"resource_key" jsonschema:"Resource identifier"`
	Limit       int    `json:"limit,omitempty" jsonschema:"Max history entries, default 50"`
}

func (t *tools) resourceHistory(ctx context.Context, _ *mcp.CallToolRequest, in resourceKeyIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, err := t.deps.Locks.ResourceHistory(ctx, p.WorkspaceID, in.ResourceKey, in.Limit)
	if err != nil {
		return fail(err)
	}
	out["success"] = true
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

// ---------------------------------------------------------------------------
// Messaging

type sendMessageIn struct {
	RecipientAgentID string `json:"recipient_agent_id,omitempty" jsonschema:"Direct recipient; omit for a task discussion or broadcast"`
	TaskID           string `json:"task_id,omitempty" jsonschema:"Related task UUID for TASK_DISCUSSION messages"`
	MessageType      string `json:"message_type,omitempty" jsonschema:"DIRECT, TASK_DISCUSSION, SYSTEM_NOTIFICATION, CONFLICT_NOTIFICATION or HANDOVER_NOTIFICATION"`
	Content          string `json:"content" jsonschema:"Message body"`
}

func (t *tools) sendMessage(ctx context.Context, _ *mcp.CallToolRequest, in sendMessageIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	mi := messaging.SendInput{WorkspaceID: p.WorkspaceID, Type: in.MessageType, Content: in.Content}
	if mi.Type == "" {
		mi.Type = "DIRECT"
	}
	if in.RecipientAgentID != "" {
		id, err := uuid.Parse(in.RecipientAgentID)
		if err != nil {
			return fail(apperr.Validation("invalid recipient_agent_id"))
		}
		mi.Recipient = &id
	}
	if in.TaskID != "" {
		id, err := uuid.Parse(in.TaskID)
		if err != nil {
			return fail(apperr.Validation("invalid task_id"))
		}
		mi.TaskID = &id
	}
	out, err := t.deps.Messages.Send(ctx, p, mi)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "message": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type broadcastIn struct {
	Content     string `json:"content" jsonschema:"Message body sent to every agent in the workspace"`
	MessageType string `json:"message_type,omitempty" jsonschema:"Defaults to BROADCAST"`
}

func (t *tools) broadcastMessage(ctx context.Context, _ *mcp.CallToolRequest, in broadcastIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	typ := in.MessageType
	if typ == "" {
		typ = "BROADCAST"
	}
	out, err := t.deps.Messages.Send(ctx, p, messaging.SendInput{WorkspaceID: p.WorkspaceID,
		Type: typ, Content: in.Content, Broadcast: true})
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "message": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type assistanceIn struct {
	TaskID           string `json:"task_id,omitempty" jsonschema:"Task you need help with"`
	RecipientAgentID string `json:"recipient_agent_id,omitempty" jsonschema:"Ask one agent; omit to ask the workspace"`
	Question         string `json:"question" jsonschema:"What you need help with"`
}

func (t *tools) requestAssistance(ctx context.Context, _ *mcp.CallToolRequest, in assistanceIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	mi := messaging.SendInput{WorkspaceID: p.WorkspaceID, Content: in.Question,
		Metadata: map[string]any{"assistance_request": true, "task_id": in.TaskID}}
	if in.RecipientAgentID != "" {
		id, err := uuid.Parse(in.RecipientAgentID)
		if err != nil {
			return fail(apperr.Validation("invalid recipient_agent_id"))
		}
		mi.Recipient = &id
		mi.Type = "DIRECT"
	} else {
		mi.Broadcast = true
		mi.Type = "BROADCAST"
	}
	if in.TaskID != "" {
		id, err := uuid.Parse(in.TaskID)
		if err != nil {
			return fail(apperr.Validation("invalid task_id"))
		}
		mi.TaskID = &id
		mi.Type = "TASK_DISCUSSION"
	}
	out, err := t.deps.Messages.Send(ctx, p, mi)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "message": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type getMessagesIn struct {
	TaskID  string `json:"task_id,omitempty" jsonschema:"Only messages for this task"`
	Type    string `json:"type,omitempty" jsonschema:"Filter by message type"`
	Unread  bool   `json:"unread_only,omitempty" jsonschema:"Only your unread direct messages"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Page size, max 200"`
	Offset  int    `json:"offset,omitempty" jsonschema:"Page offset"`
}

func (t *tools) getMessages(ctx context.Context, _ *mcp.CallToolRequest, in getMessagesIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	q := messaging.ListQuery{WorkspaceIDs: []uuid.UUID{p.WorkspaceID}, AgentID: &p.AgentID,
		Type: in.Type, Limit: in.Limit, Offset: in.Offset}
	if in.TaskID != "" {
		id, err := uuid.Parse(in.TaskID)
		if err != nil {
			return fail(apperr.Validation("invalid task_id"))
		}
		q.TaskID = &id
	}
	if in.Unread {
		q.UnreadFor = &p.AgentID
	}
	out, total, err := t.deps.Messages.List(ctx, q)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "messages": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type activityIn struct {
	AgentID string `json:"agent_id,omitempty" jsonschema:"Agent UUID; omit for yourself"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Max entries, default 25"`
}

func (t *tools) getAgentActivity(ctx context.Context, _ *mcp.CallToolRequest, in activityIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id := p.AgentID
	if in.AgentID != "" {
		parsed, err := uuid.Parse(in.AgentID)
		if err != nil {
			return fail(apperr.Validation("invalid agent_id"))
		}
		a, err := t.deps.Agents.Get(ctx, parsed)
		if err != nil {
			return fail(err)
		}
		if a.WorkspaceID != p.WorkspaceID {
			return fail(notFound("agent not found in your workspace"))
		}
		id = parsed
	}
	out, err := t.deps.Agents.Activity(ctx, id, in.Limit)
	if err != nil {
		return fail(err)
	}
	out["success"] = true
	out["agent_id"] = id
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

// ---------------------------------------------------------------------------
// Shared context and decisions

type readContextIn struct {
	Key string `json:"key" jsonschema:"Context key"`
}

func (t *tools) readContext(ctx context.Context, _ *mcp.CallToolRequest, in readContextIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, err := t.deps.Context.Get(ctx, p.WorkspaceID, in.Key)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "context": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type writeContextIn struct {
	Key             string `json:"key" jsonschema:"Context key; must be stable across updates"`
	Type            string `json:"type" jsonschema:"PROJECT_OVERVIEW, TECHNICAL_DECISION, ARCHITECTURE, TASK_CONTEXT, KNOWN_ISSUE, API_CONTRACT, PROJECT_POLICY or GENERAL_NOTE"`
	Value           string `json:"value" jsonschema:"Context body"`
	ExpectedVersion int    `json:"expected_version,omitempty" jsonschema:"Version you read; a mismatch fails with VERSION_CONFLICT. Omit only for a new key."`
}

func (t *tools) writeContext(ctx context.Context, _ *mcp.CallToolRequest, in writeContextIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	wi := ctxstore.WriteInput{WorkspaceID: p.WorkspaceID, Key: in.Key, Type: in.Type, Value: in.Value}
	if in.ExpectedVersion > 0 {
		v := in.ExpectedVersion
		wi.ExpectedVersion = &v
	}
	out, err := t.deps.Context.Write(ctx, p, wi)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "context": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type searchContextIn struct {
	Query string `json:"query" jsonschema:"Substring to search in keys and values"`
	Type  string `json:"type,omitempty" jsonschema:"Optional context type filter"`
	Limit int    `json:"limit,omitempty" jsonschema:"Max results, default 25"`
}

func (t *tools) searchContext(ctx context.Context, _ *mcp.CallToolRequest, in searchContextIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, total, err := t.deps.Context.List(ctx, []uuid.UUID{p.WorkspaceID}, in.Type, in.Query, in.Limit, 0)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "contexts": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type publishDecisionIn struct {
	Title             string   `json:"title" jsonschema:"Decision title"`
	Description       string   `json:"description,omitempty" jsonschema:"What is decided"`
	Rationale         string   `json:"rationale,omitempty" jsonschema:"Why"`
	AffectedResources []string `json:"affected_resources,omitempty" jsonschema:"Resource identifiers this decision governs"`
}

func (t *tools) publishDecision(ctx context.Context, _ *mcp.CallToolRequest, in publishDecisionIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, err := t.deps.Context.ProposeDecision(ctx, p, p.WorkspaceID, in.Title, in.Description, in.Rationale, in.AffectedResources)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "decision": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type getDecisionsIn struct {
	Status string `json:"status,omitempty" jsonschema:"PROPOSED, UNDER_REVIEW, APPROVED, REJECTED or SUPERSEDED"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Max results"`
}

func (t *tools) getDecisions(ctx context.Context, _ *mcp.CallToolRequest, in getDecisionsIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, total, err := t.deps.Context.Decisions(ctx, []uuid.UUID{p.WorkspaceID}, in.Status, in.Limit, 0)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "decisions": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type decisionActionIn struct {
	DecisionID string `json:"decision_id" jsonschema:"Decision UUID"`
	Comment    string `json:"comment,omitempty" jsonschema:"Reasoning for the approval or rejection"`
}

func (t *tools) approveDecision(ctx context.Context, _ *mcp.CallToolRequest, in decisionActionIn) (*mcp.CallToolResult, map[string]any, error) {
	return t.decide(ctx, in, true)
}

func (t *tools) rejectDecision(ctx context.Context, _ *mcp.CallToolRequest, in decisionActionIn) (*mcp.CallToolResult, map[string]any, error) {
	return t.decide(ctx, in, false)
}

func (t *tools) decide(ctx context.Context, in decisionActionIn, approve bool) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.DecisionID)
	if err != nil {
		return fail(apperr.Validation("invalid decision_id"))
	}
	out, err := t.deps.Context.ApproveOrReject(ctx, p, id, approve, in.Comment)
	if err != nil {
		return fail(err)
	}
	if out.WorkspaceID != p.WorkspaceID {
		return fail(notFound("decision not found in your workspace"))
	}
	payload := map[string]any{"success": true, "decision": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

// ---------------------------------------------------------------------------
// Conflicts

type raiseConflictIn struct {
	Type        string         `json:"conflict_type" jsonschema:"RESOURCE_CONFLICT, TASK_CONFLICT, DATA_CONFLICT, VERSION_CONFLICT, DECISION_CONFLICT, OWNERSHIP_CONFLICT or PERMISSION_CONFLICT"`
	Severity    string         `json:"severity,omitempty" jsonschema:"LOW, MEDIUM (default), HIGH or CRITICAL"`
	Title       string         `json:"title" jsonschema:"Short summary"`
	Description string         `json:"description,omitempty" jsonschema:"What happened and what you observed"`
	ResourceKey string         `json:"resource_key,omitempty" jsonschema:"Resource involved, if any"`
	TaskID      string         `json:"task_id,omitempty" jsonschema:"Task involved, if any"`
	Metadata    map[string]any `json:"metadata,omitempty" jsonschema:"Versions, tokens, agent ids and other evidence"`
}

func (t *tools) raiseConflict(ctx context.Context, _ *mcp.CallToolRequest, in raiseConflictIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	ri := conflict.RaiseInput{WorkspaceID: p.WorkspaceID, Type: in.Type, Severity: in.Severity,
		Title: in.Title, Description: in.Description, ResourceKey: in.ResourceKey, Metadata: in.Metadata}
	if in.TaskID != "" {
		id, err := uuid.Parse(in.TaskID)
		if err != nil {
			return fail(apperr.Validation("invalid task_id"))
		}
		ri.TaskID = &id
	}
	out, err := t.deps.Conflicts.Raise(ctx, p, ri)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "conflict": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type conflictIDIn struct {
	ConflictID string `json:"conflict_id" jsonschema:"Conflict UUID"`
}

func (t *tools) getConflict(ctx context.Context, _ *mcp.CallToolRequest, in conflictIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.ConflictID)
	if err != nil {
		return fail(apperr.Validation("invalid conflict_id"))
	}
	out, err := t.deps.Conflicts.Detail(ctx, id, p.WorkspaceID)
	if err != nil {
		return fail(err)
	}
	out["success"] = true
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

type listConflictsIn struct {
	Status   string `json:"status,omitempty" jsonschema:"OPEN, INVESTIGATING, ESCALATED, RESOLVED or REJECTED"`
	Severity string `json:"severity,omitempty" jsonschema:"LOW, MEDIUM, HIGH or CRITICAL"`
	Type     string `json:"type,omitempty" jsonschema:"Conflict type filter"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max results"`
}

func (t *tools) listConflicts(ctx context.Context, _ *mcp.CallToolRequest, in listConflictsIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, total, err := t.deps.Conflicts.List(ctx, []uuid.UUID{p.WorkspaceID}, in.Status, in.Severity, in.Type, in.Limit, 0)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "conflicts": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type resolveConflictIn struct {
	ConflictID    string `json:"conflict_id" jsonschema:"Conflict UUID"`
	Strategy      string `json:"strategy" jsonschema:"RETRY, REBASE, MERGE, HANDOVER, HUMAN_APPROVAL, ACCEPT_OWNER or REJECT_CHANGE"`
	Notes         string `json:"notes,omitempty" jsonschema:"What you did to resolve it"`
	RequiresHuman bool   `json:"requires_human_approval,omitempty" jsonschema:"Set to escalate instead of closing"`
	VerifiedFiles []string `json:"verified_files,omitempty" jsonschema:"Required for MERGE: files whose changes you actually validated"`
}

func (t *tools) resolveConflict(ctx context.Context, _ *mcp.CallToolRequest, in resolveConflictIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.ConflictID)
	if err != nil {
		return fail(apperr.Validation("invalid conflict_id"))
	}
	meta := map[string]any{}
	if len(in.VerifiedFiles) > 0 {
		meta["verified_files"] = in.VerifiedFiles
	}
	out, err := t.deps.Conflicts.Resolve(ctx, p, id, p.WorkspaceID, conflict.ResolveInput{
		Strategy: in.Strategy, Notes: in.Notes, RequiresHuman: in.RequiresHuman, Metadata: meta})
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "conflict": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type escalateIn struct {
	ConflictID string `json:"conflict_id" jsonschema:"Conflict UUID"`
	Note       string `json:"note,omitempty" jsonschema:"Why you are escalating"`
}

func (t *tools) escalateConflict(ctx context.Context, _ *mcp.CallToolRequest, in escalateIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id, err := uuid.Parse(in.ConflictID)
	if err != nil {
		return fail(apperr.Validation("invalid conflict_id"))
	}
	out, err := t.deps.Conflicts.Escalate(ctx, p, id, p.WorkspaceID, in.Note)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "conflict": out}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

// ---------------------------------------------------------------------------
// Workspace

type emptyIn struct{}

func (t *tools) getWorkspace(ctx context.Context, _ *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	ws, err := t.deps.Workspace.Get(ctx, p, p.WorkspaceID)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "workspace": ws, "agent": map[string]any{
		"agent_id": p.AgentID, "name": p.Name, "role": p.RoleKey, "permissions": p.Permissions}}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

func (t *tools) getWorkspaceStatus(ctx context.Context, _ *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	wsIDs := []uuid.UUID{p.WorkspaceID}
	taskCounts, err := t.deps.Tasks.Counts(ctx, wsIDs)
	if err != nil {
		return fail(err)
	}
	conflictCounts, err := t.deps.Conflicts.Counts(ctx, wsIDs)
	if err != nil {
		return fail(err)
	}
	locks, _, err := t.deps.Locks.List(ctx, wsIDs, "ACTIVE", "", 100, 0)
	if err != nil {
		return fail(err)
	}
	agents, agentTotal, err := t.deps.Agents.List(ctx, wsIDs, "", "", "", 200, 0)
	if err != nil {
		return fail(err)
	}
	byStatus := map[string]int{}
	for _, a := range agents {
		byStatus[a.Status]++
	}
	payload := map[string]any{"success": true, "workspace_id": p.WorkspaceID, "tasks": taskCounts,
		"conflicts": conflictCounts, "active_locks": len(locks), "agents": agentTotal, "agents_by_status": byStatus}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

func (t *tools) getWorkspaceAgents(ctx context.Context, _ *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, total, err := t.deps.Agents.List(ctx, []uuid.UUID{p.WorkspaceID}, "", "", "", 200, 0)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "agents": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}


