package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
)

func tokenFromLink(t *testing.T, link string) string {
	t.Helper()
	const prefix = "https://devvault.example/invitations/"
	if !strings.HasPrefix(link, prefix) {
		t.Fatalf("unexpected link %q", link)
	}
	return strings.TrimPrefix(link, prefix)
}

func TestInviteAndAccept(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob := f.user(t, "owner"), f.user(t, "bob")
	o := f.org(t, owner, nil)
	ctx := context.Background()

	res, err := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: " Bob@Example.com ", Role: models.OrgRoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Emailed || res.Invitation.ExpiresAt != f.clock.Now().Add(72*time.Hour) {
		t.Errorf("result: %+v", res)
	}
	token := tokenFromLink(t, res.Link)
	stored, _ := f.orgs.GetInvitation(ctx, res.Invitation.ID)
	if strings.Contains(string(stored.TokenHash), token) || len(stored.TokenHash) != 32 {
		t.Error("only the token hash may be stored")
	}

	msgs := f.outbox.Messages()
	if len(msgs) != 1 || msgs[0].To != "bob@example.com" || !strings.Contains(msgs[0].Body, res.Link) ||
		!strings.Contains(msgs[0].Subject, "@owner") || !strings.Contains(msgs[0].Body, "administrator") {
		t.Fatalf("email: %+v", msgs)
	}

	pending, _ := f.svc.PendingInvitations(ctx, bob.ID)
	if len(pending) != 1 || pending[0].OrgSlug != "acme" || pending[0].InviterUsername != "owner" {
		t.Errorf("PendingInvitations: %+v", pending)
	}
	members, _ := f.svc.Members(ctx, owner.ID, "acme")
	if len(members.Invitations) != 1 {
		t.Errorf("org should list the pending invitation: %+v", members.Invitations)
	}

	inv, err := f.svc.InvitationByToken(ctx, bob.ID, token)
	if err != nil || inv.ID != res.Invitation.ID {
		t.Fatalf("InvitationByToken: %v", err)
	}
	org, err := f.svc.AcceptInvitation(ctx, bob.ID, inv.ID)
	if err != nil || org.ID != o.ID {
		t.Fatalf("accept: %v", err)
	}
	if f.role(t, o.ID, bob.ID) != models.OrgRoleAdmin {
		t.Error("invitee should join with the invited role")
	}
	if got, _ := f.orgs.GetInvitation(ctx, inv.ID); got.Status != models.InvitationAccepted || got.ClosedAt == nil {
		t.Errorf("invitation not closed: %+v", got)
	}

	// The link cannot be reused.
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, inv.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("reused invitation: %v", err)
	}
	if err := f.svc.DeclineInvitation(ctx, bob.ID, inv.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("decline after accept: %v", err)
	}
}

func TestInviteValidation(t *testing.T) {
	f := newOrgFixture(t)
	owner, admin, member, suspended := f.user(t, "owner"), f.user(t, "admin1"), f.user(t, "member"), f.user(t, "gone")
	f.user(t, "bob")
	f.users.SetStatus(suspended.ID, models.UserSuspended)
	f.org(t, owner, map[*models.User]models.OrgRole{admin: models.OrgRoleAdmin, member: models.OrgRoleMember})
	ctx := context.Background()

	cases := map[string]struct {
		actor *models.User
		in    service.InviteInput
		field string
	}{
		"unknown user":        {owner, service.InviteInput{Invitee: "nobody", Role: models.OrgRoleMember}, "invitee"},
		"unknown email":       {owner, service.InviteInput{Invitee: "nobody@example.com", Role: models.OrgRoleMember}, "invitee"},
		"blank":               {owner, service.InviteInput{Invitee: "  ", Role: models.OrgRoleMember}, "invitee"},
		"already a member":    {owner, service.InviteInput{Invitee: "member", Role: models.OrgRoleMember}, "invitee"},
		"self":                {owner, service.InviteInput{Invitee: "@owner", Role: models.OrgRoleMember}, "invitee"},
		"suspended":           {owner, service.InviteInput{Invitee: "gone", Role: models.OrgRoleMember}, "invitee"},
		"invalid role":        {owner, service.InviteInput{Invitee: "bob", Role: "boss"}, "role"},
		"admin invites owner": {admin, service.InviteInput{Invitee: "bob", Role: models.OrgRoleOwner}, "role"},
		"missing role":        {owner, service.InviteInput{Invitee: "bob", Role: ""}, "role"},
	}
	for name, c := range cases {
		_, err := f.svc.Invite(ctx, c.actor.ID, "acme", c.in)
		if fieldErrors(t, err)[c.field] == "" {
			t.Errorf("%s: expected %s error, got %v", name, c.field, err)
		}
	}
	if _, err := f.svc.Invite(ctx, member.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember}); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("member invites: %v", err)
	}

	if _, err := f.svc.Invite(ctx, admin.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleAdmin}); err != nil {
		t.Fatalf("admin invites admin: %v", err)
	}
	_, err := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "BOB", Role: models.OrgRoleMember})
	if fieldErrors(t, err)["invitee"] == "" {
		t.Error("second pending invitation accepted")
	}
}

