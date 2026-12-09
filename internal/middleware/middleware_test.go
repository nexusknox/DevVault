package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

// stubAuth maps tokens to users or errors.
type stubAuth struct {
	users map[string]*models.User
	errs  map[string]error
}

func (s stubAuth) Authenticate(_ context.Context, token string) (*models.User, *models.Session, error) {
	if err, ok := s.errs[token]; ok {
		return nil, nil, err
	}
	if u, ok := s.users[token]; ok {
		return u, &models.Session{ID: u.ID * 10, UserID: u.ID}, nil
	}
	return nil, nil, service.ErrSessionInvalid
}

var (
	user  = &models.User{ID: 1, Username: "user", Role: models.RoleUser, Status: models.UserActive}
	admin = &models.User{ID: 2, Username: "admin1", Role: models.RoleAdmin, Status: models.UserActive}
)

func newAuth() *middleware.Auth {
	stub := stubAuth{
		users: map[string]*models.User{"u": user, "a": admin},
		errs: map[string]error{
			"expired":   service.ErrSessionExpired,
			"suspended": service.ErrAccountSuspended,
		},
	}
	forbidden := func(w http.ResponseWriter, r *http.Request) { http.Error(w, "forbidden", http.StatusForbidden) }
	return middleware.NewAuth(stub, middleware.SessionCookie{Name: "sid"}, testutil.DiscardLogger(), forbidden)
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	u := middleware.UserFrom(r.Context())
	s := middleware.SessionFrom(r.Context())
	if u == nil {
		w.Write([]byte("anonymous"))
		return
	}
	if s == nil || s.UserID != u.ID {
		http.Error(w, "session missing from context", http.StatusInternalServerError)
		return
	}
	w.Write([]byte("user:" + u.Username))
})

func request(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "sid", Value: token})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLoadUser(t *testing.T) {
	m := newAuth()
	h := m.LoadUser(ok)

	if body := request(h, "GET", "/", "").Body.String(); body != "anonymous" {
		t.Errorf("no cookie: %q", body)
	}
	if body := request(h, "GET", "/", "u").Body.String(); body != "user:user" {
		t.Errorf("valid cookie: %q", body)
	}
	for _, tok := range []string{"expired", "suspended", "garbage"} {
		rec := request(h, "GET", "/", tok)
		if rec.Body.String() != "anonymous" {
			t.Errorf("%s cookie: %q", tok, rec.Body.String())
		}
		if sc := rec.Header().Get("Set-Cookie"); !strings.Contains(sc, "sid=;") || !strings.Contains(sc, "Max-Age=0") {
			t.Errorf("%s session should clear cookie, got %q", tok, sc)
		}
	}
}

func TestRequireAuthRedirectsAnonymous(t *testing.T) {
	m := newAuth()
	h := m.LoadUser(m.RequireAuth(ok))

	rec := request(h, "GET", "/settings?tab=1", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Fsettings%3Ftab%3D1" {
		t.Errorf("anonymous GET: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = request(h, "POST", "/settings/profile", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("anonymous POST: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = request(h, "GET", "/dashboard", "expired")
	if loc := rec.Header().Get("Location"); loc != "/login?expired=1&next=%2Fdashboard" {
		t.Errorf("expired session location = %q", loc)
	}
	rec = request(h, "GET", "/dashboard", "u")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("authenticated: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestRequirePermission(t *testing.T) {
	m := newAuth()
	cases := []struct {
		perm  authz.Permission
		token string
		want  int
	}{
		{authz.UseApp, "u", http.StatusOK},
		{authz.UseApp, "a", http.StatusOK},
		{authz.AdminAccess, "a", http.StatusOK},
		{authz.AdminAccess, "u", http.StatusForbidden},
		{authz.ManageUsers, "u", http.StatusForbidden},
		{authz.AdminAccess, "", http.StatusSeeOther},
	}
	for _, c := range cases {
		h := m.LoadUser(m.RequirePermission(c.perm)(ok))
		if got := request(h, "GET", "/x", c.token).Code; got != c.want {
			t.Errorf("perm %s token %q: status %d, want %d", c.perm, c.token, got, c.want)
		}
	}
}

func TestRequireRole(t *testing.T) {
	m := newAuth()
	cases := []struct {
		roles []models.Role
		token string
		want  int
	}{
		{[]models.Role{models.RoleAdmin}, "a", http.StatusOK},
		{[]models.Role{models.RoleAdmin}, "u", http.StatusForbidden},
		{[]models.Role{models.RoleAdmin}, "", http.StatusSeeOther},
		{[]models.Role{models.RoleUser, models.RoleAdmin}, "u", http.StatusOK},
	}
	for _, c := range cases {
		h := m.LoadUser(m.RequireRole(c.roles...)(ok))
		if got := request(h, "GET", "/x", c.token).Code; got != c.want {
			t.Errorf("roles %v token %q: status %d, want %d", c.roles, c.token, got, c.want)
		}
	}
}

func TestRequireGuest(t *testing.T) {
	m := newAuth()
	h := m.LoadUser(m.RequireGuest(ok))
	if rec := request(h, "GET", "/login", ""); rec.Code != http.StatusOK {
		t.Errorf("anonymous: %d", rec.Code)
	}
	rec := request(h, "GET", "/login", "u")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/dashboard" {
		t.Errorf("signed in: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	rec := httptest.NewRecorder()
	middleware.SessionCookie{Name: "sid", Secure: true}.Set(rec, "tok", time.Now().Add(time.Hour))
	sc := rec.Header().Get("Set-Cookie")
	for _, want := range []string{"sid=tok", "HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie %q missing %s", sc, want)
		}
	}
}

func TestRecovererAndSecurityHeaders(t *testing.T) {
	panicky := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })
	h := middleware.Chain(panicky, middleware.SecurityHeaders(true), middleware.Recoverer(testutil.DiscardLogger()))
	rec := request(h, "GET", "/", "")
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d", rec.Code)
	}
	for _, hdr := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Strict-Transport-Security"} {
		if rec.Header().Get(hdr) == "" {
			t.Errorf("missing %s", hdr)
		}
	}
}
