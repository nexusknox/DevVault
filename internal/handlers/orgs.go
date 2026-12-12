package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// OrgService is the organization behaviour the handlers need. Every
// method enforces organization roles itself; handlers only translate
// errors into responses.
type OrgService interface {
	Create(ctx context.Context, userID int64, in service.OrgInput) (*models.Organization, error)
	Get(ctx context.Context, userID int64, slug string) (*service.OrgAccess, error)
	Memberships(ctx context.Context, userID int64) ([]models.Membership, error)
	Update(ctx context.Context, userID int64, slug string, in service.OrgInput) error
	Delete(ctx context.Context, userID int64, slug, confirm string) error
	SetLogo(ctx context.Context, userID int64, slug string, r io.Reader) error
	RemoveLogo(ctx context.Context, userID int64, slug string) error
	Logo(ctx context.Context, userID int64, slug string) (io.ReadSeekCloser, *models.Organization, error)
	Members(ctx context.Context, userID int64, slug string) (*service.MembersPage, error)
	ChangeRole(ctx context.Context, userID int64, slug string, targetID int64, role models.OrgRole) error
	RemoveMember(ctx context.Context, userID int64, slug string, targetID int64) error
	Leave(ctx context.Context, userID int64, slug string) error
	Invite(ctx context.Context, userID int64, slug string, in service.InviteInput) (*service.InviteResult, error)
	CancelInvitation(ctx context.Context, userID int64, slug string, invitationID int64) error
	PendingInvitations(ctx context.Context, userID int64) ([]models.Invitation, error)
	InvitationByToken(ctx context.Context, userID int64, token string) (*models.Invitation, error)
	AcceptInvitation(ctx context.Context, userID, invitationID int64) (*models.Organization, error)
	DeclineInvitation(ctx context.Context, userID, invitationID int64) error
}

// OrgPageData is shown on the organization pages.
type OrgPageData struct {
	*service.MembersPage
	// Tab is the active organization tab: overview, members or settings.
	Tab string
	// InviteLink is shown once, right after an invitation is created.
	InviteLink    string
	InviteEmailed bool
	Roles         []models.OrgRole
	// Projects are the organization's projects (overview tab only).
	Projects []models.Project
}

// OrgListData is shown on the organizations index.
type OrgListData struct {
	Memberships []models.Membership
	Invitations []models.Invitation
}

func orgPath(slug string, parts ...string) string {
	p := "/orgs/" + url.PathEscape(slug)
	for _, part := range parts {
		p += "/" + part
	}
	return p
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}

// orgError responds to errors from the organization service that are not
// validation errors. Non-members get 404 so private organizations are not
// revealed; members without the needed role get 403.
func (h *Handlers) orgError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, models.ErrNotFound):
		h.NotFound(w, r)
	case errors.Is(err, service.ErrForbidden):
		u := middleware.UserFrom(r.Context())
		h.Logger.WarnContext(r.Context(), "organization action forbidden", "user_id", u.ID, "path", r.URL.Path)
		h.Forbidden(w, r)
	default:
		h.serverError(w, r, err)
	}
}

