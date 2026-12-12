package repository_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/testutil"
)

func createUser(t *testing.T, users *repository.UserRepository, name string) *models.User {
	t.Helper()
	u := newUser(name)
	if err := users.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestProjectRepository(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	projects := repository.NewProjectRepository(db)

	jane, bob := createUser(t, users, "jane"), createUser(t, users, "bob")
	acme := createOrg(t, orgs, "acme", jane)

	personal := &models.Project{OwnerUserID: &jane.ID, Name: "Dotfiles", Visibility: models.VisibilityPrivate, CreatedBy: &jane.ID}
	if err := projects.CreateProject(ctx, personal); err != nil || personal.ID == 0 {
		t.Fatalf("create personal project: %v", err)
	}
	orgProject := &models.Project{OwnerOrgID: &acme.ID, Name: "dotfiles", Description: "Shared", Visibility: models.VisibilityPublic}
	if err := projects.CreateProject(ctx, orgProject); err != nil {
		t.Fatalf("same name under another owner: %v", err)
	}
	if err := projects.CreateProject(ctx, &models.Project{OwnerUserID: &jane.ID, Name: "DOTFILES", Visibility: models.VisibilityPrivate}); !errors.Is(err, models.ErrDuplicateProject) {
		t.Errorf("duplicate name (case-insensitive): %v", err)
	}
	for name, bad := range map[string]*models.Project{
		"no owner":       {Name: "x", Visibility: models.VisibilityPrivate},
		"two owners":     {OwnerUserID: &jane.ID, OwnerOrgID: &acme.ID, Name: "x", Visibility: models.VisibilityPrivate},
		"bad name":       {OwnerUserID: &jane.ID, Name: "../x", Visibility: models.VisibilityPrivate},
		"dot name":       {OwnerUserID: &jane.ID, Name: ".hidden", Visibility: models.VisibilityPrivate},
		"bad visibility": {OwnerUserID: &jane.ID, Name: "x", Visibility: "secret"},
	} {
		if err := projects.CreateProject(ctx, bad); err == nil {
			t.Errorf("%s should be rejected by the schema", name)
		}
	}

	got, err := projects.GetProject(ctx, "JANE", "dotfiles")
	if err != nil || got.ID != personal.ID || got.OwnerName != "jane" || got.IsOrgProject() {
		t.Fatalf("GetProject personal: %+v %v", got, err)
	}
	got, err = projects.GetProject(ctx, "Acme", "DotFiles")
	if err != nil || got.ID != orgProject.ID || got.OwnerName != "acme" || !got.IsOrgProject() || !got.IsPublic() {
		t.Fatalf("GetProject org: %+v %v", got, err)
	}
	if _, err := projects.GetProject(ctx, "bob", "dotfiles"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("wrong owner: %v", err)
	}

	owner, err := projects.GetOwner(ctx, "ACME")
	if err != nil || !owner.IsOrg() || owner.OrgID != acme.ID || owner.Name != "acme" {
		t.Errorf("GetOwner org: %+v %v", owner, err)
	}
	owner, err = projects.GetOwner(ctx, "Bob")
	if err != nil || owner.IsOrg() || owner.UserID != bob.ID {
		t.Errorf("GetOwner user: %+v %v", owner, err)
	}
	if _, err := projects.GetOwner(ctx, "nobody"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("GetOwner missing: %v", err)
	}
	if role, _ := projects.GetOrgRole(ctx, acme.ID, jane.ID); role != models.OrgRoleOwner {
		t.Errorf("org role = %q", role)
	}
	if role, err := projects.GetOrgRole(ctx, acme.ID, bob.ID); role != "" || err != nil {
		t.Errorf("non-member org role = %q, %v", role, err)
	}

	// Update and archive.
	got.Description, got.Visibility = "Updated", models.VisibilityPrivate
	if err := projects.UpdateProject(ctx, got); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := projects.SetProjectArchived(ctx, orgProject.ID, &now); err != nil {
		t.Fatal(err)
	}
	got, _ = projects.GetProjectByID(ctx, orgProject.ID)
	if got.Description != "Updated" || got.IsPublic() || !got.IsArchived() || !got.ArchivedAt.Equal(now) {
		t.Errorf("after update: %+v", got)
	}
	if err := projects.SetProjectArchived(ctx, orgProject.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ = projects.GetProjectByID(ctx, orgProject.ID); got.IsArchived() {
		t.Error("project still archived")
	}

	// Members.
	m := &models.ProjectMember{ProjectID: personal.ID, UserID: bob.ID, Role: models.ProjectRoleWrite, AddedBy: &jane.ID}
	if err := projects.AddProjectMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := projects.AddProjectMember(ctx, m); !errors.Is(err, models.ErrDuplicateMember) {
		t.Errorf("duplicate member: %v", err)
	}
	if err := projects.AddProjectMember(ctx, &models.ProjectMember{ProjectID: personal.ID, UserID: jane.ID, Role: models.ProjectRoleOwner}); err == nil {
		t.Error("owner role must not be stored")
	}
	if err := projects.UpdateProjectMemberRole(ctx, personal.ID, bob.ID, models.ProjectRoleAdmin); err != nil {
		t.Fatal(err)
	}
	pm, err := projects.GetProjectMember(ctx, personal.ID, bob.ID)
	if err != nil || pm.Role != models.ProjectRoleAdmin || pm.Username != "bob" {
		t.Errorf("GetProjectMember: %+v %v", pm, err)
	}
	if list, _ := projects.ListProjectMembers(ctx, personal.ID); len(list) != 1 {
		t.Errorf("ListProjectMembers: %d", len(list))
	}

	// Project lists: jane sees both (owner, org member); bob sees the
	// personal project he was added to.
	if list, _ := projects.ListProjectsForUser(ctx, jane.ID); len(list) != 2 {
		t.Errorf("jane's projects: %d", len(list))
	}
	if list, _ := projects.ListProjectsForUser(ctx, bob.ID); len(list) != 1 || list[0].ID != personal.ID {
		t.Errorf("bob's projects: %+v", list)
	}
	if list, _ := projects.ListProjectsByOrg(ctx, acme.ID); len(list) != 1 || list[0].ID != orgProject.ID {
		t.Errorf("org projects: %+v", list)
	}

	if err := projects.RemoveProjectMember(ctx, personal.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := projects.RemoveProjectMember(ctx, personal.ID, bob.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("remove missing member: %v", err)
	}

	// Activity, newest first with paging.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, action := range []string{models.ActivityProjectCreated, models.ActivityRepoCreated, models.ActivityFileUploaded} {
		a := &models.Activity{ProjectID: personal.ID, ActorID: &jane.ID, Action: action, Target: "t", CreatedAt: base.Add(time.Duration(i) * time.Minute)}
		if err := projects.AddActivity(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := projects.AddActivity(ctx, &models.Activity{ProjectID: personal.ID, Action: "DROP TABLE"}); err == nil {
		t.Error("malformed action accepted")
	}
	page, err := projects.ListActivity(ctx, personal.ID, 2, 0)
	if err != nil || len(page) != 2 || page[0].Action != models.ActivityFileUploaded || page[0].ActorName != "jane" {
		t.Fatalf("ListActivity: %+v %v", page, err)
	}
	if n, _ := projects.CountActivity(ctx, personal.ID); n != 3 {
		t.Errorf("CountActivity = %d", n)
	}

	// Owners cannot be deleted while they own projects.
	if err := orgs.DeleteOrganization(ctx, acme.ID); !errors.Is(err, models.ErrOwnerHasProjects) {
		t.Errorf("delete org with projects: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, jane.ID); err == nil {
		t.Error("deleted a user who owns projects")
	}
	if err := projects.DeleteProject(ctx, orgProject.ID); err != nil {
		t.Fatal(err)
	}
	if err := orgs.DeleteOrganization(ctx, acme.ID); err != nil {
		t.Errorf("delete org after its projects: %v", err)
	}
	if err := projects.DeleteProject(ctx, personal.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := projects.CountActivity(ctx, personal.ID); n != 0 {
		t.Error("activity not removed with the project")
	}
}

func TestOrgMemberRemovalDropsProjectRoles(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	users := repository.NewUserRepository(db)
	orgs := repository.NewOrganizationRepository(db)
	projects := repository.NewProjectRepository(db)

	jane, bob := createUser(t, users, "jane"), createUser(t, users, "bob")
	acme := createOrg(t, orgs, "acme", jane)
	if err := orgs.AddMember(ctx, &models.OrgMember{OrganizationID: acme.ID, UserID: bob.ID, Role: models.OrgRoleMember}); err != nil {
		t.Fatal(err)
	}
	orgProject := &models.Project{OwnerOrgID: &acme.ID, Name: "api", Visibility: models.VisibilityPrivate}
	personal := &models.Project{OwnerUserID: &jane.ID, Name: "api", Visibility: models.VisibilityPrivate}
	for _, p := range []*models.Project{orgProject, personal} {
		if err := projects.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := projects.AddProjectMember(ctx, &models.ProjectMember{ProjectID: p.ID, UserID: bob.ID, Role: models.ProjectRoleWrite}); err != nil {
			t.Fatal(err)
		}
	}

	if err := orgs.RemoveMember(ctx, acme.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := projects.GetProjectMember(ctx, orgProject.ID, bob.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("organization project role kept after leaving the organization: %v", err)
	}
	if _, err := projects.GetProjectMember(ctx, personal.ID, bob.ID); err != nil {
		t.Errorf("unrelated project role removed: %v", err)
	}
}

func TestRepositoryFilesAndDirectories(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	users := repository.NewUserRepository(db)
	projects := repository.NewProjectRepository(db)

	jane := createUser(t, users, "jane")
	p := &models.Project{OwnerUserID: &jane.ID, Name: "app", Visibility: models.VisibilityPublic}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{ProjectID: p.ID, Name: "web.site", Visibility: models.VisibilityPublic, CreatedBy: &jane.ID}
	if err := projects.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err := projects.CreateRepository(ctx, &models.Repository{ProjectID: p.ID, Name: "WEB.site", Visibility: models.VisibilityPrivate}); !errors.Is(err, models.ErrDuplicateRepository) {
		t.Errorf("duplicate repository: %v", err)
	}
	if got, err := projects.GetRepository(ctx, p.ID, "Web.Site"); err != nil || got.ID != repo.ID {
		t.Errorf("GetRepository: %v", err)
	}
	other := &models.Repository{ProjectID: p.ID, Name: "api", Visibility: models.VisibilityPrivate}
	projects.CreateRepository(ctx, other)
	if list, _ := projects.ListRepositories(ctx, p.ID); len(list) != 2 || list[0].Name != "api" {
		t.Errorf("ListRepositories: %+v", list)
	}

	src := &models.RepoDirectory{RepositoryID: repo.ID, Name: "src", Path: "src", CreatedBy: &jane.ID}
	if err := projects.CreateDirectory(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := projects.CreateDirectory(ctx, &models.RepoDirectory{RepositoryID: repo.ID, Name: "SRC", Path: "SRC"}); !errors.Is(err, models.ErrDuplicatePath) {
		t.Errorf("duplicate directory: %v", err)
	}
	for name, bad := range map[string]*models.RepoDirectory{
		"absolute": {RepositoryID: repo.ID, Name: "x", Path: "/x"},
		"dot-dot":  {RepositoryID: repo.ID, Name: "..", Path: "a/.."},
		"slash":    {RepositoryID: repo.ID, Name: "a/b", Path: "a/b"},
	} {
		if err := projects.CreateDirectory(ctx, bad); err == nil {
			t.Errorf("%s directory accepted by the schema", name)
		}
	}
	util := &models.RepoDirectory{RepositoryID: repo.ID, ParentID: &src.ID, Name: "util", Path: "src/util"}
	if err := projects.CreateDirectory(ctx, util); err != nil {
		t.Fatal(err)
	}
	if d, err := projects.GetDirectory(ctx, repo.ID, "SRC/Util"); err != nil || d.ID != util.ID || *d.ParentID != src.ID {
		t.Errorf("GetDirectory: %+v %v", d, err)
	}
	if list, _ := projects.ListDirectories(ctx, repo.ID, nil); len(list) != 1 || list[0].ID != src.ID {
		t.Errorf("root directories: %+v", list)
	}
	if list, _ := projects.ListDirectories(ctx, repo.ID, &src.ID); len(list) != 1 || list[0].ID != util.ID {
		t.Errorf("src directories: %+v", list)
	}

	sum := strings.Repeat("ab", 32)
	newFile := func(dir *models.RepoDirectory, name string) *models.RepoFile {
		f := &models.RepoFile{RepositoryID: repo.ID, Name: name, Path: name, StorageKey: "repos/" + name,
			Size: 5, ContentType: "text/plain; charset=utf-8", IsText: true, SHA256: sum, CreatedBy: &jane.ID}
		if dir != nil {
			f.DirectoryID, f.Path, f.StorageKey = &dir.ID, dir.Path+"/"+name, "repos/"+dir.Name+"-"+name
		}
		if err := projects.CreateFile(ctx, f); err != nil {
			t.Fatalf("create file %s: %v", f.Path, err)
		}
		return f
	}
	readme := newFile(nil, "README.md")
	newFile(src, "main.go")
	newFile(util, "strings.go")

	dup := &models.RepoFile{RepositoryID: repo.ID, Name: "readme.MD", Path: "readme.MD", StorageKey: "repos/other", Size: 1,
		ContentType: "text/plain", IsText: true, SHA256: sum}
	if err := projects.CreateFile(ctx, dup); !errors.Is(err, models.ErrDuplicatePath) {
		t.Errorf("duplicate file: %v", err)
	}
	dup.Path, dup.Name, dup.SHA256 = "other.md", "other.md", "nothex"
	if err := projects.CreateFile(ctx, dup); err == nil {
		t.Error("invalid checksum accepted")
	}

	got, err := projects.GetFile(ctx, repo.ID, "readme.md")
	if err != nil || got.ID != readme.ID || got.UpdatedByName != "jane" || got.Path != "README.md" {
		t.Fatalf("GetFile: %+v %v", got, err)
	}
	got.StorageKey, got.Size, got.IsText, got.ContentType = "repos/new-readme", 9, false, "image/png"
	if err := projects.UpdateFileContent(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, _ = projects.GetFile(ctx, repo.ID, "README.md"); got.StorageKey != "repos/new-readme" || got.Size != 9 || got.IsText {
		t.Errorf("after update: %+v", got)
	}

	if list, _ := projects.ListFiles(ctx, repo.ID, nil); len(list) != 1 {
		t.Errorf("root files: %d", len(list))
	}
	if list, _ := projects.ListAllFiles(ctx, repo.ID); len(list) != 3 || list[0].Path != "README.md" {
		t.Errorf("all files: %+v", list)
	}
	if list, _ := projects.ListAllDirectories(ctx, repo.ID); len(list) != 2 {
		t.Errorf("all directories: %d", len(list))
	}
	if keys, _ := projects.StorageKeysUnder(ctx, repo.ID, "src"); len(keys) != 2 {
		t.Errorf("keys under src: %v", keys)
	}
	if keys, _ := projects.StorageKeysForProject(ctx, p.ID); len(keys) != 3 {
		t.Errorf("project keys: %v", keys)
	}
	ref, err := projects.ReferencedStorageKeys(ctx, []string{"repos/new-readme", "repos/README.md", "repos/gone"})
	if err != nil || !ref["repos/new-readme"] || ref["repos/README.md"] || ref["repos/gone"] {
		t.Errorf("ReferencedStorageKeys: %v %v", ref, err)
	}

	// Deleting a directory removes everything below it.
	if err := projects.DeleteDirectory(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := projects.ListAllFiles(ctx, repo.ID); len(list) != 1 {
		t.Errorf("files after deleting src: %d", len(list))
	}
	if _, err := projects.GetDirectory(ctx, repo.ID, "src/util"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("subdirectory survived: %v", err)
	}
	if err := projects.DeleteFile(ctx, readme.ID); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if err := projects.SetRepositoryArchived(ctx, repo.ID, &now); err != nil {
		t.Fatal(err)
	}
	repo.Description, repo.Visibility = "Docs", models.VisibilityPrivate
	if err := projects.UpdateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if got, _ := projects.GetRepository(ctx, p.ID, "web.site"); !got.IsArchived() || got.Description != "Docs" {
		t.Errorf("repository after update: %+v", got)
	}
	if err := projects.DeleteRepository(ctx, repo.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := projects.GetRepository(ctx, p.ID, "web.site"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("deleted repository: %v", err)
	}
}
