package validation

import (
	"regexp"
	"strings"
)

// usernameRe mirrors the users_username_check constraint: 3-39 characters,
// letters, digits and single hyphens, not starting or ending with a hyphen.
var usernameRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){2,38}$`)

// reservedUsernames cannot be registered because they collide with
// application routes or could be used to impersonate staff. Users and
// organizations share one namespace, so the list applies to both.
var reservedUsernames = map[string]bool{
	"admin": true, "administrator": true, "api": true, "assets": true, "dashboard": true,
	"devvault": true, "explore": true, "healthz": true, "help": true, "invitations": true, "login": true,
	"logout": true, "new": true, "notifications": true, "org": true, "orgs": true,
	"organizations": true, "projects": true, "register": true, "root": true, "search": true,
	"settings": true, "signup": true, "static": true, "support": true, "system": true,
	"ws": true,
}

// UsernameProblem returns a message describing why username is unacceptable,
// or "" when it is acceptable.
func UsernameProblem(username string) string {
	if !usernameRe.MatchString(username) {
		return "Username must be 3-39 characters: letters, numbers and single hyphens, not starting or ending with a hyphen."
	}
	if reservedUsernames[strings.ToLower(username)] {
		return "This username is reserved."
	}
	return ""
}

// OrgSlugProblem returns a message describing why an organization name is
// unacceptable, or "" when it is acceptable. Organization names share the
// username namespace and rules, because both will appear as the first
// segment of project URLs.
func OrgSlugProblem(slug string) string {
	if !usernameRe.MatchString(slug) {
		return "Organization name must be 3-39 characters: letters, numbers and single hyphens, not starting or ending with a hyphen."
	}
	if reservedUsernames[strings.ToLower(slug)] {
		return "This name is reserved."
	}
	return ""
}
