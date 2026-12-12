package handlers_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/handlers"
	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
	"github.com/nexusknox/devvault/web"
)

type okPinger struct{}

func (okPinger) PingContext(context.Context) error { return nil }

const testSecret = "test-secret-key-0123456789abcdef"

type app struct {
	url      string
	csrf     *middleware.CSRF
	orgs     *service.OrgService
	projects *service.ProjectService
	files    *testutil.MemoryFiles
	outbox   *testutil.Outbox
	users    *testutil.MemoryUsers
	sessions *testutil.MemorySessions
	clock    *testutil.Clock
	authn    *service.AuthService
}

func newApp(t *testing.T) *app {
	t.Helper()
	logger := testutil.DiscardLogger()
	hasher, err := auth.NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	store := testutil.NewMemoryStore()
	users, sessions := store.Users(), store.Sessions()
	clock := testutil.NewClock(time.Now())
	authSvc := service.NewAuthService(users, sessions, hasher, time.Hour, logger, service.WithClock(clock.Now))
	renderer, err := render.New(web.Templates(), logger)
	if err != nil {
		t.Fatal(err)
	}
	files, outbox := testutil.NewMemoryFiles(), &testutil.Outbox{}
	orgSvc := service.NewOrgService(store.Orgs(), store.OrgTx(), users, files, outbox,
		service.OrgConfig{BaseURL: "http://devvault.test", InvitationTTL: 30 * time.Minute}, logger, service.WithClock(clock.Now))
	projectSvc := service.NewProjectService(store.Projects(), store.ProjectTx(), users, files,
		service.ProjectConfig{MaxFileSize: 1 << 10, MaxFilesPerUpload: 3}, logger, service.WithClock(clock.Now))
	h := handlers.New(handlers.Deps{
		Orgs:           orgSvc,
		Projects:       projectSvc,
		Now:            clock.Now,
		Auth:           authSvc,
		Account:        service.NewAccountService(users, sessions, hasher, logger, service.WithClock(clock.Now)),
		Admin:          service.NewAdminService(users),
		Renderer:       renderer,
		Cookie:         middleware.SessionCookie{Name: "devvault_session"},
		Logger:         logger,
		DB:             okPinger{},
		SecretKey:      testSecret,
		MaxUploadBytes: 2 << 20,
	})
	srv := httptest.NewServer(h.Routes(web.Static()))
	t.Cleanup(srv.Close)
	csrf := middleware.NewCSRF(testSecret, false, 0, logger, nil)
	return &app{url: srv.URL, csrf: csrf, orgs: orgSvc, projects: projectSvc, files: files, outbox: outbox, users: users, sessions: sessions, clock: clock, authn: authSvc}
}

// client returns an HTTP client with its own cookie jar that does not
// follow redirects, so tests can assert on them.
func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type response struct {
	status   int
	location string
	cookie   string
	body     string
}

func do(t *testing.T, c *http.Client, method, u string, form url.Values) response {
	t.Helper()
	var resp *http.Response
	var err error
	if method == http.MethodPost {
		resp, err = c.PostForm(u, form)
	} else {
		resp, err = c.Get(u)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header.Get("Location"), resp.Header.Get("Set-Cookie"), string(b)}
}

func (a *app) get(t *testing.T, c *http.Client, path string) response {
	return do(t, c, http.MethodGet, a.url+path, nil)
}

