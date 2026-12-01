package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/auth"
	"agentcollab/internal/setup"

)

// ---------------------------------------------------------------------------
// Health

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": setup.Version,
		"time": time.Now().UTC()})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.deps.Ready(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	body := ""
	if s.deps.Metrics != nil {
		body = s.deps.Metrics(r.Context())
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(body))
}

// ---------------------------------------------------------------------------
// Installation wizard

func setupOwner(r *http.Request) string {
	c, err := r.Cookie(cookieSetup)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.deps.Setup.Status(r.Context(), setupOwner(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	st.Version = setup.Version
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetupBegin(w http.ResponseWriter, r *http.Request) {
	// Rate limit wizard claims by IP to blunt lock-cycling.
	ip := clientIP(r)
	if ok, err := s.deps.Auth.RateLimit(r.Context(), "setup:"+ip, 20, 10*time.Minute); err == nil && !ok {
		writeErr(w, apperr.New(http.StatusTooManyRequests, apperr.CodeRateLimited, "too many setup attempts", nil).WithRetry(60))
		return
	}
	token, err := s.deps.Setup.Begin(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieSetup, Value: token, Path: "/", HttpOnly: true,
		Secure: s.deps.Secure, SameSite: http.SameSiteStrictMode, MaxAge: 1800})
	writeJSON(w, http.StatusOK, map[string]any{"owner": true, "expires_in": 1800})
}

func (s *Server) handleSetupChecks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.deps.Setup.Checks(r.Context()))
}

func (s *Server) handleTestDatabase(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DatabaseURL string `json:"database_url"`
		Host        string `json:"host"`
		Port        int    `json:"port"`
		Name        string `json:"database"`
		User        string `json:"username"`
		Password    string `json:"password"`
		SSLMode     string `json:"ssl_mode"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	url := strings.TrimSpace(body.DatabaseURL)
	if url == "" {
		if body.Host == "" || body.User == "" || body.Name == "" {
			writeErr(w, apperr.Validation("provide database_url or host, username, database"))
			return
		}
		port := body.Port
		if port == 0 {
			port = 5432
		}
		ssl := body.SSLMode
		if ssl == "" {
			ssl = "disable"
		}
		url = "postgres://" + strings.ReplaceAll(escapeUserInfo(body.User), " ", "%20") + ":" +
			escapeUserInfo(body.Password) + "@" + body.Host + ":" + strconv.Itoa(port) + "/" + body.Name + "?sslmode=" + ssl
	}
	version, err := setup.TestDatabase(r.Context(), url)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connected": true, "server": version})
}

func (s *Server) handleTestRedis(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RedisURL string `json:"redis_url"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Password string `json:"password"`
		DB       int    `json:"database"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	url := strings.TrimSpace(body.RedisURL)
	if url == "" {
		if body.Host == "" {
			writeErr(w, apperr.Validation("provide redis_url or host"))
			return
		}
		port := body.Port
		if port == 0 {
			port = 6379
		}
		url = "redis://"
		if body.Password != "" {
			url += ":" + escapeUserInfo(body.Password) + "@"
		}
		url += body.Host + ":" + strconv.Itoa(port) + "/" + strconv.Itoa(body.DB)
	}
	info, err := setup.TestRedis(r.Context(), url)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connected": true, "server": info})
}

func (s *Server) handleSetupConnections(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DatabaseURL string `json:"database_url"`
		RedisURL    string `json:"redis_url"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	restart, err := s.deps.Setup.SaveConnections(r.Context(), setupOwner(r), body.DatabaseURL, body.RedisURL)
	if err != nil {
		writeErr(w, err)
		return
	}
	// Never echo the URLs back.
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "restart_required": restart})
}

