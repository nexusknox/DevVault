package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nexusknox/devvault/internal/models"
)

// ProjectRepository persists projects, their members and activity, and
// their repositories, directories and file metadata. These tables change
// together (uploading a file records activity; deleting a project removes
// its repositories), so one repository covers them and can be bound to a
// transaction as a unit.
type ProjectRepository struct {
	db DBTX
}

func NewProjectRepository(db DBTX) *ProjectRepository {
	return &ProjectRepository{db: db}
}

const projectSelect = `SELECT p.id, p.owner_user_id, p.owner_org_id, COALESCE(ou.username, oo.slug, ''),
		p.name, p.description, p.visibility, p.archived_at, p.created_by, p.created_at, p.updated_at
	FROM projects p
	LEFT JOIN users ou ON ou.id = p.owner_user_id
	LEFT JOIN organizations oo ON oo.id = p.owner_org_id`

func scanProject(row scanner) (*models.Project, error) {
	var p models.Project
	err := row.Scan(&p.ID, &p.OwnerUserID, &p.OwnerOrgID, &p.OwnerName, &p.Name, &p.Description,
		&p.Visibility, &p.ArchivedAt, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func oneProject(row *sql.Row) (*models.Project, error) {
	p, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select project: %w", err)
	}
	return p, nil
}

func (r *ProjectRepository) listProjects(ctx context.Context, where string, args ...any) ([]models.Project, error) {
	rows, err := r.db.QueryContext(ctx, projectSelect+` WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []models.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// CreateProject inserts p and fills in its ID and timestamps. It returns
// models.ErrDuplicateProject when the owner already has a project with
// that name, regardless of case.
func (r *ProjectRepository) CreateProject(ctx context.Context, p *models.Project) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO projects (owner_user_id, owner_org_id, name, description, visibility, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, created_at, updated_at`,
		p.OwnerUserID, p.OwnerOrgID, p.Name, p.Description, p.Visibility, p.CreatedBy,
	).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
	switch uniqueViolation(err) {
	case "projects_user_name_key", "projects_org_name_key":
		return models.ErrDuplicateProject
	}
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

// GetProject looks up a project by owner name (a username or an
// organization name) and project name, ignoring case.
func (r *ProjectRepository) GetProject(ctx context.Context, owner, name string) (*models.Project, error) {
	return oneProject(r.db.QueryRowContext(ctx, projectSelect+`
		WHERE lower(p.name) = lower($2)
		  AND (lower(ou.username) = lower($1) OR lower(oo.slug) = lower($1))`, owner, name))
}

// GetProjectByID returns models.ErrNotFound when no project has id.
func (r *ProjectRepository) GetProjectByID(ctx context.Context, id int64) (*models.Project, error) {
	return oneProject(r.db.QueryRowContext(ctx, projectSelect+` WHERE p.id = $1`, id))
}

// LockProject takes a row lock on the project until the end of the
// current transaction, serializing membership and settings changes.
func (r *ProjectRepository) LockProject(ctx context.Context, id int64) error {
	return lockRow(ctx, r.db, `SELECT id FROM projects WHERE id = $1 FOR UPDATE`, id, "project")
}

func lockRow(ctx context.Context, db DBTX, query string, id int64, what string) error {
	var got int64
	err := db.QueryRowContext(ctx, query, id).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return models.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock %s: %w", what, err)
	}
	return nil
}

// UpdateProject saves the project's description and visibility.
func (r *ProjectRepository) UpdateProject(ctx context.Context, p *models.Project) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE projects SET description = $2, visibility = $3 WHERE id = $1`, p.ID, p.Description, p.Visibility)
	if err != nil {
		return fmt.Errorf("update project: %w", err)
	}
	return expectOne(res)
}

// SetProjectArchived archives the project at the given time, or
// unarchives it when at is nil.
func (r *ProjectRepository) SetProjectArchived(ctx context.Context, id int64, at *time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE projects SET archived_at = $2 WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("archive project: %w", err)
	}
	return expectOne(res)
}

// DeleteProject removes a project with its members, activity,
// repositories and file metadata. Stored file contents must be removed
// separately; see StorageKeysForProject.
func (r *ProjectRepository) DeleteProject(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM projects WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	return expectOne(res)
}

// ListProjectsForUser returns the projects userID can work on: personal
// projects, projects of organizations they belong to, and projects they
// were added to. Most recently updated first.
func (r *ProjectRepository) ListProjectsForUser(ctx context.Context, userID int64) ([]models.Project, error) {
	return r.listProjects(ctx, `p.owner_user_id = $1
		OR p.owner_org_id IN (SELECT organization_id FROM organization_members WHERE user_id = $1)
		OR p.id IN (SELECT project_id FROM project_members WHERE user_id = $1)
		ORDER BY p.archived_at IS NOT NULL, p.updated_at DESC, p.id DESC`, userID)
}

// ListProjectsByOrg returns all projects owned by an organization, ordered
// by name.
func (r *ProjectRepository) ListProjectsByOrg(ctx context.Context, orgID int64) ([]models.Project, error) {
	return r.listProjects(ctx, `p.owner_org_id = $1 ORDER BY p.archived_at IS NOT NULL, lower(p.name)`, orgID)
}

// GetOwner resolves a user or organization name to a project owner.
func (r *ProjectRepository) GetOwner(ctx context.Context, name string) (models.ProjectOwner, error) {
	var o models.ProjectOwner
	var userID, orgID sql.NullInt64
	err := r.db.QueryRowContext(ctx, `
		SELECT u.id, NULL::bigint, u.username FROM users u WHERE lower(u.username) = lower($1)
		UNION ALL
		SELECT NULL::bigint, o.id, o.slug FROM organizations o WHERE lower(o.slug) = lower($1)
		LIMIT 1`, name).Scan(&userID, &orgID, &o.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return o, models.ErrNotFound
	}
	if err != nil {
		return o, fmt.Errorf("select project owner: %w", err)
	}
	o.UserID, o.OrgID = userID.Int64, orgID.Int64
	return o, nil
}

// GetOrgRole returns userID's role in orgID, or "" when they are not a
// member.
func (r *ProjectRepository) GetOrgRole(ctx context.Context, orgID, userID int64) (models.OrgRole, error) {
	var role models.OrgRole
	err := r.db.QueryRowContext(ctx,
		`SELECT role FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("select organization role: %w", err)
	}
	return role, nil
}

