package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nexusknox/devvault/internal/models"
)

const repoColumns = `r.id, r.project_id, r.name, r.description, r.visibility, r.archived_at, r.created_by, r.created_at, r.updated_at`

func scanRepo(row scanner) (*models.Repository, error) {
	var r models.Repository
	err := row.Scan(&r.ID, &r.ProjectID, &r.Name, &r.Description, &r.Visibility, &r.ArchivedAt,
		&r.CreatedBy, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CreateRepository inserts repo and fills in its ID and timestamps. It
// returns models.ErrDuplicateRepository when the project already has a
// repository with that name, regardless of case.
func (r *ProjectRepository) CreateRepository(ctx context.Context, repo *models.Repository) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO repositories (project_id, name, description, visibility, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at, updated_at`,
		repo.ProjectID, repo.Name, repo.Description, repo.Visibility, repo.CreatedBy,
	).Scan(&repo.ID, &repo.CreatedAt, &repo.UpdatedAt)
	if uniqueViolation(err) == "repositories_project_name_key" {
		return models.ErrDuplicateRepository
	}
	if err != nil {
		return fmt.Errorf("insert repository: %w", err)
	}
	return nil
}

// GetRepository looks up a project's repository by name, ignoring case.
func (r *ProjectRepository) GetRepository(ctx context.Context, projectID int64, name string) (*models.Repository, error) {
	repo, err := scanRepo(r.db.QueryRowContext(ctx, `SELECT `+repoColumns+` FROM repositories r
		WHERE r.project_id = $1 AND lower(r.name) = lower($2)`, projectID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select repository: %w", err)
	}
	return repo, nil
}

// LockRepository takes a row lock on the repository until the end of the
// current transaction. Every change to a repository's files and
// directories takes it first, so path checks cannot race.
func (r *ProjectRepository) LockRepository(ctx context.Context, id int64) error {
	return lockRow(ctx, r.db, `SELECT id FROM repositories WHERE id = $1 FOR UPDATE`, id, "repository")
}

// ListRepositories returns a project's repositories, active ones first,
// then by name.
func (r *ProjectRepository) ListRepositories(ctx context.Context, projectID int64) ([]models.Repository, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+repoColumns+` FROM repositories r
		WHERE r.project_id = $1 ORDER BY r.archived_at IS NOT NULL, lower(r.name)`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	defer rows.Close()
	var out []models.Repository
	for rows.Next() {
		repo, err := scanRepo(rows)
		if err != nil {
			return nil, fmt.Errorf("scan repository: %w", err)
		}
		out = append(out, *repo)
	}
	return out, rows.Err()
}

// UpdateRepository saves a repository's description and visibility.
func (r *ProjectRepository) UpdateRepository(ctx context.Context, repo *models.Repository) error {
	res, err := r.db.ExecContext(ctx, `UPDATE repositories SET description = $2, visibility = $3 WHERE id = $1`,
		repo.ID, repo.Description, repo.Visibility)
	if err != nil {
		return fmt.Errorf("update repository: %w", err)
	}
	return expectOne(res)
}

// SetRepositoryArchived archives the repository at the given time, or
// unarchives it when at is nil.
func (r *ProjectRepository) SetRepositoryArchived(ctx context.Context, id int64, at *time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE repositories SET archived_at = $2 WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("archive repository: %w", err)
	}
	return expectOne(res)
}

// DeleteRepository removes a repository with its directories and file
// metadata. Stored file contents must be removed separately; see
// StorageKeysForRepository.
func (r *ProjectRepository) DeleteRepository(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete repository: %w", err)
	}
	return expectOne(res)
}

// StorageKeysForRepository returns the storage keys of every file in a
// repository, including those of earlier versions.
func (r *ProjectRepository) StorageKeysForRepository(ctx context.Context, repoID int64) ([]string, error) {
	return r.keys(ctx, `SELECT f.storage_key FROM repository_files f WHERE f.repository_id = $1
		UNION SELECT v.storage_key FROM file_versions v JOIN repository_files f ON f.id = v.file_id
		WHERE f.repository_id = $1`, repoID)
}

// StorageKeysUnder returns the storage keys of every file below the
// directory dirPath (exactly as stored) in a repository, including those
// of earlier versions.
func (r *ProjectRepository) StorageKeysUnder(ctx context.Context, repoID int64, dirPath string) ([]string, error) {
	return r.keys(ctx, `SELECT f.storage_key FROM repository_files f
		WHERE f.repository_id = $1 AND starts_with(f.path, $2 || '/')
		UNION SELECT v.storage_key FROM file_versions v JOIN repository_files f ON f.id = v.file_id
		WHERE f.repository_id = $1 AND starts_with(f.path, $2 || '/')`, repoID, dirPath)
}

// --- directories ---

const dirColumns = `d.id, d.repository_id, d.parent_id, d.name, d.path, d.created_by, d.created_at, d.updated_at`

func scanDir(row scanner) (*models.RepoDirectory, error) {
	var d models.RepoDirectory
	if err := row.Scan(&d.ID, &d.RepositoryID, &d.ParentID, &d.Name, &d.Path, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	return &d, nil
}

func (r *ProjectRepository) listDirs(ctx context.Context, where string, args ...any) ([]models.RepoDirectory, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+dirColumns+` FROM repository_directories d WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list directories: %w", err)
	}
	defer rows.Close()
	var out []models.RepoDirectory
	for rows.Next() {
		d, err := scanDir(rows)
		if err != nil {
			return nil, fmt.Errorf("scan directory: %w", err)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// CreateDirectory inserts d. It returns models.ErrDuplicatePath when a
// directory with the same path exists, regardless of case.
func (r *ProjectRepository) CreateDirectory(ctx context.Context, d *models.RepoDirectory) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO repository_directories (repository_id, parent_id, name, path, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, created_at, updated_at`,
		d.RepositoryID, d.ParentID, d.Name, d.Path, d.CreatedBy,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt)
	if uniqueViolation(err) == "repository_directories_path_key" {
		return models.ErrDuplicatePath
	}
	if err != nil {
		return fmt.Errorf("insert directory: %w", err)
	}
	return nil
}

// GetDirectory looks up a directory by path, ignoring case.
func (r *ProjectRepository) GetDirectory(ctx context.Context, repoID int64, path string) (*models.RepoDirectory, error) {
	d, err := scanDir(r.db.QueryRowContext(ctx, `SELECT `+dirColumns+` FROM repository_directories d
		WHERE d.repository_id = $1 AND lower(d.path) = lower($2)`, repoID, path))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select directory: %w", err)
	}
	return d, nil
}

// ListDirectories returns the subdirectories of parentID (nil for the
// repository root), ordered by name.
func (r *ProjectRepository) ListDirectories(ctx context.Context, repoID int64, parentID *int64) ([]models.RepoDirectory, error) {
	return r.listDirs(ctx, `d.repository_id = $1 AND d.parent_id IS NOT DISTINCT FROM $2
		ORDER BY lower(d.name), d.name`, repoID, parentID)
}

// ListAllDirectories returns every directory of a repository, ordered by
// path.
func (r *ProjectRepository) ListAllDirectories(ctx context.Context, repoID int64) ([]models.RepoDirectory, error) {
	return r.listDirs(ctx, `d.repository_id = $1 ORDER BY d.path`, repoID)
}

// DeleteDirectory removes a directory and everything below it.
func (r *ProjectRepository) DeleteDirectory(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM repository_directories WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete directory: %w", err)
	}
	return expectOne(res)
}

// --- files ---

const fileSelect = `SELECT f.id, f.repository_id, f.directory_id, f.name, f.path, f.storage_key, f.size_bytes,
		f.content_type, f.is_text, f.sha256, f.version, f.created_by, f.updated_by, f.created_at, f.updated_at,
		COALESCE(u.username, '')
	FROM repository_files f LEFT JOIN users u ON u.id = f.updated_by`

func scanFile(row scanner) (*models.RepoFile, error) {
	var f models.RepoFile
	err := row.Scan(&f.ID, &f.RepositoryID, &f.DirectoryID, &f.Name, &f.Path, &f.StorageKey, &f.Size,
		&f.ContentType, &f.IsText, &f.SHA256, &f.Version, &f.CreatedBy, &f.UpdatedBy, &f.CreatedAt, &f.UpdatedAt, &f.UpdatedByName)
	if err != nil {
		return nil, err
	}
	return &f, nil
}

func (r *ProjectRepository) listFiles(ctx context.Context, where string, args ...any) ([]models.RepoFile, error) {
	rows, err := r.db.QueryContext(ctx, fileSelect+` WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	defer rows.Close()
	var out []models.RepoFile
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, fmt.Errorf("scan file: %w", err)
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

// CreateFile inserts f's metadata. It returns models.ErrDuplicatePath when
// a file with the same path exists, regardless of case.
func (r *ProjectRepository) CreateFile(ctx context.Context, f *models.RepoFile) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO repository_files (repository_id, directory_id, name, path, storage_key, size_bytes,
			content_type, is_text, sha256, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		RETURNING id, version, created_at, updated_at`,
		f.RepositoryID, f.DirectoryID, f.Name, f.Path, f.StorageKey, f.Size, f.ContentType, f.IsText, f.SHA256, f.CreatedBy,
	).Scan(&f.ID, &f.Version, &f.CreatedAt, &f.UpdatedAt)
	if uniqueViolation(err) == "repository_files_path_key" {
		return models.ErrDuplicatePath
	}
	if err != nil {
		return fmt.Errorf("insert file: %w", err)
	}
	f.UpdatedBy = f.CreatedBy
	return nil
}

// UpdateFileContent points an existing file at new contents and sets its
// current version number.
func (r *ProjectRepository) UpdateFileContent(ctx context.Context, f *models.RepoFile) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE repository_files
		SET storage_key = $2, size_bytes = $3, content_type = $4, is_text = $5, sha256 = $6, updated_by = $7, version = $8
		WHERE id = $1`,
		f.ID, f.StorageKey, f.Size, f.ContentType, f.IsText, f.SHA256, f.UpdatedBy, f.Version)
	if err != nil {
		return fmt.Errorf("update file: %w", err)
	}
	return expectOne(res)
}

// GetFile looks up a file by path, ignoring case.
func (r *ProjectRepository) GetFile(ctx context.Context, repoID int64, path string) (*models.RepoFile, error) {
	f, err := scanFile(r.db.QueryRowContext(ctx, fileSelect+`
		WHERE f.repository_id = $1 AND lower(f.path) = lower($2)`, repoID, path))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select file: %w", err)
	}
	return f, nil
}

// ListFiles returns the files directly inside dirID (nil for the
// repository root), ordered by name.
func (r *ProjectRepository) ListFiles(ctx context.Context, repoID int64, dirID *int64) ([]models.RepoFile, error) {
	return r.listFiles(ctx, `f.repository_id = $1 AND f.directory_id IS NOT DISTINCT FROM $2
		ORDER BY lower(f.name), f.name`, repoID, dirID)
}

// ListAllFiles returns every file of a repository, ordered by path.
func (r *ProjectRepository) ListAllFiles(ctx context.Context, repoID int64) ([]models.RepoFile, error) {
	return r.listFiles(ctx, `f.repository_id = $1 ORDER BY f.path`, repoID)
}

// DeleteFile removes a file's metadata.
func (r *ProjectRepository) DeleteFile(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM repository_files WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete file: %w", err)
	}
	return expectOne(res)
}