func TestInvitationWrongUser(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob, mallory := f.user(t, "owner"), f.user(t, "bob"), f.user(t, "mallory")
	o := f.org(t, owner, nil)
	ctx := context.Background()
	res, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleOwner})
	token := tokenFromLink(t, res.Link)

	if _, err := f.svc.InvitationByToken(ctx, mallory.ID, token); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("someone else's link: %v", err)
	}
	if _, err := f.svc.AcceptInvitation(ctx, mallory.ID, res.Invitation.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("accept someone else's invitation: %v", err)
	}
	if err := f.svc.DeclineInvitation(ctx, mallory.ID, res.Invitation.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("decline someone else's invitation: %v", err)
	}
	if f.role(t, o.ID, mallory.ID) != "" {
		t.Fatal("mallory joined the organization")
	}
	for _, bad := range []string{"", "not-a-token", strings.Repeat("A", 43), token + "x"} {
		if _, err := f.svc.InvitationByToken(ctx, bob.ID, bad); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("token %q: %v", bad, err)
		}
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, 999999); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("unknown invitation: %v", err)
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, res.Invitation.ID); err != nil {
		t.Errorf("the right user can still accept: %v", err)
	}
}

func TestInvitationExpiry(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob, carol := f.user(t, "owner"), f.user(t, "bob"), f.user(t, "carol")
	o := f.org(t, owner, nil)
	ctx := context.Background()
	res, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})
	toCarol, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "carol", Role: models.OrgRoleMember})

	f.clock.Advance(72 * time.Hour)
	if pending, _ := f.svc.PendingInvitations(ctx, bob.ID); len(pending) != 0 {
		t.Error("expired invitations must not be listed")
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, res.Invitation.ID); !errors.Is(err, service.ErrInvitationExpired) {
		t.Fatalf("accept expired: %v", err)
	}
	if f.role(t, o.ID, bob.ID) != "" {
		t.Error("expired invitation granted membership")
	}
	if got, _ := f.orgs.GetInvitation(ctx, res.Invitation.ID); got.Status != models.InvitationExpired {
		t.Errorf("status = %s, want expired", got.Status)
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, res.Invitation.ID); !errors.Is(err, service.ErrInvitationExpired) {
		t.Errorf("accept again: %v", err)
	}

	// The background job expires the rest.
	if n, err := f.svc.ExpireInvitations(ctx); err != nil || n != 1 {
		t.Errorf("ExpireInvitations = %d, %v", n, err)
	}
	if err := f.svc.DeclineInvitation(ctx, carol.ID, toCarol.Invitation.ID); !errors.Is(err, service.ErrInvitationExpired) {
		t.Errorf("decline expired: %v", err)
	}

	// An expired invitation does not block a fresh one.
	again, err := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})
	if err != nil {
		t.Fatalf("re-invite: %v", err)
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, again.Invitation.ID); err != nil {
		t.Errorf("accept fresh invitation: %v", err)
	}
}

