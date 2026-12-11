package service_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

type orgFixture struct {
	svc    *service.OrgService
	users  *testutil.MemoryUsers
	orgs   *testutil.MemoryOrgs
	files  *testutil.MemoryFiles
	outbox *testutil.Outbox
	clock  *testutil.Clock
}

func newOrgFixture(t *testing.T) *orgFixture {
	t.Helper()
	store := testutil.NewMemoryStore()
	f := &orgFixture{
		users:  store.Users(),
		orgs:   store.Orgs(),
		files:  testutil.NewMemoryFiles(),
		outbox: &testutil.Outbox{},
		clock:  testutil.NewClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)),
	}
	f.svc = service.NewOrgService(f.orgs, store.OrgTx(), f.users, f.files, f.outbox,
		service.OrgConfig{BaseURL: "https://devvault.example/", InvitationTTL: 72 * time.Hour},
		testutil.DiscardLogger(), service.WithClock(f.clock.Now))
	return f
}

func (f *orgFixture) user(t *testing.T, name string) *models.User {
	t.Helper()
	u := &models.User{Username: name, Email: name + "@example.com", PasswordHash: "x", Role: models.RoleUser, Status: models.UserActive}
	if err := f.users.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

// org creates "acme" owned by owner and adds the given members directly.
func (f *orgFixture) org(t *testing.T, owner *models.User, members map[*models.User]models.OrgRole) *models.Organization {
	t.Helper()
	ctx := context.Background()
	o, err := f.svc.Create(ctx, owner.ID, service.OrgInput{Slug: "acme", DisplayName: "Acme Corp"})
	if err != nil {
		t.Fatal(err)
	}
	for u, role := range members {
		if err := f.orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: u.ID, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

func (f *orgFixture) role(t *testing.T, orgID, userID int64) models.OrgRole {
	t.Helper()
	m, err := f.orgs.GetMember(context.Background(), orgID, userID)
	if errors.Is(err, models.ErrNotFound) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return m.Role
}

func TestCreateOrganization(t *testing.T) {
	f := newOrgFixture(t)
	jane := f.user(t, "jane")
	ctx := context.Background()

	o, err := f.svc.Create(ctx, jane.ID, service.OrgInput{
		Slug: " Acme-Labs ", DisplayName: " Acme Labs ", Description: "Line one\r\nLine two", Website: "https://acme.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.Slug != "Acme-Labs" || o.DisplayName != "Acme Labs" || o.Description != "Line one\nLine two" {
		t.Errorf("input not normalized: %+v", o)
	}
	if f.role(t, o.ID, jane.ID) != models.OrgRoleOwner {
		t.Error("creator must become the owner")
	}

	noName, err := f.svc.Create(ctx, jane.ID, service.OrgInput{Slug: "gophers"})
	if err != nil || noName.DisplayName != "gophers" {
		t.Errorf("display name should default to the slug: %+v %v", noName, err)
	}

	cases := map[string]struct {
		in    service.OrgInput
		field string
	}{
		"duplicate (case-insensitive)": {service.OrgInput{Slug: "acme-labs"}, "slug"},
		"taken by a user":              {service.OrgInput{Slug: "JANE"}, "slug"},
		"reserved":                     {service.OrgInput{Slug: "settings"}, "slug"},
		"invalid":                      {service.OrgInput{Slug: "a_b"}, "slug"},
		"long display name":            {service.OrgInput{Slug: "ok-name", DisplayName: strings.Repeat("x", 101)}, "display_name"},
		"control characters":           {service.OrgInput{Slug: "ok-name", DisplayName: "a\x00b"}, "display_name"},
		"long description":             {service.OrgInput{Slug: "ok-name", Description: strings.Repeat("x", 501)}, "description"},
		"script website":               {service.OrgInput{Slug: "ok-name", Website: "javascript:alert(1)"}, "website"},
	}
	for name, c := range cases {
		_, err := f.svc.Create(ctx, jane.ID, c.in)
		if fieldErrors(t, err)[c.field] == "" {
			t.Errorf("%s: expected %s error, got %v", name, c.field, err)
		}
	}

	ms, _ := f.svc.Memberships(ctx, jane.ID)
	if len(ms) != 2 || ms[0].Organization.Slug != "Acme-Labs" || ms[0].Role != models.OrgRoleOwner {
		t.Errorf("Memberships = %+v", ms)
	}
}

func TestNonMembersCannotSeeOrAccessOrganization(t *testing.T) {
	f := newOrgFixture(t)
	owner, outsider := f.user(t, "owner"), f.user(t, "outsider")
	o := f.org(t, owner, nil)
	ctx := context.Background()

	// Every operation reports "not found" to outsiders, so the
	// organization's existence is not revealed.
	checks := map[string]error{
		"get":     func() error { _, err := f.svc.Get(ctx, outsider.ID, "acme"); return err }(),
		"members": func() error { _, err := f.svc.Members(ctx, outsider.ID, "acme"); return err }(),
		"update":  f.svc.Update(ctx, outsider.ID, "acme", service.OrgInput{DisplayName: "Pwned"}),
		"delete":  f.svc.Delete(ctx, outsider.ID, "acme", "acme"),
		"invite": func() error {
			_, err := f.svc.Invite(ctx, outsider.ID, "acme", service.InviteInput{Invitee: "outsider", Role: models.OrgRoleOwner})
			return err
		}(),
		"role":   f.svc.ChangeRole(ctx, outsider.ID, "acme", owner.ID, models.OrgRoleMember),
		"remove": f.svc.RemoveMember(ctx, outsider.ID, "acme", owner.ID),
		"leave":  f.svc.Leave(ctx, outsider.ID, "acme"),
		"logo":   f.svc.SetLogo(ctx, outsider.ID, "acme", bytes.NewReader(pngBytes(t, 8, 8))),
		"view logo": func() error {
			_, _, err := f.svc.Logo(ctx, outsider.ID, "acme")
			return err
		}(),
	}
	for name, err := range checks {
		if !errors.Is(err, models.ErrNotFound) {
			t.Errorf("%s: got %v, want ErrNotFound", name, err)
		}
	}
	if got, _ := f.orgs.GetOrganizationByID(ctx, o.ID); got.DisplayName != "Acme Corp" {
		t.Error("outsider changed the organization")
	}
	if _, err := f.svc.Get(ctx, owner.ID, "missing"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("missing org: %v", err)
	}
}

func TestMemberPermissions(t *testing.T) {
	f := newOrgFixture(t)
	owner, admin, member, other := f.user(t, "owner"), f.user(t, "admin1"), f.user(t, "member"), f.user(t, "member2")
	o := f.org(t, owner, map[*models.User]models.OrgRole{
		admin: models.OrgRoleAdmin, member: models.OrgRoleMember, other: models.OrgRoleMember,
	})
	ctx := context.Background()

	// Ordinary members can view but not change anything.
	a, err := f.svc.Get(ctx, member.ID, "ACME")
	if err != nil || a.Role != models.OrgRoleMember {
		t.Fatalf("member Get: %+v %v", a, err)
	}
	page, err := f.svc.Members(ctx, member.ID, "acme")
	if err != nil || len(page.Members) != 4 || page.Invitations != nil {
		t.Errorf("member Members: %+v %v", page, err)
	}
	for name, err := range map[string]error{
		"update": f.svc.Update(ctx, member.ID, "acme", service.OrgInput{DisplayName: "x"}),
		"invite": func() error {
			_, err := f.svc.Invite(ctx, member.ID, "acme", service.InviteInput{Invitee: "x", Role: models.OrgRoleMember})
			return err
		}(),
		"role":   f.svc.ChangeRole(ctx, member.ID, "acme", other.ID, models.OrgRoleAdmin),
		"remove": f.svc.RemoveMember(ctx, member.ID, "acme", other.ID),
		"delete": f.svc.Delete(ctx, member.ID, "acme", "acme"),
		"logo":   f.svc.RemoveLogo(ctx, member.ID, "acme"),
	} {
		if !errors.Is(err, service.ErrForbidden) {
			t.Errorf("member %s: got %v, want ErrForbidden", name, err)
		}
	}

	// Administrators manage members but not owners or other admins.
	if err := f.svc.Update(ctx, admin.ID, "acme", service.OrgInput{DisplayName: "Acme Inc", Website: "https://acme.example"}); err != nil {
		t.Errorf("admin update: %v", err)
	}
	if err := f.svc.ChangeRole(ctx, admin.ID, "acme", member.ID, models.OrgRoleAdmin); err != nil {
		t.Errorf("admin promotes member: %v", err)
	}
	if err := f.svc.ChangeRole(ctx, admin.ID, "acme", member.ID, models.OrgRoleMember); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin demotes another admin: %v", err)
	}
	if err := f.svc.ChangeRole(ctx, admin.ID, "acme", other.ID, models.OrgRoleOwner); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin creates an owner: %v", err)
	}
	if err := f.svc.ChangeRole(ctx, admin.ID, "acme", owner.ID, models.OrgRoleMember); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin demotes owner: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, admin.ID, "acme", owner.ID); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin removes owner: %v", err)
	}
	if err := f.svc.Delete(ctx, admin.ID, "acme", "acme"); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("admin deletes org: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, admin.ID, "acme", other.ID); err != nil {
		t.Errorf("admin removes member: %v", err)
	}
	if f.role(t, o.ID, other.ID) != "" {
		t.Error("member was not removed")
	}
	if err := f.svc.RemoveMember(ctx, admin.ID, "acme", other.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("removing a non-member: %v", err)
	}
	if err := f.svc.ChangeRole(ctx, admin.ID, "acme", member.ID, "boss"); fieldErrors(t, err)["role"] == "" {
		t.Error("invalid role accepted")
	}

	// Owners can do everything.
	if err := f.svc.ChangeRole(ctx, owner.ID, "acme", admin.ID, models.OrgRoleOwner); err != nil {
		t.Errorf("owner promotes to owner: %v", err)
	}
	if f.role(t, o.ID, admin.ID) != models.OrgRoleOwner {
		t.Error("promotion not saved")
	}
}

