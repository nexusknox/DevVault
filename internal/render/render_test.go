package render_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/diff"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
	"github.com/nexusknox/devvault/internal/validation"
	"github.com/nexusknox/devvault/web"
)

func newRenderer(t *testing.T) *render.Renderer {
	t.Helper()
	r, err := render.New(web.Templates(), testutil.DiscardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var (
	org = models.Organization{ID: 3, Slug: "acme", DisplayName: "Acme <b>Corp</b>", Description: "We build",
		Website: "https://acme.example", LogoKey: "org-logos/3-x.png", LogoContentType: "image/png"}
	inv = models.Invitation{ID: 9, OrgSlug: "acme", OrgDisplayName: "Acme", InviterUsername: "jane", Role: models.OrgRoleAdmin,
		Status: models.InvitationPending, ExpiresAt: time.Now().Add(time.Hour)}
)

var (
	ownerID  = int64(1)
	project  = models.Project{ID: 5, OwnerUserID: &ownerID, OwnerName: "jane", Name: "app", Description: "<b>bold</b>", Visibility: models.VisibilityPublic}
	repo     = models.Repository{ID: 6, ProjectID: 5, Name: "web", Visibility: models.VisibilityPublic, Description: "Site"}
	sum      = strings.Repeat("ab", 32)
	restored = 1
	versions = []models.FileVersion{
		{Version: 3, Size: 20, IsText: true, SHA256: sum, Message: "Restore <i>v1</i>", RestoredFrom: &restored, AuthorName: "jane", CreatedAt: time.Now()},
		{Version: 2, Size: 10, ContentType: "image/png", SHA256: sum, Message: "Logo", CreatedAt: time.Now()},
		{Version: 1, Size: 5, IsText: true, SHA256: sum, Message: "Add main.go", AuthorName: "bob", CreatedAt: time.Now()},
	}
	repoFiles = []models.RepoFile{
		{ID: 1, Name: "main.go", Path: "src/main.go", Size: 2048, IsText: true, SHA256: sum, UpdatedByName: "jane"},
		{ID: 2, Name: "logo.png", Path: "src/logo.png", Size: 10, ContentType: "image/png", SHA256: sum},
	}
)

func projectData(tab string, role models.ProjectRole) map[string]any {
	return map[string]any{
		"Tab":     tab,
		"Access":  &service.ProjectAccess{Project: &project, Role: role, UserID: 1},
		"Repos":   []models.Repository{repo},
		"Members": []models.ProjectMember{{UserID: 2, Username: "bob", Role: models.ProjectRoleWrite}},
		"Roles":   models.ProjectMemberRoles,
		"Activity": &service.ActivityPage{Page: 1, TotalPages: 3, Entries: []models.Activity{
			{Action: models.ActivityFileUploaded, Target: "web/<script>.go", ActorName: "jane", CreatedAt: time.Now()},
			{Action: models.ActivityProjectCreated},
		}},
	}
}

func repoAccess(role models.ProjectRole) *service.RepoAccess {
	return &service.RepoAccess{ProjectAccess: &service.ProjectAccess{Project: &project, Role: role, UserID: 1}, Repo: &repo}
}

func repoData(tab string, role models.ProjectRole, content string) map[string]any {
	file := repoFiles[0]
	file.Version = 3
	cmp := diff.Compare("a\nb\r\n<b>old</b>\n", "a\nc\r\n<script>alert(1)</script>")
	return map[string]any{
		"History": &service.HistoryPage{Access: repoAccess(role), File: &file, Crumbs: service.Breadcrumbs(file.Path), Versions: versions},
		"Compare": &service.ComparePage{Access: repoAccess(role), File: &file, Crumbs: service.Breadcrumbs(file.Path), Versions: versions,
			From: &versions[1], To: &versions[0], Diff: cmp, Hunks: cmp.Hunks(3)},
		"Tab":    tab,
		"Access": repoAccess(role),
		"Limits": service.ProjectConfig{MaxFileSize: 5 << 20, MaxFilesPerUpload: 20},
		"Tree": &service.TreePage{Path: "src", Crumbs: service.Breadcrumbs("src"),
			Directories: []models.RepoDirectory{{ID: 3, Name: "util", Path: "src/util"}}, Files: repoFiles},
		"Blob": &service.BlobPage{File: &file, Crumbs: service.Breadcrumbs(file.Path), Content: content},
	}
}

func orgData(tab string) map[string]any {
	return map[string]any{
		"Tab":    tab,
		"Access": &service.OrgAccess{Org: &org, Role: models.OrgRoleOwner},
		"Members": []models.OrgMember{
			{UserID: 1, Username: "jane", Role: models.OrgRoleOwner},
			{UserID: 2, Username: "bob", Role: models.OrgRoleMember},
		},
		"Invitations":   []models.Invitation{inv},
		"InviteLink":    "https://devvault.example/invitations/tok",
		"InviteEmailed": false,
	}
}

func TestAllPagesRender(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 1, Username: "jane", Email: "jane@example.com", Role: models.RoleAdmin, Status: models.UserActive}
	sessions := []models.Session{
		{ID: 7, UserAgent: "Firefox", IPAddress: "1.2.3.4", LastSeenAt: time.Now()},
		{ID: 8, LastSeenAt: time.Now().Add(-3 * time.Hour)},
	}
	pages := map[string]*render.PageData{
		"home":        {},
		"login":       {Form: map[string]string{"login": "jane"}},
		"register":    {Errors: validation.Errors{"username": "bad"}},
		"dashboard":   {CurrentUser: user, Data: map[string]any{"ActiveSessions": 2}},
		"settings":    {CurrentUser: user, Flash: "Saved", Data: map[string]any{"Sessions": sessions, "CurrentSessionID": int64(7)}},
		"admin_users": {CurrentUser: user, Data: &service.UserPage{Users: []models.User{*user}, Total: 30, Page: 1, TotalPages: 2}},
		"error":       {Data: map[string]any{"Status": 404, "Heading": "Not found", "Message": "x"}},
		"orgs": {CurrentUser: user, Data: map[string]any{
			"Memberships": []models.Membership{{Organization: org, Role: models.OrgRoleOwner, MemberCount: 2}},
			"Invitations": []models.Invitation{inv},
		}},
		"dashboard_with_projects": {CurrentUser: user, Data: map[string]any{"ActiveSessions": 1, "Projects": []models.Project{project}}},
		"org_new":                 {CurrentUser: user, Errors: validation.Errors{"slug": "taken"}},
		"org_show":                {CurrentUser: user, Data: orgData("overview")},
		"org_members":             {CurrentUser: user, Data: orgData("members")},
		"org_settings":            {CurrentUser: user, Data: orgData("settings"), Errors: validation.Errors{"logo": "bad"}},
		"invitations":             {CurrentUser: user, Data: []models.Invitation{inv}},
		"invitation":              {CurrentUser: user, Data: map[string]any{"Invitation": &inv, "Expired": false}},

		"projects":               {CurrentUser: user, Data: []models.Project{project}},
		"project_new":            {CurrentUser: user, Form: map[string]string{"owner": "acme"}, Data: map[string]any{"Owners": []models.ProjectOwner{{UserID: 1, Name: "jane"}, {OrgID: 3, Name: "acme"}}}},
		"project_show":           {CurrentUser: user, Data: projectData("repos", models.ProjectRoleOwner)},
		"project_settings":       {CurrentUser: user, Data: projectData("settings", models.ProjectRoleOwner), Errors: validation.Errors{"confirm": "x"}},
		"project_members":        {CurrentUser: user, Data: projectData("members", models.ProjectRoleOwner)},
		"project_activity":       {CurrentUser: user, Data: projectData("activity", models.ProjectRoleRead)},
		"repo_new":               {CurrentUser: user, Data: projectData("repos", models.ProjectRoleAdmin)},
		"repo_tree":              {CurrentUser: user, Data: repoData("code", models.ProjectRoleWrite, ""), Errors: validation.Errors{"files": "bad"}},
		"repo_blob":              {CurrentUser: user, Data: repoData("code", models.ProjectRoleWrite, "package main\n")},
		"repo_settings":          {CurrentUser: user, Data: repoData("settings", models.ProjectRoleAdmin, "")},
		"repo_history":           {CurrentUser: user, Data: repoData("code", models.ProjectRoleWrite, ""), Errors: validation.Errors{"version": "x"}},
		"repo_compare":           {CurrentUser: user, Data: repoData("code", models.ProjectRoleRead, "")},
		"repo_blob_with_version": {CurrentUser: user, Data: versionBlobData(models.ProjectRoleWrite)},
	}
	for page, data := range pages {
		t.Run(page, func(t *testing.T) {
			data.CSRFToken = "tok123"
			rec := httptest.NewRecorder()
			r.Render(rec, http.StatusOK, strings.TrimSuffix(strings.TrimSuffix(page, "_with_projects"), "_with_version"), data)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Error("layout not rendered")
			}
			// Every POST form must carry the CSRF token.
			forms := strings.Count(body, `method="post"`)
			tokens := strings.Count(body, `name="csrf_token" value="tok123"`)
			if forms != tokens {
				t.Errorf("%d POST forms but %d CSRF fields", forms, tokens)
			}
		})
	}
}

