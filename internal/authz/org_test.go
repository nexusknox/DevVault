package authz

import (
	"testing"

	"github.com/nexusknox/devvault/internal/models"
)

const (
	owner  = models.OrgRoleOwner
	admin  = models.OrgRoleAdmin
	member = models.OrgRoleMember
	none   = models.OrgRole("")
)

func TestCanOrg(t *testing.T) {
	want := map[models.OrgRole][]OrgPermission{
		owner:  {OrgView, OrgEdit, OrgInvite, OrgManageMembers, OrgDelete, OrgCreateProject},
		admin:  {OrgView, OrgEdit, OrgInvite, OrgManageMembers, OrgCreateProject},
		member: {OrgView},
		none:   nil,
		"boss": nil,
	}
	all := []OrgPermission{OrgView, OrgEdit, OrgInvite, OrgManageMembers, OrgDelete, OrgCreateProject, "org.unknown"}
	for role, granted := range want {
		set := map[OrgPermission]bool{}
		for _, p := range granted {
			set[p] = true
		}
		for _, p := range all {
			if got := CanOrg(role, p); got != set[p] {
				t.Errorf("CanOrg(%q, %s) = %v", role, p, got)
			}
		}
	}
}

func TestCanManageMember(t *testing.T) {
	cases := []struct {
		actor, target models.OrgRole
		want          bool
	}{
		{owner, owner, true}, {owner, admin, true}, {owner, member, true},
		{admin, owner, false}, {admin, admin, false}, {admin, member, true},
		{member, member, false}, {member, admin, false},
		{none, member, false}, {owner, "boss", false},
	}
	for _, c := range cases {
		if got := CanManageMember(c.actor, c.target); got != c.want {
			t.Errorf("CanManageMember(%q, %q) = %v", c.actor, c.target, got)
		}
	}
}

func TestCanGrantRole(t *testing.T) {
	cases := []struct {
		actor, role models.OrgRole
		want        bool
	}{
		{owner, owner, true}, {owner, admin, true}, {owner, member, true},
		{admin, owner, false}, {admin, admin, true}, {admin, member, true},
		{member, member, false}, {none, member, false}, {owner, "boss", false},
	}
	for _, c := range cases {
		if got := CanGrantRole(c.actor, c.role); got != c.want {
			t.Errorf("CanGrantRole(%q, %q) = %v", c.actor, c.role, got)
		}
	}
}
