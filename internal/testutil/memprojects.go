package testutil

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
)

// Projects returns the project store view. It shares users and
// organizations with the other views.
func (m *MemoryStore) Projects() *MemoryProjects { return &MemoryProjects{m: m} }

// ProjectTx returns a transaction runner for the in-memory project store.
// Transactions are serialized but, unlike PostgreSQL, not rolled back on
// error.
func (m *MemoryStore) ProjectTx() service.ProjectTxFunc {
	return func(_ context.Context, fn func(service.ProjectStore) error) error {
		m.txMu.Lock()
		defer m.txMu.Unlock()
		return fn(m.Projects())
	}
}

// MemoryProjects implements service.ProjectStore in memory, mirroring the
// database's uniqueness rules and cascading deletes.
type MemoryProjects struct{ m *MemoryStore }

func (s *MemoryProjects) lock() func() {
	s.m.mu.Lock()
	return s.m.mu.Unlock
}

// ownerName returns the name of a project's owner. Callers hold the lock.
func (s *MemoryProjects) ownerName(p *models.Project) string {
	if p.OwnerUserID != nil {
		if u, ok := s.m.users[*p.OwnerUserID]; ok {
			return u.Username
		}
	}
	if p.OwnerOrgID != nil {
		if o, ok := s.m.orgs[*p.OwnerOrgID]; ok {
			return o.Slug
		}
	}
	return ""
}

func (s *MemoryProjects) copyProject(p *models.Project) models.Project {
	cp := *p
	cp.OwnerName = s.ownerName(p)
	return cp
}

func sameOwner(a, b *models.Project) bool {
	eq := func(x, y *int64) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	return eq(a.OwnerUserID, b.OwnerUserID) && eq(a.OwnerOrgID, b.OwnerOrgID)
}

func (s *MemoryProjects) CreateProject(_ context.Context, p *models.Project) error {
	defer s.lock()()
	if (p.OwnerUserID == nil) == (p.OwnerOrgID == nil) {
		return errors.New("check violation: projects_owner_check")
	}
	for _, e := range s.m.projects {
		if sameOwner(e, p) && strings.EqualFold(e.Name, p.Name) {
			return models.ErrDuplicateProject
		}
	}
	p.ID = s.m.id()
	p.CreatedAt = time.Now()
	p.UpdatedAt = p.CreatedAt
	cp := *p
	s.m.projects[p.ID] = &cp
	return nil
}

