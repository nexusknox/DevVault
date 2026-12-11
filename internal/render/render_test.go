package render_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/render"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
	"github.com/nexusknox/devvault/internal/validation"
	"github.com/nexusknox/devvault/web"
)

func newRenderer(t *testing.T) *render.Renderer {
	t.Helper()
	r, err := render.New(web.Templates(), testutil.DiscardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAllPagesRender(t *testing.T) {
	r := newRenderer(t)
	user := &models.User{ID: 1, Username: "jane", Email: "jane@example.com", Role: models.RoleAdmin, Status: models.UserActive}
	sessions := []models.Session{
		{ID: 7, UserAgent: "Firefox", IPAddress: "1.2.3.4", LastSeenAt: time.Now()},
		{ID: 8, LastSeenAt: time.Now().Add(-3 * time.Hour)},
	}
	pages := map[string]*render.PageData{
		"home":        {},
		"login":       {Form: map[string]string{"login": "jane"}},
		"register":    {Errors: validation.Errors{"username": "bad"}},
		"dashboard":   {CurrentUser: user, Data: map[string]any{"ActiveSessions": 2}},
		"settings":    {CurrentUser: user, Flash: "Saved", Data: map[string]any{"Sessions": sessions, "CurrentSessionID": int64(7)}},
		"admin_users": {CurrentUser: user, Data: &service.UserPage{Users: []models.User{*user}, Total: 30, Page: 1, TotalPages: 2}},
		"error":       {Data: map[string]any{"Status": 404, "Heading": "Not found", "Message": "x"}},
	}
	for page, data := range pages {
		t.Run(page, func(t *testing.T) {
			data.CSRFToken = "tok123"
			rec := httptest.NewRecorder()
			r.Render(rec, http.StatusOK, page, data)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Error("layout not rendered")
			}
			// Every POST form must carry the CSRF token.
			forms := strings.Count(body, `method="post"`)
			tokens := strings.Count(body, `name="csrf_token" value="tok123"`)
			if forms != tokens {
				t.Errorf("%d POST forms but %d CSRF fields", forms, tokens)
			}
		})
	}
}

func TestNavShowsAdminLinkOnlyToAdmins(t *testing.T) {
	r := newRenderer(t)
	for role, want := range map[models.Role]bool{models.RoleAdmin: true, models.RoleUser: false} {
		u := &models.User{Username: "x", Role: role, Status: models.UserActive}
		rec := httptest.NewRecorder()
		r.Render(rec, http.StatusOK, "home", &render.PageData{CurrentUser: u})
		if got := strings.Contains(rec.Body.String(), `href="/admin/users"`); got != want {
			t.Errorf("role %s: admin link shown = %v", role, got)
		}
	}
}

func TestRenderEscapesUserInput(t *testing.T) {
	r := newRenderer(t)
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "login", &render.PageData{Form: map[string]string{"login": `"><script>alert(1)</script>`}})
	if strings.Contains(rec.Body.String(), "<script>alert(1)</script>") {
		t.Error("user input was not escaped")
	}
}

func TestRenderUnknownPage(t *testing.T) {
	r := newRenderer(t)
	rec := httptest.NewRecorder()
	r.Render(rec, http.StatusOK, "nope", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d", rec.Code)
	}
}
