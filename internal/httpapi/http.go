// Package httpapi implements the versioned REST API, cookie sessions, CSRF,
// rate limiting, the SSE event stream and the MCP mount. It is the only place
// that knows about HTTP; every rule lives in a service.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"agentcollab/internal/apperr"
)

// writeJSON encodes v with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The header is already written; nothing useful can be done.
		_ = err
	}
}

// writeErr renders a typed error consistently for every endpoint and the SSE
// error path.
func writeErr(w http.ResponseWriter, err error) {
	ae := apperr.As(err)
	status := ae.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if status >= 500 {
		// Preserve the cause for operators without leaking it to the client.
		LogError("request failed", "err", err)
		ae.Message = "internal error"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if ae.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(ae.RetryAfter))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ae)
}

// errLogger is set by the HTTP server so error rendering can log causes.
var errLogger func(msg string, args ...any)

// LogError records an internal error through the server logger.
func LogError(msg string, args ...any) {
	if errLogger != nil {
		errLogger(msg, args...)
	}
}

// SetErrLogger installs the process logger used by error rendering.
func SetErrLogger(fn func(msg string, args ...any)) { errLogger = fn }

// decodeBody reads a JSON body with a size cap and unknown-field rejection.
func decodeBody(w http.ResponseWriter, r *http.Request, dst any) error {
	ct := r.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(ct, "application/json") {
		return apperr.BadRequest("Content-Type must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.BadRequest("invalid JSON body: " + err.Error())
	}
	if dec.More() {
		return apperr.BadRequest("request body must contain a single JSON object")
	}
	return nil
}

// middleware couples the cross-cutting concerns applied to every route.
type middleware struct {
	log     *slog.Logger
	limiter func(ctx context.Context, key string, limit int64, window time.Duration) (bool, error)
	// onRequest is invoked once per finished request with its status so the
	// metrics registry can count traffic without importing it here.
	onRequest func(status int)
}

// recoverer turns a panic into a 500 without leaking the stack to the client.
func (m *middleware) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				m.log.Error("panic serving request", "path", r.URL.Path, "panic", rec, "stack", string(debug.Stack()))
				writeErr(w, apperr.Internal(errors.New("panic")))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets the defensive headers required by the spec.
func (m *middleware) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.URL.Path != "/mcp" {
			h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

// requestLog logs one line per request with status and duration.
func (m *middleware) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		level := slog.LevelInfo
		if sw.status >= 500 {
			level = slog.LevelError
		} else if sw.status >= 400 {
			level = slog.LevelWarn
		}
		m.log.Log(r.Context(), level, "http request",
			"method", r.Method, "path", r.URL.Path, "status", sw.status,
			"duration_ms", time.Since(start).Milliseconds(), "remote", clientIP(r))
		if m.onRequest != nil {
			m.onRequest(sw.status)
		}
	})
}

// bodyLimit caps request bodies globally.
func bodyLimit(max int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > max && r.ContentLength > 0 {
			writeErr(w, apperr.New(http.StatusRequestEntityTooLarge, apperr.CodeBadRequest, "request body too large", nil))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, max)
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.written {
		s.status = code
		s.written = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if !s.written {
		s.written = true
	}
	return s.ResponseWriter.Write(b)
}

// Flush passes through so SSE works behind the logging wrapper.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		if i := strings.IndexByte(v, ','); i > 0 {
			return strings.TrimSpace(v[:i])
		}
		return strings.TrimSpace(v)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
