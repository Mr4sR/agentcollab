package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

)

// EventEnvelope is one real-time notification pushed over SSE.
type EventEnvelope struct {
	WorkspaceID string         `json:"workspace_id"`
	Type        string         `json:"type"`
	AggregateID string         `json:"aggregate_id,omitempty"`
	ActorKind   string         `json:"actor_kind,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
	At          time.Time      `json:"at"`
}

// handleSSE streams workspace-scoped events to the dashboard. The connection is
// authenticated with the session cookie, and events are filtered to the
// workspaces the caller can read, so the stream cannot leak cross-workspace
// activity.
func (s *Server) handleSSE() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := PrincipalFrom(r.Context())
		if p == nil {
			writeErr(w, apperrUnauthorized())
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeErr(w, apperrBadRequest("streaming unsupported by this server"))
			return
		}
		allowed := map[string]bool{}
		wsIDs, err := s.deps.WorkspaceIDs(r.Context(), p)
		if err != nil {
			writeErr(w, err)
			return
		}
		for _, id := range wsIDs {
			allowed[id.String()] = true
		}

		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache, no-transform")
		h.Set("Connection", "keep-alive")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: hello\ndata: {\"workspace_ids\":%d}\n\n", len(allowed))
		flusher.Flush()

		ch, cancel := s.deps.Subscribe(r.Context())
		defer cancel()

		// Emit a workspace list refresh hint so a freshly-opened dashboard
		// renders counters immediately.
		keepAlive := time.NewTicker(20 * time.Second)
		defer keepAlive.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-keepAlive.C:
				_, _ = fmt.Fprint(w, ": keepalive\n\n")
				flusher.Flush()
			case ev, open := <-ch:
				if !open {
					return
				}
				if ev.WorkspaceID != "" && !allowed[ev.WorkspaceID] {
					continue
				}
				raw, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, raw)
				flusher.Flush()
			}
		}
	}
}

// sortedKeys is used by diagnostics endpoints for stable output.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