// ListMembershipsForUser returns the organizations userID belongs to.
func (r *ProjectRepository) ListMembershipsForUser(ctx context.Context, userID int64) ([]models.Membership, error) {
	return NewOrganizationRepository(r.db).ListMembershipsForUser(ctx, userID)
}

// --- members ---

const projectMemberColumns = `m.project_id, m.user_id, m.role, m.added_by, m.created_at, m.updated_at, u.username, u.full_name`

func scanProjectMember(row scanner) (*models.ProjectMember, error) {
	var m models.ProjectMember
	if err := row.Scan(&m.ProjectID, &m.UserID, &m.Role, &m.AddedBy, &m.CreatedAt, &m.UpdatedAt, &m.Username, &m.FullName); err != nil {
		return nil, err
	}
	return &m, nil
}

// AddProjectMember inserts an explicit project role. It returns
// models.ErrDuplicateMember when the user already has one.
func (r *ProjectRepository) AddProjectMember(ctx context.Context, m *models.ProjectMember) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO project_members (project_id, user_id, role, added_by)
		VALUES ($1, $2, $3, $4)
		RETURNING created_at, updated_at`,
		m.ProjectID, m.UserID, m.Role, m.AddedBy,
	).Scan(&m.CreatedAt, &m.UpdatedAt)
	if uniqueViolation(err) == "project_members_pkey" {
		return models.ErrDuplicateMember
	}
	if err != nil {
		return fmt.Errorf("insert project member: %w", err)
	}
	return nil
}

// GetProjectMember returns models.ErrNotFound when userID has no explicit
// role in projectID.
func (r *ProjectRepository) GetProjectMember(ctx context.Context, projectID, userID int64) (*models.ProjectMember, error) {
	m, err := scanProjectMember(r.db.QueryRowContext(ctx, `SELECT `+projectMemberColumns+`
		FROM project_members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = $1 AND m.user_id = $2`, projectID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select project member: %w", err)
	}
	return m, nil
}

// ListProjectMembers returns a project's explicit members, most
// privileged first, then by username.
func (r *ProjectRepository) ListProjectMembers(ctx context.Context, projectID int64) ([]models.ProjectMember, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+projectMemberColumns+`
		FROM project_members m JOIN users u ON u.id = m.user_id
		WHERE m.project_id = $1
		ORDER BY CASE m.role WHEN 'admin' THEN 0 WHEN 'write' THEN 1 ELSE 2 END, lower(u.username)`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project members: %w", err)
	}
	defer rows.Close()
	var out []models.ProjectMember
	for rows.Next() {
		m, err := scanProjectMember(rows)
		if err != nil {
			return nil, fmt.Errorf("scan project member: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// UpdateProjectMemberRole changes an explicit project role.
func (r *ProjectRepository) UpdateProjectMemberRole(ctx context.Context, projectID, userID int64, role models.ProjectRole) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE project_members SET role = $3 WHERE project_id = $1 AND user_id = $2`, projectID, userID, role)
	if err != nil {
		return fmt.Errorf("update project member: %w", err)
	}
	return expectOne(res)
}

