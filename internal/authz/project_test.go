package authz

import (
	"testing"

	"github.com/nexusknox/devvault/internal/models"
)

func TestCanProject(t *testing.T) {
	all := []ProjectPermission{ProjectView, RepoWrite, RepoManage, ProjectEdit, ProjectManageMembers, ProjectDelete, "project.unknown"}
	want := map[models.ProjectRole][]ProjectPermission{
		models.ProjectRoleOwner: {ProjectView, RepoWrite, RepoManage, ProjectEdit, ProjectManageMembers, ProjectDelete},
		models.ProjectRoleAdmin: {ProjectView, RepoWrite, RepoManage, ProjectEdit, ProjectManageMembers},
		models.ProjectRoleWrite: {ProjectView, RepoWrite},
		models.ProjectRoleRead:  {ProjectView},
		"":                      nil,
		"superuser":             nil,
	}
	for role, granted := range want {
		set := map[ProjectPermission]bool{}
		for _, p := range granted {
			set[p] = true
		}
		for _, p := range all {
			if got := CanProject(role, p); got != set[p] {
				t.Errorf("CanProject(%q, %s) = %v", role, p, got)
			}
		}
	}
}

func TestProjectRoleFor(t *testing.T) {
	userID, orgID := int64(1), int64(10)
	personal := &models.Project{OwnerUserID: &userID}
	orgProject := &models.Project{OwnerOrgID: &orgID}
	cases := []struct {
		name     string
		project  *models.Project
		user     int64
		orgRole  models.OrgRole
		explicit models.ProjectRole
		want     models.ProjectRole
	}{
		{"anonymous", personal, 0, "", "", ""},
		{"anonymous ignores grants", orgProject, 0, models.OrgRoleOwner, models.ProjectRoleAdmin, ""},
		{"personal owner", personal, 1, "", "", models.ProjectRoleOwner},
		{"stranger", personal, 2, "", "", ""},
		{"collaborator", personal, 2, "", models.ProjectRoleWrite, models.ProjectRoleWrite},
		{"explicit owner is not grantable", personal, 2, "", models.ProjectRoleOwner, ""},
		{"org role ignored on personal project", personal, 2, models.OrgRoleOwner, "", ""},
		{"org owner", orgProject, 2, models.OrgRoleOwner, "", models.ProjectRoleOwner},
		{"org admin", orgProject, 2, models.OrgRoleAdmin, models.ProjectRoleRead, models.ProjectRoleOwner},
		{"org member reads", orgProject, 2, models.OrgRoleMember, "", models.ProjectRoleRead},
		{"org member with write", orgProject, 2, models.OrgRoleMember, models.ProjectRoleWrite, models.ProjectRoleWrite},
		{"org member with admin", orgProject, 2, models.OrgRoleMember, models.ProjectRoleAdmin, models.ProjectRoleAdmin},
		{"outsider", orgProject, 2, "", "", ""},
	}
	for _, c := range cases {
		if got := ProjectRoleFor(c.project, c.user, c.orgRole, c.explicit); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestVisibility(t *testing.T) {
	public := &models.Project{Visibility: models.VisibilityPublic}
	private := &models.Project{Visibility: models.VisibilityPrivate}
	pubRepo := &models.Repository{Visibility: models.VisibilityPublic}
	privRepo := &models.Repository{Visibility: models.VisibilityPrivate}

	if !CanViewProject("", public) || CanViewProject("", private) || !CanViewProject(models.ProjectRoleRead, private) {
		t.Error("CanViewProject")
	}
	cases := []struct {
		role    models.ProjectRole
		project *models.Project
		repo    *models.Repository
		want    bool
	}{
		{"", public, pubRepo, true},
		{"", public, privRepo, false},
		{"", private, pubRepo, false}, // a public repository in a private project stays hidden
		{models.ProjectRoleRead, private, privRepo, true},
		{models.ProjectRoleRead, public, privRepo, true},
	}
	for _, c := range cases {
		if got := CanViewRepo(c.role, c.project, c.repo); got != c.want {
			t.Errorf("CanViewRepo(%q, %s, %s) = %v", c.role, c.project.Visibility, c.repo.Visibility, got)
		}
	}
}
