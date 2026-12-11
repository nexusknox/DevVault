package repository_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/testutil"
)

func createOrg(t *testing.T, repo *repository.OrganizationRepository, slug string, owner *models.User) *models.Organization {
	t.Helper()
	o := &models.Organization{Slug: slug, DisplayName: slug + " Inc", CreatedBy: &owner.ID}
	if err := repo.CreateOrganization(context.Background(), o); err != nil {
		t.Fatalf("create org %s: %v", slug, err)
	}
	if err := repo.AddMember(context.Background(), &models.OrgMember{OrganizationID: o.ID, UserID: owner.ID, Role: models.OrgRoleOwner}); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestOrganizationRepository(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	ctx := context.Background()

	jane := newUser("jane")
	users.Create(ctx, jane)
	o := createOrg(t, orgs, "Acme-Labs", jane)
	if o.ID == 0 || o.CreatedAt.IsZero() {
		t.Fatalf("ID/timestamps not populated: %+v", o)
	}

	if err := orgs.CreateOrganization(ctx, &models.Organization{Slug: "ACME-labs", DisplayName: "x"}); !errors.Is(err, models.ErrDuplicateSlug) {
		t.Errorf("duplicate slug (case-insensitive): %v", err)
	}
	for name, bad := range map[string]*models.Organization{
		"invalid slug":     {Slug: "a--b", DisplayName: "x"},
		"blank name":       {Slug: "blank", DisplayName: "  "},
		"non-http website": {Slug: "web", DisplayName: "x", Website: "javascript:alert(1)"},
	} {
		if err := orgs.CreateOrganization(ctx, bad); err == nil {
			t.Errorf("%s should be rejected by the schema", name)
		}
	}

	got, err := orgs.GetOrganizationBySlug(ctx, "acme-LABS")
	if err != nil || got.ID != o.ID || got.Slug != "Acme-Labs" || got.CreatedBy == nil || *got.CreatedBy != jane.ID {
		t.Fatalf("GetOrganizationBySlug: %+v %v", got, err)
	}
	if _, err := orgs.GetOrganizationBySlug(ctx, "nope"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("missing org: %v", err)
	}

	got.DisplayName, got.Description, got.Website = "Acme Laboratories", "We build things", "https://acme.example"
	if err := orgs.UpdateOrganization(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := orgs.SetOrganizationLogo(ctx, o.ID, "org-logos/1-abc.png", "image/png"); err != nil {
		t.Fatal(err)
	}
	got, _ = orgs.GetOrganizationByID(ctx, o.ID)
	if got.DisplayName != "Acme Laboratories" || got.Website != "https://acme.example" || !got.HasLogo() || got.LogoContentType != "image/png" {
		t.Errorf("update not persisted: %+v", got)
	}
	if err := orgs.SetOrganizationLogo(ctx, o.ID, "org-logos/x.svg", "image/svg+xml"); err == nil {
		t.Error("SVG logos must be rejected by the schema")
	}
	if err := orgs.SetOrganizationLogo(ctx, o.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ = orgs.GetOrganizationByID(ctx, o.ID); got.HasLogo() {
		t.Error("logo should be removed")
	}

	// Locking requires a transaction; outside one it still validates existence.
	if err := orgs.LockOrganization(ctx, 999999); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("lock missing org: %v", err)
	}
}

func TestSharedNamespace(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	ctx := context.Background()

	jane := newUser("jane")
	users.Create(ctx, jane)
	if err := orgs.CreateOrganization(ctx, &models.Organization{Slug: "JANE", DisplayName: "x"}); !errors.Is(err, models.ErrDuplicateSlug) {
		t.Errorf("org named after a user: %v", err)
	}
	createOrg(t, orgs, "gophers", jane)
	u := newUser("Gophers")
	u.Email = "g@example.com"
	if err := users.Create(ctx, u); !errors.Is(err, models.ErrDuplicateUsername) {
		t.Errorf("user named after an org: %v", err)
	}
}

func TestOrganizationMembers(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	ctx := context.Background()

	owner, bob, carol := newUser("owner"), newUser("bob"), newUser("carol")
	for _, u := range []*models.User{owner, bob, carol} {
		users.Create(ctx, u)
	}
	o := createOrg(t, orgs, "acme", owner)
	other := createOrg(t, orgs, "zeta", bob)

	if err := orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: carol.ID, Role: models.OrgRoleMember}); err != nil {
		t.Fatal(err)
	}
	if err := orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: bob.ID, Role: models.OrgRoleAdmin}); err != nil {
		t.Fatal(err)
	}
	if err := orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: bob.ID, Role: models.OrgRoleMember}); !errors.Is(err, models.ErrDuplicateMember) {
		t.Errorf("duplicate member: %v", err)
	}
	if err := orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: carol.ID, Role: "boss"}); err == nil {
		t.Error("unknown role must be rejected")
	}

	list, err := orgs.ListMembers(ctx, o.ID)
	if err != nil || len(list) != 3 || list[0].Username != "owner" || list[1].Username != "bob" || list[2].Username != "carol" {
		t.Fatalf("ListMembers should order owner, admin, member: %+v %v", list, err)
	}
	m, err := orgs.GetMember(ctx, o.ID, bob.ID)
	if err != nil || m.Role != models.OrgRoleAdmin || m.Username != "bob" {
		t.Errorf("GetMember: %+v %v", m, err)
	}
	if _, err := orgs.GetMember(ctx, other.ID, carol.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("non-member: %v", err)
	}

	if n, _ := orgs.CountOwners(ctx, o.ID); n != 1 {
		t.Errorf("owners = %d", n)
	}
	if err := orgs.UpdateMemberRole(ctx, o.ID, bob.ID, models.OrgRoleOwner); err != nil {
		t.Fatal(err)
	}
	if n, _ := orgs.CountOwners(ctx, o.ID); n != 2 {
		t.Errorf("owners after promotion = %d", n)
	}

	ms, err := orgs.ListMembershipsForUser(ctx, bob.ID)
	if err != nil || len(ms) != 2 || ms[0].Organization.Slug != "acme" || ms[0].Role != models.OrgRoleOwner ||
		ms[0].MemberCount != 3 || ms[1].Organization.Slug != "zeta" || ms[1].MemberCount != 1 {
		t.Errorf("ListMembershipsForUser: %+v %v", ms, err)
	}

	if err := orgs.RemoveMember(ctx, o.ID, carol.ID); err != nil {
		t.Fatal(err)
	}
	if err := orgs.RemoveMember(ctx, o.ID, carol.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("removing twice: %v", err)
	}

	// Deleting a user removes their memberships; deleting an organization
	// removes its members.
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := orgs.GetMember(ctx, o.ID, bob.ID); !errors.Is(err, models.ErrNotFound) {
		t.Error("membership should be deleted with its user")
	}
	if err := orgs.DeleteOrganization(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT count(*) FROM organization_members WHERE organization_id = $1`, o.ID).Scan(&n)
	if n != 0 {
		t.Errorf("%d memberships left after deleting the organization", n)
	}
}

func TestInvitations(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	ctx := context.Background()

	owner, bob := newUser("owner"), newUser("bob")
	users.Create(ctx, owner)
	users.Create(ctx, bob)
	o := createOrg(t, orgs, "acme", owner)
	now := time.Now().UTC().Truncate(time.Microsecond)

	mk := func(ttl time.Duration) (*models.Invitation, error) {
		_, hash, _ := auth.NewToken()
		inv := &models.Invitation{OrganizationID: o.ID, InviteeID: bob.ID, InviterID: &owner.ID, Email: bob.Email,
			Role: models.OrgRoleAdmin, TokenHash: hash, ExpiresAt: now.Add(ttl), CreatedAt: now}
		return inv, orgs.CreateInvitation(ctx, inv)
	}
	inv, err := mk(time.Hour)
	if err != nil || inv.ID == 0 || inv.Status != models.InvitationPending {
		t.Fatalf("CreateInvitation: %+v %v", inv, err)
	}
	if _, err := mk(time.Hour); !errors.Is(err, models.ErrDuplicateInvitation) {
		t.Errorf("second pending invitation: %v", err)
	}

	got, err := orgs.GetInvitationByTokenHash(ctx, inv.TokenHash)
	if err != nil || got.ID != inv.ID || got.OrgSlug != "acme" || got.InviteeUsername != "bob" ||
		got.InviterUsername != "owner" || got.Role != models.OrgRoleAdmin || got.ClosedAt != nil {
		t.Fatalf("GetInvitationByTokenHash: %+v %v", got, err)
	}
	if l, _ := orgs.ListPendingInvitationsForOrg(ctx, o.ID, now); len(l) != 1 {
		t.Errorf("pending for org = %d", len(l))
	}
	if l, _ := orgs.ListPendingInvitationsForUser(ctx, bob.ID, now); len(l) != 1 {
		t.Errorf("pending for user = %d", len(l))
	}
	if l, _ := orgs.ListPendingInvitationsForUser(ctx, bob.ID, now.Add(2*time.Hour)); len(l) != 0 {
		t.Error("expired invitations must not be listed as pending")
	}

	if err := orgs.CloseInvitation(ctx, inv.ID, models.InvitationDeclined, now); err != nil {
		t.Fatal(err)
	}
	if err := orgs.CloseInvitation(ctx, inv.ID, models.InvitationAccepted, now); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("closing a closed invitation: %v", err)
	}
	got, _ = orgs.GetInvitation(ctx, inv.ID)
	if got.Status != models.InvitationDeclined || got.ClosedAt == nil {
		t.Errorf("close not persisted: %+v", got)
	}

	// A closed invitation no longer blocks a new one.
	short, err := mk(time.Minute)
	if err != nil {
		t.Fatalf("re-invite after decline: %v", err)
	}
	if err := orgs.ExpireInvitationFor(ctx, o.ID, bob.ID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, _ := orgs.GetInvitation(ctx, short.ID); got.Status != models.InvitationExpired {
		t.Errorf("status after ExpireInvitationFor = %s", got.Status)
	}
	mk(time.Minute)
	if n, err := orgs.ExpireInvitations(ctx, now.Add(2*time.Minute)); err != nil || n != 1 {
		t.Errorf("ExpireInvitations = %d, %v", n, err)
	}

	// The inviter is kept as history but set to NULL when deleted.
	db.ExecContext(ctx, `DELETE FROM organization_members WHERE user_id = $1`, owner.ID)
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = orgs.GetInvitation(ctx, inv.ID)
	if got.InviterID != nil || got.InviterUsername != "" {
		t.Errorf("inviter should be cleared: %+v", got)
	}
}

func TestInvitationLockingInTransaction(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	ctx := context.Background()
	owner, bob := newUser("owner"), newUser("bob")
	users.Create(ctx, owner)
	users.Create(ctx, bob)
	o := createOrg(t, orgs, "acme", owner)

	_, hash, _ := auth.NewToken()
	now := time.Now()
	inv := &models.Invitation{OrganizationID: o.ID, InviteeID: bob.ID, Email: bob.Email, Role: models.OrgRoleMember,
		TokenHash: hash, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := orgs.CreateInvitation(ctx, inv); err != nil {
		t.Fatal(err)
	}

	// A failing transaction is rolled back.
	sentinel := errors.New("boom")
	err := repository.WithTx(ctx, db, func(tx *sql.Tx) error {
		r := repository.NewOrganizationRepository(tx)
		if err := r.LockOrganization(ctx, o.ID); err != nil {
			return err
		}
		if _, err := r.GetInvitationForUpdate(ctx, inv.ID); err != nil {
			return err
		}
		if err := r.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: bob.ID, Role: models.OrgRoleMember}); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WithTx error = %v", err)
	}
	if _, err := orgs.GetMember(ctx, o.ID, bob.ID); !errors.Is(err, models.ErrNotFound) {
		t.Error("membership should have been rolled back")
	}
}
