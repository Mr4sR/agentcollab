package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"agentcollab/internal/apperr"
	"agentcollab/internal/auth"
	"agentcollab/internal/setup"

	"github.com/google/uuid"
)

// Cookie names. The session cookie is HttpOnly; the CSRF cookie is readable by
// the SPA and must be echoed in the X-CSRF-Token header.
const (
	cookieSession = "ac_session"
	cookieCSRF    = "ac_csrf"
	cookieSetup   = "ac_setup"
	csrfHeader    = "X-CSRF-Token"
)

// Deps is the composition root handed to the HTTP layer.
type Deps struct {
	Log         *slog.Logger
	Auth        *auth.Service
	Setup       *setup.Service
	Secure      bool
	CORSOrigins []string
	PublicURL   string
	MaxBody     int64
	MCPHandler  http.Handler
	Ready       func(ctx context.Context) error
	System      func(ctx context.Context) (map[string]any, error)
	Metrics     func(ctx context.Context) string
	OnRequest   func(status int)
	Events      func(ctx context.Context, p *auth.Principal, limit int) (any, error)
	StaticDir   string
	WorkspaceIDs func(ctx context.Context, p *auth.Principal) ([]uuid.UUID, error)
	Subscribe   func(ctx context.Context) (<-chan EventEnvelope, func())
	// RegisterModuleRoutes is called with the router so module packages can
	// add their endpoints after authentication middleware is installed.
	RegisterModuleRoutes func(*Router)
}

// Server is the composed HTTP application.
type Server struct {
	deps Deps
	mw   *middleware
	root http.Handler
	rt   *Router
}

// PrincipalFrom exposes the authenticated caller to module handlers.
func PrincipalFrom(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(principalKey).(*auth.Principal)
	return p
}

type ctxKey int

const (
	principalKey ctxKey = 1
	csrfKey      ctxKey = 2
)

// New composes the middleware chain and the route table. Module routes are
// registered last, on a router whose handlers already sit behind auth, CSRF and
// security middleware because the chain is applied once at the root.
func New(d Deps) *Server {
	s := &Server{deps: d, mw: &middleware{log: d.Log, limiter: d.Auth.RateLimit, onRequest: d.OnRequest}}
	SetErrLogger(func(msg string, args ...any) { d.Log.Error(msg, args...) })
	r := &Router{auth: d.Auth, secure: d.Secure}
	r.mux = newMux()
	s.rt = r

	// Health and readiness are public: orchestrators must not need credentials.
	r.Public("GET /api/v1/health", s.handleHealth)
	r.Public("GET /api/v1/ready", s.handleReady)
	r.Public("GET /api/v1/metrics", s.handleMetrics)

	// Installation wizard: public but self-locking.
	r.Public("GET /api/v1/setup/status", s.handleSetupStatus)
	r.Public("POST /api/v1/setup/begin", s.handleSetupBegin)
	r.Public("GET /api/v1/setup/checks", s.handleSetupChecks)
	r.Public("POST /api/v1/setup/test-database", s.handleTestDatabase)
	r.Public("POST /api/v1/setup/test-redis", s.handleTestRedis)
	r.Public("POST /api/v1/setup/connections", s.handleSetupConnections)
	r.Public("POST /api/v1/setup/complete", s.handleSetupComplete)

	// Authentication.
	r.Public("POST /api/v1/auth/login", s.handleLogin)
	r.Public("POST /api/v1/auth/logout", s.handleLogout)
	r.Public("POST /api/v1/auth/reset-password", s.handleResetPassword)
	r.Authed("GET /api/v1/auth/me", s.handleMe)
	r.Authed("POST /api/v1/auth/change-password", s.handleChangePassword)
	r.Authed("GET /api/v1/system/status", s.handleSystemStatus)
	r.Authed("GET /api/v1/settings", s.handleGetSettings)
	r.Authed("PUT /api/v1/settings", s.handlePutSettings)
	r.Authed("GET /api/v1/events", s.handleEvents)

	if d.RegisterModuleRoutes != nil {
		d.RegisterModuleRoutes(r)
	}
	if d.MCPHandler != nil {
		r.mux.Handle("/mcp", d.MCPHandler)
		r.mux.Handle("/mcp/", d.MCPHandler)
	}
	r.mux.Handle("GET /api/v1/events/stream", s.handleSSE())
	if d.StaticDir != "" {
		MountSPA(r.mux.mux, d.StaticDir, d.Log)
	}

	// Order matters: authenticate resolves the session and plants the CSRF
	// token in the context, then csrf verifies the double-submit header.
	var root http.Handler = r.mux
	root = s.csrf(root)
	root = s.authenticate(root)
	root = bodyLimit(d.MaxBody, root)
	root = s.mw.requestLog(root)
	root = s.mw.recoverer(root)
	root = s.mw.securityHeaders(root)
	root = s.cors(root)
	s.root = root
	return s
}

