package service_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

type projectFixture struct {
	*orgFixture
	svc      *service.ProjectService
	projects *testutil.MemoryProjects
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	return newProjectFixtureWith(t, service.ProjectConfig{MaxFileSize: 64, MaxFilesPerUpload: 3})
}

func newProjectFixtureWith(t *testing.T, cfg service.ProjectConfig) *projectFixture {
	t.Helper()
	store := testutil.NewMemoryStore()
	of := &orgFixture{
		users:  store.Users(),
		orgs:   store.Orgs(),
		files:  testutil.NewMemoryFiles(),
		outbox: &testutil.Outbox{},
		clock:  testutil.NewClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)),
	}
	of.svc = service.NewOrgService(of.orgs, store.OrgTx(), of.users, of.files, of.outbox,
		service.OrgConfig{BaseURL: "https://devvault.example", InvitationTTL: time.Hour},
		testutil.DiscardLogger(), service.WithClock(of.clock.Now))
	f := &projectFixture{orgFixture: of, projects: store.Projects()}
	f.svc = service.NewProjectService(f.projects, store.ProjectTx(), of.users, of.files,
		cfg, testutil.DiscardLogger(), service.WithClock(of.clock.Now))
	return f
}

func (f *projectFixture) project(t *testing.T, owner *models.User, ownerName, name string, vis models.Visibility) *models.Project {
	t.Helper()
	p, err := f.svc.CreateProject(context.Background(), owner.ID, service.ProjectInput{Owner: ownerName, Name: name, Visibility: vis})
	if err != nil {
		t.Fatalf("create project %s/%s: %v", ownerName, name, err)
	}
	return p
}

func (f *projectFixture) repo(t *testing.T, u *models.User, owner, project, name string, vis models.Visibility) {
	t.Helper()
	if _, err := f.svc.CreateRepo(context.Background(), u.ID, owner, project, service.RepoInput{Name: name, Visibility: vis}); err != nil {
		t.Fatalf("create repo %s: %v", name, err)
	}
}

func uploads(kv ...string) []service.FileUpload {
	var out []service.FileUpload
	for i := 0; i < len(kv); i += 2 {
		out = append(out, service.FileUpload{Name: kv[i], Content: strings.NewReader(kv[i+1])})
	}
	return out
}

func TestCreateProjectOwnership(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob, carol := f.user(t, "jane"), f.user(t, "bob"), f.user(t, "carol")
	f.org(t, jane, map[*models.User]models.OrgRole{bob: models.OrgRoleAdmin, carol: models.OrgRoleMember})

	p := f.project(t, jane, "jane", "tools", models.VisibilityPrivate)
	if p.OwnerUserID == nil || *p.OwnerUserID != jane.ID || p.OwnerOrgID != nil {
		t.Errorf("personal project owner: %+v", p)
	}
	if acts := f.projects.Activity(p.ID); len(acts) != 1 || acts[0].Action != models.ActivityProjectCreated {
		t.Errorf("creation not recorded: %+v", acts)
	}
	op := f.project(t, bob, "@acme", "platform", models.VisibilityPublic)
	if op.OwnerOrgID == nil {
		t.Error("organization project has no organization owner")
	}

	for name, c := range map[string]struct {
		user  *models.User
		in    service.ProjectInput
		field string
	}{
		"someone else's account": {carol, service.ProjectInput{Owner: "jane", Name: "x", Visibility: "private"}, "owner"},
		"org member":             {carol, service.ProjectInput{Owner: "acme", Name: "x", Visibility: "private"}, "owner"},
		"unknown owner":          {carol, service.ProjectInput{Owner: "nobody", Name: "x", Visibility: "private"}, "owner"},
		"duplicate name":         {jane, service.ProjectInput{Owner: "jane", Name: "TOOLS", Visibility: "private"}, "name"},
		"bad name":               {jane, service.ProjectInput{Owner: "jane", Name: "../etc", Visibility: "private"}, "name"},
		"bad visibility":         {jane, service.ProjectInput{Owner: "jane", Name: "y", Visibility: "internal"}, "visibility"},
		"long description":       {jane, service.ProjectInput{Owner: "jane", Name: "y", Visibility: "private", Description: strings.Repeat("x", 1001)}, "description"},
	} {
		_, err := f.svc.CreateProject(ctx, c.user.ID, c.in)
		if fieldErrors(t, err)[c.field] == "" {
			t.Errorf("%s: expected %s error, got %v", name, c.field, err)
		}
	}

	choices, err := f.svc.OwnerChoices(ctx, carol)
	if err != nil || len(choices) != 1 || choices[0].Name != "carol" {
		t.Errorf("member's owner choices: %+v", choices)
	}
	if choices, _ = f.svc.OwnerChoices(ctx, bob); len(choices) != 2 || choices[1].Name != "acme" {
		t.Errorf("admin's owner choices: %+v", choices)
	}
}

