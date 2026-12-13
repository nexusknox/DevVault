package handlers

import (
	"errors"
	"mime"
	"net/http"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// RepoPageData is shown on the repository pages.
type RepoPageData struct {
	Access *service.RepoAccess
	// Tab is the active repository tab: code or settings.
	Tab     string
	Tree    *service.TreePage
	Blob    *service.BlobPage
	History *service.HistoryPage
	Compare *service.ComparePage
	Limits  service.ProjectConfig
}

func rv(r *http.Request) (owner, project, repo string) {
	return r.PathValue("owner"), r.PathValue("project"), r.PathValue("repo")
}

func (h *Handlers) renderRepo(w http.ResponseWriter, r *http.Request, status int, page string, p *render.PageData, d *RepoPageData) {
	if p == nil {
		p = h.page(w, r, "")
	}
	p.Title = d.Access.Project.FullName() + "/" + d.Access.Repo.Name
	d.Limits = h.Projects.Limits()
	p.Data = d
	h.Renderer.Render(w, status, page, p)
}

// NewRepoForm shows the create-repository form.
func (h *Handlers) NewRepoForm(w http.ResponseWriter, r *http.Request) {
	owner, name := pv(r)
	a, err := h.Projects.Get(r.Context(), userIDFrom(r), owner, name)
	if err == nil && !a.Can(authz.RepoManage) {
		err = service.ErrForbidden
	}
	if err == nil && a.Project.IsArchived() {
		err = service.ErrArchived
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	p := h.page(w, r, "")
	p.Form = map[string]string{"visibility": string(a.Project.Visibility)}
	h.renderProject(w, r, http.StatusOK, "repo_new", p, &ProjectPageData{Access: a, Tab: "repos"})
}

// CreateRepo creates a repository.
func (h *Handlers) CreateRepo(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, name := pv(r)
	in := service.RepoInput{
		Name:        r.PostForm.Get("name"),
		Description: r.PostForm.Get("description"),
		Visibility:  models.Visibility(r.PostForm.Get("visibility")),
	}
	repo, err := h.Projects.CreateRepo(r.Context(), userIDFrom(r), owner, name, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		a, err := h.Projects.Get(r.Context(), userIDFrom(r), owner, name)
		if err != nil {
			h.projectError(w, r, err)
			return
		}
		p := h.page(w, r, "")
		p.Form = map[string]string{"name": in.Name, "description": in.Description, "visibility": string(in.Visibility)}
		p.Errors = ve.Fields
		h.renderProject(w, r, http.StatusUnprocessableEntity, "repo_new", p, &ProjectPageData{Access: a, Tab: "repos"})
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "repo_created")
	http.Redirect(w, r, projectPath(owner, name, "repos", models.EscapePath(repo.Name)), http.StatusSeeOther)
}

func (h *Handlers) renderTree(w http.ResponseWriter, r *http.Request, status int, p *render.PageData, dir string) {
	owner, project, repo := rv(r)
	tp, err := h.Projects.Tree(r.Context(), userIDFrom(r), owner, project, repo, dir)
	if errors.Is(err, models.ErrNotFound) && status != http.StatusOK && dir != "" {
		// A form named a directory that is invalid or gone: show the
		// validation errors on the repository root instead.
		tp, err = h.Projects.Tree(r.Context(), userIDFrom(r), owner, project, repo, "")
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderRepo(w, r, status, "repo_tree", p, &RepoPageData{Access: tp.Access, Tab: "code", Tree: tp})
}

// RepoTree lists a directory. Public repositories are visible to anyone.
func (h *Handlers) RepoTree(w http.ResponseWriter, r *http.Request) {
	h.renderTree(w, r, http.StatusOK, nil, r.PathValue("path"))
}

// RepoBlob shows a file. Text is rendered escaped inside <pre>, never as
// markup, and syntax highlighting runs on the client.
func (h *Handlers) RepoBlob(w http.ResponseWriter, r *http.Request) {
	owner, project, repo := rv(r)
	bp, err := h.Projects.Blob(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"))
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderRepo(w, r, http.StatusOK, "repo_blob", nil, &RepoPageData{Access: bp.Access, Tab: "code", Blob: bp})
}

// RepoRaw downloads a file. Images are shown inline with their detected
// type; everything else is sent as an attachment. The response is
// sandboxed so it can never run as a document on this origin.
func (h *Handlers) RepoRaw(w http.ResponseWriter, r *http.Request) {
	owner, project, repo := rv(r)
	f, file, err := h.Projects.OpenFile(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"))
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	defer f.Close()
	disposition, contentType := "attachment", file.ContentType
	switch {
	case file.IsImage():
		disposition = "inline"
	case !file.IsText:
		contentType = "application/octet-stream"
	}
	hdr := w.Header()
	hdr.Set("Content-Type", contentType)
	hdr.Set("Content-Disposition", contentDisposition(disposition, file.Name))
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hdr.Set("Cache-Control", "private, no-cache")
	hdr.Set("ETag", `"`+file.SHA256+`"`)
	http.ServeContent(w, r, "", file.UpdatedAt, f)
}

// contentDisposition builds a Content-Disposition header. Non-ASCII names
// are encoded as RFC 2231 parameters by mime.FormatMediaType.
func contentDisposition(kind, filename string) string {
	if v := mime.FormatMediaType(kind, map[string]string{"filename": filename}); v != "" {
		return v
	}
	return kind
}

// RepoArchive downloads the whole repository as a ZIP file.
func (h *Handlers) RepoArchive(w http.ResponseWriter, r *http.Request) {
	owner, project, repo := rv(r)
	a, write, err := h.Projects.Archive(r.Context(), userIDFrom(r), owner, project, repo)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "application/zip")
	hdr.Set("Content-Disposition", contentDisposition("attachment", a.Repo.Name+".zip"))
	hdr.Set("Cache-Control", "private, no-store")
	if err := write(w); err != nil {
		// Headers are already sent; the client sees a truncated download.
		h.Logger.ErrorContext(r.Context(), "write repository archive", "repository_id", a.Repo.ID, "err", err)
	}
}

// UploadFiles stores the files of a multipart upload in a directory. The
// CSRF middleware has already parsed the body within MAX_UPLOAD_SIZE.
func (h *Handlers) UploadFiles(w http.ResponseWriter, r *http.Request) {
	owner, project, repo := rv(r)
	dir := r.FormValue("dir")
	var files []service.FileUpload
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["files"] {
			f, err := fh.Open()
			if err != nil {
				h.serverError(w, r, err)
				return
			}
			defer f.Close()
			files = append(files, service.FileUpload{Name: fh.Filename, Content: f})
		}
	}
	res, err := h.Projects.Upload(r.Context(), userIDFrom(r), owner, project, repo, dir, r.FormValue("message"), files)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Errors = ve.Fields
		p.Form = map[string]string{"message": r.FormValue("message")}
		h.renderTree(w, r, http.StatusUnprocessableEntity, p, dir)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	if len(res.Created)+len(res.Updated) == 0 {
		h.flash.set(w, "files_unchanged")
	} else {
		h.flash.set(w, "files_uploaded")
	}
	http.Redirect(w, r, h.treeURL(r, res.Dir), http.StatusSeeOther)
}

func (h *Handlers) treeURL(r *http.Request, dir string) string {
	owner, project, repo := rv(r)
	p := &models.Project{OwnerName: owner, Name: project}
	return p.TreeURL(repo, dir)
}

// CreateDirectory creates a directory (and any missing parents).
func (h *Handlers) CreateDirectory(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, project, repo := rv(r)
	parent := r.PostForm.Get("dir")
	created, err := h.Projects.CreateDirectory(r.Context(), userIDFrom(r), owner, project, repo, parent, r.PostForm.Get("name"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Form = map[string]string{"name": r.PostForm.Get("name")}
		p.Errors = ve.Fields
		h.renderTree(w, r, http.StatusUnprocessableEntity, p, parent)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "dir_created")
	http.Redirect(w, r, h.treeURL(r, created), http.StatusSeeOther)
}

// DeletePath deletes a file or a directory with its contents.
func (h *Handlers) DeletePath(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, project, repo := rv(r)
	parent, err := h.Projects.DeletePath(r.Context(), userIDFrom(r), owner, project, repo, r.PostForm.Get("path"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.badRequest(w, r)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "path_deleted")
	http.Redirect(w, r, h.treeURL(r, parent), http.StatusSeeOther)
}

// RepoSettings shows the repository settings to project admins and owners.
func (h *Handlers) RepoSettings(w http.ResponseWriter, r *http.Request) {
	owner, project, repo := rv(r)
	a, err := h.Projects.Repo(r.Context(), userIDFrom(r), owner, project, repo)
	if err == nil && !a.Can(authz.RepoManage) {
		err = service.ErrForbidden
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	p := h.page(w, r, "")
	p.Form = map[string]string{"description": a.Repo.Description, "visibility": string(a.Repo.Visibility)}
	h.renderRepo(w, r, http.StatusOK, "repo_settings", p, &RepoPageData{Access: a, Tab: "settings"})
}

func (h *Handlers) repoSettingsError(w http.ResponseWriter, r *http.Request, ve *service.ValidationError, form map[string]string) {
	owner, project, repo := rv(r)
	a, err := h.Projects.Repo(r.Context(), userIDFrom(r), owner, project, repo)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	if form == nil {
		form = map[string]string{"description": a.Repo.Description, "visibility": string(a.Repo.Visibility)}
	}
	p := h.page(w, r, "")
	p.Form, p.Errors = form, ve.Fields
	h.renderRepo(w, r, http.StatusUnprocessableEntity, "repo_settings", p, &RepoPageData{Access: a, Tab: "settings"})
}

// UpdateRepo saves the repository settings.
func (h *Handlers) UpdateRepo(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, project, repo := rv(r)
	in := service.RepoInput{Description: r.PostForm.Get("description"), Visibility: models.Visibility(r.PostForm.Get("visibility"))}
	err := h.Projects.UpdateRepo(r.Context(), userIDFrom(r), owner, project, repo, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.repoSettingsError(w, r, ve, map[string]string{"description": in.Description, "visibility": string(in.Visibility)})
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "repo_updated")
	http.Redirect(w, r, projectPath(owner, project, "repos", models.EscapePath(repo), "settings"), http.StatusSeeOther)
}

// ArchiveRepo and UnarchiveRepo toggle the repository's read-only state.
func (h *Handlers) ArchiveRepo(w http.ResponseWriter, r *http.Request) { h.setRepoArchived(w, r, true) }
func (h *Handlers) UnarchiveRepo(w http.ResponseWriter, r *http.Request) {
	h.setRepoArchived(w, r, false)
}

func (h *Handlers) setRepoArchived(w http.ResponseWriter, r *http.Request, archived bool) {
	owner, project, repo := rv(r)
	if err := h.Projects.SetRepoArchived(r.Context(), userIDFrom(r), owner, project, repo, archived); err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, map[bool]string{true: "repo_archived", false: "repo_unarchived"}[archived])
	http.Redirect(w, r, h.treeURL(r, ""), http.StatusSeeOther)
}

// DeleteRepo deletes the repository and its files.
func (h *Handlers) DeleteRepo(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	owner, project, repo := rv(r)
	err := h.Projects.DeleteRepo(r.Context(), userIDFrom(r), owner, project, repo, r.PostForm.Get("confirm"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.repoSettingsError(w, r, ve, nil)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "repo_deleted")
	http.Redirect(w, r, projectPath(owner, project), http.StatusSeeOther)
}
