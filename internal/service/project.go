package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// ErrArchived is returned for changes to an archived project or
// repository, which are read-only until unarchived.
var ErrArchived = errors.New("archived projects and repositories are read-only")

// ProjectStore is the project, membership, activity, repository and file
// metadata persistence the ProjectService needs.
type ProjectStore interface {
	CreateProject(ctx context.Context, p *models.Project) error
	GetProject(ctx context.Context, owner, name string) (*models.Project, error)
	GetProjectByID(ctx context.Context, id int64) (*models.Project, error)
	LockProject(ctx context.Context, id int64) error
	UpdateProject(ctx context.Context, p *models.Project) error
	SetProjectArchived(ctx context.Context, id int64, at *time.Time) error
	DeleteProject(ctx context.Context, id int64) error
	ListProjectsForUser(ctx context.Context, userID int64) ([]models.Project, error)
	ListProjectsByOrg(ctx context.Context, orgID int64) ([]models.Project, error)
	StorageKeysForProject(ctx context.Context, projectID int64) ([]string, error)

	GetOwner(ctx context.Context, name string) (models.ProjectOwner, error)
	GetOrgRole(ctx context.Context, orgID, userID int64) (models.OrgRole, error)
	ListMembershipsForUser(ctx context.Context, userID int64) ([]models.Membership, error)

	AddProjectMember(ctx context.Context, m *models.ProjectMember) error
	GetProjectMember(ctx context.Context, projectID, userID int64) (*models.ProjectMember, error)
	ListProjectMembers(ctx context.Context, projectID int64) ([]models.ProjectMember, error)
	UpdateProjectMemberRole(ctx context.Context, projectID, userID int64, role models.ProjectRole) error
	RemoveProjectMember(ctx context.Context, projectID, userID int64) error

	AddActivity(ctx context.Context, a *models.Activity) error
	ListActivity(ctx context.Context, projectID int64, limit, offset int) ([]models.Activity, error)
	CountActivity(ctx context.Context, projectID int64) (int, error)

	CreateRepository(ctx context.Context, r *models.Repository) error
	GetRepository(ctx context.Context, projectID int64, name string) (*models.Repository, error)
	LockRepository(ctx context.Context, id int64) error
	ListRepositories(ctx context.Context, projectID int64) ([]models.Repository, error)
	UpdateRepository(ctx context.Context, r *models.Repository) error
	SetRepositoryArchived(ctx context.Context, id int64, at *time.Time) error
	DeleteRepository(ctx context.Context, id int64) error
	StorageKeysForRepository(ctx context.Context, repoID int64) ([]string, error)
	StorageKeysUnder(ctx context.Context, repoID int64, dirPath string) ([]string, error)

	CreateDirectory(ctx context.Context, d *models.RepoDirectory) error
	GetDirectory(ctx context.Context, repoID int64, path string) (*models.RepoDirectory, error)
	ListDirectories(ctx context.Context, repoID int64, parentID *int64) ([]models.RepoDirectory, error)
	ListAllDirectories(ctx context.Context, repoID int64) ([]models.RepoDirectory, error)
	DeleteDirectory(ctx context.Context, id int64) error

	CreateFile(ctx context.Context, f *models.RepoFile) error
	UpdateFileContent(ctx context.Context, f *models.RepoFile) error
	GetFile(ctx context.Context, repoID int64, path string) (*models.RepoFile, error)
	ListFiles(ctx context.Context, repoID int64, dirID *int64) ([]models.RepoFile, error)
	ListAllFiles(ctx context.Context, repoID int64) ([]models.RepoFile, error)
	DeleteFile(ctx context.Context, id int64) error
	StorageKeysForFile(ctx context.Context, fileID int64) ([]string, error)

	CreateFileVersion(ctx context.Context, v *models.FileVersion) error
	GetFileVersion(ctx context.Context, fileID int64, version int) (*models.FileVersion, error)
	ListFileVersions(ctx context.Context, fileID int64) ([]models.FileVersion, error)
}

// ProjectTxFunc runs fn inside a database transaction, passing a store
// bound to that transaction. The transaction commits when fn returns nil.
type ProjectTxFunc func(ctx context.Context, fn func(ProjectStore) error) error

// ProjectConfig configures the ProjectService.
type ProjectConfig struct {
	// MaxFileSize is the largest file that can be uploaded.
	MaxFileSize int64
	// MaxFilesPerUpload is how many files one upload may contain.
	MaxFilesPerUpload int
}

