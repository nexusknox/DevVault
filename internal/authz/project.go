package authz

import "github.com/nexusknox/devvault/internal/models"

// ProjectPermission is a capability inside one project. It is granted by
// the user's effective project role (see ProjectRoleFor).
type ProjectPermission string

const (
	// ProjectView allows seeing a private project, its members, activity
	// and repositories, and downloading files.
	ProjectView ProjectPermission = "project.view"
	// RepoWrite allows uploading files, creating directories and deleting
	// files and directories.
	RepoWrite ProjectPermission = "repo.write"
	// RepoManage allows creating repositories and editing, archiving or
	// deleting them.
	RepoManage ProjectPermission = "repo.manage"
	// ProjectEdit allows changing the project description, visibility and
	// archived state.
	ProjectEdit ProjectPermission = "project.edit"
	// ProjectManageMembers allows adding and removing project members and
	// changing their roles.
	ProjectManageMembers ProjectPermission = "project.members.manage"
	// ProjectDelete allows deleting the project.
	ProjectDelete ProjectPermission = "project.delete"
)

var projectRolePermissions = map[models.ProjectRole]map[ProjectPermission]bool{
	models.ProjectRoleOwner: {
		ProjectView: true, RepoWrite: true, RepoManage: true, ProjectEdit: true, ProjectManageMembers: true, ProjectDelete: true,
	},
	models.ProjectRoleAdmin: {
		ProjectView: true, RepoWrite: true, RepoManage: true, ProjectEdit: true, ProjectManageMembers: true,
	},
	models.ProjectRoleWrite: {
		ProjectView: true, RepoWrite: true,
	},
	models.ProjectRoleRead: {
		ProjectView: true,
	},
}

// CanProject reports whether a project role holds permission p. The empty
// role (no access) holds nothing; whether outsiders may view a public
// project is decided by CanViewProject.
func CanProject(role models.ProjectRole, p ProjectPermission) bool {
	return projectRolePermissions[role][p]
}

// CanViewProject reports whether someone with role may see project p:
// anyone may see a public project, members see private ones.
func CanViewProject(role models.ProjectRole, p *models.Project) bool {
	return p.IsPublic() || CanProject(role, ProjectView)
}

// CanViewRepo reports whether someone with role may see repository r of
// project p. A repository is public only when both it and its project are
// public.
func CanViewRepo(role models.ProjectRole, p *models.Project, r *models.Repository) bool {
	if CanProject(role, ProjectView) {
		return true
	}
	return p.IsPublic() && r.Visibility == models.VisibilityPublic
}

// ProjectRoleFor computes a user's effective role in a project from what
// grants it:
//
//   - the owner of a personal project is its owner;
//   - owners and administrators of the owning organization are owners;
//   - other organization members can read the organization's projects;
//   - an explicit project role (explicit, "" if none) applies on top.
//
// The most privileged of these wins.
func ProjectRoleFor(p *models.Project, userID int64, orgRole models.OrgRole, explicit models.ProjectRole) models.ProjectRole {
	if userID == 0 {
		return ""
	}
	var role models.ProjectRole
	switch {
	case p.OwnerUserID != nil && *p.OwnerUserID == userID:
		role = models.ProjectRoleOwner
	case p.OwnerOrgID != nil && (orgRole == models.OrgRoleOwner || orgRole == models.OrgRoleAdmin):
		role = models.ProjectRoleOwner
	case p.OwnerOrgID != nil && orgRole == models.OrgRoleMember:
		role = models.ProjectRoleRead
	}
	if explicit.ValidMemberRole() && explicit.Rank() > role.Rank() {
		role = explicit
	}
	return role
}
