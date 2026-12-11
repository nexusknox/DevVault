package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nexusknox/devvault/internal/models"
)

const invitationSelect = `SELECT i.id, i.organization_id, i.invitee_id, i.inviter_id, i.email, i.role,
		i.token_hash, i.status, i.expires_at, i.closed_at, i.created_at, i.updated_at,
		o.slug, o.display_name, invitee.username, COALESCE(inviter.username, '')
	FROM organization_invitations i
	JOIN organizations o ON o.id = i.organization_id
	JOIN users invitee ON invitee.id = i.invitee_id
	LEFT JOIN users inviter ON inviter.id = i.inviter_id`

func scanInvitation(row scanner) (*models.Invitation, error) {
	var inv models.Invitation
	var inviterID sql.NullInt64
	var closedAt sql.NullTime
	err := row.Scan(&inv.ID, &inv.OrganizationID, &inv.InviteeID, &inviterID, &inv.Email, &inv.Role,
		&inv.TokenHash, &inv.Status, &inv.ExpiresAt, &closedAt, &inv.CreatedAt, &inv.UpdatedAt,
		&inv.OrgSlug, &inv.OrgDisplayName, &inv.InviteeUsername, &inv.InviterUsername)
	if err != nil {
		return nil, err
	}
	if inviterID.Valid {
		id := inviterID.Int64
		inv.InviterID = &id
	}
	if closedAt.Valid {
		t := closedAt.Time
		inv.ClosedAt = &t
	}
	return &inv, nil
}

func (r *OrganizationRepository) oneInvitation(row *sql.Row) (*models.Invitation, error) {
	inv, err := scanInvitation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select invitation: %w", err)
	}
	return inv, nil
}

func (r *OrganizationRepository) listInvitations(ctx context.Context, where string, args ...any) ([]models.Invitation, error) {
	rows, err := r.db.QueryContext(ctx, invitationSelect+` WHERE `+where+` ORDER BY i.created_at DESC, i.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list invitations: %w", err)
	}
	defer rows.Close()
	var out []models.Invitation
	for rows.Next() {
		inv, err := scanInvitation(rows)
		if err != nil {
			return nil, fmt.Errorf("scan invitation: %w", err)
		}
		out = append(out, *inv)
	}
	return out, rows.Err()
}

// CreateInvitation inserts inv as a pending invitation and fills in its ID
// and timestamps. It returns models.ErrDuplicateInvitation when the invitee
// already has a pending invitation to the organization.
func (r *OrganizationRepository) CreateInvitation(ctx context.Context, inv *models.Invitation) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO organization_invitations
			(organization_id, invitee_id, inviter_id, email, role, token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, status, updated_at`,
		inv.OrganizationID, inv.InviteeID, inv.InviterID, inv.Email, inv.Role, inv.TokenHash, inv.ExpiresAt, inv.CreatedAt,
	).Scan(&inv.ID, &inv.Status, &inv.UpdatedAt)
	if uniqueViolation(err) == "organization_invitations_pending_key" {
		return models.ErrDuplicateInvitation
	}
	if err != nil {
		return fmt.Errorf("insert invitation: %w", err)
	}
	return nil
}

// GetInvitation returns models.ErrNotFound when no invitation has id.
func (r *OrganizationRepository) GetInvitation(ctx context.Context, id int64) (*models.Invitation, error) {
	return r.oneInvitation(r.db.QueryRowContext(ctx, invitationSelect+` WHERE i.id = $1`, id))
}

// GetInvitationForUpdate is GetInvitation plus a row lock on the
// invitation until the end of the current transaction, so it cannot be
// accepted, declined or cancelled twice concurrently.
func (r *OrganizationRepository) GetInvitationForUpdate(ctx context.Context, id int64) (*models.Invitation, error) {
	return r.oneInvitation(r.db.QueryRowContext(ctx, invitationSelect+` WHERE i.id = $1 FOR UPDATE OF i`, id))
}

// GetInvitationByTokenHash looks up an invitation by the hash of its token.
func (r *OrganizationRepository) GetInvitationByTokenHash(ctx context.Context, hash []byte) (*models.Invitation, error) {
	return r.oneInvitation(r.db.QueryRowContext(ctx, invitationSelect+` WHERE i.token_hash = $1`, hash))
}

// ListPendingInvitationsForOrg returns an organization's invitations that
// are still pending and unexpired at now, newest first.
func (r *OrganizationRepository) ListPendingInvitationsForOrg(ctx context.Context, orgID int64, now time.Time) ([]models.Invitation, error) {
	return r.listInvitations(ctx, `i.organization_id = $1 AND i.status = 'pending' AND i.expires_at > $2`, orgID, now)
}

// ListPendingInvitationsForUser returns the invitations addressed to
// userID that are still pending and unexpired at now, newest first.
func (r *OrganizationRepository) ListPendingInvitationsForUser(ctx context.Context, userID int64, now time.Time) ([]models.Invitation, error) {
	return r.listInvitations(ctx, `i.invitee_id = $1 AND i.status = 'pending' AND i.expires_at > $2`, userID, now)
}

// CloseInvitation moves a pending invitation to status. It returns
// models.ErrNotFound when the invitation does not exist or is no longer
// pending, so an invitation can only be closed once.
func (r *OrganizationRepository) CloseInvitation(ctx context.Context, id int64, status models.InvitationStatus, at time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE organization_invitations SET status = $2, closed_at = $3
		WHERE id = $1 AND status = 'pending'`, id, status, at)
	if err != nil {
		return fmt.Errorf("close invitation: %w", err)
	}
	return expectOne(res)
}

// ExpireInvitations marks every pending invitation that expired at or
// before now as expired and returns how many were changed.
func (r *OrganizationRepository) ExpireInvitations(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE organization_invitations SET status = 'expired', closed_at = $1
		WHERE status = 'pending' AND expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("expire invitations: %w", err)
	}
	return res.RowsAffected()
}

// ExpireInvitationFor marks an expired pending invitation from orgID to
// inviteeID as expired, so that a new invitation can be created.
func (r *OrganizationRepository) ExpireInvitationFor(ctx context.Context, orgID, inviteeID int64, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `UPDATE organization_invitations SET status = 'expired', closed_at = $3
		WHERE organization_id = $1 AND invitee_id = $2 AND status = 'pending' AND expires_at <= $3`, orgID, inviteeID, now)
	if err != nil {
		return fmt.Errorf("expire invitation: %w", err)
	}
	return nil
}
