package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// SettingsData is shown on the account settings page.
type SettingsData struct {
	Sessions         []models.Session
	CurrentSessionID int64
}

// Settings renders the account settings page.
func (h *Handlers) Settings(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	p := h.page(w, r, "Account settings")
	p.Form = map[string]string{"full_name": u.FullName, "bio": u.Bio}
	h.renderSettings(w, r, http.StatusOK, p)
}

func (h *Handlers) renderSettings(w http.ResponseWriter, r *http.Request, status int, p *render.PageData) {
	u := middleware.UserFrom(r.Context())
	sessions, err := h.Account.Sessions(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p.Data = SettingsData{Sessions: sessions, CurrentSessionID: middleware.SessionFrom(r.Context()).ID}
	h.Renderer.Render(w, status, "settings", p)
}

// UpdateProfile saves the profile form.
func (h *Handlers) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	in := service.ProfileInput{FullName: r.PostForm.Get("full_name"), Bio: r.PostForm.Get("bio")}

	err := h.Account.UpdateProfile(r.Context(), u.ID, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "Account settings")
		p.Form = map[string]string{"full_name": in.FullName, "bio": in.Bio}
		p.Errors = ve.Fields
		h.renderSettings(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "profile_saved")
	http.Redirect(w, r, "/settings#profile", http.StatusSeeOther)
}

// ChangePassword handles the change-password form.
func (h *Handlers) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	sess := middleware.SessionFrom(r.Context())
	in := service.PasswordInput{
		Current: r.PostForm.Get("current_password"),
		New:     r.PostForm.Get("new_password"),
		Confirm: r.PostForm.Get("confirm_password"),
	}

	err := h.Account.ChangePassword(r.Context(), u.ID, sess.ID, in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "Account settings")
		p.Form = map[string]string{"full_name": u.FullName, "bio": u.Bio}
		p.Errors = ve.Fields
		h.renderSettings(w, r, http.StatusUnprocessableEntity, p)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "password_changed")
	http.Redirect(w, r, "/settings#password", http.StatusSeeOther)
}

// RevokeSession signs out one of the user's other sessions.
func (h *Handlers) RevokeSession(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		h.NotFound(w, r)
		return
	}
	u := middleware.UserFrom(r.Context())
	sess := middleware.SessionFrom(r.Context())

	switch err := h.Account.RevokeSession(r.Context(), u.ID, id, sess.ID); {
	case errors.Is(err, models.ErrNotFound):
		// Also covers sessions that belong to someone else.
		h.NotFound(w, r)
		return
	case errors.Is(err, service.ErrCannotRevokeCurrent):
		h.badRequest(w, r)
		return
	case err != nil:
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "session_revoked")
	http.Redirect(w, r, "/settings#sessions", http.StatusSeeOther)
}

// RevokeOtherSessions signs out every session except the current one.
func (h *Handlers) RevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	sess := middleware.SessionFrom(r.Context())
	if _, err := h.Account.RevokeOtherSessions(r.Context(), u.ID, sess.ID); err != nil {
		h.serverError(w, r, err)
		return
	}
	h.flash.set(w, "sessions_revoked")
	http.Redirect(w, r, "/settings#sessions", http.StatusSeeOther)
}
