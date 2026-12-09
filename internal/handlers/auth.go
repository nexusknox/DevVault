package handlers

import (
	"errors"
	"net/http"

	"github.com/nexusknox/devvault/internal/service"
)

// RegisterForm shows the sign-up page.
func (h *Handlers) RegisterForm(w http.ResponseWriter, r *http.Request) {
	h.Renderer.Render(w, http.StatusOK, "register", h.page(w, r, "Sign up"))
}

// Register creates an account and signs the new user in.
func (h *Handlers) Register(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	in := service.RegisterInput{
		Username:        r.PostForm.Get("username"),
		Email:           r.PostForm.Get("email"),
		FullName:        r.PostForm.Get("full_name"),
		Password:        r.PostForm.Get("password"),
		ConfirmPassword: r.PostForm.Get("confirm_password"),
	}

	user, err := h.Auth.Register(r.Context(), in)
	var ve *service.ValidationError
	if errors.As(err, &ve) {
		p := h.page(w, r, "Sign up")
		p.Form = map[string]string{"username": in.Username, "email": in.Email, "full_name": in.FullName}
		p.Errors = ve.Fields
		h.Renderer.Render(w, http.StatusUnprocessableEntity, "register", p)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	res, err := h.Auth.Login(r.Context(), user.Username, in.Password, clientInfo(r))
	if err != nil {
		// The account exists; let the user sign in manually.
		h.Logger.WarnContext(r.Context(), "auto-login after registration failed", "user_id", user.ID, "err", err)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	h.Cookie.Set(w, res.Token, res.ExpiresAt)
	http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
}

// LoginForm shows the sign-in page.
func (h *Handlers) LoginForm(w http.ResponseWriter, r *http.Request) {
	p := h.page(w, r, "Log in")
	p.Form = map[string]string{"next": safeRedirectPath(r.URL.Query().Get("next"))}
	if r.URL.Query().Get("expired") == "1" {
		p.Alert, p.AlertKind = "Your session has expired. Please log in again.", "warning"
	}
	h.Renderer.Render(w, http.StatusOK, "login", p)
}

// Login verifies credentials and starts a session.
func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		h.badRequest(w, r)
		return
	}
	identifier := r.PostForm.Get("login")
	next := safeRedirectPath(r.PostForm.Get("next"))

	res, err := h.Auth.Login(r.Context(), identifier, r.PostForm.Get("password"), clientInfo(r))
	if err != nil {
		var msg string
		status := http.StatusUnauthorized
		switch {
		case errors.Is(err, service.ErrInvalidCredentials):
			msg = "Incorrect username, email or password."
		case errors.Is(err, service.ErrAccountSuspended):
			msg = "Your account has been suspended. Please contact support."
			status = http.StatusForbidden
		default:
			h.serverError(w, r, err)
			return
		}
		p := h.page(w, r, "Log in")
		p.Form = map[string]string{"login": identifier, "next": next}
		p.Alert, p.AlertKind = msg, "danger"
		h.Renderer.Render(w, status, "login", p)
		return
	}

	// Prevent session fixation: discard any session the browser already had.
	if old := h.Cookie.Read(r); old != "" {
		if err := h.Auth.Logout(r.Context(), old); err != nil {
			h.Logger.WarnContext(r.Context(), "could not delete previous session", "err", err)
		}
	}
	h.Cookie.Set(w, res.Token, res.ExpiresAt)

	if next == "" {
		next = "/dashboard"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// Logout ends the current session.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	if token := h.Cookie.Read(r); token != "" {
		if err := h.Auth.Logout(r.Context(), token); err != nil {
			h.serverError(w, r, err)
			return
		}
	}
	h.Cookie.Clear(w)
	h.flash.set(w, "logged_out")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
