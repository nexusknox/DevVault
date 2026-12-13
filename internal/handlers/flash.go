package handlers

import (
	"net/http"
	"time"
)

// Flash messages are carried across a redirect in a short-lived cookie. The
// cookie holds only a key from this table, never free text, so it cannot be
// used to inject content into the page.
var flashMessages = map[string]flashMessage{
	"profile_saved":    {"Your profile has been updated.", "success"},
	"password_changed": {"Your password has been changed. Other sessions were signed out.", "success"},
	"session_revoked":  {"The session has been signed out.", "success"},
	"sessions_revoked": {"All other sessions have been signed out.", "success"},
	"logged_out":       {"You have been logged out.", "success"},

	"org_created":          {"Your organization has been created.", "success"},
	"org_updated":          {"The organization profile has been updated.", "success"},
	"org_deleted":          {"The organization has been deleted.", "success"},
	"logo_updated":         {"The organization logo has been updated.", "success"},
	"logo_removed":         {"The organization logo has been removed.", "success"},
	"role_changed":         {"The member's role has been changed.", "success"},
	"member_removed":       {"The member has been removed from the organization.", "success"},
	"org_left":             {"You have left the organization.", "success"},
	"last_owner":           {"An organization needs at least one owner. Make someone else an owner first, or delete the organization.", "danger"},
	"invitation_cancelled": {"The invitation has been cancelled.", "success"},
	"invitation_accepted":  {"Welcome! You are now a member of the organization.", "success"},
	"invitation_declined":  {"The invitation has been declined.", "success"},
	"invitation_expired":   {"This invitation has expired. Ask an organization owner or administrator to invite you again.", "warning"},
	"invitation_closed":    {"This invitation is no longer pending.", "warning"},
	"already_member":       {"You are already a member of this organization.", "info"},

	"project_created":        {"Your project has been created.", "success"},
	"project_updated":        {"The project settings have been saved.", "success"},
	"project_archived":       {"The project has been archived. It is now read-only.", "success"},
	"project_unarchived":     {"The project has been unarchived.", "success"},
	"project_deleted":        {"The project has been deleted.", "success"},
	"project_member_added":   {"The member has been added to the project.", "success"},
	"project_role_changed":   {"The member's project role has been changed.", "success"},
	"project_member_removed": {"The member has been removed from the project.", "success"},
	"project_left":           {"You have left the project.", "success"},
	"repo_created":           {"Your repository has been created.", "success"},
	"repo_updated":           {"The repository settings have been saved.", "success"},
	"repo_archived":          {"The repository has been archived. It is now read-only.", "success"},
	"repo_unarchived":        {"The repository has been unarchived.", "success"},
	"repo_deleted":           {"The repository has been deleted.", "success"},
	"files_uploaded":         {"Your files have been uploaded.", "success"},
	"dir_created":            {"The directory has been created.", "success"},
	"path_deleted":           {"The item has been deleted.", "success"},
	"files_unchanged":        {"The uploaded files are identical to the current versions, so nothing changed.", "info"},
	"version_restored":       {"The earlier version has been restored as a new version.", "success"},
}

// flashMessage is a fixed message and its Bootstrap alert style.
type flashMessage struct {
	Text string
	Kind string // success | danger | warning | info
}

const flashCookieName = "devvault_flash"

type flashCookie struct {
	secure bool
}

func (f flashCookie) set(w http.ResponseWriter, key string) {
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    key,
		Path:     "/",
		MaxAge:   60,
		HttpOnly: true,
		Secure:   f.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// pop returns and clears the pending flash message, if any.
func (f flashCookie) pop(w http.ResponseWriter, r *http.Request) flashMessage {
	c, err := r.Cookie(flashCookieName)
	if err != nil {
		return flashMessage{}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   f.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return flashMessages[c.Value]
}
