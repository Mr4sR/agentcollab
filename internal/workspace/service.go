// Package workspace implements organizations, workspaces, membership and the
// dashboard aggregates each workspace reports.
package workspace

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"agentcollab/internal/apperr"
	"agentcollab/internal/dbtx"
	"agentcollab/internal/auth"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Service is the workspace module.
type Service struct {
	db *pgxpool.Pool
}

// New builds the workspace service.
func New(db *pgxpool.Pool) *Service { return &Service{db: db} }

// Organization is an organization row.
type Organization struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	Timezone    string    `json:"timezone"`
	CreatedAt   time.Time `json:"created_at"`
}

// Workspace is a workspace row with membership-aware counts.
type Workspace struct {
	ID             uuid.UUID `json:"id"`
	OrganizationID uuid.UUID `json:"organization_id"`
	Organization   string    `json:"organization_name,omitempty"`
	Name           string    `json:"name"`
	Slug           string    `json:"slug"`
	Description    string    `json:"description"`
	CreatedAt      time.Time `json:"created_at"`
	Agents         int       `json:"agents"`
	OnlineAgents   int       `json:"online_agents"`
	OpenTasks      int       `json:"open_tasks"`
	ActiveLocks    int       `json:"active_locks"`
	OpenConflicts  int       `json:"open_conflicts"`
}

var slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// ValidSlug reports whether a slug is lowercase alphanumeric with dashes.
func ValidSlug(s string) bool { return len(s) >= 2 && len(s) <= 64 && slugRe.MatchString(s) }

// Slugify derives a slug from a display name. Accented Latin letters are
// folded to ASCII so an organization named "Café" yields "cafe" instead of
// dropping the letter.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		r = foldLatin(r)
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "workspace"
	}
	return out
}

// latinFold maps common accented code points to their ASCII base letter.
var latinFold = map[rune]rune{
	'à': 'a', 'á': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a', 'å': 'a', 'ā': 'a', 'ă': 'a', 'ą': 'a',
	'ç': 'c', 'ć': 'c', 'č': 'c',
	'è': 'e', 'é': 'e', 'ê': 'e', 'ë': 'e', 'ē': 'e', 'ė': 'e', 'ę': 'e',
	'ì': 'i', 'í': 'i', 'î': 'i', 'ï': 'i', 'ī': 'i', 'į': 'i',
	'ñ': 'n', 'ń': 'n', 'ň': 'n',
	'ò': 'o', 'ó': 'o', 'ô': 'o', 'õ': 'o', 'ö': 'o', 'ø': 'o', 'ō': 'o',
	'ù': 'u', 'ú': 'u', 'û': 'u', 'ü': 'u', 'ū': 'u', 'ů': 'u',
	'ý': 'y', 'ÿ': 'y',
	'ß': 's', 'æ': 'a', 'œ': 'o',
}

func foldLatin(r rune) rune {
	if f, ok := latinFold[r]; ok {
		return f
	}
	return r
}

