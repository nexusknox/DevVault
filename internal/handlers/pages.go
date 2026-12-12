package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
)

// Home renders the landing page.
func (h *Handlers) Home(w http.ResponseWriter, r *http.Request) {
	h.Renderer.Render(w, http.StatusOK, "home", h.page(w, r, ""))
}

// DashboardData is shown on the user dashboard.
type DashboardData struct {
	ActiveSessions int
	Memberships    []models.Membership
	Invitations    []models.Invitation
	Projects       []models.Project
}

// Dashboard renders the signed-in user's dashboard.
func (h *Handlers) Dashboard(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	sessions, err := h.Account.Sessions(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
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
	projects, err := h.Projects.ListForUser(r.Context(), u.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	p := h.page(w, r, "Dashboard")
	p.Data = DashboardData{ActiveSessions: len(sessions), Memberships: ms, Invitations: invs, Projects: projects}
	h.Renderer.Render(w, http.StatusOK, "dashboard", p)
}

// Health reports whether the app and database are reachable.
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := h.DB.PingContext(ctx); err != nil {
		h.Logger.ErrorContext(r.Context(), "health check failed", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"unavailable"}`))
		return
	}
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}
