package authz

import "github.com/nexusknox/devvault/internal/models"

// OrgPermission is a capability inside one organization. It is granted by
// the user's organization role, independently of their platform role.
type OrgPermission string

const (
	// OrgView allows seeing the organization, its members and its logo.
	OrgView OrgPermission = "org.view"
	// OrgEdit allows changing the organization's profile, logo and settings.
	OrgEdit OrgPermission = "org.edit"
	// OrgInvite allows inviting users and cancelling pending invitations.
	OrgInvite OrgPermission = "org.invite"
	// OrgManageMembers allows changing roles and removing members, subject
	// to CanManageMember and CanGrantRole.
	OrgManageMembers OrgPermission = "org.members.manage"
	// OrgDelete allows deleting the organization.
	OrgDelete OrgPermission = "org.delete"
	// OrgCreateProject allows creating projects owned by the organization.
	OrgCreateProject OrgPermission = "org.projects.create"
)

var orgRolePermissions = map[models.OrgRole]map[OrgPermission]bool{
	models.OrgRoleOwner: {
		OrgView: true, OrgEdit: true, OrgInvite: true, OrgManageMembers: true, OrgDelete: true, OrgCreateProject: true,
	},
	models.OrgRoleAdmin: {
		OrgView: true, OrgEdit: true, OrgInvite: true, OrgManageMembers: true, OrgCreateProject: true,
	},
	models.OrgRoleMember: {
		OrgView: true,
	},
}

// CanOrg reports whether an organization role holds permission p. The
// empty role (not a member) holds nothing.
func CanOrg(role models.OrgRole, p OrgPermission) bool {
	return orgRolePermissions[role][p]
}

// CanManageMember reports whether a member with role actor may change the
// role of, or remove, a member with role target. Owners may manage anyone;
// administrators may manage ordinary members only.
func CanManageMember(actor, target models.OrgRole) bool {
	if !CanOrg(actor, OrgManageMembers) || !target.Valid() {
		return false
	}
	return actor == models.OrgRoleOwner || target == models.OrgRoleMember
}

// CanGrantRole reports whether a member with role actor may give role to
// someone, by invitation or role change. Only owners can create owners.
func CanGrantRole(actor, role models.OrgRole) bool {
	if !role.Valid() {
		return false
	}
	switch actor {
	case models.OrgRoleOwner:
		return true
	case models.OrgRoleAdmin:
		return role != models.OrgRoleOwner
	}
	return false
}