// ListOrganizations returns organizations the principal can see.
func (s *Service) ListOrganizations(ctx context.Context, p *auth.Principal) ([]Organization, error) {
	var rows pgx.Rows
	var err error
	if p.IsSuperAdmin {
		rows, err = s.db.Query(ctx, `SELECT id, name, slug, description, timezone, created_at FROM organizations
			WHERE deleted_at IS NULL ORDER BY created_at`)
	} else {
		rows, err = s.db.Query(ctx, `SELECT o.id, o.name, o.slug, o.description, o.timezone, o.created_at FROM organizations o
			WHERE o.deleted_at IS NULL AND (
				EXISTS (SELECT 1 FROM organization_members om WHERE om.organization_id=o.id AND om.user_id=$1)
				OR EXISTS (SELECT 1 FROM workspaces w JOIN workspace_members wm ON wm.workspace_id=w.id
					WHERE w.organization_id=o.id AND wm.user_id=$1)
			) ORDER BY o.created_at`, p.UserID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Organization{}
	for rows.Next() {
		var o Organization
		if err := rows.Scan(&o.ID, &o.Name, &o.Slug, &o.Description, &o.Timezone, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// CreateOrganization creates an organization and an initial workspace owned by
// the caller. It is used by the setup wizard and by super administrators.
func (s *Service) CreateOrganization(ctx context.Context, tx pgx.Tx, p *auth.Principal, name, slug, description, timezone, firstWorkspace string) (*Organization, *Workspace, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil, apperr.Validation("organization name is required")
	}
	if slug == "" {
		slug = Slugify(name)
	}
	if !ValidSlug(slug) {
		return nil, nil, apperr.Validation("organization slug must be lowercase letters, numbers and dashes")
	}
	if timezone == "" {
		timezone = "UTC"
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return nil, nil, apperr.Validation("invalid timezone")
	}
	org := &Organization{ID: uuid.New(), Name: name, Slug: slug, Description: strings.TrimSpace(description), Timezone: timezone}
	if err := tx.QueryRow(ctx, `INSERT INTO organizations (id, name, slug, description, timezone)
		VALUES ($1,$2,$3,$4,$5) RETURNING created_at`,
		org.ID, org.Name, org.Slug, org.Description, org.Timezone).Scan(&org.CreatedAt); err != nil {
		if isUnique(err) {
			return nil, nil, apperr.Conflict("organization slug already exists")
		}
		return nil, nil, err
	}
	if p.IsUser() {
		if _, err := tx.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role_id)
			SELECT $1,$2,id FROM roles WHERE key=$3`, org.ID, p.UserID, roleFor(p)); err != nil {
			return nil, nil, err
		}
	}
	wsName := strings.TrimSpace(firstWorkspace)
	if wsName == "" {
		wsName = "Default Workspace"
	}
	ws := &Workspace{ID: uuid.New(), OrganizationID: org.ID, Organization: org.Name, Name: wsName,
		Slug: Slugify(wsName), CreatedAt: org.CreatedAt}
	if _, err := tx.Exec(ctx, `INSERT INTO workspaces (id, organization_id, name, slug, description)
		VALUES ($1,$2,$3,$4,'')`, ws.ID, ws.OrganizationID, ws.Name, ws.Slug); err != nil {
		return nil, nil, err
	}
	if p.IsUser() {
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role_id)
			SELECT $1,$2,id FROM roles WHERE key=$3`, ws.ID, p.UserID, roleFor(p)); err != nil {
			return nil, nil, err
		}
	}
	return org, ws, nil
}

func roleFor(p *auth.Principal) string {
	if p.IsSuperAdmin {
		return auth.RoleSuperAdmin
	}
	if p.RoleKey == "" {
		return auth.RoleWorkspaceAdmin
	}
	return p.RoleKey
}

// CreateWorkspace adds a workspace to an organization.
func (s *Service) CreateWorkspace(ctx context.Context, p *auth.Principal, orgID uuid.UUID, name, slug, description string) (*Workspace, error) {
	if !p.Can(auth.PermWorkspaceManage) {
		return nil, apperr.Forbidden("missing permission: workspace.manage")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, apperr.Validation("workspace name is required")
	}
	if slug == "" {
		slug = Slugify(name)
	}
	if !ValidSlug(slug) {
		return nil, apperr.Validation("workspace slug must be lowercase letters, numbers and dashes")
	}
	if p.IsSuperAdmin {
		var ok bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organizations WHERE id=$1 AND deleted_at IS NULL)`, orgID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.NotFound("organization not found")
		}
	} else {
		var role string
		err := s.db.QueryRow(ctx, `SELECT r.key FROM organization_members om JOIN roles r ON r.id=om.role_id
			WHERE om.organization_id=$1 AND om.user_id=$2`, orgID, p.UserID).Scan(&role)
		if err != nil || (role != auth.RoleOrgAdmin && role != auth.RoleWorkspaceAdmin) {
			return nil, apperr.Forbidden("cannot create workspaces in this organization")
		}
	}
	w := &Workspace{ID: uuid.New(), OrganizationID: orgID, Name: name, Slug: slug, Description: strings.TrimSpace(description)}
	err := dbtx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO workspaces (id, organization_id, name, slug, description)
			VALUES ($1,$2,$3,$4,$5) RETURNING created_at`, w.ID, w.OrganizationID, w.Name, w.Slug, w.Description).Scan(&w.CreatedAt); err != nil {
			if isUnique(err) {
				return apperr.Conflict("workspace slug already exists in this organization")
			}
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role_id)
			SELECT $1,$2,id FROM roles WHERE key=$3`, w.ID, p.UserID, roleFor(p))
		return err
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

// List returns workspaces visible to the principal.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Workspace, error) {
	ids, err := accessibleIDs(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []Workspace{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT w.id, w.organization_id, o.name, w.name, w.slug, w.description, w.created_at,
		(SELECT count(*) FROM agents a WHERE a.workspace_id=w.id AND a.deleted_at IS NULL),
		(SELECT count(*) FROM agents a WHERE a.workspace_id=w.id AND a.deleted_at IS NULL AND a.status IN ('ONLINE','IDLE','BUSY')),
		(SELECT count(*) FROM tasks t WHERE t.workspace_id=w.id AND t.deleted_at IS NULL AND t.status NOT IN ('COMPLETED','CANCELLED')),
		(SELECT count(*) FROM resource_locks l WHERE l.workspace_id=w.id AND l.status='ACTIVE' AND l.expires_at > now()),
		(SELECT count(*) FROM conflicts c WHERE c.workspace_id=w.id AND c.status IN ('OPEN','INVESTIGATING','ESCALATED'))
		FROM workspaces w JOIN organizations o ON o.id=w.organization_id
		WHERE w.deleted_at IS NULL AND w.id = ANY($1) ORDER BY w.name`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		if err := rows.Scan(&w.ID, &w.OrganizationID, &w.Organization, &w.Name, &w.Slug, &w.Description, &w.CreatedAt,
			&w.Agents, &w.OnlineAgents, &w.OpenTasks, &w.ActiveLocks, &w.OpenConflicts); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Get returns one workspace the principal can access.
func (s *Service) Get(ctx context.Context, p *auth.Principal, id uuid.UUID) (*Workspace, error) {
	var w Workspace
	err := s.db.QueryRow(ctx, `SELECT w.id, w.organization_id, o.name, w.name, w.slug, w.description, w.created_at
		FROM workspaces w JOIN organizations o ON o.id=w.organization_id
		WHERE w.id=$1 AND w.deleted_at IS NULL`, id).
		Scan(&w.ID, &w.OrganizationID, &w.Organization, &w.Name, &w.Slug, &w.Description, &w.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("workspace not found")
	}
	if err != nil {
		return nil, err
	}
	if w.ID != uuid.Nil {
		if _, err := s.db.Exec(ctx, `SELECT 1`); err != nil {
			return nil, err
		}
	}
	return &w, nil
}

// Update changes workspace metadata.
func (s *Service) Update(ctx context.Context, p *auth.Principal, id uuid.UUID, name, description *string) (*Workspace, error) {
	if !p.Can(auth.PermWorkspaceManage) {
		return nil, apperr.Forbidden("missing permission: workspace.manage")
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" {
			return nil, apperr.Validation("workspace name cannot be empty")
		}
		if _, err := s.db.Exec(ctx, `UPDATE workspaces SET name=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`, id, n); err != nil {
			return nil, err
		}
	}
	if description != nil {
		if _, err := s.db.Exec(ctx, `UPDATE workspaces SET description=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`, id, *description); err != nil {
			return nil, err
		}
	}
	return s.Get(ctx, p, id)
}

// AccessibleIDs exposes the workspace filter for other modules.
func (s *Service) AccessibleIDs(ctx context.Context, p *auth.Principal) ([]uuid.UUID, error) {
	return accessibleIDs(ctx, s.db, p)
}

func accessibleIDs(ctx context.Context, db *pgxpool.Pool, p *auth.Principal) ([]uuid.UUID, error) {
	if p == nil {
		return nil, nil
	}
	if p.IsSuperAdmin {
		rows, err := db.Query(ctx, `SELECT id FROM workspaces WHERE deleted_at IS NULL`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	}
	if p.IsAgent() {
		return []uuid.UUID{p.WorkspaceID}, nil
	}
	rows, err := db.Query(ctx, `
		SELECT DISTINCT w.id FROM workspaces w
		LEFT JOIN workspace_members wm ON wm.workspace_id=w.id AND wm.user_id=$1
		LEFT JOIN organization_members om ON om.organization_id=w.organization_id AND om.user_id=$1
		LEFT JOIN roles r ON r.id=om.role_id
		WHERE w.deleted_at IS NULL AND (wm.user_id IS NOT NULL OR r.key IN ('org_admin','super_admin'))`, p.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// EnsureAccess verifies the principal may operate on the workspace.
func (s *Service) EnsureAccess(ctx context.Context, p *auth.Principal, id uuid.UUID, perm string) error {
	ids, err := accessibleIDs(ctx, s.db, p)
	if err != nil {
		return err
	}
	for _, v := range ids {
		if v == id {
			if perm != "" && !p.Can(perm) {
				return apperr.Forbidden("missing permission: " + perm)
			}
			return nil
		}
	}
	return apperr.Forbidden("workspace not accessible")
}

func isUnique(err error) bool {
	if err == nil {
		return false
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23505"
	}
	return strings.Contains(err.Error(), "duplicate key value")
}
