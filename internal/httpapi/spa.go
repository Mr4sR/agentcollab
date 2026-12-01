package httpapi

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// SPA serves the built dashboard from disk and falls back to index.html for
// client-side routes. API and MCP paths never reach it.
func SPA(dir string, log interface {
	Warn(msg string, args ...any)
}) http.Handler {
	fileServer := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the MCP endpoint itself belongs to the server; a dashboard route
		// such as /mcp-connections must fall through to the SPA.
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
			http.NotFound(w, r)
			return
		}
		clean := path.Clean(r.URL.Path)
		if clean != "/" {
			if info, err := fs.Stat(osDir(dir), strings.TrimPrefix(clean, "/")); err == nil && !info.IsDir() {
				if strings.HasPrefix(clean, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		// index.html is never cached so a redeploy is picked up immediately.
		w.Header().Set("Cache-Control", "no-cache")
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
}

// MountSPA registers the dashboard handler for every unmatched path.
func MountSPA(mux *http.ServeMux, dir string, log interface {
	Warn(msg string, args ...any)
}) {
	if _, err := osDir(dir).Open("index.html"); err != nil {
		log.Warn("frontend build not found; serving API only", "dir", dir, "hint", "run npm run build in frontend/")
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("AgentCollab API is running. Build the dashboard with: cd frontend && npm run build\n"))
		})
		return
	}
	mux.Handle("/", SPA(dir, log))
}
