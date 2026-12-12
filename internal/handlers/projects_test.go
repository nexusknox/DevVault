package handlers_test

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type upFile struct{ name, content string }

// uploadFiles posts a multipart form with the given fields and files
// (field name "files"), adding the CSRF token unless withToken is false.
func (a *app) uploadFiles(t *testing.T, c *http.Client, path string, fields map[string]string, files []upFile, withToken bool) response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if withToken {
		mw.WriteField("csrf_token", a.csrfToken(t, c))
	}
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for _, f := range files {
		fw, _ := mw.CreateFormFile("files", f.name)
		fw.Write([]byte(f.content))
	}
	mw.Close()
	resp, err := c.Post(a.url+path, mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header.Get("Location"), resp.Header.Get("Set-Cookie"), string(b)}
}

func (a *app) getRaw(t *testing.T, c *http.Client, path string) (*http.Response, []byte) {
	t.Helper()
	resp, err := c.Get(a.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// createProject signs up owner and creates owner/app with repository web.
func (a *app) createProject(t *testing.T, owner, visibility, repoVisibility string) *http.Client {
	t.Helper()
	c := a.signUp(t, owner)
	r := a.post(t, c, "/projects", url.Values{"owner": {owner}, "name": {"app"}, "visibility": {visibility}, "description": {"Demo"}})
	expectRedirect(t, r, "/projects/"+owner+"/app")
	r = a.post(t, c, "/projects/"+owner+"/app/repos", url.Values{"name": {"web"}, "visibility": {repoVisibility}})
	expectRedirect(t, r, "/projects/"+owner+"/app/repos/web")
	return c
}

func TestProjectAndRepositoryWorkflowOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "private", "private")
	base := "/projects/jane/app/repos/web"

	if r := a.get(t, jane, "/projects"); r.status != http.StatusOK || !strings.Contains(r.body, `href="/projects/jane/app"`) {
		t.Errorf("project list: %d", r.status)
	}
	if r := a.get(t, jane, "/dashboard"); !strings.Contains(r.body, `href="/projects/jane/app"`) {
		t.Error("project missing from the dashboard")
	}
	if r := a.get(t, jane, "/projects/jane/app"); r.status != http.StatusOK || !strings.Contains(r.body, base) || !strings.Contains(r.body, "Your role: Owner") {
		t.Errorf("project page: %d", r.status)
	}

	// Directories and multi-file uploads.
	expectRedirect(t, a.post(t, jane, base+"/dirs", url.Values{"dir": {""}, "name": {"src/util"}}), base+"/tree/src/util")
	r := a.uploadFiles(t, jane, base+"/upload", map[string]string{"dir": "src"}, []upFile{
		{"main.go", "package main\n\nfunc main() {}\n"},
		{"page.html", "<script>alert('x')</script>"},
		{"café.txt", "unicode name"},
	}, true)
	expectRedirect(t, r, base+"/tree/src")
	tree := a.get(t, jane, base+"/tree/src")
	for _, want := range []string{"main.go", "page.html", "café.txt", base + "/tree/src/util", "Your files have been uploaded"} {
		if !strings.Contains(tree.body, want) {
			t.Errorf("tree lacks %q", want)
		}
	}

	// File view: contents are escaped and highlighted on the client.
	blob := a.get(t, jane, base+"/blob/src/page.html")
	if blob.status != http.StatusOK || strings.Contains(blob.body, "<script>alert") || !strings.Contains(blob.body, "&lt;script&gt;alert") {
		t.Errorf("blob view not escaped: %d", blob.status)
	}
	if b := a.get(t, jane, base+"/blob/src/caf%C3%A9.txt"); b.status != http.StatusOK || !strings.Contains(b.body, "unicode name") {
		t.Errorf("unicode file: %d", b.status)
	}

	// Raw downloads are attachments, sandboxed, with the detected type.
	resp, body := a.getRaw(t, jane, base+"/raw/src/page.html")
	if resp.StatusCode != http.StatusOK || string(body) != "<script>alert('x')</script>" ||
		resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("raw download: %d %v", resp.StatusCode, resp.Header)
	}

	// Replacing a file and the ZIP download.
	expectRedirect(t, a.uploadFiles(t, jane, base+"/upload", map[string]string{"dir": "src"}, []upFile{{"main.go", "package main // v2\n"}}, true), base+"/tree/src")
	resp, body = a.getRaw(t, jane, base+"/archive")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("archive: %d", resp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
		if f.Name == "web/src/main.go" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			if string(b) != "package main // v2\n" {
				t.Errorf("zipped main.go = %q", b)
			}
		}
	}
	for _, want := range []string{"web/src/main.go", "web/src/util/", "web/src/café.txt"} {
		if !found[want] {
			t.Errorf("archive lacks %s: %v", want, found)
		}
	}

	// Deleting files and directories.
	expectRedirect(t, a.post(t, jane, base+"/delete-path", url.Values{"path": {"src/page.html"}}), base+"/tree/src")
	if r := a.get(t, jane, base+"/blob/src/page.html"); r.status != http.StatusNotFound {
		t.Errorf("deleted file: %d", r.status)
	}
	expectRedirect(t, a.post(t, jane, base+"/delete-path", url.Values{"path": {"src"}}), base)

	// Settings, activity and archiving.
	expectRedirect(t, a.post(t, jane, "/projects/jane/app/settings", url.Values{"description": {"New text"}, "visibility": {"public"}}), "/projects/jane/app/settings")
	expectRedirect(t, a.post(t, jane, base+"/settings", url.Values{"description": {"Site"}, "visibility": {"public"}}), base+"/settings")
	act := a.get(t, jane, "/projects/jane/app/activity")
	for _, want := range []string{"created the project", "uploaded", "web/src/main.go", "deleted directory", "@jane"} {
		if !strings.Contains(act.body, want) {
			t.Errorf("activity lacks %q", want)
		}
	}
	expectRedirect(t, a.post(t, jane, base+"/archive", nil), base)
	if r := a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"x.txt", "x"}}, true); r.status != http.StatusConflict {
		t.Errorf("upload to archived repository: %d", r.status)
	}
	expectRedirect(t, a.post(t, jane, base+"/unarchive", nil), base)

	// Deleting the repository and then the project.
	if r := a.post(t, jane, base+"/delete", url.Values{"confirm": {"nope"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("delete repository without confirmation: %d", r.status)
	}
	expectRedirect(t, a.post(t, jane, base+"/delete", url.Values{"confirm": {"web"}}), "/projects/jane/app")
	expectRedirect(t, a.post(t, jane, "/projects/jane/app/delete", url.Values{"confirm": {"app"}}), "/projects")
	if r := a.get(t, jane, "/projects/jane/app"); r.status != http.StatusNotFound {
		t.Errorf("deleted project: %d", r.status)
	}
	if keys := a.files.Keys(); len(keys) != 0 {
		t.Errorf("stored files left after deleting the project: %v", keys)
	}
}

func TestUploadValidationOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "private", "private")
	base := "/projects/jane/app/repos/web"

	if r := a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"a.txt", "x"}}, false); r.status != http.StatusForbidden {
		t.Errorf("upload without CSRF token: %d", r.status)
	}
	for name, files := range map[string][]upFile{
		"executable": {{"tool.exe", "MZ\x90\x00\x03\x00\x00\x00"}},
		"too large":  {{"big.txt", strings.Repeat("x", 2048)}}, // the test app allows 1 KiB
		"too many":   {{"a", "1"}, {"b", "2"}, {"c", "3"}, {"d", "4"}},
		"none":       nil,
	} {
		if r := a.uploadFiles(t, jane, base+"/upload", nil, files, true); r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, r.status)
		}
	}
	if r := a.uploadFiles(t, jane, base+"/upload", map[string]string{"dir": "../.."}, []upFile{{"a.txt", "x"}}, true); r.status != http.StatusUnprocessableEntity {
		t.Errorf("upload into a traversal path: %d", r.status)
	}
	// Directory parts of client file names are discarded, so a file name
	// cannot place a file outside the chosen directory.
	expectRedirect(t, a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"../../evil.txt", "x"}}, true), base)
	if r := a.get(t, jane, base+"/blob/evil.txt"); r.status != http.StatusOK {
		t.Errorf("sanitized upload: %d", r.status)
	}
	if len(a.files.Keys()) != 1 {
		t.Errorf("stored files: %v", a.files.Keys())
	}

	for _, p := range []string{"/blob/..%2F..%2Fetc%2Fpasswd", "/raw/..%2Fevil.txt", "/tree/%2Fetc", "/blob/missing.txt", "/raw/src%5C..%5Cevil.txt"} {
		if r := a.get(t, jane, base+p); r.status != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, r.status)
		}
	}
	if r := a.post(t, jane, base+"/dirs", url.Values{"name": {"../escape"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("mkdir traversal: %d", r.status)
	}
	if r := a.post(t, jane, base+"/delete-path", url.Values{"path": {"../evil.txt"}}); r.status != http.StatusNotFound {
		t.Errorf("delete traversal: %d", r.status)
	}
}

func TestProjectAccessControlOverHTTP(t *testing.T) {
	a := newApp(t)
	a.createProject(t, "jane", "private", "private")
	outsider := a.signUp(t, "mallory")
	anon := newClient()
	base := "/projects/jane/app/repos/web"

	// Outsiders cannot tell a private project exists.
	gets := []string{"/projects/jane/app", "/projects/jane/app/settings", "/projects/jane/app/members", "/projects/jane/app/activity",
		"/projects/jane/app/repos/new", base, base + "/tree/src", base + "/blob/a.txt", base + "/raw/a.txt", base + "/archive", base + "/settings"}
	for _, p := range gets {
		if r := a.get(t, outsider, p); r.status != http.StatusNotFound {
			t.Errorf("outsider GET %s: %d", p, r.status)
		}
	}
	posts := map[string]url.Values{
		"/projects/jane/app/settings":       {"visibility": {"public"}},
		"/projects/jane/app/archive":        nil,
		"/projects/jane/app/delete":         {"confirm": {"app"}},
		"/projects/jane/app/members":        {"username": {"mallory"}, "role": {"admin"}},
		"/projects/jane/app/repos":          {"name": {"x"}, "visibility": {"private"}},
		base + "/dirs":                      {"name": {"x"}},
		base + "/delete-path":               {"path": {"x"}},
		base + "/settings":                  {"visibility": {"private"}},
		base + "/delete":                    {"confirm": {"web"}},
		"/projects/jane/app/members/1/role": {"role": {"admin"}},
	}
	for p, form := range posts {
		if r := a.post(t, outsider, p, form); r.status != http.StatusNotFound {
			t.Errorf("outsider POST %s: %d", p, r.status)
		}
	}
	if r := a.uploadFiles(t, outsider, base+"/upload", nil, []upFile{{"a.txt", "x"}}, true); r.status != http.StatusNotFound {
		t.Errorf("outsider upload: %d", r.status)
	}

	// Anonymous visitors get 404 for private pages and are sent to log in
	// for actions.
	for _, p := range []string{"/projects/jane/app", base, base + "/archive"} {
		if r := a.get(t, anon, p); r.status != http.StatusNotFound {
			t.Errorf("anonymous GET %s: %d", p, r.status)
		}
	}
	for _, p := range []string{"/projects", "/projects/new", "/projects/jane/app/members"} {
		if r := a.get(t, anon, p); r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login") {
			t.Errorf("anonymous GET %s: %d %q", p, r.status, r.location)
		}
	}
	if r := a.post(t, anon, base+"/delete-path", url.Values{"path": {"x"}}); r.location != "/login" {
		t.Errorf("anonymous POST: %d %q", r.status, r.location)
	}

	// Projects cannot be created for other users.
	if r := a.post(t, outsider, "/projects", url.Values{"owner": {"jane"}, "name": {"evil"}, "visibility": {"private"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("create project for someone else: %d", r.status)
	}
}

func TestPublicProjectsOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "public", "public")
	a.post(t, jane, "/projects/jane/app/repos", url.Values{"name": {"secret"}, "visibility": {"private"}})
	a.uploadFiles(t, jane, "/projects/jane/app/repos/web/upload", nil, []upFile{{"index.md", "# Hello"}}, true)
	a.uploadFiles(t, jane, "/projects/jane/app/repos/secret/upload", nil, []upFile{{"keys.txt", "hunter2"}}, true)
	anon, visitor := newClient(), a.signUp(t, "visitor")

	for _, c := range []*http.Client{anon, visitor} {
		page := a.get(t, c, "/projects/jane/app")
		if page.status != http.StatusOK || !strings.Contains(page.body, "/repos/web") || strings.Contains(page.body, "/repos/secret") {
			t.Errorf("public project page: %d", page.status)
		}
		if r := a.get(t, c, "/projects/jane/app/repos/web/blob/index.md"); r.status != http.StatusOK || !strings.Contains(r.body, "# Hello") {
			t.Errorf("public file: %d", r.status)
		}
		if resp, _ := a.getRaw(t, c, "/projects/jane/app/repos/web/archive"); resp.StatusCode != http.StatusOK {
			t.Errorf("public archive: %d", resp.StatusCode)
		}
		for _, p := range []string{"/projects/jane/app/repos/secret", "/projects/jane/app/repos/secret/raw/keys.txt", "/projects/jane/app/repos/secret/archive"} {
			if r := a.get(t, c, p); r.status != http.StatusNotFound {
				t.Errorf("private repository %s: %d", p, r.status)
			}
		}
		if r := a.get(t, c, "/projects/jane/app/repos/web"); strings.Contains(r.body, "/upload\"") || strings.Contains(r.body, "delete-path") {
			t.Error("visitor sees write actions")
		}
	}
	// Signed-in visitors can see a public project but not its members,
	// history or settings, and cannot change it.
	for _, p := range []string{"/projects/jane/app/members", "/projects/jane/app/activity", "/projects/jane/app/settings", "/projects/jane/app/repos/web/settings"} {
		if r := a.get(t, visitor, p); r.status != http.StatusForbidden {
			t.Errorf("visitor GET %s: %d", p, r.status)
		}
	}
	if r := a.uploadFiles(t, visitor, "/projects/jane/app/repos/web/upload", nil, []upFile{{"x.txt", "x"}}, true); r.status != http.StatusForbidden {
		t.Errorf("visitor upload: %d", r.status)
	}
	if r := a.post(t, visitor, "/projects/jane/app/repos/web/delete-path", url.Values{"path": {"index.md"}}); r.status != http.StatusForbidden {
		t.Errorf("visitor delete: %d", r.status)
	}
	if r := a.get(t, anon, "/projects/jane/app"); r.status != http.StatusOK || !strings.Contains(strings.ToLower(r.body), "log in") {
		t.Error("anonymous page should offer to log in")
	}
}

