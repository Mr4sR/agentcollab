package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentcollab/internal/config"
	"agentcollab/internal/database"
	"agentcollab/internal/httpapi"
	"agentcollab/internal/setup"
)

// ErrNotConfigured is returned when the database URL is absent.
var ErrNotConfigured = errors.New("database is not configured")

// IsDependencyError reports whether construction failed because a dependency is
// unreachable, which the installer repairs.
func IsDependencyError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "connect database") || strings.Contains(msg, "ping database") ||
		strings.Contains(msg, "parse database url") || strings.Contains(msg, "ping redis") ||
		strings.Contains(msg, "parse redis url") || errors.Is(err, ErrNotConfigured)
}

// SetupOnlyHandler serves the installation wizard when the database is not yet
// reachable. Only wizard endpoints answer; everything else 503s so operators do
// not mistake a half-installed server for a working one.
func SetupOnlyHandler(cfg config.Config, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeSetupJSON(w, 200, map[string]any{"status": "installing", "version": setup.Version})
	})
	mux.HandleFunc("GET /api/v1/setup/status", func(w http.ResponseWriter, r *http.Request) {
		_, hasCookie := r.Cookie("ac_setup")
		writeSetupJSON(w, 200, map[string]any{
			"installed": false, "setup_in_progress": false, "setup_owned": hasCookie != nil,
			"database_configured": cfg.DatabaseURL != "", "redis_configured": cfg.RedisURL != "",
			"version": setup.Version, "product_name": "AgentCollab",
			"degraded": true, "reason": "database unreachable; finish configuration and restart",
		})
	})
	mux.HandleFunc("POST /api/v1/setup/begin", func(w http.ResponseWriter, r *http.Request) {
		// Without a database there is no shared lock; a held cookie is the
		// ownership marker and the real lock is taken after reconnecting.
		tok := time.Now().UTC().Format("20060102T150405.000000000")
		http.SetCookie(w, &http.Cookie{Name: "ac_setup", Value: tok, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, MaxAge: 1800, Secure: cfg.SecureCookies})
		writeSetupJSON(w, 200, map[string]any{"owner": true, "degraded": true})
	})
	mux.HandleFunc("GET /api/v1/setup/checks", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		checks := []map[string]any{{"name": "Application", "status": "ok", "message": "server running in installation mode"}}
		dbStatus := "failed"
		dbMsg := "not configured"
		dbDetail := "set AC_DATABASE_URL or configure it below"
		if cfg.DatabaseURL != "" {
			if v, err := setup.TestDatabase(ctx, cfg.DatabaseURL); err == nil {
				dbStatus, dbMsg, dbDetail = "ok", "connected", v
			} else {
				dbMsg, dbDetail = "connection failed", redact(err.Error(), cfg.DatabaseURL)
			}
		}
		checks = append(checks, map[string]any{"name": "PostgreSQL", "status": dbStatus, "message": dbMsg, "detail": dbDetail})
		redisStatus := "failed"
		redisMsg := "not configured"
		if _, err := setup.TestRedis(ctx, cfg.RedisURL); err == nil {
			redisStatus, redisMsg = "ok", "connected"
		} else {
			redisMsg = "connection failed"
		}
		checks = append(checks, map[string]any{"name": "Redis", "status": redisStatus, "message": redisMsg})
		checks = append(checks, map[string]any{"name": "Migrations", "status": "failed",
			"message": "pending until the database connects"})
		writeSetupJSON(w, 200, map[string]any{"checks": checks, "all_ok": false, "degraded": true})
	})
	mux.HandleFunc("POST /api/v1/setup/test-database", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DatabaseURL string `json:"database_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": "invalid JSON"})
			return
		}
		v, err := setup.TestDatabase(r.Context(), body.DatabaseURL)
		if err != nil {
			writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": redact(err.Error(), body.DatabaseURL)})
			return
		}
		writeSetupJSON(w, 200, map[string]any{"connected": true, "server": v})
	})
	mux.HandleFunc("POST /api/v1/setup/test-redis", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RedisURL string `json:"redis_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": "invalid JSON"})
			return
		}
		v, err := setup.TestRedis(r.Context(), body.RedisURL)
		if err != nil {
			writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": redact(err.Error(), body.RedisURL)})
			return
		}
		writeSetupJSON(w, 200, map[string]any{"connected": true, "server": v})
	})
	mux.HandleFunc("POST /api/v1/setup/connections", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DatabaseURL string `json:"database_url"`
			RedisURL    string `json:"redis_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": "invalid JSON"})
			return
		}
		ov := config.Overlay{}
		if body.DatabaseURL != "" {
			if _, err := setup.TestDatabase(r.Context(), body.DatabaseURL); err != nil {
				writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": redact(err.Error(), body.DatabaseURL)})
				return
			}
			ov.DatabaseURL = body.DatabaseURL
		}
		if body.RedisURL != "" {
			if _, err := setup.TestRedis(r.Context(), body.RedisURL); err != nil {
				writeSetupJSON(w, 400, map[string]any{"error": "BAD_REQUEST", "message": redact(err.Error(), body.RedisURL)})
				return
			}
			ov.RedisURL = body.RedisURL
		}
		if err := config.WriteOverlay(cfg.DataDir, ov); err != nil {
			writeSetupJSON(w, 500, map[string]any{"error": "INTERNAL_ERROR", "message": "cannot write configuration"})
			return
		}
		log.Info("connection settings saved; restart required")
		writeSetupJSON(w, 200, map[string]any{"saved": true, "restart_required": true})
	})
	mux.HandleFunc("POST /api/v1/setup/complete", func(w http.ResponseWriter, r *http.Request) {
		writeSetupJSON(w, 503, map[string]any{"error": "SETUP_LOCKED",
			"message": "database is not connected; save the connection settings, restart the server, then finish installation"})
	})
	// The wizard itself is a client-side page: serve the dashboard build for
	// every non-API path so an operator can actually complete installation.
	if dir := frontendDir(); dir != "" {
		httpapi.MountSPA(mux, dir, log)
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			writeSetupJSON(w, 503, map[string]any{"error": "SETUP_INCOMPLETE",
				"message": "AgentCollab is not installed and the dashboard build is missing. Set AC_FRONTEND_DIR or run npm run build in frontend/."})
		})
	}
	return withSetupHeaders(mux)
}

func writeSetupJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// redact removes any URL-shaped substring from an error before it reaches a
// browser.
func redact(msg, secret string) string {
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "<redacted>")
	}
	for _, marker := range []string{"postgres://", "postgresql://", "redis://"} {
		if i := strings.Index(msg, marker); i >= 0 {
			msg = msg[:i] + "<redacted>"
		}
	}
	return msg
}

func withSetupHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// frontendDir resolves the dashboard build directory. AC_FRONTEND_DIR wins,
// then ./frontend/dist relative to the working directory.
func frontendDir() string {
	if v := os.Getenv("AC_FRONTEND_DIR"); v != "" {
		return v
	}
	if _, err := os.Stat(filepath.Join("frontend", "dist", "index.html")); err == nil {
		return filepath.Join("frontend", "dist")
	}
	return ""
}

// ProbeDependencies is exposed for the CLI to print actionable diagnostics.
func ProbeDependencies(ctx context.Context, dbURL, redisURL string) map[string]string {
	out := map[string]string{}
	if dbURL == "" {
		out["database"] = "not configured"
	} else if v, err := setup.TestDatabase(ctx, dbURL); err != nil {
		out["database"] = redact(err.Error(), dbURL)
	} else {
		out["database"] = "connected: " + v
	}
	if redisURL == "" {
		out["redis"] = "not configured"
	} else if v, err := setup.TestRedis(ctx, redisURL); err != nil {
		out["redis"] = err.Error()
	} else {
		out["redis"] = v
	}
	return out
}

// MigrateOnly applies migrations for the CLI without starting HTTP.
func MigrateOnly(ctx context.Context, dbURL string, log *slog.Logger) error {
	db, err := database.Open(ctx, dbURL, log)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Migrate(ctx, log)
}