// RemoveProjectMember deletes an explicit project role.
func (r *ProjectRepository) RemoveProjectMember(ctx context.Context, projectID, userID int64) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM project_members WHERE project_id = $1 AND user_id = $2`, projectID, userID)
	if err != nil {
		return fmt.Errorf("delete project member: %w", err)
	}
	return expectOne(res)
}

// --- activity ---

// AddActivity appends an entry to a project's history.
func (r *ProjectRepository) AddActivity(ctx context.Context, a *models.Activity) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO project_activity (project_id, actor_id, action, target, created_at)
		VALUES ($1, $2, $3, $4, COALESCE($5, now()))
		RETURNING id, created_at`,
		a.ProjectID, a.ActorID, a.Action, a.Target, nullTime(a.CreatedAt),
	).Scan(&a.ID, &a.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert project activity: %w", err)
	}
	return nil
}

func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}

// ListActivity returns a page of a project's history, newest first.
func (r *ProjectRepository) ListActivity(ctx context.Context, projectID int64, limit, offset int) ([]models.Activity, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.id, a.project_id, a.actor_id, a.action, a.target, a.created_at, COALESCE(u.username, '')
		FROM project_activity a LEFT JOIN users u ON u.id = a.actor_id
		WHERE a.project_id = $1
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT $2 OFFSET $3`, projectID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list project activity: %w", err)
	}
	defer rows.Close()
	var out []models.Activity
	for rows.Next() {
		var a models.Activity
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ActorID, &a.Action, &a.Target, &a.CreatedAt, &a.ActorName); err != nil {
			return nil, fmt.Errorf("scan project activity: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CountActivity returns the number of history entries of a project.
func (r *ProjectRepository) CountActivity(ctx context.Context, projectID int64) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM project_activity WHERE project_id = $1`, projectID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count project activity: %w", err)
	}
	return n, nil
}

// --- storage bookkeeping ---

func (r *ProjectRepository) keys(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list storage keys: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// StorageKeysForProject returns the storage keys of every file in every
// repository of a project, including those of earlier versions.
func (r *ProjectRepository) StorageKeysForProject(ctx context.Context, projectID int64) ([]string, error) {
	return r.keys(ctx, `SELECT f.storage_key FROM repository_files f
		JOIN repositories rp ON rp.id = f.repository_id WHERE rp.project_id = $1
		UNION SELECT v.storage_key FROM file_versions v JOIN repository_files f ON f.id = v.file_id
		JOIN repositories rp ON rp.id = f.repository_id WHERE rp.project_id = $1`, projectID)
}

// ReferencedStorageKeys returns the subset of keys that the database still
// refers to, as repository file contents (current or earlier versions) or
// organization logos.
func (r *ProjectRepository) ReferencedStorageKeys(ctx context.Context, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(keys) == 0 {
		return out, nil
	}
	found, err := r.keys(ctx, `
		SELECT storage_key FROM repository_files WHERE storage_key = ANY($1)
		UNION
		SELECT storage_key FROM file_versions WHERE storage_key = ANY($1)
		UNION
		SELECT logo_key FROM organizations WHERE logo_key = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	for _, k := range found {
		out[k] = true
	}
	return out, nil
}

// isForeignKeyViolation reports whether err is a foreign key violation of
// the named constraint.
func isForeignKeyViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == constraint
}
