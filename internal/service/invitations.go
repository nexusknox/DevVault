package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/mail"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// InviteInput is the invitation form. Invitee is a username or an email
// address of a registered user.
type InviteInput struct {
	Invitee string
	Role    models.OrgRole
}

// InviteResult describes a newly created invitation. Link contains the raw
// token; it is shown to the inviter once and emailed to the invitee, and
// is never stored.
type InviteResult struct {
	Invitation *models.Invitation
	Link       string
	Emailed    bool
}

// Invite creates an invitation for a registered user and emails it.
// Owners and administrators may invite; only owners may invite owners.
// Email delivery failures are logged and reported in the result but do not
// fail the invitation, since the invitee also sees it in the app.
func (s *OrgService) Invite(ctx context.Context, userID int64, slug string, in InviteInput) (*InviteResult, error) {
	a, err := require(access(ctx, s.store, userID, slug))(authz.OrgInvite)
	if err != nil {
		return nil, err
	}
	in.Invitee = strings.TrimSpace(in.Invitee)
	if !in.Role.Valid() {
		return nil, fieldError("role", "Choose a valid role.")
	}
	if !authz.CanGrantRole(a.Role, in.Role) {
		return nil, fieldError("role", "You cannot invite someone with this role.")
	}
	if in.Invitee == "" {
		return nil, fieldError("invitee", "Enter a username or email address.")
	}

	var invitee *models.User
	if strings.Contains(in.Invitee, "@") {
		invitee, err = s.users.GetByEmail(ctx, validation.NormalizeEmail(in.Invitee))
	} else {
		invitee, err = s.users.GetByUsername(ctx, strings.TrimPrefix(in.Invitee, "@"))
	}
	if errors.Is(err, models.ErrNotFound) {
		return nil, fieldError("invitee", "No registered user has that username or email address.")
	}
	if err != nil {
		return nil, err
	}
	if !invitee.IsActive() {
		return nil, fieldError("invitee", "This user cannot be invited.")
	}
	switch _, err := s.store.GetMember(ctx, a.Org.ID, invitee.ID); {
	case err == nil:
		return nil, fieldError("invitee", "This user is already a member.")
	case !errors.Is(err, models.ErrNotFound):
		return nil, err
	}

	token, hash, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	now := s.now()
	inv := &models.Invitation{
		OrganizationID: a.Org.ID, InviteeID: invitee.ID, InviterID: &userID, Email: invitee.Email,
		Role: in.Role, TokenHash: hash, Status: models.InvitationPending,
		ExpiresAt: now.Add(s.cfg.InvitationTTL), CreatedAt: now,
		OrgSlug: a.Org.Slug, OrgDisplayName: a.Org.DisplayName, InviteeUsername: invitee.Username,
	}
	err = s.inTx(ctx, func(tx OrgStore) error {
		// An expired invitation would otherwise block a new one.
		if err := tx.ExpireInvitationFor(ctx, a.Org.ID, invitee.ID, now); err != nil {
			return err
		}
		return tx.CreateInvitation(ctx, inv)
	})
	if errors.Is(err, models.ErrDuplicateInvitation) {
		return nil, fieldError("invitee", "This user already has a pending invitation.")
	}
	if err != nil {
		return nil, err
	}

	res := &InviteResult{Invitation: inv, Link: s.cfg.BaseURL + "/invitations/" + token}
	inviter, err := s.users.GetByID(ctx, userID)
	if err == nil {
		inv.InviterUsername = inviter.Username
		err = s.mailer.Send(ctx, invitationEmail(inv, res.Link))
	}
	if err != nil {
		s.logger.WarnContext(ctx, "invitation email not delivered", "invitation_id", inv.ID, "err", err)
	} else {
		res.Emailed = true
	}
	s.logger.InfoContext(ctx, "invitation created", "invitation_id", inv.ID, "org_id", a.Org.ID,
		"invitee_id", invitee.ID, "role", in.Role, "by", userID)
	return res, nil
}

func invitationEmail(inv *models.Invitation, link string) mail.Message {
	subject := fmt.Sprintf("@%s invited you to join %s on DevVault", inv.InviterUsername, inv.OrgDisplayName)
	body := fmt.Sprintf(`Hi @%s,

@%s invited you to join the %s (@%s) organization on DevVault as %s.

Review the invitation and accept or decline it here:

%s

You need to be signed in as @%s. This invitation expires on %s.
If you were not expecting it, you can ignore this email.
`, inv.InviteeUsername, inv.InviterUsername, inv.OrgDisplayName, inv.OrgSlug, strings.ToLower(inv.Role.Label()),
		link, inv.InviteeUsername, inv.ExpiresAt.UTC().Format("2 Jan 2006 15:04 MST"))
	return mail.Message{To: inv.Email, Subject: subject, Body: body}
}

