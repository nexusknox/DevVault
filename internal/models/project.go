package models

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Visibility controls who can see a project or repository.
type Visibility string

const (
	VisibilityPrivate Visibility = "private"
	VisibilityPublic  Visibility = "public"
)

// Valid reports whether v is a known visibility.
func (v Visibility) Valid() bool { return v == VisibilityPrivate || v == VisibilityPublic }

// Label returns a human-readable visibility name.
func (v Visibility) Label() string {
	switch v {
	case VisibilityPublic:
		return "Public"
	case VisibilityPrivate:
		return "Private"
	}
	return string(v)
}

// ProjectRole is a user's effective role in one project. Owner is never
// stored: it is implied by owning a personal project, or by being an owner
// or administrator of the organization that owns the project.
type ProjectRole string

const (
	ProjectRoleOwner ProjectRole = "owner"
	ProjectRoleAdmin ProjectRole = "admin"
	ProjectRoleWrite ProjectRole = "write"
	ProjectRoleRead  ProjectRole = "read"
)

// ProjectMemberRoles lists the roles that can be granted explicitly, from
// most to least privileged.
var ProjectMemberRoles = []ProjectRole{ProjectRoleAdmin, ProjectRoleWrite, ProjectRoleRead}

// Rank orders roles by privilege; 0 means no role.
func (r ProjectRole) Rank() int {
	switch r {
	case ProjectRoleOwner:
		return 4
	case ProjectRoleAdmin:
		return 3
	case ProjectRoleWrite:
		return 2
	case ProjectRoleRead:
		return 1
	}
	return 0
}

// ValidMemberRole reports whether r can be granted to a project member.
func (r ProjectRole) ValidMemberRole() bool {
	return r == ProjectRoleAdmin || r == ProjectRoleWrite || r == ProjectRoleRead
}

// Label returns a human-readable role name.
func (r ProjectRole) Label() string {
	switch r {
	case ProjectRoleOwner:
		return "Owner"
	case ProjectRoleAdmin:
		return "Admin"
	case ProjectRoleWrite:
		return "Write"
	case ProjectRoleRead:
		return "Read"
	}
	return string(r)
}

