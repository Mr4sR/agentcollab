package httpapi

import (
	"net/http"
)

// routeMux is a pattern-aware mux. Go 1.22+ ServeMux understands
// "METHOD /path" patterns, so method matching and path parameters come free.
type routeMux struct{ mux *http.ServeMux }

func newMux() *routeMux { return &routeMux{mux: http.NewServeMux()} }

func (m *routeMux) handle(pattern string, h http.HandlerFunc) { m.mux.HandleFunc(pattern, h) }

// Handle lets module packages add raw patterns.
func (m *routeMux) Handle(pattern string, h http.Handler) { m.mux.Handle(pattern, h) }

// ServeHTTP implements http.Handler.
func (m *routeMux) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.mux.ServeHTTP(w, r) }

// pathParam extracts a path segment value produced by ServeMux patterns such as
// "GET /api/v1/tasks/{id}".
func pathParam(r *http.Request, name string) string { return r.PathValue(name) }
