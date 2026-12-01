package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"agentcollab/internal/apperr"

	"github.com/google/uuid"
)

// uuidNil is the zero UUID, used where a handler wants the service to resolve
// the owning workspace itself.
var uuidNil = uuid.Nil

// parseUUID parses a path parameter.
func parseUUID(s string) (uuid.UUID, error) { return uuid.Parse(s) }

// parseTime parses an RFC3339 timestamp.
func parseTime(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) }

// pageParams reads limit/offset with bounded defaults.
func pageParams(r *http.Request) (limit, offset int) {
	limit, offset = 50, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return limit, offset
}

// atoiDefault parses an int or returns def.
func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// apperrBadRequest and apperrUnauthorized keep SSE handlers terse.
func apperrBadRequest(msg string) error { return apperr.BadRequest(msg) }
func apperrUnauthorized() error         { return apperr.Unauthorized("authentication required") }
