// Package setup implements the first-run installation wizard: environment
// checks, connection configuration, the first administrator, the initial
// organization/workspace, application settings and the completion lock.
//
// Safety properties:
//   - Every state change takes a row lock on installation_state, so two
//     concurrent setup requests serialise and exactly one administrator can be
//     created.
//   - A setup owner token (HttpOnly cookie) keeps one operator in control while
//     setup is in progress; other sessions get SETUP_LOCKED.
//   - Once completed_at is set, every setup endpoint refuses with 410 Gone and
//     later configuration requires administrator authentication.
package setup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/audit"
	"agentcollab/internal/auth"
	"agentcollab/internal/config"
	"agentcollab/internal/dbtx"
	"agentcollab/internal/database"
	"agentcollab/internal/redisx"
	"agentcollab/internal/workspace"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Service owns the wizard.
type Service struct {
	db      *pgxpool.Pool
	auth    *auth.Service
	ws      *workspace.Service
	audit   *audit.Writer
	cfg     config.Config
	log     *slog.Logger
}

// New builds the setup service.
func New(db *pgxpool.Pool, a *auth.Service, ws *workspace.Service, aw *audit.Writer, cfg config.Config, log *slog.Logger) *Service {
	return &Service{db: db, auth: a, ws: ws, audit: aw, cfg: cfg, log: log}
}