func TestNavShowsAdminLinkOnlyToAdmins(t *testing.T) {
	r := newRenderer(t)
	for role, want := range map[models.Role]bool{models.RoleAdmin: true, models.RoleUser: false} {
		u := &models.User{Username: "x", Role: role, Status: models.UserActive}
		rec := httptest.NewRecorder()
		r.Render(rec, http.StatusOK, "home", &render.PageData{CurrentUser: u})
		if got := strings.Contains(rec.Body.String(), `href="/admin/users"`); got != want {
			t.Errorf("role %s: admin link shown = %v", role, got)
		}
	}
}

func TestRenderEscapesUserInput(t *testing.T) {
	r := newRenderer(t)
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "login", &render.PageData{Form: map[string]string{"login": `"><script>alert(1)</script>`}})
	if strings.Contains(rec.Body.String(), "<script>alert(1)</script>") {
		t.Error("user input was not escaped")
	}
}

func TestRenderUnknownPage(t *testing.T) {
	r := newRenderer(t)
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "nope", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestOrgPagesEscapeAndHideActions(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 2, Username: "bob", Status: models.UserActive, Role: models.RoleUser}
	data := orgData("members")
	data["Access"] = &service.OrgAccess{Org: &org, Role: models.OrgRoleMember}
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "org_members", &render.PageData{CurrentUser: user, Data: data})
	body := rec.Body.String()
	if strings.Contains(body, "<b>Corp</b>") {
		t.Error("organization name must be escaped")
	}
	for _, hidden := range []string{"/orgs/acme/invitations\"", "/remove\"", "/role\"", "/orgs/acme/settings\""} {
		if strings.Contains(body, hidden) {
			t.Errorf("ordinary member sees %s action", hidden)
		}
	}
}

