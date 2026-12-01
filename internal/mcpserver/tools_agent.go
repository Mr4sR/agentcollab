package mcpserver

import (
	"context"
	"fmt"

	"agentcollab/internal/agent"
	"agentcollab/internal/auth"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerTools installs every AgentCollab tool with a typed schema.
func registerTools(srv *mcp.Server, d Deps) {
	s := &tools{deps: d}

	// --- Agent management -------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name: "register_agent",
		Description: "Register a new agent in your workspace and receive its API key. " +
			"Requires the agent.manage permission; agents without it should ask a workspace administrator. " +
			"The returned api_key is shown once and must be stored by the caller.",
	}, s.registerAgent)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_agent",
		Description: "Get an agent's identity, status, capabilities, active tasks and active locks.",
	}, s.getAgent)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_agents",
		Description: "List agents in your workspace with optional status/provider filters.",
	}, s.listAgents)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "update_agent_status",
		Description: "Change an agent status (ONLINE, IDLE, BUSY, OFFLINE, DISABLED). " +
			"You may always update your own status; DISABLED needs agent.manage.",
	}, s.updateAgentStatus)

	// --- Tasks ------------------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_task",
		Description: "Create a task in your workspace. Dependencies must be completed before the task can be claimed.",
	}, s.createTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "claim_task",
		Description: "Atomically claim a task for yourself. Fails with TASK_ALREADY_CLAIMED if another agent owns it " +
			"and DEPENDENCIES_UNMET when blocking tasks are open.",
	}, s.claimTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "release_task",
		Description: "Release a task you claimed so another agent can pick it up.",
	}, s.releaseTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_task",
		Description: "Update a task's title, description, priority, status or claiming agent. Illegal status transitions are rejected.",
	}, s.updateTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_task",
		Description: "Get one task with dependencies and blocking dependencies.",
	}, s.getTask)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_tasks",
		Description: "List tasks in your workspace filtered by status, priority or assigned agent.",
	}, s.listTasks)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "handover_task",
		Description: "Transfer a task you own to another agent in the workspace, atomically and with a history entry.",
	}, s.handoverTask)

	// --- Resources and locks ---------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name: "acquire_lock",
		Description: "Acquire a resource lock (EXCLUSIVE, SHARED or OPTIMISTIC) before writing a shared resource. " +
			"Returns a fencing_token that must accompany every write. On failure returns RESOURCE_LOCKED with the owner and retry_after.",
	}, s.acquireLock)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "release_lock",
		Description: "Release a lock you own. Only the owning agent may release a lock.",
	}, s.releaseLock)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "check_lock",
		Description: "Inspect the current lock holders and version of a resource without acquiring anything.",
	}, s.checkLock)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "heartbeat_lock",
		Description: "Extend your lease before it expires. Returns LOCK_EXPIRED when the lease is gone, in which case " +
			"re-acquire and re-read before writing.",
	}, s.heartbeatLock)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "write_resource",
		Description: "Commit a change to a locked resource. Validates your fencing token and the resource version; " +
			"a stale token or outdated version is rejected with STALE_FENCING_TOKEN or VERSION_CONFLICT.",
	}, s.writeResource)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_resource_history",
		Description: "Version history and lock history of a resource, newest first.",
	}, s.resourceHistory)

	// --- Collaboration ----------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "send_message",
		Description: "Send a direct message to one agent, or a task discussion message.",
	}, s.sendMessage)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "broadcast_message",
		Description: "Broadcast a message to every agent in the workspace.",
	}, s.broadcastMessage)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "request_assistance",
		Description: "Ask another agent or the whole workspace for help with a task; recorded as a message with metadata.",
	}, s.requestAssistance)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_messages",
		Description: "Read recent messages addressed to you, from you, or broadcast in the workspace.",
	}, s.getMessages)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_agent_activity",
		Description: "Recent task history and domain events for an agent.",
	}, s.getAgentActivity)

	// --- Shared context ---------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name: "read_context",
		Description: "Read a shared context entry by key. Consult these before changing architecture, APIs or policies. " +
			"Returns VERSION_CONFLICT-style data on miss with suggestions.",
	}, s.readContext)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "write_context",
		Description: "Create or update shared context. Pass expected_version to fail with VERSION_CONFLICT instead of " +
			"overwriting a newer entry.",
	}, s.writeContext)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_context",
		Description: "Search shared context by substring across keys and values.",
	}, s.searchContext)

	// --- Decisions --------------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "publish_decision",
		Description: "Register a proposed project decision with rationale and affected resources.",
	}, s.publishDecision)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_decisions",
		Description: "List decisions, optionally filtered by status (PROPOSED, UNDER_REVIEW, APPROVED, REJECTED, SUPERSEDED).",
	}, s.getDecisions)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "approve_decision",
		Description: "Approve a proposed decision. Requires the decision.manage permission.",
	}, s.approveDecision)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "reject_decision",
		Description: "Reject a proposed decision with a comment. Requires the decision.manage permission.",
	}, s.rejectDecision)

	// --- Conflicts --------------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name: "raise_conflict",
		Description: "Report a conflict you detected (resource, task, data, version, decision, ownership or permission). " +
			"Prefer this over overwriting another agent's work.",
	}, s.raiseConflict)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_conflict",
		Description: "Get a conflict with its resolution history and related events.",
	}, s.getConflict)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_conflicts",
		Description: "List conflicts in your workspace, newest and most severe first.",
	}, s.listConflicts)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "resolve_conflict",
		Description: "Close a conflict with a strategy: RETRY, REBASE, MERGE, HANDOVER, HUMAN_APPROVAL, ACCEPT_OWNER " +
			"or REJECT_CHANGE. MERGE requires metadata.verified_files with the files you actually validated.",
	}, s.resolveConflict)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "escalate_conflict",
		Description: "Escalate a conflict to a human reviewer or administrator.",
	}, s.escalateConflict)

	// --- Workspace --------------------------------------------------------
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_workspace",
		Description: "Get your workspace identity, organization and counters.",
	}, s.getWorkspace)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_workspace_status",
		Description: "Workspace health: agent status distribution, task counts, active locks and open conflicts.",
	}, s.getWorkspaceStatus)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_workspace_agents",
		Description: "List the agents currently registered in your workspace with status and workload.",
	}, s.getWorkspaceAgents)
}