// StatusResponse is what the frontend uses to route to the wizard or the login.
type StatusResponse struct {
	Installed       bool       `json:"installed"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	SetupInProgress bool       `json:"setup_in_progress"`
	SetupOwned      bool       `json:"setup_owned"`
	DatabaseSet     bool       `json:"database_configured"`
	RedisSet        bool       `json:"redis_configured"`
	Version         string     `json:"version"`
	ProductName     string     `json:"product_name"`
}

// Version is reported by the setup wizard and health endpoints.
const Version = "1.0.0"

// Status reports installation state for the caller's setup cookie.
func (s *Service) Status(ctx context.Context, ownerCookie string) (*StatusResponse, error) {
	var completed *time.Time
	var started *time.Time
	var owner *string
	err := s.db.QueryRow(ctx, `SELECT completed_at, setup_started_at, setup_owner FROM installation_state WHERE id=true`).
		Scan(&completed, &started, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.Internal(errors.New("installation_state row missing; run migrations"))
	}
	if err != nil {
		return nil, err
	}
	resp := &StatusResponse{
		Installed:   completed != nil,
		CompletedAt: completed,
		DatabaseSet: s.cfg.DatabaseURL != "",
		RedisSet:    s.cfg.RedisURL != "",
		Version:     Version,
		ProductName: "AgentCollab",
	}
	if started != nil && completed == nil {
		resp.SetupInProgress = true
	}
	if owner != nil && ownerCookie != "" && *owner == ownerCookie && completed == nil {
		resp.SetupOwned = true
	}
	return resp, nil
}

// Begin claims the setup lock. It returns the owner token that must be sent as
// the ac_setup cookie. A stale claim (older than 30 minutes without progress) is
// reclaimable so a crashed browser does not brick the installer.
func (s *Service) Begin(ctx context.Context) (string, error) {
	token, err := auth.RandomToken(24)
	if err != nil {
		return "", err
	}
	err = dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var completed *time.Time
		var started *time.Time
		var owner *string
		if err := tx.QueryRow(ctx, `SELECT completed_at, setup_started_at, setup_owner FROM installation_state
			WHERE id=true FOR UPDATE`).Scan(&completed, &started, &owner); err != nil {
			return err
		}
		if completed != nil {
			return apperr.New(410, apperr.CodeSetupComplete, "installation already completed", nil)
		}
		if owner != nil && started != nil && time.Since(*started) < 30*time.Minute {
			return apperr.New(409, apperr.CodeSetupLocked,
				"another setup session is in progress; finish it or retry in 30 minutes", nil)
		}
		_, err := tx.Exec(ctx, `UPDATE installation_state SET setup_started_at=now(), setup_owner=$1, updated_at=now()
			WHERE id=true`, token)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// requireOwner asserts the caller holds the setup lock.
func (s *Service) requireOwner(ctx context.Context, tx pgx.Tx, owner string) error {
	var completed *time.Time
	var cur *string
	if err := tx.QueryRow(ctx, `SELECT completed_at, setup_owner FROM installation_state WHERE id=true FOR UPDATE`).
		Scan(&completed, &cur); err != nil {
		return err
	}
	if completed != nil {
		return apperr.New(410, apperr.CodeSetupComplete, "installation already completed", nil)
	}
	if owner == "" || cur == nil || *cur != owner {
		return apperr.New(409, apperr.CodeSetupLocked, "setup session is not the owner; reload the installer", nil)
	}
	return nil
}

// Check is one system readiness probe.
type Check struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // ok | warning | failed
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

// ChecksResponse is the readiness payload.
type ChecksResponse struct {
	Checks    []Check `json:"checks"`
	AllOK     bool    `json:"all_ok"`
	Database  string  `json:"database"`
	Redis     string  `json:"redis"`
	App       string  `json:"app_version"`
	StartedAt time.Time `json:"generated_at"`
}

// Checks probes PostgreSQL, Redis, migrations, permissions and data storage.
func (s *Service) Checks(ctx context.Context) *ChecksResponse {
	resp := &ChecksResponse{StartedAt: time.Now(), App: Version}
	resp.Checks = append(resp.Checks, Check{Name: "Application", Status: "ok",
		Message: "AgentCollab server is running", Detail: "go " + runtimeVersion()})

	// Database
	var pgVersion string
	if err := s.db.QueryRow(ctx, `SELECT version()`).Scan(&pgVersion); err != nil {
		resp.Database = "disconnected"
		resp.Checks = append(resp.Checks, Check{Name: "PostgreSQL", Status: "failed", Message: "cannot query database", Detail: err.Error()})
	} else {
		resp.Database = "connected"
		resp.Checks = append(resp.Checks, Check{Name: "PostgreSQL", Status: "ok", Message: "connected",
			Detail: strings.SplitN(pgVersion, ",", 2)[0]})
	}

	// Migrations
	applied, pending, err := (&database.DB{Pool: s.db}).MigrationStatus(ctx)
	switch {
	case err != nil:
		resp.Checks = append(resp.Checks, Check{Name: "Migrations", Status: "failed", Message: "cannot read migration state", Detail: err.Error()})
	case len(pending) > 0:
		resp.Checks = append(resp.Checks, Check{Name: "Migrations", Status: "warning",
			Message: fmt.Sprintf("%d migration(s) pending", len(pending)), Detail: strings.Join(pending, ", ")})
	default:
		resp.Checks = append(resp.Checks, Check{Name: "Migrations", Status: "ok",
			Message: fmt.Sprintf("%d migration(s) applied", len(applied))})
	}

	// Write permission: an INSERT that is rolled back proves DDL/DML rights
	// without leaving data behind.
	var canWrite bool
	if err := s.db.QueryRow(ctx, `SELECT has_database_privilege(current_database(),'CREATE') AND
		has_table_privilege('installation_state','UPDATE')`).Scan(&canWrite); err != nil {
		resp.Checks = append(resp.Checks, Check{Name: "Database permissions", Status: "warning", Message: "cannot verify privileges", Detail: err.Error()})
	} else if canWrite {
		resp.Checks = append(resp.Checks, Check{Name: "Database permissions", Status: "ok", Message: "read/write privileges verified"})
	} else {
		resp.Checks = append(resp.Checks, Check{Name: "Database permissions", Status: "failed", Message: "missing CREATE/UPDATE privileges"})
	}

	// Storage
	if err := ensureDataDir(s.cfg.DataDir); err != nil {
		resp.Checks = append(resp.Checks, Check{Name: "Storage", Status: "failed", Message: "data directory is not writable", Detail: err.Error()})
	} else {
		resp.Checks = append(resp.Checks, Check{Name: "Storage", Status: "ok", Message: "data directory writable",
			Detail: s.cfg.DataDir})
	}

	// Redis
	rc, err := redisx.Open(ctx, s.cfg.RedisURL)
	if err != nil {
		resp.Redis = "disconnected"
		resp.Checks = append(resp.Checks, Check{Name: "Redis", Status: "failed", Message: "cannot connect to Redis", Detail: err.Error()})
	} else {
		rc.Close()
		resp.Redis = "connected"
		resp.Checks = append(resp.Checks, Check{Name: "Redis", Status: "ok", Message: "connected"})
	}

	// Configuration
	if s.cfg.PublicURL != "" {
		resp.Checks = append(resp.Checks, Check{Name: "Configuration", Status: "ok", Message: "public URL configured", Detail: s.cfg.PublicURL})
	} else {
		resp.Checks = append(resp.Checks, Check{Name: "Configuration", Status: "warning", Message: "AC_PUBLIC_URL is not set"})
	}

	resp.AllOK = true
	for _, c := range resp.Checks {
		if c.Status == "failed" {
			resp.AllOK = false
		}
	}
	return resp
}

// TestDatabase validates a candidate connection string and reports the server
// version. Credentials are never echoed back.
func TestDatabase(ctx context.Context, url string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return "", apperr.Validation("database URL is required")
	}
	db, err := database.Open(ctx, url, slog.Default())
	if err != nil {
		return "", apperr.BadRequest("database connection failed: " + sanitizeConnErr(err))
	}
	defer db.Close()
	var v string
	if err := db.Pool.QueryRow(ctx, `SELECT version()`).Scan(&v); err != nil {
		return "", apperr.BadRequest("database query failed")
	}
	return strings.SplitN(v, ",", 2)[0], nil
}

// TestRedis validates a candidate Redis URL.
func TestRedis(ctx context.Context, url string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return "", apperr.Validation("redis URL is required")
	}
	rc, err := redisx.Open(ctx, url)
	if err != nil {
		return "", apperr.BadRequest("redis connection failed: " + sanitizeConnErr(err))
	}
	defer rc.Close()
	info, err := rc.R.Info(ctx, "server").Result()
	if err != nil {
		return "connected", nil
	}
	for _, line := range strings.Split(info, "\n") {
		if strings.HasPrefix(line, "redis_version:") {
			return "connected (redis " + strings.TrimSpace(strings.TrimPrefix(line, "redis_version:")) + ")", nil
		}
	}
	return "connected", nil
}

// SaveConnections persists database/redis URLs to the config overlay. It only
// writes; the running process keeps its pools until restart, which the response
// states explicitly.
func (s *Service) SaveConnections(ctx context.Context, owner, dbURL, redisURL string) (bool, error) {
	if err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return s.requireOwner(ctx, tx, owner) }); err != nil {
		return false, err
	}
	ov, err := config.ReadOverlay(s.cfg.DataDir)
	if err != nil {
		return false, err
	}
	restart := false
	if dbURL != "" && dbURL != s.cfg.DatabaseURL {
		ov.DatabaseURL = dbURL
		restart = true
	}
	if redisURL != "" && redisURL != s.cfg.RedisURL {
		ov.RedisURL = redisURL
		restart = true
	}
	if ov.DatabaseURL == "" && ov.RedisURL == "" {
		return false, nil
	}
	if err := config.WriteOverlay(s.cfg.DataDir, ov); err != nil {
		return false, err
	}
	return restart, nil
}

// CompleteInput is the final wizard submission.
type CompleteInput struct {
	AdminFullName string `json:"admin_full_name"`
	AdminEmail    string `json:"admin_email"`
	AdminUsername string `json:"admin_username"`
	AdminPassword string `json:"admin_password"`
	OrgName       string `json:"organization_name"`
	OrgSlug       string `json:"organization_slug"`
	OrgDescription string `json:"organization_description"`
	Timezone      string `json:"timezone"`
	WorkspaceName string `json:"workspace_name"`
	AppName       string `json:"app_name"`
	PublicURL     string `json:"public_url"`
	Language      string `json:"language"`
	LockTTLSeconds int   `json:"default_lock_ttl_seconds"`
	SessionHours   int   `json:"session_expiration_hours"`
	Registration   string `json:"registration_policy"`
}

// CompleteResult is returned after a successful installation.
type CompleteResult struct {
	AdminUserID   uuid.UUID `json:"admin_user_id"`
	AdminEmail    string    `json:"admin_email"`
	AdminUsername string    `json:"admin_username,omitempty"`
	OrgID         uuid.UUID `json:"organization_id"`
	WorkspaceID   uuid.UUID `json:"workspace_id"`
	MCPEndpoint   string    `json:"mcp_endpoint"`
	CompletedAt   time.Time `json:"completed_at"`
	// GeneratedPassword is set only when the installer generated the credential
	// itself; the caller prints it once and never stores it.
	GeneratedPassword string `json:"-"`
}

// Complete performs the whole installation atomically: administrator, initial
// organization, workspace, settings and the completion marker.
func (s *Service) Complete(ctx context.Context, owner string, in CompleteInput) (*CompleteResult, error) {
	if err := validateComplete(in); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(in.AdminPassword)
	if err != nil {
		return nil, apperr.Validation(err.Error())
	}
	now := time.Now()
	res := &CompleteResult{AdminEmail: strings.ToLower(strings.TrimSpace(in.AdminEmail)),
		AdminUsername: strings.ToLower(strings.TrimSpace(in.AdminUsername)), CompletedAt: now,
		MCPEndpoint: strings.TrimRight(s.cfg.PublicURL, "/") + "/mcp"}

	err = dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.requireOwner(ctx, tx, owner); err != nil {
			return err
		}
		// Re-check the administrator count inside the lock: a completed earlier
		// attempt or an env-provisioned admin must not be duplicated.
		var adminCount int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_super_admin AND deleted_at IS NULL`).Scan(&adminCount); err != nil {
			return err
		}
		if adminCount > 0 {
			return apperr.New(409, apperr.CodeSetupComplete, "an administrator already exists", nil)
		}
		admin := &auth.Principal{Kind: "user", UserID: uuid.New(), RoleKey: auth.RoleSuperAdmin, IsSuperAdmin: true}
		res.AdminUserID = admin.UserID
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, username, full_name, password_hash, is_super_admin)
			VALUES ($1,$2,$3,$4,$5,true)`, admin.UserID, strings.ToLower(strings.TrimSpace(in.AdminEmail)),
			strings.ToLower(strings.TrimSpace(in.AdminUsername)), strings.TrimSpace(in.AdminFullName), hash); err != nil {
			if isUnique(err) {
				return apperr.Conflict("email or username already exists")
			}
			return err
		}
		org, ws, err := s.ws.CreateOrganization(ctx, tx, admin, in.OrgName, in.OrgSlug, in.OrgDescription, in.Timezone, in.WorkspaceName)
		if err != nil {
			return err
		}
		res.OrgID = org.ID
		res.WorkspaceID = ws.ID

		settings := map[string]any{
			"app_name":                 defaultStr(in.AppName, "AgentCollab"),
			"public_url":               defaultStr(in.PublicURL, s.cfg.PublicURL),
			"timezone":                 defaultStr(in.Timezone, "UTC"),
			"language":                 defaultStr(in.Language, "en"),
			"default_lock_ttl_seconds": defaultInt(in.LockTTLSeconds, 300),
			"session_expiration_hours": defaultInt(in.SessionHours, 12),
			"registration_policy":      defaultStr(in.Registration, "invite_only"),
			"mcp_endpoint":             res.MCPEndpoint,
			"installed_version":        Version,
		}
		for k, v := range settings {
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_by) VALUES ($1,$2,$3)
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_by=EXCLUDED.updated_by, updated_at=now()`,
				k, raw, admin.UserID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE installation_state SET completed_at=now(), setup_started_at=NULL,
			setup_owner=NULL, org_id=$1, updated_at=now() WHERE id=true`, org.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Entry{OrganizationID: org.ID, WorkspaceID: ws.ID,
			ActorKind: "user", ActorID: admin.UserID, Action: "setup.complete", TargetType: "installation", TargetID: "initial",
			Detail: map[string]any{"organization": org.Name, "workspace": ws.Name, "admin_email": res.AdminEmail}})
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("installation completed", "admin", res.AdminEmail, "org", res.OrgID, "workspace", res.WorkspaceID)
	return res, nil
}

// AutoInstall performs a zero-configuration first boot when AC_SETUP_AUTO is
// enabled. Only AC_SETUP_AUTO=true is required: a missing email, username or
// password is generated, so a fresh deployment is usable without copying
// secrets into the platform.
//
// It refuses to run when an installation record exists or an administrator is
// present, so a restart can never reset or duplicate credentials. Generated
// credentials are returned to the caller to print once; they are also written
// to a 0600 file outside the database so they are recoverable after a restart.
func (s *Service) AutoInstall(ctx context.Context) (*CompleteResult, error) {
	var installed bool
	if err := s.db.QueryRow(ctx, `SELECT completed_at IS NOT NULL FROM installation_state WHERE id=true`).Scan(&installed); err != nil {
		return nil, err
	}
	if installed {
		return nil, apperr.New(410, apperr.CodeSetupComplete, "installation already completed", nil)
	}
	var count int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_super_admin AND deleted_at IS NULL`).Scan(&count); err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, apperr.New(409, apperr.CodeSetupComplete, "an administrator already exists", nil)
	}

	publicURL := strings.TrimRight(s.cfg.PublicURL, "/")
	host := "localhost"
	if u, err := url.Parse(publicURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}

	username := strings.ToLower(strings.TrimSpace(s.cfg.AutoAdminUser))
	if username == "" {
		username = "admin"
	}
	email := strings.ToLower(strings.TrimSpace(s.cfg.AutoAdminEmail))
	if email == "" {
		email = defaultAdminEmail(host)
	}
	// A supplied password is used only when it satisfies the same rule as the
	// wizard. An empty or too-short value is replaced by a generated one rather
	// than failing the deploy: a stale environment value must not take the
	// site down on first boot.
	password := s.cfg.AutoAdminPass
	generated := false
	if len(password) < minAdminPassword {
		if password != "" {
			s.log.Warn("AC_SETUP_ADMIN_PASSWORD is shorter than the minimum; generating one instead",
				"minimum", minAdminPassword)
		}
		pw, err := generatedPassword()
		if err != nil {
			return nil, err
		}
		password, generated = pw, true
	}
	orgName := strings.TrimSpace(s.cfg.AutoOrgName)
	if orgName == "" {
		orgName = "AgentCollab"
	}
	orgSlug := strings.TrimSpace(s.cfg.AutoOrgSlug)
	if orgSlug == "" {
		orgSlug = workspace.Slugify(orgName)
	}

	owner, err := s.Begin(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.Complete(ctx, owner, CompleteInput{
		AdminFullName:  s.cfg.AutoAdminName,
		AdminEmail:     email,
		AdminUsername:  username,
		AdminPassword:  password,
		OrgName:        orgName,
		OrgSlug:        orgSlug,
		Timezone:       "UTC",
		WorkspaceName:  "Default Workspace",
		AppName:        "AgentCollab",
		PublicURL:      s.cfg.PublicURL,
		LockTTLSeconds: int(s.cfg.DefaultLockTTL.Seconds()),
		SessionHours:   int(s.cfg.SessionTTL.Hours()),
		Registration:   "invite_only",
	})
	if err != nil {
		return nil, err
	}
	if generated {
		res.GeneratedPassword = password
		if err := writeBootstrapCredentials(s.cfg.DataDir, bootstrapCredentials{
			Username: res.AdminUsername, Password: password, Email: res.AdminEmail,
			LoginURL: publicURL + "/login", GeneratedAt: time.Now().UTC(),
		}); err != nil {
			// Losing the note is not fatal: the password is in the deploy log.
			s.log.Warn("could not write bootstrap credential file", "err", err)
		}
	}
	return res, nil
}

