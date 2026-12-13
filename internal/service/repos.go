package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// MaxDisplayBytes is the largest text file shown inline; larger files can
// only be downloaded.
const MaxDisplayBytes = 1 << 20

// RepoAccess is a repository together with the acting user's access to
// its project.
type RepoAccess struct {
	*ProjectAccess
	Repo *models.Repository
}

// ReadOnly reports whether the repository or its project is archived.
func (a *RepoAccess) ReadOnly() bool { return a.Project.IsArchived() || a.Repo.IsArchived() }

// CanWrite reports whether the user may change the repository's files.
func (a *RepoAccess) CanWrite() bool { return a.Can(authz.RepoWrite) && !a.ReadOnly() }

// CanManage reports whether the user may change the repository's settings.
func (a *RepoAccess) CanManage() bool { return a.Can(authz.RepoManage) && !a.Project.IsArchived() }

// IsPublic reports whether anyone may see the repository.
func (a *RepoAccess) IsPublic() bool {
	return a.Project.IsPublic() && a.Repo.Visibility == models.VisibilityPublic
}

// repoAccess resolves a repository the user may see. Repositories hidden
// from the user are reported as models.ErrNotFound.
func repoAccess(ctx context.Context, store ProjectStore, userID int64, owner, project, repo string) (*RepoAccess, error) {
	a, err := projectAccess(ctx, store, userID, owner, project)
	if err != nil {
		return nil, err
	}
	r, err := store.GetRepository(ctx, a.Project.ID, repo)
	if err != nil {
		return nil, err
	}
	if !authz.CanViewRepo(a.Role, a.Project, r) {
		return nil, models.ErrNotFound
	}
	return &RepoAccess{ProjectAccess: a, Repo: r}, nil
}

// lockedRepo resolves a repository inside a transaction, locks its row and
// checks permission p. Content changes (RepoWrite) also require that
// neither the repository nor its project is archived.
func lockedRepo(ctx context.Context, tx ProjectStore, userID int64, owner, project, repo string, p authz.ProjectPermission) (*RepoAccess, error) {
	a, err := repoAccess(ctx, tx, userID, owner, project, repo)
	if err != nil {
		return nil, err
	}
	if err := tx.LockRepository(ctx, a.Repo.ID); err != nil {
		return nil, err
	}
	if a.Repo, err = tx.GetRepository(ctx, a.Project.ID, repo); err != nil {
		return nil, err
	}
	if !a.Can(p) {
		return nil, ErrForbidden
	}
	if a.Project.IsArchived() || (p == authz.RepoWrite && a.Repo.IsArchived()) {
		return nil, ErrArchived
	}
	return a, nil
}

func repoTarget(r *models.Repository, p string) string {
	if p == "" {
		return r.Name
	}
	return r.Name + "/" + p
}

// --- repositories ---

// RepoInput is the repository form. Name is only used on create.
type RepoInput struct {
	Name        string
	Description string
	Visibility  models.Visibility
}

func (in *RepoInput) validate(v *validation.Validator, p *models.Project) {
	in.Description = strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n"))
	validateDescription(v, in.Description)
	v.Check(in.Visibility.Valid(), "visibility", "Choose public or private.")
	v.Check(in.Visibility != models.VisibilityPublic || p.IsPublic(), "visibility",
		"A repository can only be public when its project is public.")
}

// CreateRepo creates a repository in a project. Project admins and owners
// only.
func (s *ProjectService) CreateRepo(ctx context.Context, userID int64, owner, project string, in RepoInput) (*models.Repository, error) {
	a, err := writable(requireProject(projectAccess(ctx, s.store, userID, owner, project))(authz.RepoManage))
	if err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	v := validation.New()
	if p := validation.RepoNameProblem(in.Name); p != "" {
		v.Add("name", p)
	}
	in.validate(v, a.Project)
	if !v.Valid() {
		return nil, &ValidationError{Fields: v.Errors}
	}
	r := &models.Repository{Name: in.Name, Description: in.Description, Visibility: in.Visibility, CreatedBy: &userID}
	err = s.inTx(ctx, func(tx ProjectStore) error {
		a, err := writable(lockedProject(ctx, tx, userID, owner, project, authz.RepoManage))
		if err != nil {
			return err
		}
		r.ProjectID = a.Project.ID
		if err := tx.CreateRepository(ctx, r); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityRepoCreated, r.Name)
	})
	if errors.Is(err, models.ErrDuplicateRepository) {
		return nil, fieldError("name", "This project already has a repository with this name.")
	}
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "repository created", "repository_id", r.ID, "project_id", r.ProjectID, "user_id", userID)
	return r, nil
}

