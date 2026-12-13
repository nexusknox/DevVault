package handlers_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestFileVersionsOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "private", "private")
	base := "/projects/jane/app/repos/web"
	upload := func(content, message string) response {
		t.Helper()
		return a.uploadFiles(t, jane, base+"/upload", map[string]string{"message": message}, []upFile{{"a.txt", content}}, true)
	}
	expectRedirect(t, upload("line 1\n<b>one</b>\n", ""), base)
	expectRedirect(t, upload("line 1\n<b>two</b>\n", "Second <i>try</i>"), base)
	expectRedirect(t, upload("line 1\n<b>three</b>\nline 3\n", ""), base)
	if r := upload("line 1\n<b>three</b>\nline 3\n", ""); !strings.Contains(a.get(t, jane, r.location).body, "nothing changed") {
		t.Error("an identical upload should report that nothing changed")
	}

	blob := a.get(t, jane, base+"/blob/a.txt")
	if !strings.Contains(blob.body, base+"/history/a.txt") {
		t.Error("file page lacks a history link")
	}
	hist := a.get(t, jane, base+"/history/a.txt")
	if hist.status != http.StatusOK || strings.Count(hist.body, "/restore/a.txt") != 2 || !strings.Contains(hist.body, "Second &lt;i&gt;try&lt;/i&gt;") ||
		strings.Contains(hist.body, "<i>try</i>") || !strings.Contains(hist.body, "Add a.txt") {
		t.Errorf("history page: %d", hist.status)
	}

	cmp := a.get(t, jane, base+"/compare/a.txt")
	if cmp.status != http.StatusOK || !strings.Contains(cmp.body, "&lt;b&gt;three&lt;/b&gt;") || strings.Contains(cmp.body, "<b>three") ||
		!strings.Contains(cmp.body, `class="diff-add"`) || !strings.Contains(cmp.body, `class="diff-del"`) {
		t.Errorf("default comparison: %d", cmp.status)
	}
	if r := a.get(t, jane, base+"/compare/a.txt?from=0&to=1"); r.status != http.StatusOK || !strings.Contains(r.body, "empty file") {
		t.Errorf("comparison with an empty file: %d", r.status)
	}
	for _, q := range []string{"?from=abc", "?to=9", "?from=1&to=-3", "?from=7&to=1"} {
		if r := a.get(t, jane, base+"/compare/a.txt"+q); r.status != http.StatusNotFound {
			t.Errorf("compare %s: %d", q, r.status)
		}
	}

	old := a.get(t, jane, base+"/versions/1/blob/a.txt")
	if old.status != http.StatusOK || !strings.Contains(old.body, "&lt;b&gt;one&lt;/b&gt;") || strings.Contains(old.body, "<b>one") {
		t.Errorf("version 1 page: %d", old.status)
	}
	for _, p := range []string{"/versions/0/blob/a.txt", "/versions/x/blob/a.txt", "/versions/9/blob/a.txt", "/versions/1/blob/missing.txt",
		"/versions/1/raw/..%2Fa.txt", "/history/missing.txt"} {
		if r := a.get(t, jane, base+p); r.status != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, r.status)
		}
	}
	resp, body := a.getRaw(t, jane, base+"/versions/1/raw/a.txt")
	if resp.StatusCode != http.StatusOK || string(body) != "line 1\n<b>one</b>\n" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("version download: %d %q %v", resp.StatusCode, body, resp.Header)
	}

	// Restoring needs a valid CSRF token.
	if r := a.post(t, jane, base+"/versions/1/restore/a.txt", url.Values{"csrf_token": {"forged"}}); r.status != http.StatusForbidden {
		t.Errorf("restore with a forged token: %d", r.status)
	}
	expectRedirect(t, a.post(t, jane, base+"/versions/1/restore/a.txt", url.Values{"message": {"Undo"}}), base+"/history/a.txt")
	hist = a.get(t, jane, base+"/history/a.txt")
	if !strings.Contains(hist.body, "has been restored") || !strings.Contains(hist.body, "v4") || !strings.Contains(hist.body, "restored v1") {
		t.Error("history after restore")
	}
	if _, body := a.getRaw(t, jane, base+"/raw/a.txt"); string(body) != "line 1\n<b>one</b>\n" {
		t.Errorf("current contents after restore: %q", body)
	}
	if r := a.post(t, jane, base+"/versions/4/restore/a.txt", nil); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already the current version") {
		t.Errorf("restore the current version: %d", r.status)
	}
	if r := a.post(t, jane, base+"/versions/9/restore/a.txt", nil); r.status != http.StatusNotFound {
		t.Errorf("restore a missing version: %d", r.status)
	}

	// Archived repositories are read-only.
	expectRedirect(t, a.post(t, jane, base+"/archive", nil), base)
	if r := a.post(t, jane, base+"/versions/2/restore/a.txt", nil); r.status != http.StatusConflict {
		t.Errorf("restore in an archived repository: %d", r.status)
	}
	if r := a.get(t, jane, base+"/history/a.txt"); r.status != http.StatusOK || strings.Contains(r.body, "/restore/") {
		t.Error("archived repository offers restore")
	}
}

func TestFileVersionAccessControlOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "private", "private")
	base := "/projects/jane/app/repos/web"
	a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"a.txt", "one\n"}}, true)
	a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"a.txt", "two\n"}}, true)
	reader := a.signUp(t, "reader")
	expectRedirect(t, a.post(t, jane, "/projects/jane/app/members", url.Values{"username": {"reader"}, "role": {"read"}}), "/projects/jane/app/members")
	outsider, anon := a.signUp(t, "mallory"), newClient()

	pages := []string{"/history/a.txt", "/compare/a.txt", "/versions/1/blob/a.txt", "/versions/1/raw/a.txt"}
	for _, p := range pages {
		if r := a.get(t, reader, base+p); r.status != http.StatusOK {
			t.Errorf("reader GET %s: %d", p, r.status)
		}
		for name, c := range map[string]*http.Client{"outsider": outsider, "anonymous": anon} {
			if r := a.get(t, c, base+p); r.status != http.StatusNotFound {
				t.Errorf("%s GET %s: %d", name, p, r.status)
			}
		}
	}
	if r := a.get(t, reader, base+"/history/a.txt"); strings.Contains(r.body, "/restore/") {
		t.Error("reader sees restore forms")
	}
	restore := base + "/versions/1/restore/a.txt"
	if r := a.post(t, reader, restore, nil); r.status != http.StatusForbidden {
		t.Errorf("reader restores: %d", r.status)
	}
	if r := a.post(t, outsider, restore, nil); r.status != http.StatusNotFound {
		t.Errorf("outsider restores: %d", r.status)
	}
	if r := a.post(t, anon, restore, nil); r.location != "/login" {
		t.Errorf("anonymous restore: %d %q", r.status, r.location)
	}
	if _, body := a.getRaw(t, jane, base+"/raw/a.txt"); string(body) != "two\n" {
		t.Errorf("a refused restore changed the file: %q", body)
	}
}

func TestPublicFileHistoryOverHTTP(t *testing.T) {
	a := newApp(t)
	jane := a.createProject(t, "jane", "public", "public")
	base := "/projects/jane/app/repos/web"
	a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"a.txt", "one\n"}}, true)
	a.uploadFiles(t, jane, base+"/upload", nil, []upFile{{"a.txt", "two\n"}}, true)
	visitor, anon := a.signUp(t, "visitor"), newClient()
	for _, c := range []*http.Client{visitor, anon} {
		for _, p := range []string{"/history/a.txt", "/compare/a.txt?from=1&to=2", "/versions/1/blob/a.txt"} {
			if r := a.get(t, c, base+p); r.status != http.StatusOK || strings.Contains(r.body, "/restore/") {
				t.Errorf("public GET %s: %d", p, r.status)
			}
		}
	}
	if r := a.post(t, visitor, base+"/versions/1/restore/a.txt", nil); r.status != http.StatusForbidden {
		t.Errorf("visitor restores: %d", r.status)
	}
	if r := a.post(t, anon, base+"/versions/1/restore/a.txt", nil); r.location != "/login" {
		t.Errorf("anonymous restore: %d %q", r.status, r.location)
	}
}