// post submits form like a browser would: it adds the CSRF token matching
// the client's CSRF cookie (fetching a page first if the client has none)
// unless the form already sets csrf_token.
func (a *app) post(t *testing.T, c *http.Client, path string, form url.Values) response {
	t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if !form.Has("csrf_token") {
		form = cloneValues(form)
		form.Set("csrf_token", a.csrfToken(t, c))
	}
	return do(t, c, http.MethodPost, a.url+path, form)
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// csrfToken returns the form token for the client's CSRF cookie.
func (a *app) csrfToken(t *testing.T, c *http.Client) string {
	t.Helper()
	u, _ := url.Parse(a.url)
	find := func() string {
		for _, ck := range c.Jar.Cookies(u) {
			if ck.Name == middleware.CSRFCookieName {
				return ck.Value
			}
		}
		return ""
	}
	if find() == "" {
		a.get(t, c, "/")
	}
	v := find()
	if v == "" {
		t.Fatal("no CSRF cookie issued")
	}
	return a.csrf.TokenFor(v)
}

func registerForm(username string) url.Values {
	return url.Values{
		"username":         {username},
		"email":            {username + "@example.com"},
		"full_name":        {"Test " + username},
		"password":         {"secret123"},
		"confirm_password": {"secret123"},
	}
}

// signUp registers username and returns a client holding its session.
func (a *app) signUp(t *testing.T, username string) *http.Client {
	t.Helper()
	c := newClient()
	if r := a.post(t, c, "/register", registerForm(username)); r.status != http.StatusSeeOther {
		t.Fatalf("register %s: status %d", username, r.status)
	}
	return c
}

func expectRedirect(t *testing.T, r response, want string) {
	t.Helper()
	if r.status != http.StatusSeeOther || r.location != want {
		t.Fatalf("got %d → %q, want 303 → %q", r.status, r.location, want)
	}
}

func TestRegistrationSignsIn(t *testing.T) {
	a := newApp(t)
	c := newClient()
	r := a.post(t, c, "/register", registerForm("jane-dev"))
	expectRedirect(t, r, "/dashboard")
	if !strings.Contains(r.cookie, "HttpOnly") || !strings.Contains(r.cookie, "SameSite=Lax") {
		t.Errorf("insecure session cookie: %q", r.cookie)
	}
	dash := a.get(t, c, "/dashboard")
	if dash.status != http.StatusOK || !strings.Contains(dash.body, "@jane-dev") {
		t.Errorf("dashboard: %d", dash.status)
	}
}

func TestRegistrationRejectsDuplicates(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")

	dupEmail := registerForm("other")
	dupEmail.Set("email", "JANE@example.com")
	r := a.post(t, newClient(), "/register", dupEmail)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already exists") {
		t.Errorf("duplicate email: %d", r.status)
	}

	dupName := registerForm("JANE")
	dupName.Set("email", "x@example.com")
	r = a.post(t, newClient(), "/register", dupName)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already taken") {
		t.Errorf("duplicate username: %d", r.status)
	}
}

func TestRegistrationValidationKeepsInput(t *testing.T) {
	a := newApp(t)
	f := registerForm("ok-name")
	f.Set("confirm_password", "nope")
	r := a.post(t, newClient(), "/register", f)
	if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, `value="ok-name"`) || !strings.Contains(r.body, "do not match") {
		t.Errorf("validation re-render: %d", r.status)
	}
	if strings.Contains(r.body, "secret123") {
		t.Error("password must not be echoed back")
	}
}

func TestLoginByUsernameOrEmail(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")
	for _, id := range []string{"jane", "JANE", "jane@example.com"} {
		r := a.post(t, newClient(), "/login", url.Values{"login": {id}, "password": {"secret123"}})
		expectRedirect(t, r, "/dashboard")
	}
}

func TestLoginWithIncorrectCredentials(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")
	r := a.post(t, newClient(), "/login", url.Values{"login": {"jane"}, "password": {"wrong1234"}})
	if r.status != http.StatusUnauthorized || r.cookie != "" || !strings.Contains(r.body, "Incorrect username, email or password") {
		t.Errorf("bad login: %d cookie=%q", r.status, r.cookie)
	}
}

func TestLoginHonoursSafeNextOnly(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")
	form := url.Values{"login": {"jane"}, "password": {"secret123"}, "next": {"/settings#sessions"}}
	expectRedirect(t, a.post(t, newClient(), "/login", form), "/settings#sessions")
	for _, evil := range []string{"https://evil.example", "//evil.example", "/\\evil.example"} {
		form.Set("next", evil)
		expectRedirect(t, a.post(t, newClient(), "/login", form), "/dashboard")
	}
}

