package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubtleCompare(t *testing.T) {
	if !subtleCompare("abc", "abc") {
		t.Fatal("equal strings must match")
	}
	if subtleCompare("abc", "abd") {
		t.Fatal("different strings must not match")
	}
	if subtleCompare("abc", "ab") {
		t.Fatal("length mismatch must not match")
	}
	if subtleCompare("", "") {
		t.Fatal("two empty tokens must not be treated as a match")
	}
}

func TestIsPublicListsOnlyUnauthenticatedEndpoints(t *testing.T) {
	public := []string{
		"/api/v1/health", "/api/v1/ready", "/api/v1/metrics",
		"/api/v1/setup/status", "/api/v1/setup/begin", "/api/v1/setup/checks",
		"/api/v1/setup/test-database", "/api/v1/setup/test-redis",
		"/api/v1/setup/connections", "/api/v1/setup/complete",
		"/api/v1/auth/login", "/api/v1/auth/logout",
	}
	for _, p := range public {
		if !isPublic(p) {
			t.Errorf("%s should be public", p)
		}
	}
	private := []string{
		"/api/v1/agents", "/api/v1/tasks", "/api/v1/locks", "/api/v1/users",
		"/api/v1/audit-logs", "/api/v1/settings", "/api/v1/auth/me",
	}
	for _, p := range private {
		if isPublic(p) {
			t.Errorf("%s must require authentication", p)
		}
	}
}

func TestDecodeBodyRejectsWrongContentTypeAndUnknownFields(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents", strings.NewReader(`{"name":"a"}`))
	req.Header.Set("Content-Type", "text/plain")
	if err := decodeBody(rec, req, &body{}); err == nil {
		t.Fatal("non-JSON content type must be rejected")
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/agents", strings.NewReader(`{"name":"a","admin":true}`))
	req.Header.Set("Content-Type", "application/json")
	if err := decodeBody(rec, req, &body{}); err == nil {
		t.Fatal("unknown fields must be rejected")
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/agents", strings.NewReader(`{"name":"a"} trailing`))
	req.Header.Set("Content-Type", "application/json")
	if err := decodeBody(rec, req, &body{}); err == nil {
		t.Fatal("trailing data must be rejected")
	}
}

func TestSecurityHeadersAreAlwaysSet(t *testing.T) {
	mw := &middleware{}
	h := mw.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q want %q", header, got, want)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP missing frame-ancestors: %q", csp)
	}
}

func TestBodyLimitRejectsOversizedRequests(t *testing.T) {
	h := bodyLimit(16, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents", strings.NewReader(strings.Repeat("x", 64)))
	req.ContentLength = 64
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("want 413, got %d", rec.Code)
	}
}

func TestRecovererTurnsPanicsIntoInternalError(t *testing.T) {
	mw := &middleware{log: discardLogger()}
	h := mw.recoverer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "boom") {
		t.Fatal("panic details must not leak to the client")
	}
}

func TestPageParamsClamps(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents?limit=5000&offset=-4", nil)
	limit, offset := pageParams(req)
	if limit != 200 || offset != 0 {
		t.Fatalf("want 200/0, got %d/%d", limit, offset)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agents?limit=abc", nil)
	limit, _ = pageParams(req)
	if limit != 50 {
		t.Fatalf("malformed limit must fall back to 50, got %d", limit)
	}
}

func TestEscapingCredentials(t *testing.T) {
	if got := escapeUserInfo("p@ss word/1"); !strings.Contains(got, "%40") || !strings.Contains(got, "%20") {
		t.Fatalf("credentials must be escaped, got %q", got)
	}
}