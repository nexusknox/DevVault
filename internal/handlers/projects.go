package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// ProjectService is the project and repository behaviour the handlers
// need. Every method enforces project roles and visibility itself;
// handlers only translate errors into responses. A userID of 0 stands for
// an anonymous visitor.
type ProjectService interface {
	OwnerChoices(ctx context.Context, u *models.User) ([]models.ProjectOwner, error)
	CreateProject(ctx context.Context, userID int64, in service.ProjectInput) (*models.Project, error)
	Get(ctx context.Context, userID int64, owner, name string) (*service.ProjectAccess, error)
	ListForUser(ctx context.Context, userID int64) ([]models.Project, error)
	OrgProjects(ctx context.Context, userID, orgID int64) ([]models.Project, error)
	Overview(ctx context.Context, userID int64, owner, name string) (*service.ProjectPage, error)
	UpdateProject(ctx context.Context, userID int64, owner, name string, in service.ProjectInput) error
	SetProjectArchived(ctx context.Context, userID int64, owner, name string, archived bool) error
	DeleteProject(ctx context.Context, userID int64, owner, name, confirm string) error
	Members(ctx context.Context, userID int64, owner, name string) (*service.ProjectMembersPage, error)
	AddMember(ctx context.Context, userID int64, owner, name string, in service.MemberInput) error
	ChangeMemberRole(ctx context.Context, userID int64, owner, name string, targetID int64, role models.ProjectRole) error
	RemoveMember(ctx context.Context, userID int64, owner, name string, targetID int64) error
	Activity(ctx context.Context, userID int64, owner, name string, page int) (*service.ActivityPage, error)

	CreateRepo(ctx context.Context, userID int64, owner, project string, in service.RepoInput) (*models.Repository, error)
	Repo(ctx context.Context, userID int64, owner, project, repo string) (*service.RepoAccess, error)
	UpdateRepo(ctx context.Context, userID int64, owner, project, repo string, in service.RepoInput) error
	SetRepoArchived(ctx context.Context, userID int64, owner, project, repo string, archived bool) error
	DeleteRepo(ctx context.Context, userID int64, owner, project, repo, confirm string) error
	Tree(ctx context.Context, userID int64, owner, project, repo, dirPath string) (*service.TreePage, error)
	Blob(ctx context.Context, userID int64, owner, project, repo, filePath string) (*service.BlobPage, error)
	OpenFile(ctx context.Context, userID int64, owner, project, repo, filePath string) (io.ReadSeekCloser, *models.RepoFile, error)
	Archive(ctx context.Context, userID int64, owner, project, repo string) (*service.RepoAccess, func(io.Writer) error, error)
	Upload(ctx context.Context, userID int64, owner, project, repo, dirPath, message string, files []service.FileUpload) (*service.UploadResult, error)
	CreateDirectory(ctx context.Context, userID int64, owner, project, repo, parentPath, name string) (string, error)
	DeletePath(ctx context.Context, userID int64, owner, project, repo, target string) (string, error)
	History(ctx context.Context, userID int64, owner, project, repo, filePath string) (*service.HistoryPage, error)
	VersionBlob(ctx context.Context, userID int64, owner, project, repo, filePath string, version int) (*service.BlobPage, error)
	OpenVersion(ctx context.Context, userID int64, owner, project, repo, filePath string, version int) (io.ReadSeekCloser, *models.RepoFile, *models.FileVersion, error)
	Compare(ctx context.Context, userID int64, owner, project, repo, filePath string, from, to int) (*service.ComparePage, error)
	RestoreVersion(ctx context.Context, userID int64, owner, project, repo, filePath string, version int, message string) (*models.FileVersion, error)
	Limits() service.ProjectConfig
}

// ProjectPageData is shown on the project pages.
type ProjectPageData struct {
	Access *service.ProjectAccess
	// Tab is the active project tab: repos, members, activity or settings.
	Tab string

	Repos    []models.Repository
	Members  []models.ProjectMember
	Roles    []models.ProjectRole
	Activity *service.ActivityPage
}

// ProjectNewData is shown on the new-project form.
type ProjectNewData struct {
	Owners []models.ProjectOwner
}

// userIDFrom returns the signed-in user's ID, or 0 for anonymous visitors.
func userIDFrom(r *http.Request) int64 {
	if u := middleware.UserFrom(r.Context()); u != nil {
		return u.ID
	}
	return 0
}

func projectPath(owner, name string, parts ...string) string {
	p := "/projects/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
	for _, part := range parts {
		p += "/" + part
	}
	return p
}

func pv(r *http.Request) (owner, project string) {
	return r.PathValue("owner"), r.PathValue("project")
}