func TestRepositoryPagesEscapeContent(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 1, Username: "jane", Status: models.UserActive, Role: models.RoleUser}
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_blob", &render.PageData{CurrentUser: user,
		Data: repoData("code", models.ProjectRoleRead, `</code><script>alert(1)</script><img src=x onerror=alert(2)>`)})
	body := rec.Body.String()
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<img src=x") {
		t.Error("file content was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped content missing")
	}
	if !strings.Contains(body, `class="language-go" data-highlight`) || !strings.Contains(body, "highlight.min.js") ||
		!strings.Contains(body, `integrity="sha384-`) {
		t.Error("syntax highlighting not set up")
	}

	rec = httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "project_activity", &render.PageData{CurrentUser: user, Data: projectData("activity", models.ProjectRoleRead)})
	if body := rec.Body.String(); strings.Contains(body, "<script>.go") || strings.Contains(body, "<b>bold</b>") {
		t.Error("activity or description not escaped")
	}
}

func TestRepositoryPagesHideActionsFromReaders(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 2, Username: "bob", Status: models.UserActive, Role: models.RoleUser}
	checks := map[string]map[string]any{
		"repo_tree":       repoData("code", models.ProjectRoleRead, ""),
		"repo_blob":       repoData("code", models.ProjectRoleRead, "x"),
		"project_show":    projectData("repos", models.ProjectRoleRead),
		"project_members": projectData("members", models.ProjectRoleRead),
	}
	for page, data := range checks {
		rec := httptest.NewRecorder()
		r.Render(rec, http.StatusOK, page, &render.PageData{CurrentUser: user, Data: data})
		body := rec.Body.String()
		for _, hidden := range []string{"/upload\"", "/dirs\"", "/delete-path\"", "/app/settings\"", "/web/settings\"", "/repos/new\"", "/role\"", "/members\" novalidate"} {
			if strings.Contains(body, hidden) {
				t.Errorf("%s: reader sees %s", page, hidden)
			}
		}
	}

	// Writers can upload, but an archived repository hides the forms.
	data := repoData("code", models.ProjectRoleWrite, "")
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_tree", &render.PageData{CurrentUser: user, Data: data})
	if !strings.Contains(rec.Body.String(), "/upload\"") {
		t.Error("writer cannot see the upload form")
	}
	archived := repo
	now := time.Now()
	archived.ArchivedAt = &now
	data["Access"] = &service.RepoAccess{ProjectAccess: &service.ProjectAccess{Project: &project, Role: models.ProjectRoleWrite}, Repo: &archived}
	rec = httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_tree", &render.PageData{CurrentUser: user, Data: data})
	if body := rec.Body.String(); strings.Contains(body, "/upload\"") || !strings.Contains(body, "read-only") {
		t.Error("archived repository still offers uploads")
	}
}

