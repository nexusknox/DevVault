// Package handlers contains thin HTTP handlers: they parse requests, call
// services and render responses. Business rules live in package service.
package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
)

// maxFormBytes caps the size of URL-encoded form bodies.
const maxFormBytes = 1 << 20

// AuthService is the authentication behaviour the handlers need.
type AuthService interface {
	Register(ctx context.Context, in service.RegisterInput) (*models.User, error)
	Login(ctx context.Context, identifier, password string, client service.ClientInfo) (*service.LoginResult, error)
	Logout(ctx context.Context, token string) error
	Authenticate(ctx context.Context, token string) (*models.User, *models.Session, error)
}

// AccountService is the account-settings behaviour the handlers need.
type AccountService interface {
	UpdateProfile(ctx context.Context, userID int64, in service.ProfileInput) error
	ChangePassword(ctx context.Context, userID, currentSessionID int64, in service.PasswordInput) error
	Sessions(ctx context.Context, userID int64) ([]models.Session, error)
	RevokeSession(ctx context.Context, userID, sessionID, currentSessionID int64) error
	RevokeOtherSessions(ctx context.Context, userID, currentSessionID int64) (int64, error)
}

// AdminService is the administration behaviour the handlers need.
type AdminService interface {
	ListUsers(ctx context.Context, page int) (*service.UserPage, error)
}

// Pinger reports database health.
type Pinger interface {
	PingContext(ctx context.Context) error
}

// Deps are the dependencies of the HTTP layer.
type Deps struct {
	Auth       AuthService
	Account    AccountService
	Admin      AdminService
	Orgs       OrgService
	Projects   ProjectService
	Renderer   *render.Renderer
	Cookie     middleware.SessionCookie
	Logger     *slog.Logger
	DB         Pinger
	Production bool
	// SecretKey signs CSRF tokens.
	SecretKey string
	// MaxUploadBytes bounds multipart request bodies.
	MaxUploadBytes int64
	// Now is the clock used for display decisions such as "expired".
	// It defaults to time.Now.
	Now func() time.Time
}

// Handlers implements the application's HTTP endpoints.
type Handlers struct {
	Deps
	flash flashCookie
	csrf  *middleware.CSRF
}

func New(d Deps) *Handlers {
	if d.Now == nil {
		d.Now = time.Now
	}
	h := &Handlers{Deps: d, flash: flashCookie{secure: d.Production}}
	h.csrf = middleware.NewCSRF(d.SecretKey, d.Production, d.MaxUploadBytes, d.Logger, h.requestRejected)
	return h
}

// page builds PageData with the current user and any pending flash message.
func (h *Handlers) page(w http.ResponseWriter, r *http.Request, title string) *render.PageData {
	flash := h.flash.pop(w, r)
	return &render.PageData{
		Title:       title,
		CurrentUser: middleware.UserFrom(r.Context()),
		Flash:       flash.Text,
		FlashKind:   flash.Kind,
		CSRFToken:   middleware.CSRFTokenFrom(r.Context()),
	}
}

func (h *Handlers) errorPage(w http.ResponseWriter, r *http.Request, status int, heading, message string) {
	p := &render.PageData{Title: heading, CurrentUser: middleware.UserFrom(r.Context()),
		CSRFToken: middleware.CSRFTokenFrom(r.Context())}
	p.Data = map[string]any{"Status": status, "Heading": heading, "Message": message}
	h.Renderer.Render(w, status, "error", p)
}

// NotFound renders the 404 page.
func (h *Handlers) NotFound(w http.ResponseWriter, r *http.Request) {
	h.errorPage(w, r, http.StatusNotFound, "Page not found", "The page you are looking for does not exist.")
}

// Forbidden renders the 403 page.
func (h *Handlers) Forbidden(w http.ResponseWriter, r *http.Request) {
	h.errorPage(w, r, http.StatusForbidden, "Access denied", "You do not have permission to view this page.")
}

// requestRejected renders the error page for requests refused by the CSRF
// middleware.
func (h *Handlers) requestRejected(w http.ResponseWriter, r *http.Request, status int) {
	switch status {
	case http.StatusForbidden:
		h.errorPage(w, r, status, "Form expired",
			"This form could not be verified. Go back, reload the page and try again.")
	case http.StatusRequestEntityTooLarge:
		h.errorPage(w, r, status, "Upload too large", "The file you sent is too large.")
	case http.StatusBadRequest:
		h.badRequest(w, r)
	default:
		h.errorPage(w, r, status, "Something went wrong", "Please try again shortly.")
	}
}

func (h *Handlers) badRequest(w http.ResponseWriter, r *http.Request) {
	h.errorPage(w, r, http.StatusBadRequest, "Bad request", "The request could not be understood.")
}

func (h *Handlers) serverError(w http.ResponseWriter, r *http.Request, err error) {
	h.Logger.ErrorContext(r.Context(), "internal error",
		"err", err, "path", r.URL.Path, "request_id", middleware.RequestIDFrom(r.Context()))
	h.errorPage(w, r, http.StatusInternalServerError, "Something went wrong",
		"An unexpected error occurred. Please try again shortly.")
}

// parseForm limits the body size and parses a URL-encoded form.
func parseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	return r.ParseForm()
}

// safeRedirectPath returns p if it is a local path, otherwise "". This
// prevents open redirects via the ?next= parameter.
func safeRedirectPath(p string) string {
	if p == "" || p[0] != '/' || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") {
		return ""
	}
	if strings.ContainsAny(p, "\r\n\t") {
		return ""
	}
	return p
}

func clientInfo(r *http.Request) service.ClientInfo {
	return service.ClientInfo{IPAddress: middleware.ClientIP(r), UserAgent: r.UserAgent()}
}

func (h *Handlers) now() time.Time { return h.Now() }
