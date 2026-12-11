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