func TestLoginIgnoresPlantedSessionCookie(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")

	// Session fixation: an attacker plants a cookie value and hopes the
	// victim's login upgrades it. The server must issue a fresh token.
	c := newClient()
	u, _ := url.Parse(a.url)
	planted, _, _ := auth.NewToken()
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "devvault_session", Value: planted, Path: "/"}})

	r := a.post(t, c, "/login", url.Values{"login": {"jane"}, "password": {"secret123"}})
	expectRedirect(t, r, "/dashboard")
	if !strings.HasPrefix(r.cookie, "devvault_session=") || strings.Contains(r.cookie, planted) {
		t.Fatalf("login must issue a new session token, got %q", r.cookie)
	}
	attacker := newClient()
	attacker.Jar.SetCookies(u, []*http.Cookie{{Name: "devvault_session", Value: planted, Path: "/"}})
	if a.get(t, attacker, "/dashboard").status != http.StatusSeeOther {
		t.Error("planted token must not be authenticated")
	}
}

func TestLogout(t *testing.T) {
	a := newApp(t)
	c := a.signUp(t, "jane")
	expectRedirect(t, a.post(t, c, "/logout", nil), "/")
	if a.sessions.Count() != 0 {
		t.Error("session should be deleted on logout")
	}
	if home := a.get(t, c, "/"); !strings.Contains(home.body, "You have been logged out") {
		t.Error("logout flash not shown")
	}
	expectRedirect(t, a.get(t, c, "/dashboard"), "/login?next=%2Fdashboard")
}

func TestSessionExpiryRequiresNewLogin(t *testing.T) {
	a := newApp(t)
	c := a.signUp(t, "jane")
	a.clock.Advance(time.Hour + time.Second)
	expectRedirect(t, a.get(t, c, "/settings"), "/login?expired=1&next=%2Fsettings")
	if r := a.get(t, c, "/login?expired=1"); !strings.Contains(r.body, "session has expired") {
		t.Error("expiry notice not shown")
	}
}

func TestUnauthorizedAccess(t *testing.T) {
	a := newApp(t)
	c := newClient()
	for _, path := range []string{"/dashboard", "/settings", "/admin/users"} {
		r := a.get(t, c, path)
		if r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login") {
			t.Errorf("GET %s: %d %q", path, r.status, r.location)
		}
	}
	for _, path := range []string{"/logout", "/settings/profile", "/settings/password", "/settings/sessions/1/revoke", "/settings/sessions/revoke-others"} {
		r := a.post(t, c, path, url.Values{"full_name": {"hacker"}})
		if r.status != http.StatusSeeOther || r.location != "/login" {
			t.Errorf("POST %s: %d %q", path, r.status, r.location)
		}
	}
}

func TestRoleBasedAuthorization(t *testing.T) {
	a := newApp(t)
	user := a.signUp(t, "regular")
	if _, err := a.authn.CreateAdmin(context.Background(), service.RegisterInput{
		Username: "boss", Email: "boss@example.com", Password: "adminpass1",
	}); err != nil {
		t.Fatal(err)
	}
	admin := newClient()
	expectRedirect(t, a.post(t, admin, "/login", url.Values{"login": {"boss"}, "password": {"adminpass1"}}), "/dashboard")

	if r := a.get(t, user, "/admin/users"); r.status != http.StatusForbidden {
		t.Errorf("user → admin: %d", r.status)
	}
	if r := a.get(t, user, "/dashboard"); strings.Contains(r.body, `href="/admin/users"`) {
		t.Error("admin link shown to regular user")
	}
	r := a.get(t, admin, "/admin/users")
	if r.status != http.StatusOK || !strings.Contains(r.body, "@regular") || !strings.Contains(r.body, "@boss") {
		t.Errorf("admin → admin: %d", r.status)
	}
	if r := a.get(t, admin, "/settings"); r.status != http.StatusOK {
		t.Errorf("admin → settings: %d", r.status)
	}
}

