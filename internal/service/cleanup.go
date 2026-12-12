package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/nexusknox/devvault/internal/storage"
)

// StoredFiles lists and deletes stored files for the orphan cleanup.
type StoredFiles interface {
	List(prefix string) ([]storage.Object, error)
	DeleteObject(o storage.Object) error
}

// KeyReferencer reports which storage keys the database still uses.
type KeyReferencer interface {
	ReferencedStorageKeys(ctx context.Context, keys []string) (map[string]bool, error)
}

// StorageCleaner deletes stored files that nothing refers to any more:
// contents whose database change was rolled back or never committed (for
// example after a crash), files whose deletion failed, and abandoned
// temporary files. Only files older than a grace period are considered,
// so uploads that are still being committed are never touched.
type StorageCleaner struct {
	files    StoredFiles
	refs     KeyReferencer
	prefixes []string
	grace    time.Duration
	now      func() time.Time
	logger   *slog.Logger
}

// StoragePrefixes are the storage directories that hold database-tracked
// files.
var StoragePrefixes = []string{"repos", "org-logos"}

func NewStorageCleaner(files StoredFiles, refs KeyReferencer, grace time.Duration, logger *slog.Logger, opts ...Option) *StorageCleaner {
	o := applyOptions(opts)
	return &StorageCleaner{files: files, refs: refs, prefixes: StoragePrefixes, grace: grace, now: o.now, logger: logger}
}

const cleanupBatch = 500

// CleanupOrphanedFiles deletes unreferenced files older than the grace
// period and returns how many were deleted.
func (c *StorageCleaner) CleanupOrphanedFiles(ctx context.Context) (int64, error) {
	cutoff := c.now().Add(-c.grace)
	var candidates []storage.Object
	for _, prefix := range c.prefixes {
		objs, err := c.files.List(prefix)
		if err != nil {
			return 0, err
		}
		for _, o := range objs {
			if o.ModTime.Before(cutoff) {
				candidates = append(candidates, o)
			}
		}
	}

	var deleted int64
	for start := 0; start < len(candidates); start += cleanupBatch {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		batch := candidates[start:min(start+cleanupBatch, len(candidates))]
		keys := make([]string, 0, len(batch))
		for _, o := range batch {
			if !o.Temp {
				keys = append(keys, o.Key)
			}
		}
		used, err := c.refs.ReferencedStorageKeys(ctx, keys)
		if err != nil {
			return deleted, err
		}
		for _, o := range batch {
			if !o.Temp && used[o.Key] {
				continue
			}
			if err := c.files.DeleteObject(o); err != nil {
				c.logger.WarnContext(ctx, "could not delete orphaned file", "key", o.Key, "err", err)
				continue
			}
			deleted++
		}
	}
	return deleted, nil
}
