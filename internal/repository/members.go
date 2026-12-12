package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nexusknox/devvault/internal/models"
)

const memberColumns = `m.organization_id, m.user_id, m.role, m.created_at, m.updated_at, u.username, u.full_name`

func scanMember(row scanner) (*models.OrgMember, error) {
	var m models.OrgMember
	if err := row.Scan(&m.OrganizationID, &m.UserID, &m.Role, &m.CreatedAt, &m.UpdatedAt, &m.Username, &m.FullName); err != nil {
		return nil, err
	}
	return &m, nil
}

// AddMember inserts a membership. It returns models.ErrDuplicateMember when
// the user already belongs to the organization.
func (r *OrganizationRepository) AddMember(ctx context.Context, m *models.OrgMember) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role)
		VALUES ($1, $2, $3)
		RETURNING created_at, updated_at`,
		m.OrganizationID, m.UserID, m.Role,
	).Scan(&m.CreatedAt, &m.UpdatedAt)
	if uniqueViolation(err) == "organization_members_pkey" {
		return models.ErrDuplicateMember
	}
	if err != nil {
		return fmt.Errorf("insert organization member: %w", err)
	}
	return nil
}

// GetMember returns models.ErrNotFound when userID is not a member of orgID.
func (r *OrganizationRepository) GetMember(ctx context.Context, orgID, userID int64) (*models.OrgMember, error) {
	m, err := scanMember(r.db.QueryRowContext(ctx, `SELECT `+memberColumns+`
		FROM organization_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1 AND m.user_id = $2`, orgID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select organization member: %w", err)
	}
	return m, nil
}

// ListMembers returns an organization's members, owners first, then
// administrators, then members, each group ordered by username.
func (r *OrganizationRepository) ListMembers(ctx context.Context, orgID int64) ([]models.OrgMember, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+memberColumns+`
		FROM organization_members m JOIN users u ON u.id = m.user_id
		WHERE m.organization_id = $1
		ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, lower(u.username)`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list organization members: %w", err)
	}
	defer rows.Close()
	var out []models.OrgMember
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, fmt.Errorf("scan organization member: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// CountOwners returns the number of owners of an organization.
func (r *OrganizationRepository) CountOwners(ctx context.Context, orgID int64) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT count(*) FROM organization_members WHERE organization_id = $1 AND role = 'owner'`, orgID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count organization owners: %w", err)
	}
	return n, nil
}

// UpdateMemberRole changes a member's role.
func (r *OrganizationRepository) UpdateMemberRole(ctx context.Context, orgID, userID int64, role models.OrgRole) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE organization_members SET role = $3 WHERE organization_id = $1 AND user_id = $2`, orgID, userID, role)
	if err != nil {
		return fmt.Errorf("update organization member: %w", err)
	}
	return expectOne(res)
}

// RemoveMember deletes a membership, together with the user's explicit
// roles in the organization's projects: project roles in an organization
// project require organization membership. Callers run it inside a
// transaction so both deletions happen together.
func (r *OrganizationRepository) RemoveMember(ctx context.Context, orgID, userID int64) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, userID)
	if err != nil {
		return fmt.Errorf("delete organization member: %w", err)
	}
	if err := expectOne(res); err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `
		DELETE FROM project_members m USING projects p
		WHERE p.id = m.project_id AND p.owner_org_id = $1 AND m.user_id = $2`, orgID, userID)
	if err != nil {
		return fmt.Errorf("delete project memberships: %w", err)
	}
	return nil
}

// ListMembershipsForUser returns the organizations userID belongs to, with
// the user's role and each organization's member count, ordered by name.
func (r *OrganizationRepository) ListMembershipsForUser(ctx context.Context, userID int64) ([]models.Membership, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+orgColumns+`, m.role,
			(SELECT count(*) FROM organization_members c WHERE c.organization_id = o.id)
		FROM organization_members m JOIN organizations o ON o.id = m.organization_id
		WHERE m.user_id = $1
		ORDER BY lower(o.slug)`, userID)
	if err != nil {
		return nil, fmt.Errorf("list memberships: %w", err)
	}
	defer rows.Close()
	var out []models.Membership
	for rows.Next() {
		var ms models.Membership
		o, err := scanOrg(rows, &ms.Role, &ms.MemberCount)
		if err != nil {
			return nil, fmt.Errorf("scan membership: %w", err)
		}
		ms.Organization = *o
		out = append(out, ms)
	}
	return out, rows.Err()
}
