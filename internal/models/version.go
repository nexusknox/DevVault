package models

import (
	"strconv"
	"time"
)

// MaxVersionMessage is the longest change description, in characters.
const MaxVersionMessage = 500

// FileVersion is one entry in a file's history: the contents the file had
// after an upload or a restore. Versions are numbered from 1 per file and
// never change once recorded. The contents live in file storage under
// StorageKey; restoring a version reuses its contents, so several
// versions of a file may share a key.
type FileVersion struct {
	ID          int64
	FileID      int64
	Version     int
	StorageKey  string
	Size        int64
	ContentType string
	IsText      bool
	SHA256      string
	// Message describes the change.
	Message string
	// RestoredFrom is the number of the version this one restored, if any.
	RestoredFrom *int
	AuthorID     *int64
	CreatedAt    time.Time

	// AuthorName is the author's username, or "" if the account is gone.
	AuthorName string
}

// SizeLabel returns the size in human-readable form.
func (v *FileVersion) SizeLabel() string { return FormatBytes(v.Size) }

// IsImage reports whether the version is an image that browsers can display.
func (v *FileVersion) IsImage() bool {
	f := RepoFile{ContentType: v.ContentType}
	return f.IsImage()
}

// Label returns the version's short name, e.g. "v3".
func (v *FileVersion) Label() string { return "v" + strconv.Itoa(v.Version) }

// VersionURL returns the address of an earlier version of a file.
func (p *Project) VersionURL(repo, file string, version int) string {
	return p.RepoURL(repo, "versions", strconv.Itoa(version), "blob", file)
}

// VersionRawURL returns the download address of an earlier version.
func (p *Project) VersionRawURL(repo, file string, version int) string {
	return p.RepoURL(repo, "versions", strconv.Itoa(version), "raw", file)
}

// RestoreURL returns the address that restores an earlier version.
func (p *Project) RestoreURL(repo, file string, version int) string {
	return p.RepoURL(repo, "versions", strconv.Itoa(version), "restore", file)
}

// HistoryURL returns the address of a file's version history.
func (p *Project) HistoryURL(repo, file string) string { return p.RepoURL(repo, "history", file) }

// CompareURL returns the address of the diff between two versions of a
// file. from may be 0 to compare with an empty file.
func (p *Project) CompareURL(repo, file string, from, to int) string {
	return p.RepoURL(repo, "compare", file) + "?from=" + strconv.Itoa(from) + "&to=" + strconv.Itoa(to)
}
