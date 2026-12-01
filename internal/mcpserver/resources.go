package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerResources exposes read-only MCP resources so clients can attach the
// workspace overview and the open-work list as context without tool calls.
func registerResources(srv *mcp.Server, d Deps) {
	srv.AddResource(&mcp.Resource{
		URI:         "agentcollab://workspace/overview",
		Name:        "Workspace overview",
		Description: "Identity, counters and policy summary of the caller's workspace.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		ws, err := d.Workspace.Get(ctx, p, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		body, err := marshalResource(map[string]any{"workspace": ws, "agent": p.Name})
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI,
			MIMEType: "application/json", Text: body}}}, nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "agentcollab://workspace/{workspace_id}/context/{key}",
		Name:        "Shared context entry",
		Description: "Read one shared context key by name.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		wsID, key, err := parseContextURI(req.Params.URI, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		c, err := d.Context.Get(ctx, wsID, key)
		if err != nil {
			return nil, err
		}
		body, err := marshalResource(c)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI,
			MIMEType: "application/json", Text: body}}}, nil
	})
}
