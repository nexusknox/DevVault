package handlers

import (
	"errors"
	"net/http"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
)

// InvitationData is shown on the page an invitation link opens.
type InvitationData struct {
	Invitation *models.Invitation
	Expired    bool
}

// Invitations lists the invitations waiting for the current user.
func (h *Handlers) Invitations(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	invs, err := h.Orgs.PendingInvitations(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p := h.page(w, r, "Invitations")
	p.Data = invs
	h.Renderer.Render(w, http.StatusOK, "invitations", p)
}

// InvitationByToken shows the invitation an emailed link points to. The
// link only works for the invited account; anyone else gets 404.
func (h *Handlers) InvitationByToken(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	inv, err := h.Orgs.InvitationByToken(r.Context(), u.ID, r.PathValue("token"))
	if err != nil {
		h.orgError(w, r, err)
		return
	}
	// The token is in the URL: keep it out of Referer headers.
	w.Header().Set("Referrer-Policy", "no-referrer")
	p := h.page(w, r, "Invitation to "+inv.OrgDisplayName)
	p.Data = InvitationData{Invitation: inv, Expired: inv.IsExpired(h.now())}
	h.Renderer.Render(w, http.StatusOK, "invitation", p)
}

// respondError maps invitation response errors to flash messages. It
// reports false when it already wrote a response.
func (h *Handlers) respondError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, service.ErrInvitationExpired):
		h.flash.set(w, "invitation_expired")
	case errors.Is(err, service.ErrInvitationClosed):
		h.flash.set(w, "invitation_closed")
	default:
		h.orgError(w, r, err)
		return false
	}
	return true
}

// AcceptInvitation joins the organization.
func (h *Handlers) AcceptInvitation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		h.NotFound(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	org, err := h.Orgs.AcceptInvitation(r.Context(), u.ID, id)
	switch {
	case err == nil:
		h.flash.set(w, "invitation_accepted")
	case errors.Is(err, service.ErrAlreadyMember):
		h.flash.set(w, "already_member")
	default:
		if h.respondError(w, r, err) {
			http.Redirect(w, r, "/invitations", http.StatusSeeOther)
		}
		return
	}
	http.Redirect(w, r, orgPath(org.Slug), http.StatusSeeOther)
}

// DeclineInvitation declines an invitation.
func (h *Handlers) DeclineInvitation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		h.NotFound(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	err := h.Orgs.DeclineInvitation(r.Context(), u.ID, id)
	if err == nil {
		h.flash.set(w, "invitation_declined")
	} else if !h.respondError(w, r, err) {
		return
	}
	http.Redirect(w, r, "/invitations", http.StatusSeeOther)
}