func TestProjectVisibilityAndAccess(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob, carol, eve := f.user(t, "jane"), f.user(t, "bob"), f.user(t, "carol"), f.user(t, "eve")
	f.org(t, jane, map[*models.User]models.OrgRole{carol: models.OrgRoleMember})

	f.project(t, jane, "jane", "secret", models.VisibilityPrivate)
	pub := f.project(t, jane, "jane", "open", models.VisibilityPublic)
	f.project(t, jane, "acme", "internal", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "open", "site", models.VisibilityPublic)
	f.repo(t, jane, "jane", "open", "ops", models.VisibilityPrivate)

	// Private projects are invisible to outsiders and anonymous visitors.
	for _, uid := range []int64{0, bob.ID, eve.ID} {
		if _, err := f.svc.Get(ctx, uid, "jane", "secret"); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("user %d sees private project: %v", uid, err)
		}
		if _, err := f.svc.Get(ctx, uid, "acme", "internal"); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("user %d sees private org project: %v", uid, err)
		}
	}
	// Organization members can read organization projects.
	if a, err := f.svc.Get(ctx, carol.ID, "acme", "internal"); err != nil || a.Role != models.ProjectRoleRead {
		t.Errorf("org member access: %+v %v", a, err)
	}

	// Public projects show only public repositories to outsiders, and
	// keep members and history private.
	page, err := f.svc.Overview(ctx, 0, "jane", "open")
	if err != nil || len(page.Repos) != 1 || page.Repos[0].Name != "site" {
		t.Fatalf("anonymous overview: %+v %v", page, err)
	}
	if _, err := f.svc.Tree(ctx, bob.ID, "jane", "open", "ops", ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider sees private repository: %v", err)
	}
	if _, err := f.svc.Members(ctx, bob.ID, "jane", "open"); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("outsider sees members: %v", err)
	}
	if _, err := f.svc.Activity(ctx, 0, "jane", "open", 1); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("anonymous sees activity: %v", err)
	}
	if page, _ := f.svc.Overview(ctx, jane.ID, "jane", "open"); len(page.Repos) != 2 {
		t.Errorf("owner sees %d repositories", len(page.Repos))
	}

	// Visitors cannot change anything.
	if _, err := f.svc.CreateRepo(ctx, bob.ID, "jane", "open", service.RepoInput{Name: "x", Visibility: "private"}); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("visitor creates repository: %v", err)
	}
	if _, err := f.svc.Upload(ctx, bob.ID, "jane", "open", "site", "", "", uploads("a.txt", "x")); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("visitor uploads: %v", err)
	}
	if err := f.svc.UpdateProject(ctx, bob.ID, "jane", "open", service.ProjectInput{Visibility: "private"}); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("visitor edits project: %v", err)
	}
	if err := f.svc.DeleteProject(ctx, bob.ID, "jane", "secret", "secret"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider deletes private project: %v", err)
	}

	// A public repository cannot be created in a private project, and a
	// project that turns private hides its public repositories.
	_, err = f.svc.CreateRepo(ctx, jane.ID, "jane", "secret", service.RepoInput{Name: "x", Visibility: "public"})
	if fieldErrors(t, err)["visibility"] == "" {
		t.Errorf("public repository in private project: %v", err)
	}
	if err := f.svc.UpdateProject(ctx, jane.ID, "jane", "open", service.ProjectInput{Visibility: "private"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Tree(ctx, 0, "jane", "open", "site", ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("public repository of a private project is visible: %v", err)
	}
	if acts := f.projects.Activity(pub.ID); acts[0].Action != models.ActivityProjectUpdated || acts[0].Target != "visibility: private" {
		t.Errorf("visibility change not recorded: %+v", acts[0])
	}
}

func TestProjectMembers(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob, carol, dave := f.user(t, "jane"), f.user(t, "bob"), f.user(t, "carol"), f.user(t, "dave")
	f.org(t, jane, map[*models.User]models.OrgRole{bob: models.OrgRoleMember, carol: models.OrgRoleMember})
	f.project(t, jane, "acme", "api", models.VisibilityPrivate)
	f.repo(t, jane, "acme", "api", "server", models.VisibilityPrivate)

	add := func(actor *models.User, username string, role models.ProjectRole) error {
		return f.svc.AddMember(ctx, actor.ID, "acme", "api", service.MemberInput{Username: username, Role: role})
	}
	// Read-only org members cannot manage members or upload.
	if err := add(bob, "carol", models.ProjectRoleWrite); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("reader adds member: %v", err)
	}
	if _, err := f.svc.Upload(ctx, bob.ID, "acme", "api", "server", "", "", uploads("a.txt", "x")); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("reader uploads: %v", err)
	}

	if err := add(jane, "@bob", models.ProjectRoleWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, bob.ID, "acme", "api", "server", "", "", uploads("a.txt", "x")); err != nil {
		t.Errorf("writer uploads: %v", err)
	}
	if _, err := f.svc.CreateRepo(ctx, bob.ID, "acme", "api", service.RepoInput{Name: "x", Visibility: "private"}); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("writer creates repository: %v", err)
	}

	for name, c := range map[string]struct {
		username string
		role     models.ProjectRole
		field    string
	}{
		"not an org member": {"dave", models.ProjectRoleRead, "username"},
		"unknown user":      {"nobody", models.ProjectRoleRead, "username"},
		"duplicate":         {"bob", models.ProjectRoleRead, "username"},
		"owner role":        {"carol", models.ProjectRoleOwner, "role"},
		"empty":             {"", models.ProjectRoleRead, "username"},
	} {
		if err := add(jane, c.username, c.role); fieldErrors(t, err)[c.field] == "" {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A project admin can manage members but not delete the project.
	if err := add(jane, "carol", models.ProjectRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeMemberRole(ctx, carol.ID, "acme", "api", bob.ID, models.ProjectRoleRead); err != nil {
		t.Errorf("admin changes role: %v", err)
	}
	if a, _ := f.svc.Get(ctx, bob.ID, "acme", "api"); a.Role != models.ProjectRoleRead {
		t.Errorf("bob's role = %s", a.Role)
	}
	if err := f.svc.ChangeMemberRole(ctx, carol.ID, "acme", "api", dave.ID, models.ProjectRoleRead); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("change role of non-member: %v", err)
	}
	if err := f.svc.DeleteProject(ctx, carol.ID, "acme", "api", "api"); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("project admin deletes project: %v", err)
	}

	// Members can leave; others need the permission.
	if err := f.svc.RemoveMember(ctx, bob.ID, "acme", "api", carol.ID); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("reader removes admin: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, bob.ID, "acme", "api", bob.ID); err != nil {
		t.Errorf("member leaves: %v", err)
	}

	// Leaving the organization drops explicit project roles.
	if err := f.svc.RemoveMember(ctx, jane.ID, "acme", "api", dave.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("remove non-member: %v", err)
	}
	if err := f.orgFixture.svc.Leave(ctx, carol.ID, "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, carol.ID, "acme", "api"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("former org member keeps project access: %v", err)
	}

	// The organization cannot be deleted while it owns projects.
	if err := f.orgFixture.svc.Delete(ctx, jane.ID, "acme", "acme"); fieldErrors(t, err)["confirm"] == "" {
		t.Errorf("delete org with projects: %v", err)
	}
	if err := f.svc.DeleteProject(ctx, jane.ID, "acme", "api", "API"); err != nil {
		t.Fatal(err)
	}
	if err := f.orgFixture.svc.Delete(ctx, jane.ID, "acme", "acme"); err != nil {
		t.Errorf("delete org after deleting projects: %v", err)
	}
}

