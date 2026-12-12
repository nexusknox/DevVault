package validation

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// projectNameRe mirrors the projects_name_check and repositories_name_check
// constraints: 1-100 letters, digits, '.', '_' and '-', not starting with
// a dot.
var projectNameRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,99}$`)

// reservedRepoNames collide with repository routes.
var reservedRepoNames = map[string]bool{"new": true}

// ProjectNameProblem returns a message describing why a project name is
// unacceptable, or "" when it is acceptable.
func ProjectNameProblem(name string) string {
	if !projectNameRe.MatchString(name) {
		return "Name must be 1-100 characters: letters, numbers, '.', '_' and '-', not starting with a dot."
	}
	return ""
}

// RepoNameProblem returns a message describing why a repository name is
// unacceptable, or "" when it is acceptable.
func RepoNameProblem(name string) string {
	if p := ProjectNameProblem(name); p != "" {
		return p
	}
	if reservedRepoNames[strings.ToLower(name)] {
		return "This name is reserved."
	}
	return ""
}

// Limits for paths inside a repository.
const (
	MaxEntryNameBytes = 255
	MaxRepoPathBytes  = 1024
	MaxRepoPathDepth  = 32
)

// windowsReserved are device names that cannot be used as file names on
// Windows, even with an extension. Refusing them keeps downloaded archives
// extractable everywhere.
var windowsReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// EntryNameProblem returns a message describing why name cannot be used
// for a file or directory, or "" when it can. name must already be NFC
// normalized (see CleanRepoPath). Besides '/', characters that are invalid
// in Windows file names are refused, so that archives unpack anywhere.
func EntryNameProblem(name string) string {
	switch {
	case name == "":
		return "Names must not be empty."
	case len(name) > MaxEntryNameBytes:
		return "Names must be at most 255 bytes."
	case !utf8.ValidString(name):
		return "Names must be valid UTF-8."
	case name == "." || name == "..":
		return `"." and ".." are not allowed as names.`
	case strings.ContainsFunc(name, unicode.IsControl):
		return "Names must not contain control characters."
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return `Names must not contain any of / \ : * ? " < > |`
	case strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.HasSuffix(name, "."):
		return "Names must not start or end with a space or end with a dot."
	}
	base, _, _ := strings.Cut(strings.ToLower(name), ".")
	if windowsReserved[base] {
		return "This name is reserved on some operating systems."
	}
	return ""
}

// CleanRepoPath validates a slash-separated path inside a repository and
// returns it in normalized form: Unicode NFC, without leading "./" or a
// trailing slash. The empty path is the repository root. Absolute paths,
// backslashes, empty segments, "." and ".." segments and names refused by
// EntryNameProblem are rejected, so a cleaned path can never point outside
// the repository. problem is "" when the path is acceptable.
func CleanRepoPath(p string) (clean, problem string) {
	if !utf8.ValidString(p) {
		return "", "Paths must be valid UTF-8."
	}
	p = norm.NFC.String(strings.TrimSpace(p))
	if strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return "", "Paths must be relative to the repository root and use forward slashes."
	}
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return "", ""
	}
	if len(p) > MaxRepoPathBytes {
		return "", "Paths must be at most 1024 bytes."
	}
	segments := strings.Split(p, "/")
	if len(segments) > MaxRepoPathDepth {
		return "", "Paths can be at most 32 directories deep."
	}
	for _, seg := range segments {
		if problem := EntryNameProblem(seg); problem != "" {
			return "", problem
		}
	}
	return p, ""
}
