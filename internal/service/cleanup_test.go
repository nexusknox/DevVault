package service_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/storage"
	"github.com/nexusknox/devvault/internal/testutil"
)

type keySet map[string]bool

func (k keySet) ReferencedStorageKeys(_ context.Context, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, key := range keys {
		if k[key] {
			out[key] = true
		}
	}
	return out, nil
}

func TestStorageCleanerDeletesOnlyOldOrphans(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "storage")
	files, err := storage.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	for _, k := range []string{"repos/1/used", "repos/1/orphan", "org-logos/1-a.png", "org-logos/1-old.png", "other/untracked"} {
		files.Put(k, strings.NewReader(k))
	}
	os.WriteFile(filepath.Join(dir, "repos", "1", ".tmp-abc"), []byte("partial"), 0o600)
	files.Put("repos/2/fresh-orphan", strings.NewReader("new"))

	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{"repos/1/used", "repos/1/orphan", "repos/1/.tmp-abc", "org-logos/1-a.png", "org-logos/1-old.png", "other/untracked"} {
		os.Chtimes(filepath.Join(dir, filepath.FromSlash(p)), old, old)
	}

	refs := keySet{"repos/1/used": true, "org-logos/1-a.png": true}
	c := service.NewStorageCleaner(files, refs, time.Hour, testutil.DiscardLogger())
	n, err := c.CleanupOrphanedFiles(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("deleted %d, %v; want 3", n, err)
	}
	for p, want := range map[string]bool{
		"repos/1/used": true, "repos/1/orphan": false, "repos/1/.tmp-abc": false, "org-logos/1-a.png": true,
		"org-logos/1-old.png": false, "repos/2/fresh-orphan": true, "other/untracked": true,
	} {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p)))
		if exists := err == nil; exists != want {
			t.Errorf("%s exists = %v, want %v", p, exists, want)
		}
	}
}