func TestArchivedProjectsAndRepositoriesAreReadOnly(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)

	if err := f.svc.SetRepoArchived(ctx, jane.ID, "jane", "app", "web", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("a.txt", "x")); !errors.Is(err, service.ErrArchived) {
		t.Errorf("upload to archived repository: %v", err)
	}
	if _, err := f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", "", "src"); !errors.Is(err, service.ErrArchived) {
		t.Errorf("mkdir in archived repository: %v", err)
	}
	if err := f.svc.UpdateRepo(ctx, jane.ID, "jane", "app", "web", service.RepoInput{Visibility: "private"}); !errors.Is(err, service.ErrArchived) {
		t.Errorf("edit archived repository: %v", err)
	}
	if err := f.svc.SetRepoArchived(ctx, jane.ID, "jane", "app", "web", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("a.txt", "x")); err != nil {
		t.Errorf("upload after unarchiving: %v", err)
	}

	if err := f.svc.SetProjectArchived(ctx, jane.ID, "jane", "app", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("b.txt", "x")); !errors.Is(err, service.ErrArchived) {
		t.Errorf("upload to archived project: %v", err)
	}
	if _, err := f.svc.CreateRepo(ctx, jane.ID, "jane", "app", service.RepoInput{Name: "x", Visibility: "private"}); !errors.Is(err, service.ErrArchived) {
		t.Errorf("new repository in archived project: %v", err)
	}
	if err := f.svc.UpdateProject(ctx, jane.ID, "jane", "app", service.ProjectInput{Visibility: "public"}); !errors.Is(err, service.ErrArchived) {
		t.Errorf("edit archived project: %v", err)
	}
	if _, err := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "a.txt"); err != nil {
		t.Errorf("archived files stay readable: %v", err)
	}
	if err := f.svc.SetProjectArchived(ctx, jane.ID, "jane", "app", false); err != nil {
		t.Fatal(err)
	}
}