func TestLastOwnerProtection(t *testing.T) {
	f := newOrgFixture(t)
	owner, second := f.user(t, "owner"), f.user(t, "second")
	o := f.org(t, owner, nil)
	ctx := context.Background()

	if err := f.svc.ChangeRole(ctx, owner.ID, "acme", owner.ID, models.OrgRoleAdmin); !errors.Is(err, service.ErrLastOwner) {
		t.Errorf("demote last owner: %v", err)
	}
	if err := f.svc.Leave(ctx, owner.ID, "acme"); !errors.Is(err, service.ErrLastOwner) {
		t.Errorf("last owner leaves: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, owner.ID, "acme", owner.ID); !errors.Is(err, service.ErrLastOwner) {
		t.Errorf("last owner removes self: %v", err)
	}

	f.orgs.AddMember(ctx, &models.OrgMember{OrganizationID: o.ID, UserID: second.ID, Role: models.OrgRoleOwner})
	if err := f.svc.ChangeRole(ctx, owner.ID, "acme", owner.ID, models.OrgRoleMember); err != nil {
		t.Fatalf("demote self with another owner present: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, second.ID, "acme", second.ID); !errors.Is(err, service.ErrLastOwner) {
		t.Errorf("new last owner removes self: %v", err)
	}
	if err := f.svc.Leave(ctx, owner.ID, "acme"); err != nil {
		t.Errorf("member leaves: %v", err)
	}
	if n, _ := f.orgs.CountOwners(ctx, o.ID); n != 1 {
		t.Errorf("owners = %d", n)
	}
}

func TestDeleteOrganization(t *testing.T) {
	f := newOrgFixture(t)
	owner := f.user(t, "owner")
	o := f.org(t, owner, nil)
	ctx := context.Background()
	if err := f.svc.SetLogo(ctx, owner.ID, "acme", bytes.NewReader(pngBytes(t, 4, 4))); err != nil {
		t.Fatal(err)
	}

	if err := f.svc.Delete(ctx, owner.ID, "acme", "wrong"); fieldErrors(t, err)["confirm"] == "" {
		t.Error("deletion without confirmation")
	}
	if err := f.svc.Delete(ctx, owner.ID, "acme", "ACME"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.orgs.GetOrganizationByID(ctx, o.ID); !errors.Is(err, models.ErrNotFound) {
		t.Error("organization still exists")
	}
	if keys := f.files.Keys(); len(keys) != 0 {
		t.Errorf("logo files left behind: %v", keys)
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOrganizationLogo(t *testing.T) {
	f := newOrgFixture(t)
	owner, member := f.user(t, "owner"), f.user(t, "member")
	f.org(t, owner, map[*models.User]models.OrgRole{member: models.OrgRoleMember})
	ctx := context.Background()

	if _, _, err := f.svc.Logo(ctx, member.ID, "acme"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("no logo yet: %v", err)
	}
	logo := pngBytes(t, 16, 16)
	if err := f.svc.SetLogo(ctx, owner.ID, "acme", bytes.NewReader(logo)); err != nil {
		t.Fatal(err)
	}
	first := f.files.Keys()
	if len(first) != 1 || !strings.HasPrefix(first[0], "org-logos/") || !strings.HasSuffix(first[0], ".png") {
		t.Fatalf("stored keys = %v", first)
	}
	r, org, err := f.svc.Logo(ctx, member.ID, "acme")
	if err != nil || org.LogoContentType != "image/png" {
		t.Fatalf("member reads logo: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, logo) {
		t.Error("logo content differs")
	}

	// Replacing the logo removes the old file.
	if err := f.svc.SetLogo(ctx, owner.ID, "acme", bytes.NewReader(pngBytes(t, 32, 32))); err != nil {
		t.Fatal(err)
	}
	if keys := f.files.Keys(); len(keys) != 1 || keys[0] == first[0] {
		t.Errorf("old logo not replaced: %v", keys)
	}

	bad := map[string][]byte{
		"empty":     {},
		"svg":       []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
		"html":      []byte(`<html><script>alert(1)</script></html>`),
		"truncated": logo[:20],
		"too large": append(pngBytes(t, 4, 4), make([]byte, service.MaxLogoBytes)...),
		"too wide":  pngBytes(t, 4097, 1),
	}
	for name, data := range bad {
		if err := f.svc.SetLogo(ctx, owner.ID, "acme", bytes.NewReader(data)); fieldErrors(t, err)["logo"] == "" {
			t.Errorf("%s logo accepted: %v", name, err)
		}
	}
	if len(f.files.Keys()) != 1 {
		t.Error("rejected uploads must not leave files behind")
	}

	if err := f.svc.RemoveLogo(ctx, owner.ID, "acme"); err != nil {
		t.Fatal(err)
	}
	if len(f.files.Keys()) != 0 {
		t.Error("logo file not deleted")
	}
}