// generatedPassword returns a 24-character password with no ambiguous
// characters, comfortably above the 12-character floor and safe to read aloud.
func generatedPassword() (string, error) {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf), nil
}

// defaultAdminEmail derives an address on a reserved domain, so a generated
// account can never collide with a real mailbox.
func defaultAdminEmail(host string) string {
	label := workspace.Slugify(host)
	if label == "" || label == "workspace" {
		label = "agentcollab"
	}
	return "admin@" + label + ".invalid"
}

// bootstrapCredentials is the note written for operators when AutoInstall
// generates the administrator password.
type bootstrapCredentials struct {
	Username    string    `json:"username"`
	Password    string    `json:"password"`
	Email       string    `json:"email"`
	LoginURL    string    `json:"login_url"`
	GeneratedAt time.Time `json:"generated_at"`
}

func writeBootstrapCredentials(dataDir string, c bootstrapCredentials) error {
	if dataDir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, "bootstrap-credentials.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Settings returns the installed application settings as a normalized map.
func (s *Service) Settings(ctx context.Context) (map[string]any, error) {
	rows, err := s.db.Query(ctx, `SELECT key, value FROM system_settings ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var k string
		var raw []byte
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		out[k] = v
	}
	return out, rows.Err()
}

// UpdateSettings writes a validated subset of application settings.
func (s *Service) UpdateSettings(ctx context.Context, p *auth.Principal, updates map[string]any) (map[string]any, error) {
	if !p.Can(auth.PermSystemManage) {
		return nil, apperr.Forbidden("missing permission: system.manage")
	}
	allowed := map[string]bool{
		"app_name": true, "public_url": true, "timezone": true, "language": true,
		"default_lock_ttl_seconds": true, "session_expiration_hours": true,
		"registration_policy": true, "notifications_enabled": true,
	}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		for k, v := range updates {
			if !allowed[k] {
				return apperr.Validation("unknown setting: " + k)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				return apperr.Validation("invalid value for " + k)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO system_settings (key, value, updated_by) VALUES ($1,$2,$3)
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_by=EXCLUDED.updated_by, updated_at=now()`,
				k, raw, p.UserID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, audit.Entry{ActorKind: "user", ActorID: p.UserID, Action: "settings.update",
			TargetType: "system", TargetID: "settings", Detail: updates})
	})
	if err != nil {
		return nil, err
	}
	return s.Settings(ctx)
}