func TestUploadAndBrowse(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	p := f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	up := func(dir string, files []service.FileUpload) (*service.UploadResult, error) {
		return f.svc.Upload(ctx, jane.ID, "jane", "app", "web", dir, "", files)
	}

	if path, err := f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", "", "src/util/"); err != nil || path != "src/util" {
		t.Fatalf("mkdir -p: %q %v", path, err)
	}
	res, err := up("SRC", uploads("main.go", "package main\n", "page.html", "<script>alert(1)</script>"))
	if err != nil || len(res.Created) != 2 || res.Dir != "src" {
		t.Fatalf("upload: %+v %v", res, err)
	}
	if _, err := up("", uploads("README.md", "# App\n")); err != nil {
		t.Fatal(err)
	}

	tree, err := f.svc.Tree(ctx, jane.ID, "jane", "app", "web", "")
	if err != nil || len(tree.Directories) != 1 || len(tree.Files) != 1 {
		t.Fatalf("root tree: %+v %v", tree, err)
	}
	tree, err = f.svc.Tree(ctx, jane.ID, "jane", "app", "web", "src/")
	if err != nil || tree.Path != "src" || len(tree.Directories) != 1 || len(tree.Files) != 2 || len(tree.Crumbs) != 1 {
		t.Fatalf("src tree: %+v %v", tree, err)
	}
	for _, bad := range []string{"../", "src/../..", "/etc", `src\util`, "missing"} {
		if _, err := f.svc.Tree(ctx, jane.ID, "jane", "app", "web", bad); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("tree %q: %v", bad, err)
		}
	}

	blob, err := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "src/page.html")
	if err != nil || blob.Content != "<script>alert(1)</script>" || blob.File.ContentType != "text/plain; charset=utf-8" || blob.Lines() != 1 {
		t.Fatalf("blob: %+v %v", blob, err)
	}
	if _, err := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "src"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("blob of a directory: %v", err)
	}

	// Re-uploading a file makes a new version and keeps the old contents.
	before := f.files.Keys()
	res, err = up("src", uploads("Main.go", "package main // v2\n"))
	if err != nil || len(res.Updated) != 1 || res.Updated[0] != "src/main.go" {
		t.Fatalf("replace: %+v %v", res, err)
	}
	if after := f.files.Keys(); len(after) != len(before)+1 {
		t.Errorf("stored files after replace: %d, before %d", len(after), len(before))
	}
	r, file, err := f.svc.OpenFile(ctx, jane.ID, "jane", "app", "web", "src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "package main // v2\n" || file.Size != int64(len(b)) || len(file.SHA256) != 64 || file.Version != 2 {
		t.Errorf("replaced content %q, %+v", b, file)
	}

	acts := f.projects.Activity(p.ID)
	if acts[0].Action != models.ActivityFileUpdated || acts[0].Target != "web/src/main.go" {
		t.Errorf("latest activity: %+v", acts[0])
	}
}

