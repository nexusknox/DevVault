package service

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/diff"
	"github.com/nexusknox/devvault/internal/models"
)

// Limits for comparing versions. Larger files are reported as too large
// to diff instead of being read; both sides are held in memory at most
// once per request.
const (
	// MaxDiffBytes is the largest version, per side, that is compared.
	MaxDiffBytes = MaxDisplayBytes
	// MaxDiffLines is the most lines, per side, that are compared.
	MaxDiffLines = 20000
	// DiffContext is the number of unchanged lines shown around changes.
	DiffContext = 3
)

// cleanVersionMessage normalizes a change description to a single line
// and checks its length.
func cleanVersionMessage(m string) (string, error) {
	m = strings.Join(strings.Fields(m), " ")
	if utf8.RuneCountInString(m) > models.MaxVersionMessage {
		return "", fieldError("message", fmt.Sprintf("Use at most %d characters.", models.MaxVersionMessage))
	}
	return m, nil
}

func defaultMessage(message, fallback string) string {
	if message != "" {
		return message
	}
	return fallback
}

// addVersion records content as the next version of f and points f at it.
// The caller holds the repository lock, so f.Version is current and the
// next number is free; the unique index on (file, version) still rejects
// a lost update should that ever not hold.
func (s *ProjectService) addVersion(ctx context.Context, tx ProjectStore, userID int64, f *models.RepoFile, content models.FileVersion) (*models.FileVersion, error) {
	content.FileID, content.Version, content.AuthorID = f.ID, f.Version+1, &userID
	if err := tx.CreateFileVersion(ctx, &content); err != nil {
		return nil, err
	}
	f.StorageKey, f.Size, f.ContentType, f.IsText, f.SHA256 = content.StorageKey, content.Size, content.ContentType, content.IsText, content.SHA256
	f.Version, f.UpdatedBy = content.Version, &userID
	if err := tx.UpdateFileContent(ctx, f); err != nil {
		return nil, err
	}
	return &content, nil
}