// ProjectService implements projects, project members, activity history
// and repositories with their files. Every method resolves the acting
// user's effective project role first and checks it against package
// authz. A userID of 0 means an anonymous visitor, who can only view
// public projects and repositories.
type ProjectService struct {
	store  ProjectStore
	inTx   ProjectTxFunc
	users  OrgUserStore
	files  FileStore
	cfg    ProjectConfig
	now    func() time.Time
	logger *slog.Logger
}

func NewProjectService(store ProjectStore, inTx ProjectTxFunc, users OrgUserStore, files FileStore,
	cfg ProjectConfig, logger *slog.Logger, opts ...Option) *ProjectService {
	o := applyOptions(opts)
	return &ProjectService{store: store, inTx: inTx, users: users, files: files, cfg: cfg, now: o.now, logger: logger}
}

// Limits reports the upload limits, for display.
func (s *ProjectService) Limits() ProjectConfig { return s.cfg }

// ProjectAccess is a project together with the acting user's effective
// role in it ("" for visitors of a public project).
type ProjectAccess struct {
	Project *models.Project
	Role    models.ProjectRole
	UserID  int64
}

// Can reports whether the user holds permission p. Templates use it to
// decide what to display; the service enforces the same checks.
func (a *ProjectAccess) Can(p authz.ProjectPermission) bool { return authz.CanProject(a.Role, p) }

// IsMember reports whether the user has any role in the project.
func (a *ProjectAccess) IsMember() bool { return a.Role != "" }

// roleIn computes userID's effective role in p.
func roleIn(ctx context.Context, store ProjectStore, p *models.Project, userID int64) (models.ProjectRole, error) {
	if userID == 0 {
		return "", nil
	}
	var orgRole models.OrgRole
	if p.OwnerOrgID != nil {
		r, err := store.GetOrgRole(ctx, *p.OwnerOrgID, userID)
		if err != nil {
			return "", err
		}
		orgRole = r
	}
	var explicit models.ProjectRole
	m, err := store.GetProjectMember(ctx, p.ID, userID)
	switch {
	case err == nil:
		explicit = m.Role
	case !errors.Is(err, models.ErrNotFound):
		return "", err
	}
	return authz.ProjectRoleFor(p, userID, orgRole, explicit), nil
}

// projectAccess resolves owner/name and the user's role. Projects the user
// may not see are reported as models.ErrNotFound, so private projects are
// not revealed.
func projectAccess(ctx context.Context, store ProjectStore, userID int64, owner, name string) (*ProjectAccess, error) {
	p, err := store.GetProject(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	role, err := roleIn(ctx, store, p, userID)
	if err != nil {
		return nil, err
	}
	if !authz.CanViewProject(role, p) {
		return nil, models.ErrNotFound
	}
	return &ProjectAccess{Project: p, Role: role, UserID: userID}, nil
}

// requireProject turns an access lookup into a permission check.
func requireProject(a *ProjectAccess, err error) func(authz.ProjectPermission) (*ProjectAccess, error) {
	return func(p authz.ProjectPermission) (*ProjectAccess, error) {
		if err != nil {
			return nil, err
		}
		if !a.Can(p) {
			return nil, ErrForbidden
		}
		return a, nil
	}
}

// lockedProject is projectAccess inside a transaction: it locks the
// project row and re-reads the project and the user's role, so checks see
// current data.
func lockedProject(ctx context.Context, tx ProjectStore, userID int64, owner, name string, p authz.ProjectPermission) (*ProjectAccess, error) {
	pr, err := tx.GetProject(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if err := tx.LockProject(ctx, pr.ID); err != nil {
		return nil, err
	}
	return requireProject(projectAccess(ctx, tx, userID, owner, name))(p)
}

// writable additionally refuses changes to archived projects.
func writable(a *ProjectAccess, err error) (*ProjectAccess, error) {
	if err != nil {
		return nil, err
	}
	if a.Project.IsArchived() {
		return nil, ErrArchived
	}
	return a, nil
}

func (s *ProjectService) record(ctx context.Context, tx ProjectStore, projectID, actorID int64, action, target string) error {
	a := &models.Activity{ProjectID: projectID, Action: action, Target: truncate(target, 1100), CreatedAt: s.now()}
	if actorID != 0 {
		a.ActorID = &actorID
	}
	return tx.AddActivity(ctx, a)
}

// deleteFiles removes stored contents that the database no longer refers
// to. Failures are logged; the orphan cleanup job retries later.
func (s *ProjectService) deleteFiles(ctx context.Context, keys []string) {
	for _, k := range keys {
		if err := s.files.Delete(k); err != nil {
			s.logger.WarnContext(ctx, "could not delete stored file", "key", k, "err", err)
		}
	}
}

// --- projects ---

// OwnerChoices lists the owners userID may create projects for: their own
// account and organizations where their role allows it.
func (s *ProjectService) OwnerChoices(ctx context.Context, u *models.User) ([]models.ProjectOwner, error) {
	out := []models.ProjectOwner{{UserID: u.ID, Name: u.Username}}
	ms, err := s.store.ListMembershipsForUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if authz.CanOrg(m.Role, authz.OrgCreateProject) {
			out = append(out, models.ProjectOwner{OrgID: m.Organization.ID, Name: m.Organization.Slug})
		}
	}
	return out, nil
}

// ProjectInput is the project form. Owner and Name are only used on
// create; a project keeps its URL afterwards.
type ProjectInput struct {
	Owner       string
	Name        string
	Description string
	Visibility  models.Visibility
}

func (in *ProjectInput) normalize() {
	in.Owner = strings.TrimPrefix(strings.TrimSpace(in.Owner), "@")
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n"))
}

func validateDescription(v *validation.Validator, d string) {
	v.Check(validation.LengthBetween(d, 0, 1000), "description", "Description must be at most 1000 characters.")
	v.Check(!strings.ContainsFunc(d, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }),
		"description", "Description must not contain control characters.")
}