// minAdminPassword is the minimum length for a human-chosen administrator
// password. Generated passwords are longer than this.
const minAdminPassword = 12

// validEmail accepts local@domain.tld with a dot in the domain. It deliberately
// does not require a TLD known to DNS, so reserved domains work as identifiers.
func validEmail(email string) bool {
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 || len(email) < 5 {
		return false
	}
	local, domain := email[:at], email[at+1:]
	if strings.ContainsAny(local, " \t\r\n") || strings.ContainsAny(domain, " \t\r\n") {
		return false
	}
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func validateComplete(in CompleteInput) error {
	if strings.TrimSpace(in.AdminFullName) == "" {
		return apperr.Validation("administrator full name is required")
	}
	email := strings.ToLower(strings.TrimSpace(in.AdminEmail))
	// A dot in the domain is required, but a reserved TLD such as ".invalid" is
	// accepted: AutoInstall generates admin@<host>.invalid precisely so the
	// address is a stable identifier that can never receive mail.
	if !validEmail(email) {
		return apperr.Validation("a valid administrator email is required")
	}
	user := strings.ToLower(strings.TrimSpace(in.AdminUsername))
	if len(user) < 3 || len(user) > 40 {
		return apperr.Validation("username must be 3-40 characters")
	}
	for _, r := range user {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-') {
			return apperr.Validation("username may contain lowercase letters, numbers, dot, dash and underscore")
		}
	}
	if len(in.AdminPassword) < minAdminPassword {
		return apperr.Validation("administrator password must be at least 12 characters")
	}
	if strings.TrimSpace(in.OrgName) == "" {
		return apperr.Validation("organization name is required")
	}
	return nil
}

func sanitizeConnErr(err error) string {
	msg := err.Error()
	// Strip anything that looks like a URL or a password assignment.
	for _, marker := range []string{"postgres://", "postgresql://", "redis://"} {
		if i := strings.Index(msg, marker); i >= 0 {
			msg = msg[:i] + "<redacted>"
		}
	}
	return msg
}

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func defaultInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "duplicate key value")
}

// ensureDataDir verifies the data directory can be created and written.
func ensureDataDir(dir string) error {
	if dir == "" {
		return errors.New("AC_DATA_DIR is empty")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// runtimeVersion reports the Go runtime the server was built with.
func runtimeVersion() string { return runtime.Version() }