func TestSuspendedUserIsSignedOut(t *testing.T) {
	a := newApp(t)
	c := a.signUp(t, "jane")
	u, _ := a.users.GetByUsername(context.Background(), "jane")
	a.users.SetStatus(u.ID, models.UserSuspended)

	if r := a.get(t, c, "/dashboard"); r.status != http.StatusSeeOther {
		t.Errorf("suspended dashboard: %d", r.status)
	}
	r := a.post(t, newClient(), "/login", url.Values{"login": {"jane"}, "password": {"secret123"}})
	if r.status != http.StatusForbidden || !strings.Contains(r.body, "suspended") {
		t.Errorf("suspended login: %d", r.status)
	}
}

func TestUpdateProfile(t *testing.T) {
	a := newApp(t)
	c := a.signUp(t, "jane")
	r := a.post(t, c, "/settings/profile", url.Values{"full_name": {"Jane Q. Dev"}, "bio": {"<b>Gopher</b>"}})
	expectRedirect(t, r, "/settings#profile")

	page := a.get(t, c, "/settings")
	if !strings.Contains(page.body, "Your profile has been updated") || !strings.Contains(page.body, "Jane Q. Dev") {
		t.Error("profile update not reflected")
	}
	dash := a.get(t, c, "/dashboard")
	if strings.Contains(dash.body, "<b>Gopher</b>") || !strings.Contains(dash.body, "&lt;b&gt;Gopher&lt;/b&gt;") {
		t.Error("bio must be HTML-escaped")
	}

	bad := a.post(t, c, "/settings/profile", url.Values{"bio": {strings.Repeat("x", 501)}})
	if bad.status != http.StatusUnprocessableEntity {
		t.Errorf("long bio: %d", bad.status)
	}
}

func TestChangePasswordSignsOutOtherDevices(t *testing.T) {
	a := newApp(t)
	laptop := a.signUp(t, "jane")
	phone := newClient()
	a.post(t, phone, "/login", url.Values{"login": {"jane"}, "password": {"secret123"}})

	wrong := a.post(t, laptop, "/settings/password", url.Values{
		"current_password": {"nope1234"}, "new_password": {"newsecret456"}, "confirm_password": {"newsecret456"},
	})
	if wrong.status != http.StatusUnprocessableEntity || !strings.Contains(wrong.body, "Current password is incorrect") {
		t.Errorf("wrong current password: %d", wrong.status)
	}

	ok := a.post(t, laptop, "/settings/password", url.Values{
		"current_password": {"secret123"}, "new_password": {"newsecret456"}, "confirm_password": {"newsecret456"},
	})
	expectRedirect(t, ok, "/settings#password")
	if r := a.get(t, laptop, "/settings"); r.status != http.StatusOK {
		t.Errorf("current device signed out: %d", r.status)
	}
	if r := a.get(t, phone, "/settings"); r.status != http.StatusSeeOther {
		t.Errorf("other device still signed in: %d", r.status)
	}
	expectRedirect(t, a.post(t, newClient(), "/login", url.Values{"login": {"jane"}, "password": {"newsecret456"}}), "/dashboard")
}

func TestSessionRevocation(t *testing.T) {
	a := newApp(t)
	laptop := a.signUp(t, "jane")
	phone := newClient()
	a.post(t, phone, "/login", url.Values{"login": {"jane"}, "password": {"secret123"}})
	tablet := newClient()
	a.post(t, tablet, "/login", url.Values{"login": {"jane"}, "password": {"secret123"}})

	u, _ := a.users.GetByUsername(context.Background(), "jane")
	list, _ := a.sessions.ListByUser(context.Background(), u.ID, a.clock.Now())
	if len(list) != 3 {
		t.Fatalf("sessions = %d", len(list))
	}
	page := a.get(t, laptop, "/settings")
	if !strings.Contains(page.body, "This device") {
		t.Error("current session not marked")
	}

	// Find the phone's session: it is the one the phone can still use.
	var phoneID int64
	for _, s := range list {
		a.post(t, laptop, fmt.Sprintf("/settings/sessions/%d/revoke", s.ID), nil)
		if a.get(t, phone, "/dashboard").status == http.StatusSeeOther {
			phoneID = s.ID
			break
		}
	}
	if phoneID == 0 {
		t.Fatal("revoking sessions never signed the phone out")
	}

	expectRedirect(t, a.post(t, laptop, "/settings/sessions/revoke-others", nil), "/settings#sessions")
	if a.get(t, tablet, "/dashboard").status != http.StatusSeeOther {
		t.Error("tablet should be signed out")
	}
	if a.get(t, laptop, "/dashboard").status != http.StatusOK {
		t.Error("laptop (current) should stay signed in")
	}
}