func TestUploadValidation(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	if _, err := f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", "", "docs"); err != nil {
		t.Fatal(err)
	}

	exe := "MZ\x90\x00\x03\x00\x00\x00\x04\x00\x00\x00\xff\xff"
	cases := map[string][]service.FileUpload{
		"no files":         nil,
		"too many":         uploads("a", "1", "b", "2", "c", "3", "d", "4"),
		"too large":        uploads("big.txt", strings.Repeat("x", 65)),
		"executable":       uploads("tool.exe", exe),
		"NUL bytes":        uploads("data.txt", "a\x00b"),
		"traversal":        uploads("../escape.txt", "x"),
		"absolute":         uploads("/etc/passwd", "x"),
		"backslash":        uploads(`..\evil.txt`, "x"),
		"reserved":         uploads("CON.txt", "x"),
		"empty name":       uploads("", "x"),
		"same name twice":  uploads("a.txt", "1", "A.TXT", "2"),
		"directory clash":  uploads("docs", "x"),
		"one bad file":     uploads("ok.txt", "fine", "bad.bin", exe),
		"invalid encoding": uploads("latin1.txt", "caf\xe9"),
	}
	for name, files := range cases {
		_, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", files)
		if fieldErrors(t, err)["files"] == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "../..", "", uploads("a.txt", "x")); fieldErrors(t, err)["files"] == "" {
		t.Errorf("upload into a traversal path: %v", err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "missing", "", uploads("a.txt", "x")); fieldErrors(t, err)["files"] == "" {
		t.Errorf("upload into a missing directory: %v", err)
	}
	if keys := f.files.Keys(); len(keys) != 0 {
		t.Errorf("rejected uploads left files behind: %v", keys)
	}
	if tree, _ := f.svc.Tree(ctx, jane.ID, "jane", "app", "web", ""); len(tree.Files) != 0 {
		t.Errorf("rejected uploads created files: %+v", tree.Files)
	}

	// Accepted binary formats are stored as binary and never as text.
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("logo.png", png, "empty.txt", "")); err != nil {
		t.Fatal(err)
	}
	blob, _ := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "logo.png")
	if blob.File.IsText || blob.File.ContentType != "image/png" || blob.Content != "" {
		t.Errorf("png: %+v", blob.File)
	}
	if blob, _ := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "empty.txt"); !blob.File.IsText {
		t.Error("empty file should be text")
	}
}

func TestDirectoriesAndDeletion(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	mkdir := func(parent, name string) (string, error) {
		return f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", parent, name)
	}

	if _, err := mkdir("", "src/a/b"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "src/a", "", uploads("x.txt", "x", "y.txt", "y")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("keep.txt", "k")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"exists":         {"", "SRC/A"},
		"file clash":     {"src/a", "x.txt"},
		"traversal":      {"", "../x"},
		"empty":          {"", "  "},
		"missing parent": {"nope", "x"},
		"bad parent":     {"..", "x"},
	} {
		if _, err := mkdir(c[0], c[1]); fieldErrors(t, err)["name"] == "" {
			t.Errorf("mkdir %s: %v", name, err)
		}
	}
	if p, err := mkdir("SRC", "a/c"); err != nil || p != "src/a/c" {
		t.Errorf("nested mkdir under existing directories: %q %v", p, err)
	}

	del := func(p string) (string, error) { return f.svc.DeletePath(ctx, jane.ID, "jane", "app", "web", p) }
	if parent, err := del("src/a/x.txt"); err != nil || parent != "src/a" {
		t.Errorf("delete file: %q %v", parent, err)
	}
	if len(f.files.Keys()) != 2 {
		t.Errorf("stored files after deleting one: %v", f.files.Keys())
	}
	if parent, err := del("src"); err != nil || parent != "" {
		t.Errorf("delete directory: %q %v", parent, err)
	}
	if keys := f.files.Keys(); len(keys) != 1 {
		t.Errorf("stored files after deleting a directory: %v", keys)
	}
	if _, err := f.svc.Tree(ctx, jane.ID, "jane", "app", "web", "src/a/b"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("subdirectory survived: %v", err)
	}
	if _, err := del(""); fieldErrors(t, err)["path"] == "" {
		t.Errorf("delete root: %v", err)
	}
	for _, p := range []string{"missing.txt", "../keep.txt", "/keep.txt"} {
		if _, err := del(p); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("delete %q: %v", p, err)
		}
	}
}

