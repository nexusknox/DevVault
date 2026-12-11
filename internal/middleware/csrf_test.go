package middleware_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/nexusknox/devvault/internal/middleware"
	"github.com/nexusknox/devvault/internal/testutil"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func newCSRF(maxUpload int64) *middleware.CSRF {
	fail := func(w http.ResponseWriter, r *http.Request, status int) { http.Error(w, "fail", status) }
	return middleware.NewCSRF(testSecret, false, maxUpload, testutil.DiscardLogger(), fail)
}

var echoToken = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(middleware.CSRFTokenFrom(r.Context()) + "|" + r.PostFormValue("name")))
})

const cookieValue = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 32 zero bytes

func postForm(h http.Handler, cookie string, form url.Values, header string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: cookie})
	}
	if header != "" {
		req.Header.Set(middleware.CSRFHeader, header)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCSRFIssuesCookieAndToken(t *testing.T) {
	c := newCSRF(1 << 20)
	h := c.Protect(echoToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	set := rec.Header().Get("Set-Cookie")
	if !strings.HasPrefix(set, middleware.CSRFCookieName+"=") || !strings.Contains(set, "HttpOnly") || !strings.Contains(set, "SameSite=Lax") {
		t.Fatalf("cookie: %q", set)
	}
	value := strings.TrimPrefix(strings.SplitN(set, ";", 2)[0], middleware.CSRFCookieName+"=")
	if got := strings.Split(rec.Body.String(), "|")[0]; got != c.TokenFor(value) || got == "" {
		t.Errorf("token in context %q does not match cookie", got)
	}

	// An existing valid cookie is kept.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: cookieValue})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Set-Cookie") != "" || !strings.HasPrefix(rec.Body.String(), c.TokenFor(cookieValue)) {
		t.Error("valid cookie should be reused")
	}
}

func TestCSRFVerifiesUnsafeRequests(t *testing.T) {
	c := newCSRF(1 << 20)
	h := c.Protect(echoToken)
	good := c.TokenFor(cookieValue)
	other := c.TokenFor(strings.Repeat("B", 43))

	cases := []struct {
		name   string
		cookie string
		form   url.Values
		header string
		want   int
	}{
		{"valid field", cookieValue, url.Values{"csrf_token": {good}, "name": {"x"}}, "", http.StatusOK},
		{"valid header", cookieValue, url.Values{"name": {"x"}}, good, http.StatusOK},
		{"missing token", cookieValue, url.Values{"name": {"x"}}, "", http.StatusForbidden},
		{"wrong token", cookieValue, url.Values{"csrf_token": {"nope"}}, "", http.StatusForbidden},
		{"token for another cookie", cookieValue, url.Values{"csrf_token": {other}}, "", http.StatusForbidden},
		{"no cookie", "", url.Values{"csrf_token": {good}}, "", http.StatusForbidden},
		{"malformed cookie", "short", url.Values{"csrf_token": {c.TokenFor("short")}}, "", http.StatusForbidden},
	}
	for _, tc := range cases {
		if got := postForm(h, tc.cookie, tc.form, tc.header).Code; got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
	if body := postForm(h, cookieValue, url.Values{"csrf_token": {good}, "name": {"kept"}}, "").Body.String(); !strings.HasSuffix(body, "|kept") {
		t.Errorf("form values must stay available to the handler: %q", body)
	}
	tooBig := url.Values{"csrf_token": {good}, "name": {strings.Repeat("x", 1<<20)}}
	if got := postForm(h, cookieValue, tooBig, "").Code; got != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized form: %d", got)
	}
}

func multipartBody(t *testing.T, token string, fileSize int) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if token != "" {
		mw.WriteField("csrf_token", token)
	}
	fw, _ := mw.CreateFormFile("logo", "logo.png")
	fw.Write(bytes.Repeat([]byte{1}, fileSize))
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func TestCSRFMultipart(t *testing.T) {
	c := newCSRF(64 << 10)
	var gotSize int64
	h := c.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hdr, err := r.FormFile("logo")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotSize = hdr.Size
	}))
	send := func(token string, size int) int {
		body, ct := multipartBody(t, token, size)
		req := httptest.NewRequest(http.MethodPost, "/upload", body)
		req.Header.Set("Content-Type", ct)
		req.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: cookieValue})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := send(c.TokenFor(cookieValue), 1000); code != http.StatusOK || gotSize != 1000 {
		t.Errorf("valid upload: %d size=%d", code, gotSize)
	}
	if code := send("", 1000); code != http.StatusForbidden {
		t.Errorf("upload without token: %d", code)
	}
	if code := send(c.TokenFor(cookieValue), 2<<20); code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized upload: %d (limit %s)", code, strconv.Itoa(64<<10))
	}
}
