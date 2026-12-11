package validation

import (
	"strings"
	"testing"
)

func TestIsEmail(t *testing.T) {
	good := []string{"a@b.co", "jane.doe+tag@example.com", "x@sub.example.org"}
	bad := []string{"", "plain", "@example.com", "a@b", "a@b.", "Jane <jane@example.com>", "a b@example.com", strings.Repeat("a", 250) + "@b.co"}
	for _, s := range good {
		if !IsEmail(s) {
			t.Errorf("IsEmail(%q) = false", s)
		}
	}
	for _, s := range bad {
		if IsEmail(s) {
			t.Errorf("IsEmail(%q) = true", s)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	if got := NormalizeEmail("  Jane@Example.COM "); got != "jane@example.com" {
		t.Errorf("got %q", got)
	}
}

func TestPasswordProblem(t *testing.T) {
	cases := map[string]bool{
		"short1":                  false,
		"onlyletters":             false,
		"12345678":                false,
		"letters123":              true,
		strings.Repeat("a1", 37):  false, // 74 bytes
		"pässwörd1":               true,
		"correct horse battery 9": true,
	}
	for pw, ok := range cases {
		if got := PasswordProblem(pw) == ""; got != ok {
			t.Errorf("PasswordProblem(%q) acceptable=%v, want %v", pw, got, ok)
		}
	}
}

func TestValidatorFirstErrorWins(t *testing.T) {
	v := New()
	v.Check(false, "email", "first")
	v.Check(false, "email", "second")
	v.Check(true, "name", "never")
	if v.Valid() || v.Errors["email"] != "first" || len(v.Errors) != 1 {
		t.Errorf("unexpected errors: %v", v.Errors)
	}
}

func TestUsernameProblem(t *testing.T) {
	good := []string{"abc", "Jane-Doe", "dev42", "a1b", strings.Repeat("a", 39)}
	bad := []string{"", "ab", "-abc", "abc-", "a--b", "has space", "under_score", "émile", strings.Repeat("a", 40), "admin", "Settings"}
	for _, u := range good {
		if p := UsernameProblem(u); p != "" {
			t.Errorf("UsernameProblem(%q) = %q, want ok", u, p)
		}
	}
	for _, u := range bad {
		if UsernameProblem(u) == "" {
			t.Errorf("UsernameProblem(%q) accepted", u)
		}
	}
}

func TestOrgSlugProblem(t *testing.T) {
	good := []string{"acme", "Acme-Labs", "go4it", strings.Repeat("a", 39)}
	bad := []string{"", "ab", "-acme", "acme-", "a--b", "acme labs", "acme_labs", "orgs", "Settings", "invitations", strings.Repeat("a", 40)}
	for _, s := range good {
		if p := OrgSlugProblem(s); p != "" {
			t.Errorf("OrgSlugProblem(%q) = %q, want ok", s, p)
		}
	}
	for _, s := range bad {
		if OrgSlugProblem(s) == "" {
			t.Errorf("OrgSlugProblem(%q) accepted", s)
		}
	}
}

func TestIsWebURL(t *testing.T) {
	good := []string{"https://acme.example", "http://acme.example/about?x=1"}
	bad := []string{"", "acme.example", "javascript:alert(1)", "ftp://acme.example", "https://user:pw@acme.example",
		"https://", "https://acme.example/a b", "https://" + strings.Repeat("a", 250) + ".com"}
	for _, s := range good {
		if !IsWebURL(s) {
			t.Errorf("IsWebURL(%q) = false", s)
		}
	}
	for _, s := range bad {
		if IsWebURL(s) {
			t.Errorf("IsWebURL(%q) = true", s)
		}
	}
}
