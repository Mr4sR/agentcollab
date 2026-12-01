// Package auth implements Argon2id password hashing, API key hashing,
// database-backed browser sessions with CSRF tokens, login throttling and the
// permission model shared by REST and MCP.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters. 64 MiB / 3 iterations / 2 lanes is the OWASP baseline
// for interactive logins; hashes embed the parameters so they can be upgraded
// without invalidating existing credentials.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

// HashPassword returns a PHC-format Argon2id string.
func HashPassword(password string) (string, error) {
	if len(password) < 12 {
		return "", errors.New("password must be at least 12 characters")
	}
	if len(password) > 1024 {
		return "", errors.New("password must be at most 1024 characters")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks a password against a PHC-format Argon2id hash in
// constant time relative to the derived key comparison.
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	var mem, iter uint32
	var par uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &par); err != nil {
		return false, errors.New("malformed argon2 parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, errors.New("malformed salt")
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, errors.New("malformed hash")
	}
	got := argon2.IDKey([]byte(password), salt, iter, mem, par, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// RandomToken returns a URL-safe random string with n bytes of entropy.
func RandomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns the hex SHA-256 of a bearer token. Session and API keys are
// high-entropy random values, so a fast hash is appropriate and keeps lookups
// indexable; passwords use Argon2id.
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// NewAPIKey creates a prefixed credential and its stored hash.
// Format: ac_<kind>_<prefix>_<secret>. Only the prefix is stored in clear.
func NewAPIKey(kind string) (plain, prefix, hash string, err error) {
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return "", "", "", err
	}
	pfxRaw := make([]byte, 4)
	if _, err := rand.Read(pfxRaw); err != nil {
		return "", "", "", err
	}
	prefix = hex.EncodeToString(pfxRaw)
	plain = "ac_" + kind + "_" + prefix + "_" + base64.RawURLEncoding.EncodeToString(secret)
	return plain, prefix, HashToken(plain), nil
}

// ParseAPIKey returns the kind and prefix of a presented key. The secret is
// base64url, whose alphabet contains '_', so the remainder is rejoined rather
// than requiring exactly four segments.
func ParseAPIKey(tok string) (kind, prefix string, ok bool) {
	parts := strings.SplitN(tok, "_", 4)
	if len(parts) != 4 || parts[0] != "ac" || parts[3] == "" {
		return "", "", false
	}
	if parts[1] != "agent" && parts[1] != "user" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// Permission keys used across the application.
const (
	PermWorkspaceRead    = "workspace.read"
	PermWorkspaceWrite   = "workspace.write"
	PermWorkspaceManage  = "workspace.manage"
	PermAgentManage      = "agent.manage"
	PermTaskManage       = "task.manage"
	PermLockManage       = "lock.manage"
	PermContextWrite     = "context.write"
	PermDecisionManage   = "decision.manage"
	PermConflictResolve  = "conflict.resolve"
	PermMessageSend      = "message.send"
	PermOrgManage        = "org.manage"
	PermUserManage       = "user.manage"
	PermSystemManage     = "system.manage"
	PermAuditRead        = "audit.read"
	RoleSuperAdmin       = "super_admin"
	RoleOrgAdmin         = "org_admin"
	RoleWorkspaceAdmin   = "workspace_admin"
	RoleDeveloper        = "developer"
	RoleReviewer         = "reviewer"
	RoleViewer           = "viewer"
	AgentRoleDeveloper   = "developer"
	AgentRoleReviewer    = "reviewer"
	AgentRoleCoordinator = "coordinator"
)

// RolePermissions maps a role key to its permission set. The database is the
// source of truth for users; this mirror is used to render the role matrix and
// to authorise agent roles which cannot be edited at runtime.
var RolePermissions = map[string][]string{
	RoleSuperAdmin:  {PermWorkspaceRead, PermWorkspaceWrite, PermWorkspaceManage, PermAgentManage, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermConflictResolve, PermMessageSend, PermOrgManage, PermUserManage, PermSystemManage, PermAuditRead},
	RoleOrgAdmin:    {PermWorkspaceRead, PermWorkspaceWrite, PermWorkspaceManage, PermAgentManage, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermConflictResolve, PermMessageSend, PermOrgManage, PermUserManage, PermAuditRead},
	RoleWorkspaceAdmin: {PermWorkspaceRead, PermWorkspaceWrite, PermWorkspaceManage, PermAgentManage, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermConflictResolve, PermMessageSend, PermUserManage, PermAuditRead},
	RoleDeveloper:   {PermWorkspaceRead, PermWorkspaceWrite, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermMessageSend},
	RoleReviewer:    {PermWorkspaceRead, PermConflictResolve, PermDecisionManage, PermMessageSend, PermAuditRead},
	RoleViewer:      {PermWorkspaceRead},
}

// AgentRolePermissions defines what a registered agent may do through MCP.
var AgentRolePermissions = map[string][]string{
	AgentRoleCoordinator: {PermWorkspaceRead, PermWorkspaceWrite, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermMessageSend, PermConflictResolve},
	AgentRoleDeveloper:   {PermWorkspaceRead, PermWorkspaceWrite, PermTaskManage, PermLockManage, PermContextWrite, PermDecisionManage, PermMessageSend},
	AgentRoleReviewer:    {PermWorkspaceRead, PermConflictResolve, PermDecisionManage, PermMessageSend},
}

// HasPermission reports whether perms contains want.
func HasPermission(perms []string, want string) bool {
	for _, p := range perms {
		if p == want {
			return true
		}
	}
	return false
}

// ParseInt64 parses a decimal int64, used for fencing and version headers.
func ParseInt64(s string) (int64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return v, err == nil
}