// Project groups repositories. It is owned by a user or an organization.
type Project struct {
	ID          int64
	OwnerUserID *int64
	OwnerOrgID  *int64
	// OwnerName is the owning user's username or organization's name.
	OwnerName   string
	Name        string
	Description string
	Visibility  Visibility
	ArchivedAt  *time.Time
	CreatedBy   *int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// IsOrgProject reports whether an organization owns the project.
func (p *Project) IsOrgProject() bool { return p.OwnerOrgID != nil }

// IsArchived reports whether the project is read-only.
func (p *Project) IsArchived() bool { return p.ArchivedAt != nil }

// IsPublic reports whether anyone may view the project.
func (p *Project) IsPublic() bool { return p.Visibility == VisibilityPublic }

// FullName returns "owner/name".
func (p *Project) FullName() string { return p.OwnerName + "/" + p.Name }

// ProjectMember is an explicit project role, with the user details needed
// to display it.
type ProjectMember struct {
	ProjectID int64
	UserID    int64
	Role      ProjectRole
	AddedBy   *int64
	CreatedAt time.Time
	UpdatedAt time.Time

	Username string
	FullName string
}

// DisplayName returns the member's full name, falling back to the username.
func (m *ProjectMember) DisplayName() string {
	if m.FullName != "" {
		return m.FullName
	}
	return m.Username
}

// ProjectOwner is a user or organization that can own projects. Users and
// organizations share one namespace, so a name identifies either.
type ProjectOwner struct {
	UserID int64
	OrgID  int64
	Name   string
}

// IsOrg reports whether the owner is an organization.
func (o ProjectOwner) IsOrg() bool { return o.OrgID != 0 }

// Activity actions recorded in a project's history.
const (
	ActivityProjectCreated    = "project.created"
	ActivityProjectUpdated    = "project.updated"
	ActivityProjectArchived   = "project.archived"
	ActivityProjectUnarchived = "project.unarchived"
	ActivityMemberAdded       = "member.added"
	ActivityMemberRoleChanged = "member.role_changed"
	ActivityMemberRemoved     = "member.removed"
	ActivityRepoCreated       = "repository.created"
	ActivityRepoUpdated       = "repository.updated"
	ActivityRepoArchived      = "repository.archived"
	ActivityRepoUnarchived    = "repository.unarchived"
	ActivityRepoDeleted       = "repository.deleted"
	ActivityFileUploaded      = "file.uploaded"
	ActivityFileUpdated       = "file.updated"
	ActivityFileDeleted       = "file.deleted"
	ActivityFileRestored      = "file.restored"
	ActivityDirCreated        = "directory.created"
	ActivityDirDeleted        = "directory.deleted"
)

var activityLabels = map[string]string{
	ActivityProjectCreated:    "created the project",
	ActivityProjectUpdated:    "updated the project settings",
	ActivityProjectArchived:   "archived the project",
	ActivityProjectUnarchived: "unarchived the project",
	ActivityMemberAdded:       "added a member",
	ActivityMemberRoleChanged: "changed a member's role",
	ActivityMemberRemoved:     "removed a member",
	ActivityRepoCreated:       "created repository",
	ActivityRepoUpdated:       "updated repository",
	ActivityRepoArchived:      "archived repository",
	ActivityRepoUnarchived:    "unarchived repository",
	ActivityRepoDeleted:       "deleted repository",
	ActivityFileUploaded:      "uploaded",
	ActivityFileUpdated:       "updated",
	ActivityFileDeleted:       "deleted file",
	ActivityFileRestored:      "restored an earlier version of",
	ActivityDirCreated:        "created directory",
	ActivityDirDeleted:        "deleted directory",
}

// Activity is one entry in a project's history. Target names the affected
// item, e.g. "repo-name", "repo-name/src/main.go" or "@username (write)".
type Activity struct {
	ID        int64
	ProjectID int64
	ActorID   *int64
	Action    string
	Target    string
	CreatedAt time.Time

	// ActorName is the actor's username, or "" if the account is gone.
	ActorName string
}

// Label describes the action in plain words.
func (a *Activity) Label() string {
	if l, ok := activityLabels[a.Action]; ok {
		return l
	}
	return a.Action
}

// Repository holds source files inside a project.
type Repository struct {
	ID          int64
	ProjectID   int64
	Name        string
	Description string
	Visibility  Visibility
	ArchivedAt  *time.Time
	CreatedBy   *int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// IsArchived reports whether the repository is read-only.
func (r *Repository) IsArchived() bool { return r.ArchivedAt != nil }

// RepoDirectory is a directory inside a repository. The repository root
// has no row; top-level directories have a nil ParentID.
type RepoDirectory struct {
	ID           int64
	RepositoryID int64
	ParentID     *int64
	Name         string
	// Path is the full slash-separated path from the repository root.
	Path      string
	CreatedBy *int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RepoFile is a file's metadata. Its contents live in file storage under
// StorageKey.
type RepoFile struct {
	ID           int64
	RepositoryID int64
	DirectoryID  *int64
	Name         string
	Path         string
	StorageKey   string
	Size         int64
	ContentType  string
	IsText       bool
	SHA256       string
	// Version is the number of the current version; see FileVersion.
	Version   int
	CreatedBy *int64
	UpdatedBy *int64
	CreatedAt time.Time
	UpdatedAt time.Time

	// UpdatedByName is the username of the last uploader, if known.
	UpdatedByName string
}

// Ext returns the lower-cased file extension without the dot.
func (f *RepoFile) Ext() string {
	return strings.TrimPrefix(strings.ToLower(path.Ext(f.Name)), ".")
}

// SizeLabel returns the file size in human-readable form.
func (f *RepoFile) SizeLabel() string { return FormatBytes(f.Size) }

// IsImage reports whether the file is an image that browsers can display.
func (f *RepoFile) IsImage() bool {
	switch f.ContentType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// FormatBytes renders a size such as "5 MiB", "1.5 KiB" or "300 B".
func FormatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	s := strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/float64(div)), ".0")
	return s + " " + string("KMGTPE"[exp]) + "iB"
}

// Errors returned by the project repositories.
var (
	ErrDuplicateProject    = errors.New("a project with this name already exists")
	ErrDuplicateRepository = errors.New("a repository with this name already exists")
	ErrDuplicatePath       = errors.New("a file or directory with this path already exists")
	// ErrDuplicateVersion is returned when a file version number is taken.
	ErrDuplicateVersion = errors.New("this file version already exists")
	// ErrOwnerHasProjects is returned when deleting an organization that
	// still owns projects.
	ErrOwnerHasProjects = errors.New("the owner still has projects")
)