func (s *MemoryProjects) findProject(match func(*models.Project) bool) (*models.Project, error) {
	defer s.lock()()
	for _, p := range s.m.projects {
		if match(p) {
			cp := s.copyProject(p)
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryProjects) GetProject(_ context.Context, owner, name string) (*models.Project, error) {
	return s.findProject(func(p *models.Project) bool {
		return strings.EqualFold(p.Name, name) && strings.EqualFold(s.ownerName(p), owner)
	})
}

func (s *MemoryProjects) GetProjectByID(_ context.Context, id int64) (*models.Project, error) {
	return s.findProject(func(p *models.Project) bool { return p.ID == id })
}

func (s *MemoryProjects) LockProject(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.projects[id]; !ok {
		return models.ErrNotFound
	}
	return nil
}

func (s *MemoryProjects) updateProject(id int64, fn func(*models.Project)) error {
	defer s.lock()()
	p, ok := s.m.projects[id]
	if !ok {
		return models.ErrNotFound
	}
	fn(p)
	p.UpdatedAt = time.Now()
	return nil
}

func (s *MemoryProjects) UpdateProject(_ context.Context, p *models.Project) error {
	return s.updateProject(p.ID, func(e *models.Project) { e.Description, e.Visibility = p.Description, p.Visibility })
}

func (s *MemoryProjects) SetProjectArchived(_ context.Context, id int64, at *time.Time) error {
	return s.updateProject(id, func(e *models.Project) { e.ArchivedAt = at })
}

func (s *MemoryProjects) DeleteProject(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.projects[id]; !ok {
		return models.ErrNotFound
	}
	delete(s.m.projects, id)
	for k := range s.m.projectMembers {
		if k.org == id {
			delete(s.m.projectMembers, k)
		}
	}
	kept := s.m.activity[:0]
	for _, a := range s.m.activity {
		if a.ProjectID != id {
			kept = append(kept, a)
		}
	}
	s.m.activity = kept
	for rid, r := range s.m.repos {
		if r.ProjectID == id {
			s.deleteRepoLocked(rid)
		}
	}
	return nil
}

func (s *MemoryProjects) listProjects(match func(*models.Project) bool, less func(a, b *models.Project) bool) []models.Project {
	defer s.lock()()
	var out []models.Project
	for _, p := range s.m.projects {
		if match(p) {
			out = append(out, s.copyProject(p))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ai, aj := out[i].IsArchived(), out[j].IsArchived(); ai != aj {
			return aj
		}
		return less(&out[i], &out[j])
	})
	return out
}

func (s *MemoryProjects) ListProjectsForUser(_ context.Context, userID int64) ([]models.Project, error) {
	return s.listProjects(func(p *models.Project) bool {
		if p.OwnerUserID != nil && *p.OwnerUserID == userID {
			return true
		}
		if p.OwnerOrgID != nil {
			if _, ok := s.m.members[memberKey{*p.OwnerOrgID, userID}]; ok {
				return true
			}
		}
		_, ok := s.m.projectMembers[memberKey{p.ID, userID}]
		return ok
	}, func(a, b *models.Project) bool {
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.ID > b.ID
	}), nil
}

func (s *MemoryProjects) ListProjectsByOrg(_ context.Context, orgID int64) ([]models.Project, error) {
	return s.listProjects(func(p *models.Project) bool { return p.OwnerOrgID != nil && *p.OwnerOrgID == orgID },
		func(a, b *models.Project) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) }), nil
}

func (s *MemoryProjects) StorageKeysForProject(_ context.Context, projectID int64) ([]string, error) {
	defer s.lock()()
	return s.keysLocked(func(f *models.RepoFile) bool {
		r, ok := s.m.repos[f.RepositoryID]
		return ok && r.ProjectID == projectID
	}), nil
}

// keysLocked returns the distinct storage keys of the matching files and
// of all their versions. Callers hold the lock.
func (s *MemoryProjects) keysLocked(match func(*models.RepoFile) bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for id, f := range s.m.files {
		if match(f) {
			add(f.StorageKey)
			for _, v := range s.m.versions[id] {
				add(v.StorageKey)
			}
		}
	}
	return out
}

// deleteFileLocked removes a file with its versions. Callers hold the lock.
func (s *MemoryProjects) deleteFileLocked(id int64) {
	delete(s.m.files, id)
	delete(s.m.versions, id)
}

func (s *MemoryProjects) GetOwner(_ context.Context, name string) (models.ProjectOwner, error) {
	defer s.lock()()
	for _, u := range s.m.users {
		if strings.EqualFold(u.Username, name) {
			return models.ProjectOwner{UserID: u.ID, Name: u.Username}, nil
		}
	}
	for _, o := range s.m.orgs {
		if strings.EqualFold(o.Slug, name) {
			return models.ProjectOwner{OrgID: o.ID, Name: o.Slug}, nil
		}
	}
	return models.ProjectOwner{}, models.ErrNotFound
}

func (s *MemoryProjects) GetOrgRole(_ context.Context, orgID, userID int64) (models.OrgRole, error) {
	defer s.lock()()
	if m, ok := s.m.members[memberKey{orgID, userID}]; ok {
		return m.Role, nil
	}
	return "", nil
}

func (s *MemoryProjects) ListMembershipsForUser(ctx context.Context, userID int64) ([]models.Membership, error) {
	return s.m.Orgs().ListMembershipsForUser(ctx, userID)
}