// Repo returns a repository if userID may see it.
func (s *ProjectService) Repo(ctx context.Context, userID int64, owner, project, repo string) (*RepoAccess, error) {
	return repoAccess(ctx, s.store, userID, owner, project, repo)
}

// UpdateRepo saves a repository's description and visibility.
func (s *ProjectService) UpdateRepo(ctx context.Context, userID int64, owner, project, repo string, in RepoInput) error {
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoManage)
		if err != nil {
			return err
		}
		if a.Repo.IsArchived() {
			return ErrArchived
		}
		v := validation.New()
		in.validate(v, a.Project)
		if !v.Valid() {
			return &ValidationError{Fields: v.Errors}
		}
		r := *a.Repo
		target := r.Name
		if r.Visibility != in.Visibility {
			target += " (visibility: " + string(in.Visibility) + ")"
		}
		r.Description, r.Visibility = in.Description, in.Visibility
		if err := tx.UpdateRepository(ctx, &r); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityRepoUpdated, target)
	})
}

// SetRepoArchived archives or unarchives a repository. An archived
// repository is read-only.
func (s *ProjectService) SetRepoArchived(ctx context.Context, userID int64, owner, project, repo string, archived bool) error {
	return s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoManage)
		if err != nil {
			return err
		}
		if a.Repo.IsArchived() == archived {
			return nil
		}
		var at *time.Time
		action := models.ActivityRepoUnarchived
		if archived {
			now := s.now()
			at, action = &now, models.ActivityRepoArchived
		}
		if err := tx.SetRepositoryArchived(ctx, a.Repo.ID, at); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, action, a.Repo.Name)
	})
}

// DeleteRepo removes a repository and its stored files. confirm must
// repeat the repository name.
func (s *ProjectService) DeleteRepo(ctx context.Context, userID int64, owner, project, repo, confirm string) error {
	var keys []string
	err := s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoManage)
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(confirm), a.Repo.Name) {
			return fieldError("confirm", "Type the repository name to confirm.")
		}
		if keys, err = tx.StorageKeysForRepository(ctx, a.Repo.ID); err != nil {
			return err
		}
		if err := tx.DeleteRepository(ctx, a.Repo.ID); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityRepoDeleted, a.Repo.Name)
	})
	if err != nil {
		return err
	}
	s.deleteFiles(ctx, keys)
	return nil
}

// --- browsing ---

// Crumb is one step of a breadcrumb trail inside a repository.
type Crumb struct {
	Name string
	Path string
}

// Breadcrumbs splits a repository path into its directories.
func Breadcrumbs(p string) []Crumb {
	if p == "" {
		return nil
	}
	var out []Crumb
	parts := strings.Split(p, "/")
	for i, name := range parts {
		out = append(out, Crumb{Name: name, Path: strings.Join(parts[:i+1], "/")})
	}
	return out
}

// TreePage is a directory listing.
type TreePage struct {
	Access *RepoAccess
	// Path is the directory's path ("" for the repository root).
	Path        string
	Crumbs      []Crumb
	Directories []models.RepoDirectory
	Files       []models.RepoFile
}

// resolveDir returns the directory at a clean path, or nil for the root.
func resolveDir(ctx context.Context, store ProjectStore, repoID int64, p string) (*models.RepoDirectory, error) {
	if p == "" {
		return nil, nil
	}
	return store.GetDirectory(ctx, repoID, p)
}

func cleanPathOrNotFound(p string) (string, error) {
	clean, problem := validation.CleanRepoPath(p)
	if problem != "" {
		return "", models.ErrNotFound
	}
	return clean, nil
}