// OrgList lists the user's organizations and pending invitations.
func (h *Handlers) OrgList(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	ms, err := h.Orgs.Memberships(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	invs, err := h.Orgs.PendingInvitations(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p := h.page(w, r, "Organizations")
	p.Data = OrgListData{Memberships: ms, Invitations: invs}
	h.Renderer.Render(w, http.StatusOK, "orgs", p)
}

// NewOrgForm shows the create-organization form.
func (h *Handlers) NewOrgForm(w http.ResponseWriter, r *http.Request) {
	h.Renderer.Render(w, http.StatusOK, "org_new", h.page(w, r, "New organization"))
}

// CreateOrg creates an organization owned by the current user.
func (h *Handlers) CreateOrg(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	in := service.OrgInput{
		Slug:        r.PostForm.Get("slug"),
		DisplayName: r.PostForm.Get("display_name"),
		Description: r.PostForm.Get("description"),
		Website:     r.PostForm.Get("website"),
	}
	org, err := h.Orgs.Create(r.Context(), u.ID, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "New organization")
		p.Form = map[string]string{"slug": in.Slug, "display_name": in.DisplayName, "description": in.Description, "website": in.Website}
		p.Errors = ve.Fields
		h.Renderer.Render(w, http.StatusUnprocessableEntity, "org_new", p)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "org_created")
	http.Redirect(w, r, orgPath(org.Slug), http.StatusSeeOther)
}

// renderOrg loads the members page data and renders an organization page.
func (h *Handlers) renderOrg(w http.ResponseWriter, r *http.Request, status int, page, tab string, p *render.PageData, extra func(*OrgPageData)) {
	u := middleware.UserFrom(r.Context())
	mp, err := h.Orgs.Members(r.Context(), u.ID, r.PathValue("org"))
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	if p == nil {
		p = h.page(w, r, "")
	}
	p.Title = mp.Access.Org.DisplayName
	data := &OrgPageData{MembersPage: mp, Tab: tab, Roles: models.OrgRoles}
	if extra != nil {
		extra(data)
	}
	p.Data = data
	h.Renderer.Render(w, status, page, p)
}

// OrgOverview shows an organization's profile, projects and members.
func (h *Handlers) OrgOverview(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	h.renderOrg(w, r, http.StatusOK, "org_show", "overview", nil, func(d *OrgPageData) {
		ps, err := h.Projects.OrgProjects(r.Context(), u.ID, d.Access.Org.ID)
		if err != nil {
			h.Logger.ErrorContext(r.Context(), "list organization projects", "org_id", d.Access.Org.ID, "err", err)
		}
		d.Projects = ps
	})
}

// OrgMembers shows member management and invitations.
func (h *Handlers) OrgMembers(w http.ResponseWriter, r *http.Request) {
	h.renderOrg(w, r, http.StatusOK, "org_members", "members", nil, nil)
}

// OrgSettings shows the organization settings. Owners and administrators
// only.
func (h *Handlers) OrgSettings(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	a, err := h.Orgs.Get(r.Context(), u.ID, r.PathValue("org"))
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	if !a.Can("org.edit") {
		h.orgError(w, r, service.ErrForbidden)
		return
	}
	p := h.page(w, r, "")
	p.Form = map[string]string{"display_name": a.Org.DisplayName, "description": a.Org.Description, "website": a.Org.Website}
	h.renderOrg(w, r, http.StatusOK, "org_settings", "settings", p, nil)
}

// settingsError re-renders the settings page with validation errors.
func (h *Handlers) settingsError(w http.ResponseWriter, r *http.Request, ve *service.ValidationError, form map[string]string) {
	u := middleware.UserFrom(r.Context())
	if form == nil {
		a, err := h.Orgs.Get(r.Context(), u.ID, r.PathValue("org"))
		if err != nil {
			h.orgError(w, r, err)
			return
		}
		form = map[string]string{"display_name": a.Org.DisplayName, "description": a.Org.Description, "website": a.Org.Website}
	}
	p := h.page(w, r, "")
	p.Form = form
	p.Errors = ve.Fields
	h.renderOrg(w, r, http.StatusUnprocessableEntity, "org_settings", "settings", p, nil)
}

// UpdateOrg saves the organization profile.
func (h *Handlers) UpdateOrg(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	in := service.OrgInput{
		DisplayName: r.PostForm.Get("display_name"),
		Description: r.PostForm.Get("description"),
		Website:     r.PostForm.Get("website"),
	}
	err := h.Orgs.Update(r.Context(), u.ID, slug, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.settingsError(w, r, ve, map[string]string{"display_name": in.DisplayName, "description": in.Description, "website": in.Website})
		return
	}
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	h.flash.set(w, "org_updated")
	http.Redirect(w, r, orgPath(slug, "settings"), http.StatusSeeOther)
}

// UploadOrgLogo stores a new organization logo.
func (h *Handlers) UploadOrgLogo(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	file, _, err := r.FormFile("logo")
	if err != nil {
		h.settingsError(w, r, &service.ValidationError{Fields: map[string]string{"logo": "Choose an image to upload."}}, nil)
		return
	}
	defer file.Close()

	err = h.Orgs.SetLogo(r.Context(), u.ID, slug, file)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.settingsError(w, r, ve, nil)
		return
	}
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	h.flash.set(w, "logo_updated")
	http.Redirect(w, r, orgPath(slug, "settings"), http.StatusSeeOther)
}

// RemoveOrgLogo deletes the organization logo.
func (h *Handlers) RemoveOrgLogo(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	if err := h.Orgs.RemoveLogo(r.Context(), u.ID, slug); err != nil {
		h.orgError(w, r, err)
		return
	}
	h.flash.set(w, "logo_removed")
	http.Redirect(w, r, orgPath(slug, "settings"), http.StatusSeeOther)
}