// CreateProject validates in and creates a project owned by userID or by
// one of their organizations.
func (s *ProjectService) CreateProject(ctx context.Context, userID int64, in ProjectInput) (*models.Project, error) {
	in.normalize()
	v := validation.New()
	v.Check(in.Owner != "", "owner", "Choose an owner.")
	if p := validation.ProjectNameProblem(in.Name); p != "" {
		v.Add("name", p)
	}
	validateDescription(v, in.Description)
	v.Check(in.Visibility.Valid(), "visibility", "Choose public or private.")
	if !v.Valid() {
		return nil, &ValidationError{Fields: v.Errors}
	}

	owner, err := s.store.GetOwner(ctx, in.Owner)
	if errors.Is(err, models.ErrNotFound) {
		return nil, fieldError("owner", "Choose an owner.")
	}
	if err != nil {
		return nil, err
	}
	p := &models.Project{Name: in.Name, Description: in.Description, Visibility: in.Visibility, CreatedBy: &userID, OwnerName: owner.Name}
	if owner.IsOrg() {
		role, err := s.store.GetOrgRole(ctx, owner.OrgID, userID)
		if err != nil {
			return nil, err
		}
		if !authz.CanOrg(role, authz.OrgCreateProject) {
			return nil, fieldError("owner", "You cannot create projects for this organization.")
		}
		p.OwnerOrgID = &owner.OrgID
	} else {
		if owner.UserID != userID {
			return nil, fieldError("owner", "You can only create personal projects for yourself.")
		}
		p.OwnerUserID = &owner.UserID
	}

	err = s.inTx(ctx, func(tx ProjectStore) error {
		if err := tx.CreateProject(ctx, p); err != nil {
			return err
		}
		return s.record(ctx, tx, p.ID, userID, models.ActivityProjectCreated, p.Name)
	})
	if errors.Is(err, models.ErrDuplicateProject) {
		return nil, fieldError("name", "This owner already has a project with this name.")
	}
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "project created", "project_id", p.ID, "project", p.FullName(), "user_id", userID)
	return p, nil
}

// Get returns the project if userID may see it.
func (s *ProjectService) Get(ctx context.Context, userID int64, owner, name string) (*ProjectAccess, error) {
	return projectAccess(ctx, s.store, userID, owner, name)
}

// ListForUser returns the projects userID can work on.
func (s *ProjectService) ListForUser(ctx context.Context, userID int64) ([]models.Project, error) {
	return s.store.ListProjectsForUser(ctx, userID)
}

// OrgProjects lists an organization's projects for one of its members.
// Non-members get none: the organization pages are members-only.
func (s *ProjectService) OrgProjects(ctx context.Context, userID, orgID int64) ([]models.Project, error) {
	role, err := s.store.GetOrgRole(ctx, orgID, userID)
	if err != nil || role == "" {
		return nil, err
	}
	return s.store.ListProjectsByOrg(ctx, orgID)
}