func TestRepositoryArchiveDownload(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob := f.user(t, "jane"), f.user(t, "bob")
	f.project(t, jane, "jane", "app", models.VisibilityPublic)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPublic)
	f.repo(t, jane, "jane", "app", "ops", models.VisibilityPrivate)
	f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", "", "src/empty")
	f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "src", "", uploads("main.go", "package main\n", "ünï.txt", "x"))

	if _, _, err := f.svc.Archive(ctx, bob.ID, "jane", "app", "ops"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider downloads private repository: %v", err)
	}
	_, write, err := f.svc.Archive(ctx, 0, "jane", "app", "web")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := write(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		names[zf.Name] = string(b)
	}
	for _, want := range []string{"web/", "web/src/", "web/src/empty/", "web/src/main.go", "web/src/ünï.txt"} {
		if _, ok := names[want]; !ok {
			t.Errorf("archive lacks %q: %v", want, names)
		}
	}
	if names["web/src/main.go"] != "package main\n" {
		t.Errorf("main.go = %q", names["web/src/main.go"])
	}
}

func TestDeleteProjectAndRepositoryCleanUpFiles(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "api", models.VisibilityPrivate)
	f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("a.txt", "a"))
	f.svc.Upload(ctx, jane.ID, "jane", "app", "api", "", "", uploads("b.txt", "b"))

	if err := f.svc.DeleteRepo(ctx, jane.ID, "jane", "app", "web", "wrong"); fieldErrors(t, err)["confirm"] == "" {
		t.Errorf("delete repository without confirmation: %v", err)
	}
	if err := f.svc.DeleteRepo(ctx, jane.ID, "jane", "app", "web", "WEB"); err != nil {
		t.Fatal(err)
	}
	if keys := f.files.Keys(); len(keys) != 1 {
		t.Errorf("files after deleting a repository: %v", keys)
	}
	if err := f.svc.DeleteProject(ctx, jane.ID, "jane", "app", ""); fieldErrors(t, err)["confirm"] == "" {
		t.Errorf("delete project without confirmation: %v", err)
	}
	if err := f.svc.DeleteProject(ctx, jane.ID, "jane", "app", "app"); err != nil {
		t.Fatal(err)
	}
	if keys := f.files.Keys(); len(keys) != 0 {
		t.Errorf("files after deleting the project: %v", keys)
	}
	if _, err := f.svc.Get(ctx, jane.ID, "jane", "app"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("deleted project: %v", err)
	}
}

func TestProjectActivityPaging(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	for i := 0; i < service.ActivityPageSize+5; i++ {
		f.clock.Advance(time.Minute)
		archived := i%2 == 0
		if err := f.svc.SetProjectArchived(ctx, jane.ID, "jane", "app", archived); err != nil {
			t.Fatal(err)
		}
	}
	page, err := f.svc.Activity(ctx, jane.ID, "jane", "app", 1)
	if err != nil || page.TotalPages != 2 || len(page.Entries) != service.ActivityPageSize || page.Entries[0].ActorName != "jane" {
		t.Fatalf("page 1: %d entries, %d pages, %v", len(page.Entries), page.TotalPages, err)
	}
	if !page.Entries[0].CreatedAt.After(page.Entries[1].CreatedAt) {
		t.Error("activity not newest first")
	}
	if page, _ = f.svc.Activity(ctx, jane.ID, "jane", "app", 99); page.Page != 2 || len(page.Entries) != 6 {
		t.Errorf("last page: page %d, %d entries", page.Page, len(page.Entries))
	}
}

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1 KiB", 1536: "1.5 KiB", 5 << 20: "5 MiB"} {
		if got := models.FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