func TestOrganizationProjectsOverHTTP(t *testing.T) {
	a := newApp(t)
	owner := a.createOrg(t, "owner")
	member := a.signUp(t, "member")
	a.post(t, member, a.acceptPath(t, member, a.invite(t, owner, "member", "member")), nil)
	other := a.signUp(t, "other")
	// A second organization whose members must not see acme's projects.
	expectRedirect(t, a.post(t, other, "/orgs", url.Values{"slug": {"globex"}}), "/orgs/globex")

	expectRedirect(t, a.post(t, owner, "/projects", url.Values{"owner": {"acme"}, "name": {"platform"}, "visibility": {"private"}}), "/projects/acme/platform")
	expectRedirect(t, a.post(t, owner, "/projects/acme/platform/repos", url.Values{"name": {"api"}, "visibility": {"private"}}), "/projects/acme/platform/repos/api")
	if r := a.get(t, owner, "/orgs/acme"); !strings.Contains(r.body, `href="/projects/acme/platform"`) {
		t.Error("project missing from the organization page")
	}

	// Ordinary org members cannot create org projects, and only read.
	if r := a.post(t, member, "/projects", url.Values{"owner": {"acme"}, "name": {"x"}, "visibility": {"private"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("member creates org project: %d", r.status)
	}
	if r := a.get(t, member, "/projects/acme/platform/repos/api"); r.status != http.StatusOK || strings.Contains(r.body, "/upload\"") {
		t.Errorf("member reads org project: %d", r.status)
	}
	if r := a.uploadFiles(t, member, "/projects/acme/platform/repos/api/upload", nil, []upFile{{"x.txt", "x"}}, true); r.status != http.StatusForbidden {
		t.Errorf("reader uploads: %d", r.status)
	}

	// Cross-organization access is refused.
	for _, p := range []string{"/projects/acme/platform", "/projects/acme/platform/repos/api", "/projects/acme/platform/repos/api/archive"} {
		if r := a.get(t, other, p); r.status != http.StatusNotFound {
			t.Errorf("other org GET %s: %d", p, r.status)
		}
	}
	if r := a.post(t, owner, "/projects/acme/platform/members", url.Values{"username": {"other"}, "role": {"write"}}); r.status != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Only members of the organization") {
		t.Errorf("add non-member to org project: %d", r.status)
	}

	// Granting write lets the member upload.
	expectRedirect(t, a.post(t, owner, "/projects/acme/platform/members", url.Values{"username": {"member"}, "role": {"write"}}), "/projects/acme/platform/members")
	expectRedirect(t, a.uploadFiles(t, member, "/projects/acme/platform/repos/api/upload", nil, []upFile{{"x.txt", "x"}}, true), "/projects/acme/platform/repos/api")

	// The organization cannot be deleted while it has projects.
	if r := a.post(t, owner, "/orgs/acme/delete", url.Values{"confirm": {"acme"}}); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "still owns projects") {
		t.Errorf("delete org with projects: %d", r.status)
	}
}