// ProjectPage is the project overview.
type ProjectPage struct {
	Access *ProjectAccess
	// Repos are the repositories the user may see.
	Repos []models.Repository
}

// Overview returns the project and the repositories userID may see.
func (s *ProjectService) Overview(ctx context.Context, userID int64, owner, name string) (*ProjectPage, error) {
	a, err := projectAccess(ctx, s.store, userID, owner, name)
	if err != nil {
		return nil, err
	}
	repos, err := s.store.ListRepositories(ctx, a.Project.ID)
	if err != nil {
		return nil, err
	}
	page := &ProjectPage{Access: a}
	for i := range repos {
		if authz.CanViewRepo(a.Role, a.Project, &repos[i]) {
			page.Repos = append(page.Repos, repos[i])
		}
	}
	return page, nil
}

// UpdateProject saves the description and visibility. Project admins and
// owners only.
func (s *ProjectService) UpdateProject(ctx context.Context, userID int64, owner, name string, in ProjectInput) error {
	in.normalize()
	v := validation.New()
	validateDescription(v, in.Description)
	v.Check(in.Visibility.Valid(), "visibility", "Choose public or private.")
	if !v.Valid() {
		return &ValidationError{Fields: v.Errors}
	}
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := writable(lockedProject(ctx, tx, userID, owner, name, authz.ProjectEdit))
		if err != nil {
			return err
		}
		p := *a.Project
		target := ""
		if p.Visibility != in.Visibility {
			target = "visibility: " + string(in.Visibility)
		}
		p.Description, p.Visibility = in.Description, in.Visibility
		if err := tx.UpdateProject(ctx, &p); err != nil {
			return err
		}
		return s.record(ctx, tx, p.ID, userID, models.ActivityProjectUpdated, target)
	})
}

// SetProjectArchived archives or unarchives a project. An archived
// project and its repositories are read-only.
func (s *ProjectService) SetProjectArchived(ctx context.Context, userID int64, owner, name string, archived bool) error {
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedProject(ctx, tx, userID, owner, name, authz.ProjectEdit)
		if err != nil {
			return err
		}
		if a.Project.IsArchived() == archived {
			return nil
		}
		var at *time.Time
		action := models.ActivityProjectUnarchived
		if archived {
			now := s.now()
			at, action = &now, models.ActivityProjectArchived
		}
		if err := tx.SetProjectArchived(ctx, a.Project.ID, at); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, action, "")
	})
}

// DeleteProject removes the project, its repositories and their stored
// files. Project owners only; confirm must repeat the project name.
func (s *ProjectService) DeleteProject(ctx context.Context, userID int64, owner, name, confirm string) error {
	var keys []string
	var p *models.Project
	err := s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedProject(ctx, tx, userID, owner, name, authz.ProjectDelete)
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(confirm), a.Project.Name) {
			return fieldError("confirm", "Type the project name to confirm.")
		}
		p = a.Project
		if keys, err = tx.StorageKeysForProject(ctx, p.ID); err != nil {
			return err
		}
		return tx.DeleteProject(ctx, p.ID)
	})
	if err != nil {
		return err
	}
	s.deleteFiles(ctx, keys)
	s.logger.InfoContext(ctx, "project deleted", "project_id", p.ID, "project", p.FullName(), "user_id", userID, "files", len(keys))
	return nil
}

// --- members ---

// ProjectMembersPage lists a project's members.
type ProjectMembersPage struct {
	Access  *ProjectAccess
	Members []models.ProjectMember
}

// Members lists the explicit project members. Only people with a role in
// the project may see it, even when the project is public.
func (s *ProjectService) Members(ctx context.Context, userID int64, owner, name string) (*ProjectMembersPage, error) {
	a, err := requireProject(projectAccess(ctx, s.store, userID, owner, name))(authz.ProjectView)
	if err != nil {
		return nil, err
	}
	members, err := s.store.ListProjectMembers(ctx, a.Project.ID)
	if err != nil {
		return nil, err
	}
	return &ProjectMembersPage{Access: a, Members: members}, nil
}

// MemberInput is the add-member form. Username may start with "@".
type MemberInput struct {
	Username string
	Role     models.ProjectRole
}