// readText reads at most limit bytes of stored contents.
func (s *ProjectService) readText(key string, limit int64) (string, error) {
	r, err := s.files.Open(key)
	if err != nil {
		return "", fmt.Errorf("open contents: %w", err)
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil {
		return "", fmt.Errorf("read contents: %w", err)
	}
	return string(b), nil
}

// fileVersion resolves a version of a file the user may see.
func (s *ProjectService) fileVersion(ctx context.Context, userID int64, owner, project, repo, filePath string, version int) (*RepoAccess, *models.RepoFile, *models.FileVersion, error) {
	a, f, err := s.file(ctx, userID, owner, project, repo, filePath)
	if err != nil {
		return nil, nil, nil, err
	}
	if version < 1 {
		return nil, nil, nil, models.ErrNotFound
	}
	v, err := s.store.GetFileVersion(ctx, f.ID, version)
	if err != nil {
		return nil, nil, nil, err
	}
	return a, f, v, nil
}

// HistoryPage lists a file's versions, newest first.
type HistoryPage struct {
	Access   *RepoAccess
	File     *models.RepoFile
	Crumbs   []Crumb
	Versions []models.FileVersion
}

// CanRestore reports whether the user may restore earlier versions.
func (h *HistoryPage) CanRestore() bool { return h.Access.CanWrite() }

// History returns a file's version history. Anyone who can see the file
// can see its history.
func (s *ProjectService) History(ctx context.Context, userID int64, owner, project, repo, filePath string) (*HistoryPage, error) {
	a, f, err := s.file(ctx, userID, owner, project, repo, filePath)
	if err != nil {
		return nil, err
	}
	versions, err := s.store.ListFileVersions(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	return &HistoryPage{Access: a, File: f, Crumbs: Breadcrumbs(f.Path), Versions: versions}, nil
}

// VersionBlob shows an earlier version of a file.
func (s *ProjectService) VersionBlob(ctx context.Context, userID int64, owner, project, repo, filePath string, version int) (*BlobPage, error) {
	a, f, v, err := s.fileVersion(ctx, userID, owner, project, repo, filePath, version)
	if err != nil {
		return nil, err
	}
	page := &BlobPage{Access: a, File: f, Version: v, Crumbs: Breadcrumbs(f.Path)}
	if !v.IsText {
		return page, nil
	}
	if v.Size > MaxDisplayBytes {
		page.TooLarge = true
		return page, nil
	}
	if page.Content, err = s.readText(v.StorageKey, MaxDisplayBytes); err != nil {
		return nil, fmt.Errorf("file %d version %d: %w", f.ID, v.Version, err)
	}
	return page, nil
}

// OpenVersion opens an earlier version's contents for download. The
// caller must close the reader.
func (s *ProjectService) OpenVersion(ctx context.Context, userID int64, owner, project, repo, filePath string, version int) (io.ReadSeekCloser, *models.RepoFile, *models.FileVersion, error) {
	_, f, v, err := s.fileVersion(ctx, userID, owner, project, repo, filePath, version)
	if err != nil {
		return nil, nil, nil, err
	}
	r, err := s.files.Open(v.StorageKey)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open file %d version %d: %w", f.ID, v.Version, err)
	}
	return r, f, v, nil
}

// ComparePage is the difference between two versions of a file.
type ComparePage struct {
	Access   *RepoAccess
	File     *models.RepoFile
	Crumbs   []Crumb
	Versions []models.FileVersion
	// From is the older side, or nil to compare with an empty file.
	From *models.FileVersion
	To   *models.FileVersion

	// Exactly one of these explains why there is no line diff, if any.
	Identical bool // same contents
	Binary    bool // at least one side is not text
	TooLarge  bool // a side exceeds MaxDiffBytes or MaxDiffLines

	Diff  *diff.Result
	Hunks []diff.Hunk
}

// FromVersion returns the number of the older side, 0 for an empty file.
func (c *ComparePage) FromVersion() int {
	if c.From == nil {
		return 0
	}
	return c.From.Version
}

// Compare diffs two versions of a file. to = 0 means the current version;
// from = -1 means the version before to, and from = 0 an empty file.
func (s *ProjectService) Compare(ctx context.Context, userID int64, owner, project, repo, filePath string, from, to int) (*ComparePage, error) {
	a, f, err := s.file(ctx, userID, owner, project, repo, filePath)
	if err != nil {
		return nil, err
	}
	if to == 0 {
		to = f.Version
	}
	if from == -1 {
		from = to - 1
	}
	if from < 0 || to < 1 {
		return nil, models.ErrNotFound
	}
	page := &ComparePage{Access: a, File: f, Crumbs: Breadcrumbs(f.Path)}
	if page.Versions, err = s.store.ListFileVersions(ctx, f.ID); err != nil {
		return nil, err
	}
	find := func(n int) *models.FileVersion {
		for i := range page.Versions {
			if page.Versions[i].Version == n {
				return &page.Versions[i]
			}
		}
		return nil
	}
	if page.To = find(to); page.To == nil {
		return nil, models.ErrNotFound
	}
	if from > 0 {
		if page.From = find(from); page.From == nil {
			return nil, models.ErrNotFound
		}
	}

	switch {
	case page.From != nil && page.From.SHA256 == page.To.SHA256:
		page.Identical = true
		return page, nil
	case !page.To.IsText || (page.From != nil && !page.From.IsText):
		page.Binary = true
		return page, nil
	case page.To.Size > MaxDiffBytes || (page.From != nil && page.From.Size > MaxDiffBytes):
		page.TooLarge = true
		return page, nil
	}
	var oldText, newText string
	if page.From != nil {
		if oldText, err = s.readText(page.From.StorageKey, MaxDiffBytes); err != nil {
			return nil, fmt.Errorf("file %d version %d: %w", f.ID, page.From.Version, err)
		}
	}
	if newText, err = s.readText(page.To.StorageKey, MaxDiffBytes); err != nil {
		return nil, fmt.Errorf("file %d version %d: %w", f.ID, page.To.Version, err)
	}
	if diff.CountLines(oldText) > MaxDiffLines || diff.CountLines(newText) > MaxDiffLines {
		page.TooLarge = true
		return page, nil
	}
	page.Diff = diff.Compare(oldText, newText)
	page.Hunks = page.Diff.Hunks(DiffContext)
	return page, nil
}

// RestoreVersion makes an earlier version of a file current again by
// recording its contents as a new version; nothing in the history is
// changed or removed. Writers, admins and owners only, and not in
// archived repositories.
func (s *ProjectService) RestoreVersion(ctx context.Context, userID int64, owner, project, repo, filePath string, version int, message string) (*models.FileVersion, error) {
	clean, err := cleanPathOrNotFound(filePath)
	if err != nil || clean == "" || version < 1 {
		return nil, models.ErrNotFound
	}
	if message, err = cleanVersionMessage(message); err != nil {
		return nil, err
	}
	var restored *models.FileVersion
	err = s.inTx(ctx, func(tx ProjectStore) error {
		a, err := lockedRepo(ctx, tx, userID, owner, project, repo, authz.RepoWrite)
		if err != nil {
			return err
		}
		f, err := tx.GetFile(ctx, a.Repo.ID, clean)
		if err != nil {
			return err
		}
		old, err := tx.GetFileVersion(ctx, f.ID, version)
		if err != nil {
			return err
		}
		if old.Version == f.Version {
			return fieldError("version", fmt.Sprintf("Version %d is already the current version.", version))
		}
		if old.SHA256 == f.SHA256 {
			return fieldError("version", fmt.Sprintf("Version %d has the same contents as the current version.", version))
		}
		n := old.Version
		content := models.FileVersion{StorageKey: old.StorageKey, Size: old.Size, ContentType: old.ContentType,
			IsText: old.IsText, SHA256: old.SHA256, RestoredFrom: &n,
			Message: defaultMessage(message, fmt.Sprintf("Restore version %d", n))}
		if restored, err = s.addVersion(ctx, tx, userID, f, content); err != nil {
			return err
		}
		return s.record(ctx, tx, a.Project.ID, userID, models.ActivityFileRestored, repoTarget(a.Repo, f.Path))
	})
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "file version restored", "file", clean, "version", version, "new_version", restored.Version, "user_id", userID)
	return restored, nil
}