// --- members ---

func (s *MemoryProjects) AddProjectMember(_ context.Context, pm *models.ProjectMember) error {
	defer s.lock()()
	if !pm.Role.ValidMemberRole() {
		return errors.New("check violation: project_members_role_check")
	}
	k := memberKey{pm.ProjectID, pm.UserID}
	if _, ok := s.m.projectMembers[k]; ok {
		return models.ErrDuplicateMember
	}
	pm.CreatedAt = time.Now()
	pm.UpdatedAt = pm.CreatedAt
	cp := *pm
	s.m.projectMembers[k] = &cp
	return nil
}

func (s *MemoryProjects) withUser(pm *models.ProjectMember) models.ProjectMember {
	cp := *pm
	if u, ok := s.m.users[pm.UserID]; ok {
		cp.Username, cp.FullName = u.Username, u.FullName
	}
	return cp
}

func (s *MemoryProjects) GetProjectMember(_ context.Context, projectID, userID int64) (*models.ProjectMember, error) {
	defer s.lock()()
	pm, ok := s.m.projectMembers[memberKey{projectID, userID}]
	if !ok {
		return nil, models.ErrNotFound
	}
	cp := s.withUser(pm)
	return &cp, nil
}

func (s *MemoryProjects) ListProjectMembers(_ context.Context, projectID int64) ([]models.ProjectMember, error) {
	defer s.lock()()
	var out []models.ProjectMember
	for k, pm := range s.m.projectMembers {
		if k.org == projectID {
			out = append(out, s.withUser(pm))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := out[i].Role.Rank(), out[j].Role.Rank(); ri != rj {
			return ri > rj
		}
		return strings.ToLower(out[i].Username) < strings.ToLower(out[j].Username)
	})
	return out, nil
}

func (s *MemoryProjects) UpdateProjectMemberRole(_ context.Context, projectID, userID int64, role models.ProjectRole) error {
	defer s.lock()()
	pm, ok := s.m.projectMembers[memberKey{projectID, userID}]
	if !ok {
		return models.ErrNotFound
	}
	pm.Role, pm.UpdatedAt = role, time.Now()
	return nil
}

func (s *MemoryProjects) RemoveProjectMember(_ context.Context, projectID, userID int64) error {
	defer s.lock()()
	k := memberKey{projectID, userID}
	if _, ok := s.m.projectMembers[k]; !ok {
		return models.ErrNotFound
	}
	delete(s.m.projectMembers, k)
	return nil
}

// --- activity ---

func (s *MemoryProjects) AddActivity(_ context.Context, a *models.Activity) error {
	defer s.lock()()
	a.ID = s.m.id()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	cp := *a
	s.m.activity = append(s.m.activity, &cp)
	return nil
}