// OrgLogo serves the organization logo to members. The content type is
// the one detected at upload time, and the response is sandboxed so the
// file can never run as a document.
func (h *Handlers) OrgLogo(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	f, org, err := h.Orgs.Logo(r.Context(), u.ID, r.PathValue("org"))
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	defer f.Close()
	hdr := w.Header()
	hdr.Set("Content-Type", org.LogoContentType)
	hdr.Set("Content-Disposition", "inline")
	hdr.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hdr.Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", org.UpdatedAt, f)
}

// DeleteOrg deletes the organization. Owners only.
func (h *Handlers) DeleteOrg(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	err := h.Orgs.Delete(r.Context(), u.ID, r.PathValue("org"), r.PostForm.Get("confirm"))
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		h.settingsError(w, r, ve, nil)
		return
	}
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	h.flash.set(w, "org_deleted")
	http.Redirect(w, r, "/orgs", http.StatusSeeOther)
}

// LeaveOrg removes the current user from the organization.
func (h *Handlers) LeaveOrg(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	err := h.Orgs.Leave(r.Context(), u.ID, slug)
	if errors.Is(err, service.ErrLastOwner) {
		h.flash.set(w, "last_owner")
		http.Redirect(w, r, orgPath(slug), http.StatusSeeOther)
		return
	}
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	h.flash.set(w, "org_left")
	http.Redirect(w, r, "/orgs", http.StatusSeeOther)
}

// ChangeMemberRole changes a member's role.
func (h *Handlers) ChangeMemberRole(w http.ResponseWriter, r *http.Request) {
	targetID, ok := pathID(r, "user")
	if !ok {
		h.NotFound(w, r)
		return
	}
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	err := h.Orgs.ChangeRole(r.Context(), u.ID, slug, targetID, models.OrgRole(r.PostForm.Get("role")))
	var ve *service.ValidationError
	switch {
	case errors.As(err, &ve):
		h.badRequest(w, r)
		return
	case errors.Is(err, service.ErrLastOwner):
		h.flash.set(w, "last_owner")
	case err != nil:
		h.orgError(w, r, err)
		return
	default:
		h.flash.set(w, "role_changed")
	}
	http.Redirect(w, r, orgPath(slug, "members"), http.StatusSeeOther)
}

// RemoveOrgMember removes a member from the organization.
func (h *Handlers) RemoveOrgMember(w http.ResponseWriter, r *http.Request) {
	targetID, ok := pathID(r, "user")
	if !ok {
		h.NotFound(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	err := h.Orgs.RemoveMember(r.Context(), u.ID, slug, targetID)
	switch {
	case errors.Is(err, service.ErrLastOwner):
		h.flash.set(w, "last_owner")
	case err != nil:
		h.orgError(w, r, err)
		return
	case targetID == u.ID:
		h.flash.set(w, "org_left")
		http.Redirect(w, r, "/orgs", http.StatusSeeOther)
		return
	default:
		h.flash.set(w, "member_removed")
	}
	http.Redirect(w, r, orgPath(slug, "members"), http.StatusSeeOther)
}

// InviteMember creates an invitation. On success the members page is
// rendered directly (not redirected) so the invitation link, which is not
// stored anywhere, can be shown to the inviter once.
func (h *Handlers) InviteMember(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	in := service.InviteInput{Invitee: r.PostForm.Get("invitee"), Role: models.OrgRole(r.PostForm.Get("role"))}
	res, err := h.Orgs.Invite(r.Context(), u.ID, r.PathValue("org"), in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "")
		p.Form = map[string]string{"invitee": in.Invitee, "role": string(in.Role)}
		p.Errors = ve.Fields
		h.renderOrg(w, r, http.StatusUnprocessableEntity, "org_members", "members", p, nil)
		return
	}
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	p := h.page(w, r, "")
	p.Alert, p.AlertKind = "Invitation created for @"+res.Invitation.InviteeUsername+".", "success"
	h.renderOrg(w, r, http.StatusOK, "org_members", "members", p, func(d *OrgPageData) {
		d.InviteLink, d.InviteEmailed = res.Link, res.Emailed
	})
}

// CancelInvitation withdraws a pending invitation.
func (h *Handlers) CancelInvitation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		h.NotFound(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	slug := r.PathValue("org")
	err := h.Orgs.CancelInvitation(r.Context(), u.ID, slug, id)
	switch {
	case errors.Is(err, service.ErrInvitationClosed):
		h.flash.set(w, "invitation_closed")
	case err != nil:
		h.orgError(w, r, err)
		return
	default:
		h.flash.set(w, "invitation_cancelled")
	}
	http.Redirect(w, r, orgPath(slug, "members"), http.StatusSeeOther)
}