// tools holds the dependency set for tool handlers.
type tools struct{ deps Deps }

// ---------------------------------------------------------------------------
// Agent tools

type registerAgentIn struct {
	Name         string         `json:"name" jsonschema:"Unique agent name within the workspace"`
	Description  string         `json:"description,omitempty" jsonschema:"What the agent does"`
	Provider     string         `json:"provider" jsonschema:"AI provider, for example openai, anthropic, google, cursor, langgraph, custom"`
	Model        string         `json:"model,omitempty" jsonschema:"Model identifier, for example gpt-5, claude-sonnet"`
	Runtime      string         `json:"runtime,omitempty" jsonschema:"Agent runtime or framework, for example python, typescript, langchain"`
	Role         string         `json:"role,omitempty" jsonschema:"Agent role: coordinator, developer or reviewer (default developer)"`
	Capabilities []string       `json:"capabilities,omitempty" jsonschema:"Free-form capability tags"`
	Metadata     map[string]any `json:"metadata,omitempty" jsonschema:"Arbitrary JSON metadata"`
}

func (t *tools) registerAgent(ctx context.Context, _ *mcp.CallToolRequest, in registerAgentIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	if err := p.Require(auth.PermAgentManage); err != nil {
		return fail(err)
	}
	a, key, err := t.deps.Agents.Register(ctx, p, p.WorkspaceID, agent.RegisterInput{
		Name: in.Name, Description: in.Description, Provider: in.Provider, Model: in.Model,
		Runtime: in.Runtime, Role: in.Role, Capabilities: in.Capabilities, Metadata: in.Metadata,
	})
	if err != nil {
		return fail(err)
	}
	out := map[string]any{"success": true, "agent": a, "api_key": key,
		"notice": "store this API key now; it cannot be retrieved again"}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

type agentIDIn struct {
	AgentID string `json:"agent_id,omitempty" jsonschema:"Agent UUID; omit for yourself"`
}

func (t *tools) getAgent(ctx context.Context, _ *mcp.CallToolRequest, in agentIDIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id := p.AgentID
	if in.AgentID != "" {
		parsed, err := uuid.Parse(in.AgentID)
		if err != nil {
			return fail(fmt.Errorf("invalid agent_id"))
		}
		id = parsed
	}
	a, err := t.deps.Agents.Get(ctx, id)
	if err != nil {
		return fail(err)
	}
	if a.WorkspaceID != p.WorkspaceID {
		return fail(notFound("agent not found in your workspace"))
	}
	out := map[string]any{"success": true, "agent": a}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}

type listAgentsIn struct {
	Status   string `json:"status,omitempty" jsonschema:"Filter by status: ONLINE, IDLE, BUSY, OFFLINE or DISABLED"`
	Provider string `json:"provider,omitempty" jsonschema:"Filter by provider"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Page size, max 200"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Page offset"`
}

func (t *tools) listAgents(ctx context.Context, _ *mcp.CallToolRequest, in listAgentsIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	out, total, err := t.deps.Agents.List(ctx, []uuid.UUID{p.WorkspaceID}, in.Status, in.Provider, "", in.Limit, in.Offset)
	if err != nil {
		return fail(err)
	}
	payload := map[string]any{"success": true, "agents": out, "total": total}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(payload)}}}, payload, nil
}

type updateStatusIn struct {
	AgentID string `json:"agent_id,omitempty" jsonschema:"Agent UUID; omit for yourself"`
	Status  string `json:"status" jsonschema:"New status: ONLINE, IDLE, BUSY, OFFLINE or DISABLED"`
}

func (t *tools) updateAgentStatus(ctx context.Context, _ *mcp.CallToolRequest, in updateStatusIn) (*mcp.CallToolResult, map[string]any, error) {
	p, err := principal(ctx)
	if err != nil {
		return fail(err)
	}
	id := p.AgentID
	if in.AgentID != "" {
		parsed, err := uuid.Parse(in.AgentID)
		if err != nil {
			return fail(fmt.Errorf("invalid agent_id"))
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
	a, err := t.deps.Agents.UpdateStatus(ctx, p, id, in.Status)
	if err != nil {
		return fail(err)
	}
	out := map[string]any{"success": true, "agent": a}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text(out)}}}, out, nil
}