// Tree lists a directory of a repository.
func (s *ProjectService) Tree(ctx context.Context, userID int64, owner, project, repo, dirPath string) (*TreePage, error) {
	a, err := repoAccess(ctx, s.store, userID, owner, project, repo)
	if err != nil {
		return nil, err
	}
	clean, err := cleanPathOrNotFound(dirPath)
	if err != nil {
		return nil, err
	}
	dir, err := resolveDir(ctx, s.store, a.Repo.ID, clean)
	if err != nil {
		return nil, err
	}
	page := &TreePage{Access: a}
	var dirID *int64
	if dir != nil {
		dirID, page.Path = &dir.ID, dir.Path
	}
	page.Crumbs = Breadcrumbs(page.Path)
	if page.Directories, err = s.store.ListDirectories(ctx, a.Repo.ID, dirID); err != nil {
		return nil, err
	}
	if page.Files, err = s.store.ListFiles(ctx, a.Repo.ID, dirID); err != nil {
		return nil, err
	}
	return page, nil
}

// BlobPage shows one file.
type BlobPage struct {
	Access *RepoAccess
	File   *models.RepoFile
	// Version is the earlier version being shown, or nil for the current
	// contents. File still describes the file as it is now.
	Version *models.FileVersion
	Crumbs  []Crumb
	// Content is the file's text when it is a text file of at most
	// MaxDisplayBytes. Templates escape it; it is never executed.
	Content  string
	TooLarge bool
}

// Lines counts the lines of the displayed content.
func (b *BlobPage) Lines() int {
	if b.Content == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(b.Content, "\n"), "\n") + 1
}

// Blob returns a file's metadata and, for text files, its contents.
func (s *ProjectService) Blob(ctx context.Context, userID int64, owner, project, repo, filePath string) (*BlobPage, error) {
	a, f, err := s.file(ctx, userID, owner, project, repo, filePath)
	if err != nil {
		return nil, err
	}
	page := &BlobPage{Access: a, File: f, Crumbs: Breadcrumbs(f.Path)}
	if !f.IsText {
		return page, nil
	}
	if f.Size > MaxDisplayBytes {
		page.TooLarge = true
		return page, nil
	}
	if page.Content, err = s.readText(f.StorageKey, MaxDisplayBytes); err != nil {
		return nil, fmt.Errorf("file %d: %w", f.ID, err)
	}
	return page, nil
}

func (s *ProjectService) file(ctx context.Context, userID int64, owner, project, repo, filePath string) (*RepoAccess, *models.RepoFile, error) {
	a, err := repoAccess(ctx, s.store, userID, owner, project, repo)
	if err != nil {
		return nil, nil, err
	}
	clean, err := cleanPathOrNotFound(filePath)
	if err != nil || clean == "" {
		return nil, nil, models.ErrNotFound
	}
	f, err := s.store.GetFile(ctx, a.Repo.ID, clean)
	if err != nil {
		return nil, nil, err
	}
	return a, f, nil
}

// OpenFile opens a file's contents for download. The caller must close
// the reader.
func (s *ProjectService) OpenFile(ctx context.Context, userID int64, owner, project, repo, filePath string) (io.ReadSeekCloser, *models.RepoFile, error) {
	_, f, err := s.file(ctx, userID, owner, project, repo, filePath)
	if err != nil {
		return nil, nil, err
	}
	r, err := s.files.Open(f.StorageKey)
	if err != nil {
		return nil, nil, fmt.Errorf("open file %d: %w", f.ID, err)
	}
	return r, f, nil
}

// Archive authorizes a ZIP download of the whole repository and returns
// the repository and a function that streams the archive to w. Entries are
// placed under a top-level directory named after the repository.
func (s *ProjectService) Archive(ctx context.Context, userID int64, owner, project, repo string) (*RepoAccess, func(w io.Writer) error, error) {
	a, err := repoAccess(ctx, s.store, userID, owner, project, repo)
	if err != nil {
		return nil, nil, err
	}
	write := func(w io.Writer) error {
		dirs, err := s.store.ListAllDirectories(ctx, a.Repo.ID)
		if err != nil {
			return err
		}
		files, err := s.store.ListAllFiles(ctx, a.Repo.ID)
		if err != nil {
			return err
		}
		zw := zip.NewWriter(w)
		root := a.Repo.Name + "/"
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: root, Modified: a.Repo.UpdatedAt}); err != nil {
			return err
		}
		for _, d := range dirs {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: root + d.Path + "/", Modified: d.UpdatedAt}); err != nil {
				return err
			}
		}
		for _, f := range files {
			if err := s.addToZip(ctx, zw, root+f.Path, &f); err != nil {
				return err
			}
		}
		return zw.Close()
	}
	return a, write, nil
}

