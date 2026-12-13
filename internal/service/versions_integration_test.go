package service_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/storage"
	"github.com/nexusknox/devvault/internal/testutil"
)

// ageStoredFiles makes every stored file look older than the cleanup grace
// period.
func ageStoredFiles(t *testing.T, dir string) {
	t.Helper()
	old := time.Now().Add(-48 * time.Hour)
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.Chtimes(p, old, old)
		}
		return nil
	})
}

// The orphaned file cleanup must keep the contents of earlier versions,
// which only file_versions refers to, while still removing real orphans.
func TestVersionHistoryWithPostgres(t *testing.T) {
	svc, db, dir := newPostgresProjectService(t)
	ctx := context.Background()
	jane := pgUser(t, db, "jane")
	svc.CreateProject(ctx, jane.ID, service.ProjectInput{Owner: "jane", Name: "app", Visibility: "private"})
	svc.CreateRepo(ctx, jane.ID, "jane", "app", service.RepoInput{Name: "web", Visibility: "private"})
	for i, c := range []string{"one\n", "two\n", "three\n"} {
		msg := ""
		if i == 2 {
			msg = "Third"
		}
		if _, err := svc.Upload(ctx, jane.ID, "jane", "app", "web", "", msg, uploads("a.txt", c)); err != nil {
			t.Fatal(err)
		}
	}
	if n := storedFiles(t, dir); n != 3 {
		t.Fatalf("stored contents = %d, want 3", n)
	}

	files, err := storage.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	if _, err := files.Put("repos/999/orphan", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	ageStoredFiles(t, dir)
	cleaner := service.NewStorageCleaner(files, repository.NewProjectRepository(db), time.Hour, testutil.DiscardLogger())
	if n, err := cleaner.CleanupOrphanedFiles(ctx); err != nil || n != 1 {
		t.Fatalf("cleanup deleted %d (%v), want only the orphan", n, err)
	}
	for v := 1; v <= 3; v++ {
		if _, err := svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "a.txt", v); err != nil {
			t.Errorf("version %d after cleanup: %v", v, err)
		}
	}

	v, err := svc.RestoreVersion(ctx, jane.ID, "jane", "app", "web", "a.txt", 1, "")
	if err != nil || v.Version != 4 || *v.RestoredFrom != 1 {
		t.Fatalf("restore: %+v %v", v, err)
	}
	h, err := svc.History(ctx, jane.ID, "jane", "app", "web", "a.txt")
	if err != nil || len(h.Versions) != 4 || h.Versions[0].AuthorName != "jane" || h.Versions[1].Message != "Third" {
		t.Fatalf("history: %+v %v", h, err)
	}
	cmp, err := svc.Compare(ctx, jane.ID, "jane", "app", "web", "a.txt", 3, 4)
	if err != nil || cmp.Diff == nil || cmp.Diff.Added != 1 || cmp.Diff.Removed != 1 {
		t.Errorf("compare v3..v4: %+v %v", cmp, err)
	}
	// Restoring shares the stored contents of version 1.
	if n := storedFiles(t, dir); n != 3 {
		t.Errorf("stored contents after restore = %d, want 3", n)
	}
	ageStoredFiles(t, dir)
	if n, _ := cleaner.CleanupOrphanedFiles(ctx); n != 0 {
		t.Errorf("cleanup deleted %d version contents after restore", n)
	}

	if _, err := svc.DeletePath(ctx, jane.ID, "jane", "app", "web", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if n := storedFiles(t, dir); n != 0 {
		t.Errorf("stored contents after deleting the file = %d", n)
	}
}
