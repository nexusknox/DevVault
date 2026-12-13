package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// versionParam reads the {version} path value. Anything but a positive
// number is reported as not found.
func versionParam(r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("version"))
	return n, err == nil && n >= 1
}

// queryVersion reads an optional version number from the query string,
// returning def when it is absent.
func queryVersion(r *http.Request, key string, def int) (int, bool) {
	s := r.URL.Query().Get(key)
	if s == "" {
		return def, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0
}

func (h *Handlers) renderHistory(w http.ResponseWriter, r *http.Request, status int, p *render.PageData) {
	owner, project, repo := rv(r)
	hp, err := h.Projects.History(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"))
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderRepo(w, r, status, "repo_history", p, &RepoPageData{Access: hp.Access, Tab: "code", History: hp})
}

// FileHistory lists the versions of a file.
func (h *Handlers) FileHistory(w http.ResponseWriter, r *http.Request) {
	h.renderHistory(w, r, http.StatusOK, nil)
}

// VersionBlob shows an earlier version of a file. Like RepoBlob, text is
// rendered escaped and never as markup.
func (h *Handlers) VersionBlob(w http.ResponseWriter, r *http.Request) {
	version, ok := versionParam(r)
	if !ok {
		h.NotFound(w, r)
		return
	}
	owner, project, repo := rv(r)
	bp, err := h.Projects.VersionBlob(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"), version)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderRepo(w, r, http.StatusOK, "repo_blob", nil, &RepoPageData{Access: bp.Access, Tab: "code", Blob: bp})
}

// VersionRaw downloads an earlier version of a file with the same
// sandboxing as RepoRaw.
func (h *Handlers) VersionRaw(w http.ResponseWriter, r *http.Request) {
	version, ok := versionParam(r)
	if !ok {
		h.NotFound(w, r)
		return
	}
	owner, project, repo := rv(r)
	f, file, v, err := h.Projects.OpenVersion(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"), version)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	defer f.Close()
	disposition, contentType := "attachment", v.ContentType
	switch {
	case v.IsImage():
		disposition = "inline"
	case !v.IsText:
		contentType = "application/octet-stream"
	}
	hdr := w.Header()
	hdr.Set("Content-Type", contentType)
	hdr.Set("Content-Disposition", contentDisposition(disposition, file.Name))
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hdr.Set("Cache-Control", "private, no-cache")
	hdr.Set("ETag", `"`+v.SHA256+`"`)
	http.ServeContent(w, r, "", v.CreatedAt, f)
}

// CompareVersions shows the line diff between two versions of a file:
// ?from=N&to=M, by default the current version against the one before it.
func (h *Handlers) CompareVersions(w http.ResponseWriter, r *http.Request) {
	from, okFrom := queryVersion(r, "from", -1)
	to, okTo := queryVersion(r, "to", 0)
	if !okFrom || !okTo {
		h.NotFound(w, r)
		return
	}
	owner, project, repo := rv(r)
	cp, err := h.Projects.Compare(r.Context(), userIDFrom(r), owner, project, repo, r.PathValue("path"), from, to)
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.renderRepo(w, r, http.StatusOK, "repo_compare", nil, &RepoPageData{Access: cp.Access, Tab: "code", Compare: cp})
}

// RestoreVersion makes an earlier version current again by recording it
// as a new version.
func (h *Handlers) RestoreVersion(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	version, ok := versionParam(r)
	if !ok {
		h.NotFound(w, r)
		return
	}
	owner, project, repo := rv(r)
	filePath := r.PathValue("path")
	_, err := h.Projects.RestoreVersion(r.Context(), userIDFrom(r), owner, project, repo, filePath, version, r.PostForm.Get("message"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Errors = ve.Fields
		p.Form = map[string]string{"message": r.PostForm.Get("message"), "version": strconv.Itoa(version)}
		h.renderHistory(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if err != nil {
		h.projectError(w, r, err)
		return
	}
	h.flash.set(w, "version_restored")
	pr := &models.Project{OwnerName: owner, Name: project}
	http.Redirect(w, r, pr.HistoryURL(repo, filePath), http.StatusSeeOther)
}