func (s *ProjectService) addToZip(ctx context.Context, zw *zip.Writer, name string, f *models.RepoFile) error {
	r, err := s.files.Open(f.StorageKey)
	if err != nil {
		// Deleted while the archive was being written: leave it out.
		s.logger.WarnContext(ctx, "file missing from archive", "file_id", f.ID, "err", err)
		return nil
	}
	defer r.Close()
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: f.UpdatedAt})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r)
	return err
}

// --- changing files ---

// allowedBinaryTypes are the non-text formats repositories accept, as
// detected from the content. Anything else that is not UTF-8 text, such
// as executables, is refused.
var allowedBinaryTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"application/pdf": true, "application/zip": true, "application/x-gzip": true,
	"font/woff": true, "font/woff2": true, "font/ttf": true, "font/otf": true,
}

// textContentType is recorded for every text file, whatever its
// extension, so text is never served as HTML or script.
const textContentType = "text/plain; charset=utf-8"

// classify decides whether data may be stored and how it is served:
// valid UTF-8 without NUL bytes is text; otherwise the detected type must
// be in allowedBinaryTypes.
func classify(data []byte) (contentType string, isText, ok bool) {
	if utf8.Valid(data) && !bytes.Contains(data, []byte{0}) {
		return textContentType, true, true
	}
	ct := http.DetectContentType(data)
	return ct, false, allowedBinaryTypes[ct]
}

// FileUpload is one uploaded file. Name is the client's file name without
// directories.
type FileUpload struct {
	Name    string
	Content io.Reader
}

// UploadResult lists the paths that were added, replaced with a new
// version, or left alone because their contents did not change.
type UploadResult struct {
	Dir       string
	Created   []string
	Updated   []string
	Unchanged []string
}

type preparedFile struct {
	name, key, contentType, sum string
	isText                      bool
	data                        []byte
}

