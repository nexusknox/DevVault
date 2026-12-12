package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nexusknox/devvault/internal/models"
)

// OrganizationRepository persists organizations, their members and their
// invitations. The three tables change together (creating an organization
// adds its owner, accepting an invitation adds a member), so one repository
// covers them and can be bound to a transaction as a unit.
type OrganizationRepository struct {
	db DBTX
}

func NewOrganizationRepository(db DBTX) *OrganizationRepository {
	return &OrganizationRepository{db: db}
}

const orgColumns = `o.id, o.slug, o.display_name, o.description, o.website,
	o.logo_key, o.logo_content_type, o.created_by, o.created_at, o.updated_at`

func scanOrg(row scanner, extra ...any) (*models.Organization, error) {
	var o models.Organization
	var logoKey, logoType sql.NullString
	var createdBy sql.NullInt64
	dest := append([]any{&o.ID, &o.Slug, &o.DisplayName, &o.Description, &o.Website,
		&logoKey, &logoType, &createdBy, &o.CreatedAt, &o.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	o.LogoKey, o.LogoContentType = logoKey.String, logoType.String
	if createdBy.Valid {
		id := createdBy.Int64
		o.CreatedBy = &id
	}
	return &o, nil
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// CreateOrganization inserts o and fills in its ID and timestamps. It
// returns models.ErrDuplicateSlug when the name is used by another
// organization or by a user.
func (r *OrganizationRepository) CreateOrganization(ctx context.Context, o *models.Organization) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO organizations (slug, display_name, description, website, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at, updated_at`,
		o.Slug, o.DisplayName, o.Description, o.Website, o.CreatedBy,
	).Scan(&o.ID, &o.CreatedAt, &o.UpdatedAt)
	switch uniqueViolation(err) {
	case "organizations_slug_key", namespaceTaken:
		return models.ErrDuplicateSlug
	}
	if err != nil {
		return fmt.Errorf("insert organization: %w", err)
	}
	return nil
}

func (r *OrganizationRepository) oneOrg(row *sql.Row) (*models.Organization, error) {
	o, err := scanOrg(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select organization: %w", err)
	}
	return o, nil
}

// GetOrganizationBySlug looks up an organization by name, ignoring case.
func (r *OrganizationRepository) GetOrganizationBySlug(ctx context.Context, slug string) (*models.Organization, error) {
	return r.oneOrg(r.db.QueryRowContext(ctx,
		`SELECT `+orgColumns+` FROM organizations o WHERE lower(o.slug) = lower($1)`, slug))
}

// GetOrganizationByID returns models.ErrNotFound when no organization has id.
func (r *OrganizationRepository) GetOrganizationByID(ctx context.Context, id int64) (*models.Organization, error) {
	return r.oneOrg(r.db.QueryRowContext(ctx, `SELECT `+orgColumns+` FROM organizations o WHERE o.id = $1`, id))
}

// LockOrganization takes a row lock on the organization until the end of
// the current transaction. Membership changes take this lock first so
// that checks such as "at least one owner remains" cannot race.
func (r *OrganizationRepository) LockOrganization(ctx context.Context, id int64) error {
	var got int64
	err := r.db.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return models.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock organization: %w", err)
	}
	return nil
}

// UpdateOrganization saves the editable profile fields of o.
func (r *OrganizationRepository) UpdateOrganization(ctx context.Context, o *models.Organization) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE organizations SET display_name = $2, description = $3, website = $4 WHERE id = $1`,
		o.ID, o.DisplayName, o.Description, o.Website)
	if err != nil {
		return fmt.Errorf("update organization: %w", err)
	}
	return expectOne(res)
}

// SetOrganizationLogo records the logo's storage key and content type. An
// empty key removes the logo.
func (r *OrganizationRepository) SetOrganizationLogo(ctx context.Context, id int64, key, contentType string) error {
	if key == "" {
		contentType = ""
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE organizations SET logo_key = $2, logo_content_type = $3 WHERE id = $1`,
		id, nullString(key), nullString(contentType))
	if err != nil {
		return fmt.Errorf("update organization logo: %w", err)
	}
	return expectOne(res)
}

// DeleteOrganization removes an organization together with its members and
// invitations. It returns models.ErrOwnerHasProjects while the
// organization still owns projects.
func (r *OrganizationRepository) DeleteOrganization(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, id)
	if isForeignKeyViolation(err, "projects_owner_org_id_fkey") {
		return models.ErrOwnerHasProjects
	}
	if err != nil {
		return fmt.Errorf("delete organization: %w", err)
	}
	return expectOne(res)
}