func (s *Server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	var in setup.CompleteInput
	if err := decodeBody(w, r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.deps.Setup.Complete(r.Context(), setupOwner(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	// Setup is done: drop the setup cookie. The user now logs in normally.
	http.SetCookie(w, &http.Cookie{Name: cookieSetup, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.deps.Secure})
	writeJSON(w, http.StatusCreated, map[string]any{
		"installed": true, "admin_email": res.AdminEmail, "organization_id": res.OrgID,
		"workspace_id": res.WorkspaceID, "mcp_endpoint": res.MCPEndpoint, "completed_at": res.CompletedAt,
	})
}

// ---------------------------------------------------------------------------
// Authentication

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Login    string `json:"login"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	ip := clientIP(r)
	if ok, err := s.deps.Auth.RateLimit(r.Context(), "login:"+ip, 10, 5*time.Minute); err == nil && !ok {
		writeErr(w, apperr.New(http.StatusTooManyRequests, apperr.CodeRateLimited, "too many login attempts", nil).WithRetry(120))
		return
	}
	if ok, err := s.deps.Auth.RateLimit(r.Context(), "login:user:"+strings.ToLower(strings.TrimSpace(body.Login)), 8, 5*time.Minute); err == nil && !ok {
		writeErr(w, apperr.New(http.StatusTooManyRequests, apperr.CodeRateLimited, "too many attempts for this account", nil).WithRetry(300))
		return
	}
	sess, token, p, err := s.deps.Auth.Login(r.Context(), body.Login, body.Password, ip, r.UserAgent(), body.Remember)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeErr(w, apperr.Unauthorized("invalid credentials"))
			return
		}
		writeErr(w, err)
		return
	}
	s.setCookies(w, token, sess.CSRFToken, sess.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]any{"user": p, "csrf_token": sess.CSRFToken})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieSession); err == nil {
		_ = s.deps.Auth.Logout(r.Context(), c.Value)
	}
	s.clearSessionCookies(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleResetPassword consumes a one-time reset token. It is public because the
// holder has no session; the token itself is the credential.
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	if ok, err := s.deps.Auth.RateLimit(r.Context(), "reset:"+clientIP(r), 10, 10*time.Minute); err == nil && !ok {
		writeErr(w, apperr.New(http.StatusTooManyRequests, apperr.CodeRateLimited, "too many reset attempts", nil).WithRetry(300))
		return
	}
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
		Confirm  string `json:"confirm_password"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	if body.Password != body.Confirm {
		writeErr(w, apperr.Validation("passwords do not match"))
		return
	}
	if err := s.deps.Auth.ConsumePasswordReset(r.Context(), body.Token, body.Password); err != nil {
		writeErr(w, err)
		return
	}
	s.clearSessionCookies(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sessions_revoked": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	csrf, _ := r.Context().Value(csrfKey).(string)
	writeJSON(w, http.StatusOK, map[string]any{"user": p, "csrf_token": csrf})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	if !p.IsUser() {
		writeErr(w, apperr.Forbidden("password changes apply to user accounts"))
		return
	}
	var body struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
		Confirm string `json:"confirm_password"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	if body.New != body.Confirm {
		writeErr(w, apperr.Validation("new passwords do not match"))
		return
	}
	if err := s.deps.Auth.ChangePassword(r.Context(), p.UserID, p.SessionID, body.Current, body.New); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "other_sessions_revoked": true})
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	out, err := s.deps.System(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	settings, err := s.deps.Setup.Settings(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings, "editable": p.Can(auth.PermSystemManage)})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var body map[string]any
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, err)
		return
	}
	settings, err := s.deps.Setup.UpdateSettings(r.Context(), p, body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	events, err := s.deps.Events(r.Context(), p, limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// setCookies issues the session and CSRF cookies.
func (s *Server) setCookies(w http.ResponseWriter, token, csrf string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	http.SetCookie(w, &http.Cookie{Name: cookieSession, Value: token, Path: "/", HttpOnly: true,
		Secure: s.deps.Secure, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge})
	http.SetCookie(w, &http.Cookie{Name: cookieCSRF, Value: csrf, Path: "/", HttpOnly: false,
		Secure: s.deps.Secure, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge})
}

func (s *Server) clearSessionCookies(w http.ResponseWriter) {
	for _, name := range []string{cookieSession, cookieCSRF} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1,
			HttpOnly: name == cookieSession, Secure: s.deps.Secure})
	}
}

// escapeUserInfo percent-encodes credentials for a URL userinfo component.
// PathEscape keeps a space as %20 rather than the %2B-ish query form.
func escapeUserInfo(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '.', r == '_', r == '~':
			b.WriteRune(r)
		default:
			b.WriteString("%")
			b.WriteString(fmt.Sprintf("%02X", r))
		}
	}
	return b.String()
}