// Upload stores files in the directory dirPath ("" for the root). A file
// with the same name as an existing one becomes that file's next version;
// the earlier versions stay available. Uploading identical contents
// records nothing. message is an optional description of the change.
// Every file is validated (name, size, type) before anything is stored,
// and all metadata changes happen in one transaction under the repository
// lock: either every file is uploaded or none is, and concurrent uploads
// to one path become consecutive versions.
func (s *ProjectService) Upload(ctx context.Context, userID int64, owner, project, repo, dirPath, message string, uploads []FileUpload) (*UploadResult, error) {
	a, err := repoAccess(ctx, s.store, userID, owner, project, repo)
	if err != nil {
		return nil, err
	}
	if !a.Can(authz.RepoWrite) {
		return nil, ErrForbidden
	}
	if a.ReadOnly() {
		return nil, ErrArchived
	}
	dir, problem := validation.CleanRepoPath(dirPath)
	if problem != "" {
		return nil, fieldError("files", problem)
	}
	message, err = cleanVersionMessage(message)
	if err != nil {
		return nil, err
	}
	prepared, err := s.prepare(uploads)
	if err != nil {
		return nil, err
	}

	// Store the contents first, under fresh random keys; the database only
	// starts referring to them if the transaction commits.
	for i := range prepared {
		p := &prepared[i]
		p.key = fmt.Sprintf("repos/%d/%s", a.Repo.ID, randomHex(16))
		if _, err := s.files.Put(p.key, bytes.NewReader(p.data)); err != nil {
			s.deleteFiles(ctx, keysOf(prepared[:i]))
			return nil, fmt.Errorf("store file: %w", err)
		}
	}

	res := &UploadResult{}
	var unused []string
	err = s.inTx(ctx, func(tx ProjectStore) error {
		res.Created, res.Updated, res.Unchanged, unused = nil, nil, nil, nil
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoWrite)
		if err != nil {
			return err
		}
		parent, err := resolveDir(ctx, tx, a.Repo.ID, dir)
		if errors.Is(err, models.ErrNotFound) {
			return fieldError("files", "The target directory no longer exists.")
		}
		if err != nil {
			return err
		}
		var parentID *int64
		if parent != nil {
			parentID, res.Dir = &parent.ID, parent.Path
		}
		for _, p := range prepared {
			full := path.Join(res.Dir, p.name)
			if _, err := tx.GetDirectory(ctx, a.Repo.ID, full); err == nil {
				return fieldError("files", fmt.Sprintf("%q is a directory.", p.name))
			} else if !errors.Is(err, models.ErrNotFound) {
				return err
			}
			content := models.FileVersion{StorageKey: p.key, Size: int64(len(p.data)), ContentType: p.contentType,
				IsText: p.isText, SHA256: p.sum, AuthorID: &userID}
			existing, err := tx.GetFile(ctx, a.Repo.ID, full)
			switch {
			case err == nil && existing.SHA256 == p.sum:
				unused = append(unused, p.key)
				res.Unchanged = append(res.Unchanged, existing.Path)
			case err == nil:
				content.Message = defaultMessage(message, "Update "+existing.Name)
				if _, err := s.addVersion(ctx, tx, userID, existing, content); err != nil {
					return err
				}
				res.Updated = append(res.Updated, existing.Path)
				if err := s.record(ctx, tx, a.Project.ID, userID, models.ActivityFileUpdated, repoTarget(a.Repo, existing.Path)); err != nil {
					return err
				}
			case errors.Is(err, models.ErrNotFound):
				f := &models.RepoFile{RepositoryID: a.Repo.ID, DirectoryID: parentID, Name: p.name, Path: full,
					StorageKey: p.key, Size: content.Size, ContentType: p.contentType, IsText: p.isText,
					SHA256: p.sum, CreatedBy: &userID}
				if err := tx.CreateFile(ctx, f); err != nil {
					return err
				}
				content.FileID, content.Version = f.ID, f.Version
				content.Message = defaultMessage(message, "Add "+f.Name)
				if err := tx.CreateFileVersion(ctx, &content); err != nil {
					return err
				}
				res.Created = append(res.Created, full)
				if err := s.record(ctx, tx, a.Project.ID, userID, models.ActivityFileUploaded, repoTarget(a.Repo, full)); err != nil {
					return err
				}
			default:
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.deleteFiles(ctx, keysOf(prepared))
		return nil, err
	}
	s.deleteFiles(ctx, unused)
	return res, nil
}

func keysOf(ps []preparedFile) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.key)
	}
	return out
}

// prepare validates uploads and reads them into memory. The request body
// is bounded by MAX_UPLOAD_SIZE and each file by MaxFileSize.
func (s *ProjectService) prepare(uploads []FileUpload) ([]preparedFile, error) {
	if len(uploads) == 0 {
		return nil, fieldError("files", "Choose at least one file to upload.")
	}
	if len(uploads) > s.cfg.MaxFilesPerUpload {
		return nil, fieldError("files", fmt.Sprintf("Upload at most %d files at a time.", s.cfg.MaxFilesPerUpload))
	}
	seen := map[string]bool{}
	out := make([]preparedFile, 0, len(uploads))
	for _, u := range uploads {
		name, problem := validation.CleanRepoPath(u.Name)
		if problem == "" && (name == "" || strings.Contains(name, "/")) {
			problem = "Each file needs a plain file name."
		}
		if problem != "" {
			return nil, fieldError("files", fmt.Sprintf("%q: %s", truncate(u.Name, 100), problem))
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fieldError("files", fmt.Sprintf("%q was selected more than once.", name))
		}
		seen[key] = true
		data, err := io.ReadAll(io.LimitReader(u.Content, s.cfg.MaxFileSize+1))
		if err != nil {
			return nil, fmt.Errorf("read upload: %w", err)
		}
		if int64(len(data)) > s.cfg.MaxFileSize {
			return nil, fieldError("files", fmt.Sprintf("%q is larger than the %s limit.", name, models.FormatBytes(s.cfg.MaxFileSize)))
		}
		ct, isText, ok := classify(data)
		if !ok {
			return nil, fieldError("files", fmt.Sprintf("%q is not an accepted file type. Upload UTF-8 text files, images (PNG, JPEG, GIF, WebP), PDF, ZIP, gzip or web fonts.", name))
		}
		sum := sha256.Sum256(data)
		out = append(out, preparedFile{name: name, contentType: ct, isText: isText, sum: hex.EncodeToString(sum[:]), data: data})
	}
	return out, nil
}