// versionBlobData shows version 1 of a file whose current version is 3.
func versionBlobData(role models.ProjectRole) map[string]any {
	data := repoData("code", role, "old <script>alert(1)</script>")
	blob := data["Blob"].(*service.BlobPage)
	blob.Version = &versions[2]
	return data
}

func TestVersionPagesEscapeContent(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 1, Username: "jane", Status: models.UserActive, Role: models.RoleUser}
	for _, page := range []string{"repo_history", "repo_compare", "repo_blob"} {
		data := repoData("code", models.ProjectRoleWrite, "")
		if page == "repo_blob" {
			data = versionBlobData(models.ProjectRoleWrite)
		}
		rec := httptest.NewRecorder()
		r.Render(rec, http.StatusOK, page, &render.PageData{CurrentUser: user, Data: data})
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", page, rec.Code)
		}
		for _, raw := range []string{"<script>alert(1)", "<i>v1</i>", "<b>old</b>"} {
			if strings.Contains(body, raw) {
				t.Errorf("%s: %s not escaped", page, raw)
			}
		}
	}

	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_compare", &render.PageData{CurrentUser: user, Data: repoData("code", models.ProjectRoleRead, "")})
	body := rec.Body.String()
	for _, want := range []string{`class="diff-del"`, `class="diff-add"`, "&lt;script&gt;alert(1)&lt;/script&gt;", "@@ -1,3 &#43;1,3 @@",
		"No newline at end of file", `class="diff-cr"`, "+2", "−2"} {
		if !strings.Contains(body, want) {
			t.Errorf("compare page lacks %q", want)
		}
	}

	rec = httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_blob", &render.PageData{CurrentUser: user, Data: versionBlobData(models.ProjectRoleWrite)})
	body = rec.Body.String()
	for _, want := range []string{"/versions/1/raw/src/main.go", "/versions/1/restore/src/main.go", "/compare/src/main.go?from=1&amp;to=3"} {
		if !strings.Contains(body, want) {
			t.Errorf("version page lacks %q", want)
		}
	}
	if strings.Contains(body, "/delete-path") {
		t.Error("version page offers to delete the file")
	}
}

func TestVersionPagesHideRestoreFromReaders(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 2, Username: "bob", Status: models.UserActive, Role: models.RoleUser}
	for page, data := range map[string]map[string]any{
		"repo_history": repoData("code", models.ProjectRoleRead, ""),
		"repo_blob":    versionBlobData(models.ProjectRoleRead),
	} {
		rec := httptest.NewRecorder()
		r.Render(rec, http.StatusOK, page, &render.PageData{CurrentUser: user, Data: data})
		body := rec.Body.String()
		if strings.Contains(body, "/restore/") {
			t.Errorf("%s: reader sees a restore form", page)
		}
		if !strings.Contains(body, "/history/src/main.go") && page == "repo_blob" {
			t.Errorf("%s: history link missing", page)
		}
	}
	// Writers see restore forms for every version but the current one.
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "repo_history", &render.PageData{CurrentUser: user, Data: repoData("code", models.ProjectRoleWrite, "")})
	if n := strings.Count(rec.Body.String(), "/restore/"); n != 2 {
		t.Errorf("restore forms = %d, want 2", n)
	}
}