// AddMember gives a registered user an explicit role. Members of an
// organization project must belong to the organization.
func (s *ProjectService) AddMember(ctx context.Context, userID int64, owner, name string, in MemberInput) error {
	in.Username = strings.TrimPrefix(strings.TrimSpace(in.Username), "@")
	if !in.Role.ValidMemberRole() {
		return fieldError("role", "Choose a valid role.")
	}
	if in.Username == "" {
		return fieldError("username", "Enter a username.")
	}
	target, err := s.users.GetByUsername(ctx, in.Username)
	if errors.Is(err, models.ErrNotFound) {
		return fieldError("username", "No registered user has that username.")
	}
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedProject(ctx, tx, userID, owner, name, authz.ProjectManageMembers)
		if err != nil {
			return err
		}
		p := a.Project
		if p.OwnerUserID != nil && *p.OwnerUserID == target.ID {
			return fieldError("username", "The project owner already has full access.")
		}
		if p.OwnerOrgID != nil {
			role, err := tx.GetOrgRole(ctx, *p.OwnerOrgID, target.ID)
			if err != nil {
				return err
			}
			if role == "" {
				return fieldError("username", "Only members of the organization can be added. Invite them to the organization first.")
			}
		}
		err = tx.AddProjectMember(ctx, &models.ProjectMember{ProjectID: p.ID, UserID: target.ID, Role: in.Role, AddedBy: &userID})
		if errors.Is(err, models.ErrDuplicateMember) {
			return fieldError("username", "This user is already a project member.")
		}
		if err != nil {
			return err
		}
		return s.record(ctx, tx, p.ID, userID, models.ActivityMemberAdded, fmt.Sprintf("@%s (%s)", target.Username, in.Role.Label()))
	})
}

// ChangeMemberRole changes an explicit project role.
func (s *ProjectService) ChangeMemberRole(ctx context.Context, userID int64, owner, name string, targetID int64, role models.ProjectRole) error {
	if !role.ValidMemberRole() {
		return fieldError("role", "Choose a valid role.")
	}
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedProject(ctx, tx, userID, owner, name, authz.ProjectManageMembers)
		if err != nil {
			return err
		}
		m, err := tx.GetProjectMember(ctx, a.Project.ID, targetID)
		if err != nil {
			return err
		}
		if m.Role == role {
			return nil
		}
		if err := tx.UpdateProjectMemberRole(ctx, a.Project.ID, targetID, role); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityMemberRoleChanged,
			fmt.Sprintf("@%s (%s → %s)", m.Username, m.Role.Label(), role.Label()))
	})
}

// RemoveMember removes an explicit project role. Members may always
// remove themselves; removing others needs the member management
// permission.
func (s *ProjectService) RemoveMember(ctx context.Context, userID int64, owner, name string, targetID int64) error {
	return s.inTx(ctx, func(tx ProjectStore) error {
		perm := authz.ProjectManageMembers
		if targetID == userID {
			perm = authz.ProjectView
		}
		a, err := lockedProject(ctx, tx, userID, owner, name, perm)
		if err != nil {
			return err
		}
		m, err := tx.GetProjectMember(ctx, a.Project.ID, targetID)
		if err != nil {
			return err
		}
		if err := tx.RemoveProjectMember(ctx, a.Project.ID, targetID); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityMemberRemoved, "@"+m.Username)
	})
}

// --- activity ---

// ActivityPageSize is the number of history entries per page.
const ActivityPageSize = 30

// ActivityPage is one page of a project's history.
type ActivityPage struct {
	Access     *ProjectAccess
	Entries    []models.Activity
	Page       int
	TotalPages int
}

// Activity returns a page of the project's history. Only people with a
// role in the project may see it, because entries name private
// repositories and files.
func (s *ProjectService) Activity(ctx context.Context, userID int64, owner, name string, page int) (*ActivityPage, error) {
	a, err := requireProject(projectAccess(ctx, s.store, userID, owner, name))(authz.ProjectView)
	if err != nil {
		return nil, err
	}
	total, err := s.store.CountActivity(ctx, a.Project.ID)
	if err != nil {
		return nil, err
	}
	pages := max(1, (total+ActivityPageSize-1)/ActivityPageSize)
	page = min(max(page, 1), pages)
	entries, err := s.store.ListActivity(ctx, a.Project.ID, ActivityPageSize, (page-1)*ActivityPageSize)
	if err != nil {
		return nil, err
	}
	return &ActivityPage{Access: a, Entries: entries, Page: page, TotalPages: pages}, nil
}
