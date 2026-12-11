package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"mime"
	"net/http"
)

// CSRF field, header and cookie names.
const (
	CSRFField      = "csrf_token"
	CSRFHeader     = "X-CSRF-Token"
	CSRFCookieName = "devvault_csrf"
)

// csrfFormBytes caps URL-encoded bodies read by the CSRF check, matching
// the handlers' own limit.
const csrfFormBytes = 1 << 20

// CSRF protects state-changing requests with signed double-submit tokens.
//
// Each browser gets a random value in an HttpOnly cookie. Pages embed
// HMAC-SHA256(secret, cookie value) in a hidden form field, and every
// POST, PUT, PATCH or DELETE must send that token back (form field or
// X-CSRF-Token header). A cross-site attacker can neither read the cookie
// nor compute the HMAC without the server secret, so forged requests fail.
// This works for signed-out forms (login, registration) as well as
// signed-in ones, and complements the SameSite=Lax session cookie.
type CSRF struct {
	key            []byte
	secure         bool
	maxUploadBytes int64
	logger         *slog.Logger
	// fail renders an error page with the given status: 403 for a
	// missing or wrong token, 413 for an oversized body, 400 otherwise.
	fail func(w http.ResponseWriter, r *http.Request, status int)
}

// NewCSRF builds the CSRF middleware. secret is the application secret
// key; maxUploadBytes bounds multipart bodies, which must be parsed to
// find the token.
func NewCSRF(secret string, secure bool, maxUploadBytes int64, logger *slog.Logger,
	fail func(w http.ResponseWriter, r *http.Request, status int)) *CSRF {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("devvault csrf key"))
	return &CSRF{key: mac.Sum(nil), secure: secure, maxUploadBytes: maxUploadBytes, logger: logger, fail: fail}
}

// TokenFor returns the form token that matches a CSRF cookie value.
func (c *CSRF) TokenFor(cookieValue string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(cookieValue))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func validCookieValue(v string) bool {
	b, err := base64.RawURLEncoding.DecodeString(v)
	return err == nil && len(b) == 32
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions || m == http.MethodTrace
}

// Protect issues the CSRF cookie when needed, exposes the token to
// handlers through the request context and verifies it on unsafe methods.
func (c *CSRF) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cookieValue string
		if ck, err := r.Cookie(CSRFCookieName); err == nil && validCookieValue(ck.Value) {
			cookieValue = ck.Value
		}
		hadCookie := cookieValue != ""
		if !hadCookie {
			b := make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				c.fail(w, r, http.StatusInternalServerError)
				return
			}
			cookieValue = base64.RawURLEncoding.EncodeToString(b)
			http.SetCookie(w, &http.Cookie{
				Name:     CSRFCookieName,
				Value:    cookieValue,
				Path:     "/",
				HttpOnly: true,
				Secure:   c.secure,
				SameSite: http.SameSiteLaxMode,
			})
		}
		token := c.TokenFor(cookieValue)
		r = r.WithContext(context.WithValue(r.Context(), csrfTokenKey, token))

		if !safeMethod(r.Method) {
			if status := c.parseBody(w, r); status != 0 {
				c.fail(w, r, status)
				return
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			sent := r.Header.Get(CSRFHeader)
			if sent == "" {
				sent = r.PostFormValue(CSRFField)
			}
			if !hadCookie || !hmac.Equal([]byte(sent), []byte(token)) {
				c.logger.WarnContext(r.Context(), "CSRF check failed", "path", r.URL.Path,
					"had_cookie", hadCookie, "token_sent", sent != "", "request_id", RequestIDFrom(r.Context()))
				c.fail(w, r, http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// parseBody reads the form so the token can be checked. It returns 0 on
// success or the HTTP status to respond with.
func (c *CSRF) parseBody(w http.ResponseWriter, r *http.Request) int {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var err error
	if mediaType == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, c.maxUploadBytes+csrfFormBytes)
		err = r.ParseMultipartForm(csrfFormBytes)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, csrfFormBytes)
		err = r.ParseForm()
	}
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &tooLarge):
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusBadRequest
	}
}

// CSRFTokenFrom returns the CSRF token for forms on the current page.
func CSRFTokenFrom(ctx context.Context) string {
	t, _ := ctx.Value(csrfTokenKey).(string)
	return t
}
