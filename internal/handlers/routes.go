package handlers

import (
	"io/fs"
	"net/http"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/middleware"
)

// Routes builds the application's router with all middleware applied.
func (h *Handlers) Routes(static fs.FS) http.Handler {
	mux := http.NewServeMux()
	authMW := middleware.NewAuth(h.Auth, h.Cookie, h.Logger, h.Forbidden)

	guest := authMW.RequireGuest
	signedIn := authMW.RequirePermission(authz.UseApp)
	admin := authMW.RequirePermission(authz.AdminAccess)
	handle := func(pattern string, mw func(http.Handler) http.Handler, fn http.HandlerFunc) {
		mux.Handle(pattern, mw(fn))
	}

	mux.Handle("GET /static/", http.StripPrefix("/static/", staticFiles(static)))
	mux.HandleFunc("GET /healthz", h.Health)
	mux.HandleFunc("GET /{$}", h.Home)

	handle("GET /register", guest, h.RegisterForm)
	handle("POST /register", guest, h.Register)
	handle("GET /login", guest, h.LoginForm)
	handle("POST /login", guest, h.Login)
	handle("POST /logout", authMW.RequireAuth, h.Logout)

	handle("GET /dashboard", signedIn, h.Dashboard)
	handle("GET /settings", signedIn, h.Settings)
	handle("POST /settings/profile", signedIn, h.UpdateProfile)
	handle("POST /settings/password", signedIn, h.ChangePassword)
	handle("POST /settings/sessions/{id}/revoke", signedIn, h.RevokeSession)
	handle("POST /settings/sessions/revoke-others", signedIn, h.RevokeOtherSessions)

	handle("GET /admin/users", admin, h.AdminUsers)

	handle("GET /orgs", signedIn, h.OrgList)
	handle("GET /orgs/new", signedIn, h.NewOrgForm)
	handle("POST /orgs", signedIn, h.CreateOrg)
	handle("GET /orgs/{org}", signedIn, h.OrgOverview)
	handle("GET /orgs/{org}/members", signedIn, h.OrgMembers)
	handle("POST /orgs/{org}/members/{user}/role", signedIn, h.ChangeMemberRole)
	handle("POST /orgs/{org}/members/{user}/remove", signedIn, h.RemoveOrgMember)
	handle("POST /orgs/{org}/leave", signedIn, h.LeaveOrg)
	handle("POST /orgs/{org}/invitations", signedIn, h.InviteMember)
	handle("POST /orgs/{org}/invitations/{id}/cancel", signedIn, h.CancelInvitation)
	handle("GET /orgs/{org}/settings", signedIn, h.OrgSettings)
	handle("POST /orgs/{org}/settings", signedIn, h.UpdateOrg)
	handle("GET /orgs/{org}/logo", signedIn, h.OrgLogo)
	handle("POST /orgs/{org}/logo", signedIn, h.UploadOrgLogo)
	handle("POST /orgs/{org}/logo/delete", signedIn, h.RemoveOrgLogo)
	handle("POST /orgs/{org}/delete", signedIn, h.DeleteOrg)

	// Projects and repositories. Pages of public projects and
	// repositories are open to anonymous visitors (public); the service
	// decides what each user may see. Everything that changes data
	// requires signing in.
	public := noStore
	handle("GET /projects", signedIn, h.ProjectList)
	handle("GET /projects/new", signedIn, h.NewProjectForm)
	handle("POST /projects", signedIn, h.CreateProject)
	handle("GET /projects/{owner}/{project}", public, h.ProjectOverview)
	handle("GET /projects/{owner}/{project}/settings", signedIn, h.ProjectSettings)
	handle("POST /projects/{owner}/{project}/settings", signedIn, h.UpdateProject)
	handle("POST /projects/{owner}/{project}/archive", signedIn, h.ArchiveProject)
	handle("POST /projects/{owner}/{project}/unarchive", signedIn, h.UnarchiveProject)
	handle("POST /projects/{owner}/{project}/delete", signedIn, h.DeleteProject)
	handle("GET /projects/{owner}/{project}/members", signedIn, h.ProjectMembers)
	handle("POST /projects/{owner}/{project}/members", signedIn, h.AddProjectMember)
	handle("POST /projects/{owner}/{project}/members/{user}/role", signedIn, h.ChangeProjectMemberRole)
	handle("POST /projects/{owner}/{project}/members/{user}/remove", signedIn, h.RemoveProjectMember)
	handle("GET /projects/{owner}/{project}/activity", signedIn, h.ProjectActivity)
	handle("GET /projects/{owner}/{project}/repos/new", signedIn, h.NewRepoForm)
	handle("POST /projects/{owner}/{project}/repos", signedIn, h.CreateRepo)

	repo := "/projects/{owner}/{project}/repos/{repo}"
	handle("GET "+repo, public, h.RepoTree)
	handle("GET "+repo+"/tree/{path...}", public, h.RepoTree)
	handle("GET "+repo+"/blob/{path...}", public, h.RepoBlob)
	handle("GET "+repo+"/raw/{path...}", public, h.RepoRaw)
	handle("GET "+repo+"/archive", public, h.RepoArchive)
	handle("POST "+repo+"/upload", signedIn, h.UploadFiles)
	handle("POST "+repo+"/dirs", signedIn, h.CreateDirectory)
	handle("POST "+repo+"/delete-path", signedIn, h.DeletePath)
	handle("GET "+repo+"/history/{path...}", public, h.FileHistory)
	handle("GET "+repo+"/compare/{path...}", public, h.CompareVersions)
	handle("GET "+repo+"/versions/{version}/blob/{path...}", public, h.VersionBlob)
	handle("GET "+repo+"/versions/{version}/raw/{path...}", public, h.VersionRaw)
	handle("POST "+repo+"/versions/{version}/restore/{path...}", signedIn, h.RestoreVersion)
	handle("GET "+repo+"/settings", signedIn, h.RepoSettings)
	handle("POST "+repo+"/settings", signedIn, h.UpdateRepo)
	handle("POST "+repo+"/archive", signedIn, h.ArchiveRepo)
	handle("POST "+repo+"/unarchive", signedIn, h.UnarchiveRepo)
	handle("POST "+repo+"/delete", signedIn, h.DeleteRepo)

	handle("GET /invitations", signedIn, h.Invitations)
	handle("GET /invitations/{token}", signedIn, h.InvitationByToken)
	handle("POST /invitations/{id}/accept", signedIn, h.AcceptInvitation)
	handle("POST /invitations/{id}/decline", signedIn, h.DeclineInvitation)

	mux.HandleFunc("/", h.NotFound)

	return middleware.Chain(mux,
		middleware.RequestID,
		middleware.Logger(h.Logger),
		middleware.Recoverer(h.Logger),
		middleware.SecurityHeaders(h.Production),
		authMW.LoadUser,
		h.csrf.Protect,
	)
}

// staticFiles serves embedded assets without directory listings.
func staticFiles(fsys fs.FS) http.Handler {
	fileServer := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || r.URL.Path[len(r.URL.Path)-1] == '/' {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		fileServer.ServeHTTP(w, r)
	})
}