// Router routes HTTP requests.
type Router struct {
	mux    *routeMux
	auth   *auth.Service
	secure bool
}

// Public registers a route without authentication.
func (r *Router) Public(pattern string, h http.HandlerFunc) {
	r.mux.handle(pattern, h)
}

// Authed registers a route requiring any authenticated principal.
func (r *Router) Authed(pattern string, h func(http.ResponseWriter, *http.Request, *auth.Principal)) {
	r.mux.handle(pattern, requirePrincipal(h))
}

// Perm registers a route requiring a specific permission.
func (r *Router) Perm(pattern, perm string, h func(http.ResponseWriter, *http.Request, *auth.Principal)) {
	r.Authed(pattern, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		if err := p.Require(perm); err != nil {
			writeErr(w, err)
			return
		}
		h(w, req, p)
	})
}

// Agent registers a route restricted to agent principals (MCP-adjacent API).
func (r *Router) Agent(pattern, perm string, h func(http.ResponseWriter, *http.Request, *auth.Principal)) {
	r.Authed(pattern, func(w http.ResponseWriter, req *http.Request, p *auth.Principal) {
		if !p.IsAgent() {
			writeErr(w, apperr.Forbidden("this endpoint is for registered agents"))
			return
		}
		if perm != "" {
			if err := p.Require(perm); err != nil {
				writeErr(w, err)
				return
			}
		}
		h(w, req, p)
	})
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.root.ServeHTTP(w, r) }

// ---------------------------------------------------------------------------

func requirePrincipal(h func(http.ResponseWriter, *http.Request, *auth.Principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		p := PrincipalFrom(req.Context())
		if p == nil {
			writeErr(w, apperr.Unauthorized("authentication required"))
			return
		}
		h(w, req, p)
	}
}

// authenticate attaches the caller to the request context from a bearer API key
// or a session cookie.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/api/v1") && !strings.HasPrefix(path, "/mcp") {
			next.ServeHTTP(w, r)
			return
		}
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
			p, err := s.deps.Auth.APIPrincipal(r.Context(), tok)
			if err == nil {
				r = r.WithContext(context.WithValue(r.Context(), principalKey, p))
			} else if !isPublic(path) {
				writeErr(w, apperr.Unauthorized("invalid or revoked API key"))
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie(cookieSession); err == nil && c.Value != "" {
			sess, p, err := s.deps.Auth.SessionByToken(r.Context(), c.Value)
			if err == nil && sess != nil {
				s.deps.Auth.TouchSession(r.Context(), sess.ID)
				ctx := context.WithValue(r.Context(), principalKey, p)
				ctx = context.WithValue(ctx, csrfKey, sess.CSRFToken)
				r = r.WithContext(ctx)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isPublic lists endpoints that tolerate an absent/invalid credential.
func isPublic(path string) bool {
	switch path {
	case "/api/v1/health", "/api/v1/ready", "/api/v1/metrics",
		"/api/v1/setup/status", "/api/v1/setup/begin", "/api/v1/setup/checks",
		"/api/v1/setup/test-database", "/api/v1/setup/test-redis", "/api/v1/setup/connections",
		"/api/v1/setup/complete", "/api/v1/auth/login", "/api/v1/auth/logout",
		"/api/v1/auth/reset-password":
		return true
	}
	return false
}

// csrf enforces the double-submit token for cookie-authenticated mutations.
// Bearer-authenticated requests are exempt: script clients hold no ambient
// cookie, so they cannot be forged into a cross-site request.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			next.ServeHTTP(w, r)
			return
		}
		// MCP never authenticates with the session cookie: its handler requires
		// a Bearer agent key, and an ambient cookie cannot be forged by a
		// cross-site form post, so the double-submit check does not apply.
		if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := r.Cookie(cookieSession); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		want, _ := r.Context().Value(csrfKey).(string)
		got := r.Header.Get(csrfHeader)
		if want == "" || got == "" || !subtleCompare(want, got) {
			writeErr(w, apperr.New(http.StatusForbidden, apperr.CodeForbidden, "CSRF token missing or invalid", nil))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func subtleCompare(a, b string) bool {
	// An empty expectation must never match: that would let a request with no
	// CSRF token satisfy a session whose token failed to load.
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	var v byte
	for i := range len(a) {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// cors allows configured origins, which is needed for the Vite dev server.
func (s *Server) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, o := range s.deps.CORSOrigins {
		allowed[strings.TrimRight(o, "/")] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && allowed[origin] {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-CSRF-Token")
			h.Set("Access-Control-Max-Age", "600")
			h.Add("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