func TestInvitationExpiresExactlyAtDeadline(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob := f.user(t, "owner"), f.user(t, "bob")
	f.org(t, owner, nil)
	ctx := context.Background()
	res, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})

	f.clock.Advance(72*time.Hour - time.Second)
	if err := f.svc.DeclineInvitation(ctx, bob.ID, res.Invitation.ID); err != nil {
		t.Errorf("one second before expiry: %v", err)
	}
}

func TestDeclineAndCancelInvitation(t *testing.T) {
	f := newOrgFixture(t)
	owner, admin, member, bob, carol := f.user(t, "owner"), f.user(t, "admin1"), f.user(t, "member"), f.user(t, "bob"), f.user(t, "carol")
	o := f.org(t, owner, map[*models.User]models.OrgRole{admin: models.OrgRoleAdmin, member: models.OrgRoleMember})
	ctx := context.Background()

	toBob, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})
	if err := f.svc.DeclineInvitation(ctx, bob.ID, toBob.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	if f.role(t, o.ID, bob.ID) != "" {
		t.Error("declining must not add the member")
	}
	if _, err := f.svc.AcceptInvitation(ctx, bob.ID, toBob.Invitation.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("accept after decline: %v", err)
	}

	ownerInvite, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "carol", Role: models.OrgRoleOwner})
	if err := f.svc.CancelInvitation(ctx, member.ID, "acme", ownerInvite.Invitation.ID); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("member cancels: %v", err)
	}
	if err := f.svc.CancelInvitation(ctx, admin.ID, "acme", ownerInvite.Invitation.ID); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin cancels an owner invitation: %v", err)
	}
	if err := f.svc.CancelInvitation(ctx, owner.ID, "acme", ownerInvite.Invitation.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CancelInvitation(ctx, owner.ID, "acme", ownerInvite.Invitation.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("cancel twice: %v", err)
	}
	if _, err := f.svc.AcceptInvitation(ctx, carol.ID, ownerInvite.Invitation.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("accept cancelled: %v", err)
	}

	// An invitation from one organization cannot be cancelled through another.
	if _, err := f.svc.Create(ctx, carol.ID, service.OrgInput{Slug: "other"}); err != nil {
		t.Fatal(err)
	}
	adminInvite, _ := f.svc.Invite(ctx, admin.ID, "acme", service.InviteInput{Invitee: "carol", Role: models.OrgRoleMember})
	if err := f.svc.CancelInvitation(ctx, carol.ID, "other", adminInvite.Invitation.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("cross-organization cancel: %v", err)
	}
	if err := f.svc.CancelInvitation(ctx, admin.ID, "acme", adminInvite.Invitation.ID); err != nil {
		t.Errorf("admin cancels member invitation: %v", err)
	}
}

func TestAcceptWhenAlreadyMember(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob := f.user(t, "owner"), f.user(t, "bob")
	o := f.org(t, owner, nil)
	ctx := context.Background()
	res, _ := f.svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleAdmin})

	// Bob joins some other way before answering.
	f.orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: bob.ID, Role: models.OrgRoleMember})

	org, err := f.svc.AcceptInvitation(ctx, bob.ID, res.Invitation.ID)
	if !errors.Is(err, service.ErrAlreadyMember) || org == nil || org.ID != o.ID {
		t.Fatalf("accept as member: %v", err)
	}
	if f.role(t, o.ID, bob.ID) != models.OrgRoleMember {
		t.Error("existing role must not change")
	}
	if got, _ := f.orgs.GetInvitation(ctx, res.Invitation.ID); got.Status != models.InvitationAccepted {
		t.Errorf("invitation should be closed, status %s", got.Status)
	}
}

func TestInviteSurvivesEmailFailure(t *testing.T) {
	f := newOrgFixture(t)
	owner, bob := f.user(t, "owner"), f.user(t, "bob")
	f.org(t, owner, nil)
	f.outbox.Err = errors.New("smtp down")

	res, err := f.svc.Invite(context.Background(), owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})
	if err != nil || res.Emailed {
		t.Fatalf("invite with failing mailer: %+v %v", res, err)
	}
	if pending, _ := f.svc.PendingInvitations(context.Background(), bob.ID); len(pending) != 1 {
		t.Error("invitation must still be created")
	}
}
