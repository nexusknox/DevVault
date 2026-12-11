package service_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

// Compile-time checks that the real implementations satisfy the service
// interfaces.
var (
	_ service.OrgStore     = (*repository.OrganizationRepository)(nil)
	_ service.OrgUserStore = (*repository.UserRepository)(nil)
)

func newPostgresOrgService(t *testing.T) (*service.OrgService, *sql.DB, *testutil.Outbox) {
	t.Helper()
	db := testutil.TestDB(t)
	inTx := func(ctx context.Context, fn func(service.OrgStore) error) error {
		return repository.WithTx(ctx, db, func(tx *sql.Tx) error {
			return fn(repository.NewOrganizationRepository(tx))
		})
	}
	outbox := &testutil.Outbox{}
	svc := service.NewOrgService(repository.NewOrganizationRepository(db), inTx, repository.NewUserRepository(db),
		testutil.NewMemoryFiles(), outbox, service.OrgConfig{BaseURL: "https://devvault.example", InvitationTTL: time.Hour},
		testutil.DiscardLogger())
	return svc, db, outbox
}

func pgUser(t *testing.T, db *sql.DB, name string) *models.User {
	t.Helper()
	u := &models.User{Username: name, Email: name + "@example.com", PasswordHash: "x", Role: models.RoleUser, Status: models.UserActive}
	if err := repository.NewUserRepository(db).Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOrganizationLifecycleWithPostgres(t *testing.T) {
	svc, db, outbox := newPostgresOrgService(t)
	ctx := context.Background()
	owner, bob := pgUser(t, db, "owner"), pgUser(t, db, "bob")

	if _, err := svc.Create(ctx, owner.ID, service.OrgInput{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, bob.ID, service.OrgInput{Slug: "OWNER"}); fieldErrors(t, err)["slug"] == "" {
		t.Error("organization named after a user")
	}

	res, err := svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleAdmin})
	if err != nil || len(outbox.Messages()) != 1 {
		t.Fatalf("invite: %v", err)
	}
	token := tokenFromLink(t, res.Link)
	inv, err := svc.InvitationByToken(ctx, bob.ID, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AcceptInvitation(ctx, bob.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AcceptInvitation(ctx, bob.ID, inv.ID); !errors.Is(err, service.ErrInvitationClosed) {
		t.Errorf("reuse: %v", err)
	}
	page, err := svc.Members(ctx, bob.ID, "acme")
	if err != nil || len(page.Members) != 2 || page.Access.Role != models.OrgRoleAdmin {
		t.Fatalf("members: %+v %v", page, err)
	}

	if err := svc.Leave(ctx, owner.ID, "acme"); !errors.Is(err, service.ErrLastOwner) {
		t.Errorf("last owner leaves: %v", err)
	}
	if err := svc.Delete(ctx, owner.ID, "acme", "acme"); err != nil {
		t.Fatal(err)
	}
	if ms, _ := svc.Memberships(ctx, bob.ID); len(ms) != 0 {
		t.Error("memberships should be gone with the organization")
	}
}

// TestConcurrentOwnerDemotion checks that the organization row lock keeps
// "at least one owner" true when two owners demote each other at once.
func TestConcurrentOwnerDemotion(t *testing.T) {
	svc, db, _ := newPostgresOrgService(t)
	ctx := context.Background()
	a, b := pgUser(t, db, "alice"), pgUser(t, db, "bob")
	o, err := svc.Create(ctx, a.ID, service.OrgInput{Slug: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	orgs := repository.NewOrganizationRepository(db)
	orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: b.ID, Role: models.OrgRoleOwner})

	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = svc.ChangeRole(ctx, pair[0], "acme", pair[1], models.OrgRoleMember)
			}()
		}
		wg.Wait()
		if n, _ := orgs.CountOwners(ctx, o.ID); n != 1 {
			t.Fatalf("round %d: %d owners left (errors %v)", round, n, errs)
		}
		// Restore both owners for the next round.
		orgs.UpdateMemberRole(ctx, o.ID, a.ID, models.OrgRoleOwner)
		orgs.UpdateMemberRole(ctx, o.ID, b.ID, models.OrgRoleOwner)
	}
}

// TestConcurrentAccept checks that an invitation can be used only once
// even when accepted twice at the same moment.
func TestConcurrentAccept(t *testing.T) {
	svc, db, _ := newPostgresOrgService(t)
	ctx := context.Background()
	owner, bob := pgUser(t, db, "owner"), pgUser(t, db, "bob")
	svc.Create(ctx, owner.ID, service.OrgInput{Slug: "acme"})
	res, err := svc.Invite(ctx, owner.ID, "acme", service.InviteInput{Invitee: "bob", Role: models.OrgRoleMember})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = svc.AcceptInvitation(ctx, bob.ID, res.Invitation.ID)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, service.ErrInvitationClosed):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("%d accepts succeeded, want exactly 1", ok)
	}
}