// CreateDirectory creates name (which may contain slashes, like mkdir -p)
// inside parentPath and returns the new directory's path.
func (s *ProjectService) CreateDirectory(ctx context.Context, userID int64, owner, project, repo, parentPath, name string) (string, error) {
	parentClean, problem := validation.CleanRepoPath(parentPath)
	if problem != "" {
		return "", fieldError("name", problem)
	}
	rel, problem := validation.CleanRepoPath(name)
	if problem != "" {
		return "", fieldError("name", problem)
	}
	if rel == "" {
		return "", fieldError("name", "Enter a directory name.")
	}
	var created string
	err := s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoWrite)
		if err != nil {
			return err
		}
		cur, err := resolveDir(ctx, tx, a.Repo.ID, parentClean)
		if errors.Is(err, models.ErrNotFound) {
			return fieldError("name", "The parent directory no longer exists.")
		}
		if err != nil {
			return err
		}
		segments := strings.Split(rel, "/")
		madeAny := false
		for _, seg := range segments {
			base, parentID := "", (*int64)(nil)
			if cur != nil {
				base, parentID = cur.Path, &cur.ID
			}
			full := path.Join(base, seg)
			if _, err := tx.GetFile(ctx, a.Repo.ID, full); err == nil {
				return fieldError("name", fmt.Sprintf("A file named %q already exists.", full))
			} else if !errors.Is(err, models.ErrNotFound) {
				return err
			}
			d, err := tx.GetDirectory(ctx, a.Repo.ID, full)
			if err == nil {
				cur = d
				continue
			}
			if !errors.Is(err, models.ErrNotFound) {
				return err
			}
			d = &models.RepoDirectory{RepositoryID: a.Repo.ID, ParentID: parentID, Name: seg, Path: full, CreatedBy: &userID}
			if err := tx.CreateDirectory(ctx, d); err != nil {
				return err
			}
			cur, madeAny = d, true
		}
		if !madeAny {
			return fieldError("name", fmt.Sprintf("The directory %q already exists.", cur.Path))
		}
		created = cur.Path
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityDirCreated, repoTarget(a.Repo, created))
	})
	return created, err
}

// DeletePath deletes a file, or a directory with everything below it, and
// returns the path of the containing directory.
func (s *ProjectService) DeletePath(ctx context.Context, userID int64, owner, project, repo, target string) (string, error) {
	clean, err := cleanPathOrNotFound(target)
	if err != nil {
		return "", err
	}
	if clean == "" {
		return "", fieldError("path", "The repository root cannot be deleted.")
	}
	var keys []string
	var deleted string
	err = s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoWrite)
		if err != nil {
			return err
		}
		f, err := tx.GetFile(ctx, a.Repo.ID, clean)
		if err == nil {
			// The file goes with its whole history.
			if keys, err = tx.StorageKeysForFile(ctx, f.ID); err != nil {
				return err
			}
			if err := tx.DeleteFile(ctx, f.ID); err != nil {
				return err
			}
			deleted = f.Path
			return s.record(ctx, tx, a.Project.ID, userID, models.ActivityFileDeleted, repoTarget(a.Repo, f.Path))
		}
		if !errors.Is(err, models.ErrNotFound) {
			return err
		}
		d, err := tx.GetDirectory(ctx, a.Repo.ID, clean)
		if err != nil {
			return err
		}
		if keys, err = tx.StorageKeysUnder(ctx, a.Repo.ID, d.Path); err != nil {
			return err
		}
		if err := tx.DeleteDirectory(ctx, d.ID); err != nil {
			return err
		}
		deleted = d.Path
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityDirDeleted, repoTarget(a.Repo, d.Path))
	})
	if err != nil {
		return "", err
	}
	s.deleteFiles(ctx, keys)
	parent := path.Dir(deleted)
	if parent == "." {
		parent = ""
	}
	return parent, nil
}