// projectError responds to errors from the project service that are not
// validation errors. Projects and repositories the user may not see get
// 404 so they are not revealed; visible ones the user may not change get
// 403; archived ones get 409.
func (h *Handlers) projectError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, models.ErrNotFound):
		h.NotFound(w, r)
	case errors.Is(err, service.ErrForbidden):
		h.Logger.WarnContext(r.Context(), "project action forbidden", "user_id", userIDFrom(r), "path", r.URL.Path)
		h.Forbidden(w, r)
	case errors.Is(err, service.ErrArchived):
		h.errorPage(w, r, http.StatusConflict, "Read-only",
			"This project or repository is archived. Unarchive it to make changes.")
	default:
		h.serverError(w, r, err)
	}
}

// noStore keeps pages that may show private data out of shared caches.
// Routes behind RequireAuth already get it; public project pages need it
// too because signed-in members see more than visitors.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// ProjectList lists the projects the user can work on.
func (h *Handlers) ProjectList(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	ps, err := h.Projects.ListForUser(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p := h.page(w, r, "Projects")
	p.Data = ps
	h.Renderer.Render(w, http.StatusOK, "projects", p)
}

func (h *Handlers) renderNewProject(w http.ResponseWriter, r *http.Request, status int, p *render.PageData) {
	u := middleware.UserFrom(r.Context())
	owners, err := h.Projects.OwnerChoices(r.Context(), u)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p.Title = "New project"
	p.Data = ProjectNewData{Owners: owners}
	h.Renderer.Render(w, status, "project_new", p)
}

// NewProjectForm shows the create-project form. ?owner= preselects an
// organization.
func (h *Handlers) NewProjectForm(w http.ResponseWriter, r *http.Request) {
	p := h.page(w, r, "")
	owner := r.URL.Query().Get("owner")
	if owner == "" {
		owner = middleware.UserFrom(r.Context()).Username
	}
	p.Form = map[string]string{"owner": owner, "visibility": string(models.VisibilityPrivate)}
	h.renderNewProject(w, r, http.StatusOK, p)
}

// CreateProject creates a project.
func (h *Handlers) CreateProject(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	in := service.ProjectInput{
		Owner:       r.PostForm.Get("owner"),
		Name:        r.PostForm.Get("name"),
		Description: r.PostForm.Get("description"),
		Visibility:  models.Visibility(r.PostForm.Get("visibility")),
	}
	proj, err := h.Projects.CreateProject(r.Context(), u.ID, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Form = map[string]string{"owner": in.Owner, "name": in.Name, "description": in.Description, "visibility": string(in.Visibility)}
		p.Errors = ve.Fields
		h.renderNewProject(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "project_created")
	http.Redirect(w, r, projectPath(proj.OwnerName, proj.Name), http.StatusSeeOther)
}

func (h *Handlers) renderProject(w http.ResponseWriter, r *http.Request, status int, page string, p *render.PageData, d *ProjectPageData) {
	if p == nil {
		p = h.page(w, r, "")
	}
	p.Title = d.Access.Project.FullName()
	p.Data = d
	h.Renderer.Render(w, status, page, p)
}

// ProjectOverview shows a project and the repositories the user may see.
// Public projects are visible to anyone, including anonymous visitors.
func (h *Handlers) ProjectOverview(w http.ResponseWriter, r *http.Request) {
	owner, name := pv(r)
	pp, err := h.Projects.Overview(r.Context(), userIDFrom(r), owner, name)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderProject(w, r, http.StatusOK, "project_show", nil, &ProjectPageData{Access: pp.Access, Tab: "repos", Repos: pp.Repos})
}

// ProjectSettings shows the project settings to project admins and owners.
func (h *Handlers) ProjectSettings(w http.ResponseWriter, r *http.Request) {
	owner, name := pv(r)
	a, err := h.Projects.Get(r.Context(), userIDFrom(r), owner, name)
	if err == nil && !a.Can(authz.ProjectEdit) {
		err = service.ErrForbidden
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	p := h.page(w, r, "")
	p.Form = map[string]string{"description": a.Project.Description, "visibility": string(a.Project.Visibility)}
	h.renderProject(w, r, http.StatusOK, "project_settings", p, &ProjectPageData{Access: a, Tab: "settings"})
}

func (h *Handlers) projectSettingsError(w http.ResponseWriter, r *http.Request, ve *service.ValidationError, form map[string]string) {
	owner, name := pv(r)
	a, err := h.Projects.Get(r.Context(), userIDFrom(r), owner, name)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	if form == nil {
		form = map[string]string{"description": a.Project.Description, "visibility": string(a.Project.Visibility)}
	}
	p := h.page(w, r, "")
	p.Form, p.Errors = form, ve.Fields
	h.renderProject(w, r, http.StatusUnprocessableEntity, "project_settings", p, &ProjectPageData{Access: a, Tab: "settings"})
}

// UpdateProject saves the project settings.
func (h *Handlers) UpdateProject(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, name := pv(r)
	in := service.ProjectInput{Description: r.PostForm.Get("description"), Visibility: models.Visibility(r.PostForm.Get("visibility"))}
	err := h.Projects.UpdateProject(r.Context(), userIDFrom(r), owner, name, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.projectSettingsError(w, r, ve, map[string]string{"description": in.Description, "visibility": string(in.Visibility)})
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "project_updated")
	http.Redirect(w, r, projectPath(owner, name, "settings"), http.StatusSeeOther)
}

// ArchiveProject and UnarchiveProject toggle the read-only state.
func (h *Handlers) ArchiveProject(w http.ResponseWriter, r *http.Request) {
	h.setProjectArchived(w, r, true)
}

func (h *Handlers) UnarchiveProject(w http.ResponseWriter, r *http.Request) {
	h.setProjectArchived(w, r, false)
}

func (h *Handlers) setProjectArchived(w http.ResponseWriter, r *http.Request, archived bool) {
	owner, name := pv(r)
	if err := h.Projects.SetProjectArchived(r.Context(), userIDFrom(r), owner, name, archived); err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, map[bool]string{true: "project_archived", false: "project_unarchived"}[archived])
	http.Redirect(w, r, projectPath(owner, name), http.StatusSeeOther)
}

// DeleteProject deletes the project. Project owners only.
func (h *Handlers) DeleteProject(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, name := pv(r)
	err := h.Projects.DeleteProject(r.Context(), userIDFrom(r), owner, name, r.PostForm.Get("confirm"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.projectSettingsError(w, r, ve, nil)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "project_deleted")
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

func (h *Handlers) renderProjectMembers(w http.ResponseWriter, r *http.Request, status int, p *render.PageData) {
	owner, name := pv(r)
	mp, err := h.Projects.Members(r.Context(), userIDFrom(r), owner, name)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderProject(w, r, status, "project_members", p,
		&ProjectPageData{Access: mp.Access, Tab: "members", Members: mp.Members, Roles: models.ProjectMemberRoles})
}

// ProjectMembers lists the project's members. Members only.
func (h *Handlers) ProjectMembers(w http.ResponseWriter, r *http.Request) {
	h.renderProjectMembers(w, r, http.StatusOK, nil)
}

// AddProjectMember gives a user a project role.
func (h *Handlers) AddProjectMember(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, name := pv(r)
	in := service.MemberInput{Username: r.PostForm.Get("username"), Role: models.ProjectRole(r.PostForm.Get("role"))}
	err := h.Projects.AddMember(r.Context(), userIDFrom(r), owner, name, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Form = map[string]string{"username": in.Username, "role": string(in.Role)}
		p.Errors = ve.Fields
		h.renderProjectMembers(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "project_member_added")
	http.Redirect(w, r, projectPath(owner, name, "members"), http.StatusSeeOther)
}

// ChangeProjectMemberRole changes a member's project role.
func (h *Handlers) ChangeProjectMemberRole(w http.ResponseWriter, r *http.Request) {
	targetID, ok := pathID(r, "user")
	if !ok {
		h.NotFound(w, r)
		return
	}
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, name := pv(r)
	err := h.Projects.ChangeMemberRole(r.Context(), userIDFrom(r), owner, name, targetID, models.ProjectRole(r.PostForm.Get("role")))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.badRequest(w, r)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "project_role_changed")
	http.Redirect(w, r, projectPath(owner, name, "members"), http.StatusSeeOther)
}

// RemoveProjectMember removes a member, or lets a member leave.
func (h *Handlers) RemoveProjectMember(w http.ResponseWriter, r *http.Request) {
	targetID, ok := pathID(r, "user")
	if !ok {
		h.NotFound(w, r)
		return
	}
	owner, name := pv(r)
	uid := userIDFrom(r)
	if err := h.Projects.RemoveMember(r.Context(), uid, owner, name, targetID); err != nil {
		h.projectError(w, r, err)
		return
	}
	if targetID == uid {
		h.flash.set(w, "project_left")
		http.Redirect(w, r, "/projects", http.StatusSeeOther)
		return
	}
	h.flash.set(w, "project_member_removed")
	http.Redirect(w, r, projectPath(owner, name, "members"), http.StatusSeeOther)
}

// ProjectActivity shows the project history. Members only.
func (h *Handlers) ProjectActivity(w http.ResponseWriter, r *http.Request) {
	owner, name := pv(r)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	ap, err := h.Projects.Activity(r.Context(), userIDFrom(r), owner, name, page)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderProject(w, r, http.StatusOK, "project_activity", nil, &ProjectPageData{Access: ap.Access, Tab: "activity", Activity: ap})
}
