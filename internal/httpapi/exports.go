package httpapi

import (
	"net/http"
	"time"

	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
)

// WriteJSON is the exported encoder used by the app package.
func WriteJSON(w http.ResponseWriter, status int, v any) { writeJSON(w, status, v) }

// WriteErr is the exported error renderer.
func WriteErr(w http.ResponseWriter, err error) { writeErr(w, err) }

// Decode is the exported body decoder.
func Decode(w http.ResponseWriter, r *http.Request, dst any) error { return decodeBody(w, r, dst) }

// PageParams exposes limit/offset parsing.
func PageParams(r *http.Request) (limit, offset int) { return pageParams(r) }

// AuditEntry builds an audit entry carrying the caller and request metadata.
func AuditEntry(r *http.Request, p *auth.Principal, action, targetType, targetID string, detail map[string]any) audit.Entry {
	e := audit.Entry{ActorKind: "user", Action: action, TargetType: targetType, TargetID: targetID,
		IP: clientIP(r), UserAgent: r.UserAgent(), Detail: detail}
	if p != nil {
		e.ActorKind = p.Kind
		e.ActorID = p.UserID
		if p.IsAgent() {
			e.ActorID = p.AgentID
		}
		e.OrganizationID = p.OrgID
		e.WorkspaceID = p.WorkspaceID
	}
	_ = time.Now
	return e
}
