package models

import (
	"net/url"
	"strings"
)

// EscapePath escapes each segment of a slash-separated path for use in a
// URL, keeping the slashes.
func EscapePath(p string) string {
	if p == "" {
		return ""
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// URL returns the project's address, optionally followed by sub-paths
// such as "settings". Sub-paths are escaped segment by segment.
func (p *Project) URL(parts ...string) string {
	u := "/projects/" + url.PathEscape(p.OwnerName) + "/" + url.PathEscape(p.Name)
	for _, part := range parts {
		if part != "" {
			u += "/" + EscapePath(part)
		}
	}
	return u
}

// RepoURL returns the address of one of the project's repositories,
// optionally followed by sub-paths such as "tree", "src/main.go".
func (p *Project) RepoURL(repo string, parts ...string) string {
	return p.URL(append([]string{"repos", repo}, parts...)...)
}

// TreeURL returns the address of a directory listing ("" for the root).
func (p *Project) TreeURL(repo, dir string) string {
	if dir == "" {
		return p.RepoURL(repo)
	}
	return p.RepoURL(repo, "tree", dir)
}

// BlobURL returns the address of a file's page.
func (p *Project) BlobURL(repo, file string) string { return p.RepoURL(repo, "blob", file) }

// RawURL returns the download address of a file.
func (p *Project) RawURL(repo, file string) string { return p.RepoURL(repo, "raw", file) }
