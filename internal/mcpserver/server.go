// Package mcpserver exposes AgentCollab over the Model Context Protocol using
// the official Go SDK. Tools delegate to the same services as the REST API, so
// authorization and rules cannot drift between transports.
//
// Identity model: every MCP request must present an agent API key as a Bearer
// token. The server resolves that key to an agent principal and ignores any
// agent_id passed as a tool argument, which prevents impersonation.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"agentcollab/internal/agent"
	"agentcollab/internal/apperr"
	"agentcollab/internal/auth"
	"agentcollab/internal/conflict"
	"agentcollab/internal/ctxstore"
	"agentcollab/internal/event"
	"agentcollab/internal/locking"
	"agentcollab/internal/messaging"
	"agentcollab/internal/task"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Deps is the MCP composition root.
type Deps struct {
	Log       *slog.Logger
	Auth      *auth.Service
	Workspace *workspace.Service
	Agents    *agent.Service
	Tasks     *task.Service
	Locks     *locking.Service
	Context   *ctxstore.Service
	Messages  *messaging.Service
	Conflicts *conflict.Service
	Events    *event.Bus
	Version   string
}

// Server builds MCP servers per authenticated request.
type Server struct {
	deps Deps
	log  *slog.Logger
}

// New builds the MCP front end.
func New(d Deps) *Server { return &Server{deps: d, log: d.Log} }

// principalKey carries the authenticated agent into tool handlers.
type principalKey struct{}

func withPrincipal(ctx context.Context, p *auth.Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func principal(ctx context.Context) (*auth.Principal, error) {
	p, ok := ctx.Value(principalKey{}).(*auth.Principal)
	if !ok || p == nil {
		return nil, apperr.Unauthorized("MCP tool call is not authenticated")
	}
	if !p.IsAgent() {
		return nil, apperr.Forbidden("MCP tool calls require an agent credential")
	}
	return p, nil
}

// newServer builds a fully populated MCP server. It is cheap enough to build per
// request, which keeps stateless HTTP serving simple and avoids sharing session
// state across agents.
func (s *Server) newServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "agentcollab", Version: s.deps.Version}, &mcp.ServerOptions{
		Instructions: "AgentCollab coordinates multiple AI agents working in one workspace. " +
			"Always acquire a lock before writing shared resources, claim a task before starting it, " +
			"read shared context before changing established decisions, and raise a conflict instead of overwriting another agent's work. " +
			"Your identity and workspace are derived from your API key; never pass another agent's id.",
		Logger: s.log,
	})
	registerTools(srv, s.deps)
	registerResources(srv, s.deps)
	return srv
}

// HTTPHandler serves the MCP streamable HTTP transport at /mcp.
func (s *Server) HTTPHandler() http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.newServer() },
		&mcp.StreamableHTTPOptions{
			Stateless:            true,
			JSONResponse:         false,
			Logger:               s.log,
			MaxRequestBodyBytes:  2 << 20,
			SessionTimeout:       30 * time.Minute,
			StreamKeepAlive:      20 * time.Second,
		})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="agentcollab"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "UNAUTHORIZED", "message": err.Error()})
			return
		}
		handler.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
	})
}

// StdioTransport returns a transport for local MCP clients. The caller builds it
// after resolving AC_AGENT_API_KEY, so stdio sessions are authenticated exactly
// like HTTP sessions.
func StdioTransport() mcp.Transport { return &mcp.StdioTransport{} }

// ServeStdio runs an authenticated stdio session using the agent key from the
// environment. It is used by `agentcollab mcp stdio`.
func (s *Server) ServeStdio(ctx context.Context, apiKey string) error {
	p, err := s.deps.Auth.APIPrincipal(ctx, apiKey)
	if err != nil {
		return fmt.Errorf("authenticate stdio session: %w", err)
	}
	if !p.IsAgent() {
		return fmt.Errorf("stdio sessions require an agent API key")
	}
	srv := s.newServer()
	return srv.Run(ctx, &mcp.StdioTransport{})
}

// authenticate resolves the Bearer agent key.
func (s *Server) authenticate(r *http.Request) (*auth.Principal, error) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return nil, fmt.Errorf("missing bearer token; use your agent API key")
	}
	tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	p, err := s.deps.Auth.APIPrincipal(r.Context(), tok)
	if err != nil {
		return nil, err
	}
	if !p.IsAgent() {
		return nil, fmt.Errorf("MCP requires an agent API key, not a user key")
	}
	return p, nil
}

// Envelope is the structured error shape shared by every tool.
type Envelope struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// fail converts a service error into a structured tool result with IsError set,
// so an MCP client sees a machine-readable code rather than a protocol error.
func fail(err error) (*mcp.CallToolResult, map[string]any, error) {
	ae := apperr.As(err)
	payload := map[string]any{"success": false, "error": string(ae.Code), "message": ae.Message}
	for k, v := range ae.Details {
		payload[k] = v
	}
	if ae.RetryAfter > 0 {
		payload["retry_after"] = ae.RetryAfter
	}
	raw, _ := json.MarshalIndent(payload, "", "  ")
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}},
	}, payload, nil
}

// workspaceParam resolves the workspace a tool call should act on. Agents may
// only ever act in their bound workspace; a conflicting argument is rejected
// rather than silently overridden.
func (s *Server) workspaceParam(p *auth.Principal, supplied string) (uuid.UUID, error) {
	if supplied == "" {
		if p.WorkspaceID == uuid.Nil {
			return uuid.Nil, apperr.Validation("workspace_id is required")
		}
		return p.WorkspaceID, nil
	}
	id, err := uuid.Parse(supplied)
	if err != nil {
		return uuid.Nil, apperr.Validation("invalid workspace_id")
	}
	if id != p.WorkspaceID {
		return uuid.Nil, apperr.Forbidden("you are not a member of this workspace")
	}
	return id, nil
}

// text renders a structured payload as pretty JSON for clients that only show
// text content.
func text(v any) string {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(raw)
}