// CancelInvitation withdraws a pending invitation. Owners and
// administrators may cancel, but only owners may cancel an invitation to
// become an owner.
func (s *OrgService) CancelInvitation(ctx context.Context, userID int64, slug string, invitationID int64) error {
	return s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgInvite)
		if err != nil {
			return err
		}
		inv, err := tx.GetInvitationForUpdate(ctx, invitationID)
		if err != nil {
			return err
		}
		if inv.OrganizationID != a.Org.ID {
			return models.ErrNotFound
		}
		if !authz.CanGrantRole(a.Role, inv.Role) {
			return ErrForbidden
		}
		if inv.Status != models.InvitationPending {
			return ErrInvitationClosed
		}
		return tx.CloseInvitation(ctx, inv.ID, models.InvitationCancelled, s.now())
	})
}

// PendingInvitations lists the invitations waiting for userID's answer.
func (s *OrgService) PendingInvitations(ctx context.Context, userID int64) ([]models.Invitation, error) {
	return s.store.ListPendingInvitationsForUser(ctx, userID, s.now())
}

// InvitationByToken returns the invitation identified by the token from an
// invitation link. Unknown tokens and invitations addressed to someone else
// both yield models.ErrNotFound, so a leaked link reveals nothing to other
// users. The invitation is returned whatever its status, so the page can
// explain why it can no longer be accepted.
func (s *OrgService) InvitationByToken(ctx context.Context, userID int64, token string) (*models.Invitation, error) {
	hash, err := auth.ParseToken(token)
	if err != nil {
		return nil, models.ErrNotFound
	}
	inv, err := s.store.GetInvitationByTokenHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if inv.InviteeID != userID {
		return nil, models.ErrNotFound
	}
	return inv, nil
}

// respond locks a pending invitation addressed to userID and runs fn. An
// invitation found to be expired is marked as such and ErrInvitationExpired
// is returned after that change has been committed.
func (s *OrgService) respond(ctx context.Context, userID, invitationID int64, fn func(tx OrgStore, inv *models.Invitation) error) error {
	expired := false
	err := s.inTx(ctx, func(tx OrgStore) error {
		inv, err := tx.GetInvitationForUpdate(ctx, invitationID)
		if err != nil {
			return err
		}
		if inv.InviteeID != userID {
			return models.ErrNotFound
		}
		now := s.now()
		if inv.IsExpired(now) {
			expired = true
			if inv.Status == models.InvitationPending {
				return tx.CloseInvitation(ctx, inv.ID, models.InvitationExpired, now)
			}
			return nil
		}
		if inv.Status != models.InvitationPending {
			return ErrInvitationClosed
		}
		return fn(tx, inv)
	})
	if err == nil && expired {
		return ErrInvitationExpired
	}
	return err
}

// AcceptInvitation adds userID to the organization with the invited role
// and closes the invitation. If the user already belongs to the
// organization, the invitation is closed and ErrAlreadyMember is returned
// together with the organization.
func (s *OrgService) AcceptInvitation(ctx context.Context, userID, invitationID int64) (*models.Organization, error) {
	alreadyMember := false
	var orgID int64
	err := s.respond(ctx, userID, invitationID, func(tx OrgStore, inv *models.Invitation) error {
		orgID = inv.OrganizationID
		if err := tx.LockOrganization(ctx, inv.OrganizationID); err != nil {
			return err
		}
		switch _, err := tx.GetMember(ctx, inv.OrganizationID, userID); {
		case err == nil:
			alreadyMember = true
		case errors.Is(err, models.ErrNotFound):
			if err := tx.AddMember(ctx, &models.OrgMember{OrganizationID: inv.OrganizationID, UserID: userID, Role: inv.Role}); err != nil {
				return err
			}
		default:
			return err
		}
		return tx.CloseInvitation(ctx, inv.ID, models.InvitationAccepted, s.now())
	})
	if err != nil {
		return nil, err
	}
	org, err := s.store.GetOrganizationByID(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if alreadyMember {
		return org, ErrAlreadyMember
	}
	s.logger.InfoContext(ctx, "invitation accepted", "invitation_id", invitationID, "org_id", orgID, "user_id", userID)
	return org, nil
}

// DeclineInvitation closes a pending invitation addressed to userID.
func (s *OrgService) DeclineInvitation(ctx context.Context, userID, invitationID int64) error {
	return s.respond(ctx, userID, invitationID, func(tx OrgStore, inv *models.Invitation) error {
		return tx.CloseInvitation(ctx, inv.ID, models.InvitationDeclined, s.now())
	})
}

// ExpireInvitations marks all pending invitations past their expiry as
// expired. It runs as a background job.
func (s *OrgService) ExpireInvitations(ctx context.Context) (int64, error) {
	return s.store.ExpireInvitations(ctx, s.now())
}
