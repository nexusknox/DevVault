package validation

import (
	"strings"
	"testing"
)

func TestProjectAndRepoNames(t *testing.T) {
	good := []string{"a", "api", "web.site", "my_project-2", "-x", strings.Repeat("a", 100)}
	bad := []string{"", ".git", "..", "a/b", "a b", "ünï", "a\\b", strings.Repeat("a", 101)}
	for _, n := range good {
		if p := ProjectNameProblem(n); p != "" {
			t.Errorf("ProjectNameProblem(%q) = %q", n, p)
		}
	}
	for _, n := range bad {
		if ProjectNameProblem(n) == "" || RepoNameProblem(n) == "" {
			t.Errorf("name %q accepted", n)
		}
	}
	if ProjectNameProblem("new") != "" || RepoNameProblem("New") == "" {
		t.Error("\"new\" is reserved for repositories only")
	}
}

func TestCleanRepoPath(t *testing.T) {
	good := map[string]string{
		"":                       "",
		"src":                    "src",
		"src/main.go":            "src/main.go",
		"./src/":                 "src",
		" docs/README.md ":       "docs/README.md",
		".gitignore":             ".gitignore",
		"src/.env.example":       "src/.env.example",
		"e\u0301t\u00e9/caf.txt": "\u00e9t\u00e9/caf.txt", // NFC
		"日本語/ファイル.txt":           "日本語/ファイル.txt",
	}
	for in, want := range good {
		got, problem := CleanRepoPath(in)
		if problem != "" || got != want {
			t.Errorf("CleanRepoPath(%q) = %q, %q; want %q", in, got, problem, want)
		}
	}
	bad := []string{
		"/etc/passwd", "/", "../secret", "a/../../b", "a/./b", "a//b", "..", ".",
		`a\b`, `..\..\windows`, "C:/x", "c:", "a/b:c", "x\x00y", "tab\there", "new\nline",
		"a/ b", "a /b", "trailing.", "CON", "src/nul.txt", "Com1.log", "a*b", "a?b", `a"b`, "a<b", "a>b", "a|b",
		"\xff\xfe", strings.Repeat("a", 256), strings.Repeat("a/", 33) + "a", strings.Repeat(strings.Repeat("a", 200)+"/", 6),
	}
	for _, in := range bad {
		if got, problem := CleanRepoPath(in); problem == "" {
			t.Errorf("CleanRepoPath(%q) accepted as %q", in, got)
		}
	}
}