func TestCannotRevokeOtherUsersSession(t *testing.T) {
	a := newApp(t)
	victim := a.signUp(t, "victim")
	attacker := a.signUp(t, "attacker")
	v, _ := a.users.GetByUsername(context.Background(), "victim")
	list, _ := a.sessions.ListByUser(context.Background(), v.ID, a.clock.Now())

	r := a.post(t, attacker, fmt.Sprintf("/settings/sessions/%d/revoke", list[0].ID), nil)
	if r.status != http.StatusNotFound {
		t.Errorf("status = %d, want 404", r.status)
	}
	if a.get(t, victim, "/dashboard").status != http.StatusOK {
		t.Error("victim was signed out")
	}
	if r := a.post(t, attacker, "/settings/sessions/abc/revoke", nil); r.status != http.StatusNotFound {
		t.Errorf("non-numeric id: %d", r.status)
	}
}

func TestGuestPagesRedirectSignedInUsers(t *testing.T) {
	a := newApp(t)
	c := a.signUp(t, "jane")
	expectRedirect(t, a.get(t, c, "/login"), "/dashboard")
	expectRedirect(t, a.get(t, c, "/register"), "/dashboard")
}

func TestPublicPagesAndNotFound(t *testing.T) {
	a := newApp(t)
	c := newClient()
	for path, want := range map[string]int{
		"/":                   200,
		"/login":              200,
		"/register":           200,
		"/healthz":            200,
		"/static/css/app.css": 200,
		"/static/css/":        404,
		"/does-not-exist":     404,
	} {
		if got := a.get(t, c, path).status; got != want {
			t.Errorf("%s: status %d, want %d", path, got, want)
		}
	}
}

func TestCSRFProtection(t *testing.T) {
	a := newApp(t)
	a.signUp(t, "jane")

	// A cross-site form post carries no token.
	r := a.post(t, newClient(), "/login", url.Values{"login": {"jane"}, "password": {"secret123"}, "csrf_token": {""}})
	if r.status != http.StatusForbidden || !strings.Contains(r.body, "Form expired") || r.location != "" {
		t.Errorf("login without token: %d %q", r.status, r.location)
	}

	c := a.signUp(t, "victim")
	forged := url.Values{"full_name": {"Hacked"}, "csrf_token": {a.csrf.TokenFor(strings.Repeat("A", 43))}}
	if r := a.post(t, c, "/settings/profile", forged); r.status != http.StatusForbidden {
		t.Errorf("profile with another browser's token: %d", r.status)
	}
	if r := a.post(t, c, "/logout", url.Values{"csrf_token": {"wrong"}}); r.status != http.StatusForbidden {
		t.Errorf("logout with wrong token: %d", r.status)
	}
	if a.get(t, c, "/dashboard").status != http.StatusOK {
		t.Error("forged logout must not end the session")
	}
	u, _ := a.users.GetByUsername(context.Background(), "victim")
	if u.FullName == "Hacked" {
		t.Error("forged profile update was applied")
	}

	// Rendered forms carry the token for this browser.
	page := a.get(t, c, "/settings")
	if !strings.Contains(page.body, `name="csrf_token" value="`+a.csrfToken(t, c)+`"`) {
		t.Error("settings forms must embed the CSRF token")
	}
}
