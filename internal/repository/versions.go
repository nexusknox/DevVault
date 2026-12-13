package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nexusknox/devvault/internal/models"
)

const versionSelect = `SELECT v.id, v.file_id, v.version, v.storage_key, v.size_bytes, v.content_type, v.is_text,
		v.sha256, v.message, v.restored_from, v.author_id, v.created_at, COALESCE(u.username, '')
	FROM file_versions v LEFT JOIN users u ON u.id = v.author_id`

func scanVersion(row scanner) (*models.FileVersion, error) {
	var v models.FileVersion
	var restored sql.NullInt32
	err := row.Scan(&v.ID, &v.FileID, &v.Version, &v.StorageKey, &v.Size, &v.ContentType, &v.IsText,
		&v.SHA256, &v.Message, &restored, &v.AuthorID, &v.CreatedAt, &v.AuthorName)
	if err != nil {
		return nil, err
	}
	if restored.Valid {
		n := int(restored.Int32)
		v.RestoredFrom = &n
	}
	return &v, nil
}

// CreateFileVersion records a version of a file and fills in its ID and
// creation time. It returns models.ErrDuplicateVersion when the file
// already has a version with that number.
func (r *ProjectRepository) CreateFileVersion(ctx context.Context, v *models.FileVersion) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO file_versions (file_id, version, storage_key, size_bytes, content_type, is_text, sha256,
			message, restored_from, author_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, created_at`,
		v.FileID, v.Version, v.StorageKey, v.Size, v.ContentType, v.IsText, v.SHA256, v.Message, v.RestoredFrom, v.AuthorID,
	).Scan(&v.ID, &v.CreatedAt)
	if uniqueViolation(err) == "file_versions_file_version_key" {
		return models.ErrDuplicateVersion
	}
	if err != nil {
		return fmt.Errorf("insert file version: %w", err)
	}
	return nil
}

// GetFileVersion returns one version of a file.
func (r *ProjectRepository) GetFileVersion(ctx context.Context, fileID int64, version int) (*models.FileVersion, error) {
	v, err := scanVersion(r.db.QueryRowContext(ctx, versionSelect+` WHERE v.file_id = $1 AND v.version = $2`, fileID, version))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select file version: %w", err)
	}
	return v, nil
}

// ListFileVersions returns a file's versions, newest first.
func (r *ProjectRepository) ListFileVersions(ctx context.Context, fileID int64) ([]models.FileVersion, error) {
	rows, err := r.db.QueryContext(ctx, versionSelect+` WHERE v.file_id = $1 ORDER BY v.version DESC`, fileID)
	if err != nil {
		return nil, fmt.Errorf("list file versions: %w", err)
	}
	defer rows.Close()
	var out []models.FileVersion
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, fmt.Errorf("scan file version: %w", err)
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// StorageKeysForFile returns the storage keys of a file's current and
// earlier contents.
func (r *ProjectRepository) StorageKeysForFile(ctx context.Context, fileID int64) ([]string, error) {
	return r.keys(ctx, `SELECT storage_key FROM repository_files WHERE id = $1
		UNION SELECT storage_key FROM file_versions WHERE file_id = $1`, fileID)
}