func (s *MemoryProjects) projectActivity(projectID int64) []models.Activity {
	var out []models.Activity
	for _, a := range s.m.activity {
		if a.ProjectID == projectID {
			cp := *a
			if a.ActorID != nil {
				if u, ok := s.m.users[*a.ActorID]; ok {
					cp.ActorName = u.Username
				}
			}
			out = append(out, cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (s *MemoryProjects) ListActivity(_ context.Context, projectID int64, limit, offset int) ([]models.Activity, error) {
	defer s.lock()()
	all := s.projectActivity(projectID)
	if offset >= len(all) {
		return nil, nil
	}
	return all[offset:min(offset+limit, len(all))], nil
}

func (s *MemoryProjects) CountActivity(_ context.Context, projectID int64) (int, error) {
	defer s.lock()()
	return len(s.projectActivity(projectID)), nil
}

// Activity returns every recorded activity entry of a project, newest
// first. Tests use it to check what was logged.
func (s *MemoryProjects) Activity(projectID int64) []models.Activity {
	defer s.lock()()
	return s.projectActivity(projectID)
}

// --- repositories ---

func (s *MemoryProjects) CreateRepository(_ context.Context, r *models.Repository) error {
	defer s.lock()()
	if _, ok := s.m.projects[r.ProjectID]; !ok {
		return errors.New("foreign key violation: project")
	}
	for _, e := range s.m.repos {
		if e.ProjectID == r.ProjectID && strings.EqualFold(e.Name, r.Name) {
			return models.ErrDuplicateRepository
		}
	}
	r.ID = s.m.id()
	r.CreatedAt = time.Now()
	r.UpdatedAt = r.CreatedAt
	cp := *r
	s.m.repos[r.ID] = &cp
	return nil
}

func (s *MemoryProjects) GetRepository(_ context.Context, projectID int64, name string) (*models.Repository, error) {
	defer s.lock()()
	for _, r := range s.m.repos {
		if r.ProjectID == projectID && strings.EqualFold(r.Name, name) {
			cp := *r
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryProjects) LockRepository(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.repos[id]; !ok {
		return models.ErrNotFound
	}
	return nil
}

func (s *MemoryProjects) ListRepositories(_ context.Context, projectID int64) ([]models.Repository, error) {
	defer s.lock()()
	var out []models.Repository
	for _, r := range s.m.repos {
		if r.ProjectID == projectID {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ai, aj := out[i].IsArchived(), out[j].IsArchived(); ai != aj {
			return aj
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (s *MemoryProjects) updateRepo(id int64, fn func(*models.Repository)) error {
	defer s.lock()()
	r, ok := s.m.repos[id]
	if !ok {
		return models.ErrNotFound
	}
	fn(r)
	r.UpdatedAt = time.Now()
	return nil
}

func (s *MemoryProjects) UpdateRepository(_ context.Context, r *models.Repository) error {
	return s.updateRepo(r.ID, func(e *models.Repository) { e.Description, e.Visibility = r.Description, r.Visibility })
}

func (s *MemoryProjects) SetRepositoryArchived(_ context.Context, id int64, at *time.Time) error {
	return s.updateRepo(id, func(e *models.Repository) { e.ArchivedAt = at })
}

// deleteRepoLocked removes a repository with its directories and files.
// Callers hold the lock.
func (s *MemoryProjects) deleteRepoLocked(id int64) {
	delete(s.m.repos, id)
	for did, d := range s.m.dirs {
		if d.RepositoryID == id {
			delete(s.m.dirs, did)
		}
	}
	for fid, f := range s.m.files {
		if f.RepositoryID == id {
			s.deleteFileLocked(fid)
		}
	}
}

func (s *MemoryProjects) DeleteRepository(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.repos[id]; !ok {
		return models.ErrNotFound
	}
	s.deleteRepoLocked(id)
	return nil
}

func (s *MemoryProjects) StorageKeysForRepository(_ context.Context, repoID int64) ([]string, error) {
	defer s.lock()()
	return s.keysLocked(func(f *models.RepoFile) bool { return f.RepositoryID == repoID }), nil
}

func (s *MemoryProjects) StorageKeysUnder(_ context.Context, repoID int64, dirPath string) ([]string, error) {
	defer s.lock()()
	return s.keysLocked(func(f *models.RepoFile) bool {
		return f.RepositoryID == repoID && strings.HasPrefix(f.Path, dirPath+"/")
	}), nil
}

// --- directories ---

func (s *MemoryProjects) pathTaken(repoID int64, p string, files bool) bool {
	if files {
		for _, f := range s.m.files {
			if f.RepositoryID == repoID && strings.EqualFold(f.Path, p) {
				return true
			}
		}
		return false
	}
	for _, d := range s.m.dirs {
		if d.RepositoryID == repoID && strings.EqualFold(d.Path, p) {
			return true
		}
	}
	return false
}

func (s *MemoryProjects) CreateDirectory(_ context.Context, d *models.RepoDirectory) error {
	defer s.lock()()
	if d.Path == "" || strings.HasPrefix(d.Path, "/") || strings.Contains(d.Name, "/") {
		return errors.New("check violation: repository_directories_path_check")
	}
	if s.pathTaken(d.RepositoryID, d.Path, false) {
		return models.ErrDuplicatePath
	}
	d.ID = s.m.id()
	d.CreatedAt = time.Now()
	d.UpdatedAt = d.CreatedAt
	cp := *d
	s.m.dirs[d.ID] = &cp
	return nil
}

func (s *MemoryProjects) GetDirectory(_ context.Context, repoID int64, p string) (*models.RepoDirectory, error) {
	defer s.lock()()
	for _, d := range s.m.dirs {
		if d.RepositoryID == repoID && strings.EqualFold(d.Path, p) {
			cp := *d
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func sameParent(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (s *MemoryProjects) listDirs(match func(*models.RepoDirectory) bool, less func(a, b *models.RepoDirectory) bool) []models.RepoDirectory {
	defer s.lock()()
	var out []models.RepoDirectory
	for _, d := range s.m.dirs {
		if match(d) {
			out = append(out, *d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return less(&out[i], &out[j]) })
	return out
}

func (s *MemoryProjects) ListDirectories(_ context.Context, repoID int64, parentID *int64) ([]models.RepoDirectory, error) {
	return s.listDirs(func(d *models.RepoDirectory) bool {
		return d.RepositoryID == repoID && sameParent(d.ParentID, parentID)
	},
		func(a, b *models.RepoDirectory) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) }), nil
}

func (s *MemoryProjects) ListAllDirectories(_ context.Context, repoID int64) ([]models.RepoDirectory, error) {
	return s.listDirs(func(d *models.RepoDirectory) bool { return d.RepositoryID == repoID },
		func(a, b *models.RepoDirectory) bool { return a.Path < b.Path }), nil
}

func (s *MemoryProjects) DeleteDirectory(_ context.Context, id int64) error {
	defer s.lock()()
	d, ok := s.m.dirs[id]
	if !ok {
		return models.ErrNotFound
	}
	prefix := d.Path + "/"
	for did, e := range s.m.dirs {
		if e.RepositoryID == d.RepositoryID && (did == id || strings.HasPrefix(e.Path, prefix)) {
			delete(s.m.dirs, did)
		}
	}
	for fid, f := range s.m.files {
		if f.RepositoryID == d.RepositoryID && strings.HasPrefix(f.Path, prefix) {
			s.deleteFileLocked(fid)
		}
	}
	return nil
}

// --- files ---

func (s *MemoryProjects) withUploader(f *models.RepoFile) models.RepoFile {
	cp := *f
	cp.UpdatedByName = ""
	if f.UpdatedBy != nil {
		if u, ok := s.m.users[*f.UpdatedBy]; ok {
			cp.UpdatedByName = u.Username
		}
	}
	return cp
}

func (s *MemoryProjects) CreateFile(_ context.Context, f *models.RepoFile) error {
	defer s.lock()()
	if s.pathTaken(f.RepositoryID, f.Path, true) {
		return models.ErrDuplicatePath
	}
	f.ID = s.m.id()
	f.CreatedAt = time.Now()
	f.UpdatedAt = f.CreatedAt
	f.UpdatedBy = f.CreatedBy
	f.Version = 1
	cp := *f
	s.m.files[f.ID] = &cp
	return nil
}

func (s *MemoryProjects) UpdateFileContent(_ context.Context, f *models.RepoFile) error {
	defer s.lock()()
	e, ok := s.m.files[f.ID]
	if !ok {
		return models.ErrNotFound
	}
	e.StorageKey, e.Size, e.ContentType, e.IsText, e.SHA256, e.UpdatedBy = f.StorageKey, f.Size, f.ContentType, f.IsText, f.SHA256, f.UpdatedBy
	e.Version = f.Version
	e.UpdatedAt = time.Now()
	return nil
}

func (s *MemoryProjects) GetFile(_ context.Context, repoID int64, p string) (*models.RepoFile, error) {
	defer s.lock()()
	for _, f := range s.m.files {
		if f.RepositoryID == repoID && strings.EqualFold(f.Path, p) {
			cp := s.withUploader(f)
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryProjects) listFiles(match func(*models.RepoFile) bool, less func(a, b *models.RepoFile) bool) []models.RepoFile {
	defer s.lock()()
	var out []models.RepoFile
	for _, f := range s.m.files {
		if match(f) {
			out = append(out, s.withUploader(f))
		}
	}
	sort.Slice(out, func(i, j int) bool { return less(&out[i], &out[j]) })
	return out
}

func (s *MemoryProjects) ListFiles(_ context.Context, repoID int64, dirID *int64) ([]models.RepoFile, error) {
	return s.listFiles(func(f *models.RepoFile) bool { return f.RepositoryID == repoID && sameParent(f.DirectoryID, dirID) },
		func(a, b *models.RepoFile) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) }), nil
}

func (s *MemoryProjects) ListAllFiles(_ context.Context, repoID int64) ([]models.RepoFile, error) {
	return s.listFiles(func(f *models.RepoFile) bool { return f.RepositoryID == repoID },
		func(a, b *models.RepoFile) bool { return a.Path < b.Path }), nil
}

func (s *MemoryProjects) DeleteFile(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.files[id]; !ok {
		return models.ErrNotFound
	}
	s.deleteFileLocked(id)
	return nil
}

// --- file versions ---

func (s *MemoryProjects) withAuthor(v *models.FileVersion) models.FileVersion {
	cp := *v
	cp.AuthorName = ""
	if v.AuthorID != nil {
		if u, ok := s.m.users[*v.AuthorID]; ok {
			cp.AuthorName = u.Username
		}
	}
	return cp
}

func (s *MemoryProjects) CreateFileVersion(_ context.Context, v *models.FileVersion) error {
	defer s.lock()()
	if _, ok := s.m.files[v.FileID]; !ok {
		return errors.New("foreign key violation: file_versions_file_id_fkey")
	}
	if v.Version < 1 || len([]rune(v.Message)) > models.MaxVersionMessage {
		return errors.New("check violation: file_versions")
	}
	for _, e := range s.m.versions[v.FileID] {
		if e.Version == v.Version {
			return models.ErrDuplicateVersion
		}
	}
	v.ID = s.m.id()
	v.CreatedAt = time.Now()
	cp := *v
	s.m.versions[v.FileID] = append(s.m.versions[v.FileID], &cp)
	return nil
}

func (s *MemoryProjects) GetFileVersion(_ context.Context, fileID int64, version int) (*models.FileVersion, error) {
	defer s.lock()()
	for _, v := range s.m.versions[fileID] {
		if v.Version == version {
			cp := s.withAuthor(v)
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryProjects) ListFileVersions(_ context.Context, fileID int64) ([]models.FileVersion, error) {
	defer s.lock()()
	var out []models.FileVersion
	for _, v := range s.m.versions[fileID] {
		out = append(out, s.withAuthor(v))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

func (s *MemoryProjects) StorageKeysForFile(_ context.Context, fileID int64) ([]string, error) {
	defer s.lock()()
	return s.keysLocked(func(f *models.RepoFile) bool { return f.ID == fileID }), nil
}

// ReferencedStorageKeys reports which keys files or file versions still
// use, like the PostgreSQL repository (organization logos excluded).
func (s *MemoryProjects) ReferencedStorageKeys(_ context.Context, keys []string) (map[string]bool, error) {
	defer s.lock()()
	used := map[string]bool{}
	for _, k := range s.keysLocked(func(*models.RepoFile) bool { return true }) {
		used[k] = true
	}
	out := map[string]bool{}
	for _, k := range keys {
		if used[k] {
			out[k] = true
		}
	}
	return out, nil
}
