// Package apperr defines the single error type shared by REST, MCP and the
// service layer so that status codes, error codes and retry hints stay
// consistent regardless of the transport.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is a stable machine-readable error code.
type Code string

const (
	CodeBadRequest      Code = "BAD_REQUEST"
	CodeValidation      Code = "VALIDATION_ERROR"
	CodeUnauthorized    Code = "UNAUTHORIZED"
	CodeForbidden       Code = "FORBIDDEN"
	CodeNotFound        Code = "NOT_FOUND"
	CodeConflict        Code = "CONFLICT"
	CodeResourceLocked  Code = "RESOURCE_LOCKED"
	CodeLockExpired     Code = "LOCK_EXPIRED"
	CodeStaleFencing    Code = "STALE_FENCING_TOKEN"
	CodeVersionConflict Code = "VERSION_CONFLICT"
	CodeTaskTaken       Code = "TASK_ALREADY_CLAIMED"
	CodeRateLimited     Code = "RATE_LIMITED"
	CodeSetupComplete   Code = "SETUP_ALREADY_COMPLETED"
	CodeSetupLocked     Code = "SETUP_LOCKED"
	CodeDependency      Code = "DEPENDENCIES_UNMET"
	CodeInternal        Code = "INTERNAL_ERROR"
)

// Error carries the HTTP status, stable code and optional retry hint.
type Error struct {
	Status     int            `json:"-"`
	Code       Code           `json:"error"`
	Message    string         `json:"message"`
	RetryAfter int            `json:"retry_after,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// New builds an error with an explicit status.
func New(status int, code Code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Code: code, Message: msg, Details: details}
}

// WithRetry sets a retry hint (seconds).
func (e *Error) WithRetry(sec int) *Error { e.RetryAfter = sec; return e }

// WithDetail adds one key to the details map.
func (e *Error) WithDetail(k string, v any) *Error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	e.Details[k] = v
	return e
}

func BadRequest(msg string) *Error   { return New(http.StatusBadRequest, CodeBadRequest, msg, nil) }
func Validation(msg string) *Error   { return New(http.StatusUnprocessableEntity, CodeValidation, msg, nil) }
func Unauthorized(msg string) *Error { return New(http.StatusUnauthorized, CodeUnauthorized, msg, nil) }
func Forbidden(msg string) *Error    { return New(http.StatusForbidden, CodeForbidden, msg, nil) }
func NotFound(msg string) *Error     { return New(http.StatusNotFound, CodeNotFound, msg, nil) }
func Conflict(msg string) *Error     { return New(http.StatusConflict, CodeConflict, msg, nil) }
func Internal(err error) *Error {
	return New(http.StatusInternalServerError, CodeInternal, "internal error", nil)
}

// As extracts an *Error from err, wrapping unknown errors as internal errors.
// The original error is kept for logging through Unwrap semantics.
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal, Message: "internal error", Details: map[string]any{"cause": err.Error()}}
}

// Is reports whether err carries the given code.
func Is(err error, code Code) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
