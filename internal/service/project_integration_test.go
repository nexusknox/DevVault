package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/storage"
	"github.com/nexusknox/devvault/internal/testutil"
)

var _ service.ProjectStore = (*repository.ProjectRepository)(nil)

func newPostgresProjectService(t *testing.T) (*service.ProjectService, *sql.DB, string) {
	t.Helper()
	db := testutil.TestDB(t)
	dir := filepath.Join(t.TempDir(), "storage")
	files, err := storage.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { files.Close() })
	inTx := func(ctx context.Context, fn func(service.ProjectStore) error) error {
		return repository.WithTx(ctx, db, func(tx *sql.Tx) error {
			return fn(repository.NewProjectRepository(tx))
		})
	}
	svc := service.NewProjectService(repository.NewProjectRepository(db), inTx, repository.NewUserRepository(db), files,
		service.ProjectConfig{MaxFileSize: 1 << 20, MaxFilesPerUpload: 10}, testutil.DiscardLogger())
	return svc, db, dir
}

// storedFiles counts the files below dir.
func storedFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func TestProjectLifecycleWithPostgres(t *testing.T) {
	svc, db, dir := newPostgresProjectService(t)
	ctx := context.Background()
	jane, bob := pgUser(t, db, "jane"), pgUser(t, db, "bob")

	if _, err := svc.CreateProject(ctx, jane.ID, service.ProjectInput{Owner: "jane", Name: "app", Visibility: "public"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateProject(ctx, jane.ID, service.ProjectInput{Owner: "JANE", Name: "APP", Visibility: "public"}); fieldErrors(t, err)["name"] == "" {
		t.Errorf("duplicate project: %v", err)
	}
	if _, err := svc.CreateRepo(ctx, jane.ID, "jane", "app", service.RepoInput{Name: "web", Visibility: "public"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMember(ctx, jane.ID, "jane", "app", service.MemberInput{Username: "bob", Role: models.ProjectRoleWrite}); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.CreateDirectory(ctx, bob.ID, "jane", "app", "web", "", "src/pkg"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Upload(ctx, bob.ID, "jane", "app", "web", "src", "", uploads("main.go", "package main\n", "README.md", "# hi\n"))
	if err != nil || len(res.Created) != 2 {
		t.Fatalf("upload: %+v %v", res, err)
	}
	if n := storedFiles(t, dir); n != 2 {
		t.Errorf("stored files = %d", n)
	}
	if _, err := svc.Upload(ctx, bob.ID, "jane", "app", "web", "src", "", uploads("pkg", "x")); fieldErrors(t, err)["files"] == "" {
		t.Errorf("file over a directory: %v", err)
	}
	if n := storedFiles(t, dir); n != 2 {
		t.Errorf("a failed upload left %d stored files", n)
	}

	r, f, err := svc.OpenFile(ctx, 0, "jane", "app", "web", "SRC/MAIN.GO")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "package main\n" || f.UpdatedByName != "bob" {
		t.Errorf("anonymous download of a public file: %q %+v", b, f)
	}

	if _, err := svc.DeletePath(ctx, bob.ID, "jane", "app", "web", "src"); err != nil {
		t.Fatal(err)
	}
	if n := storedFiles(t, dir); n != 0 {
		t.Errorf("stored files after deleting src = %d", n)
	}
	page, err := svc.Activity(ctx, jane.ID, "jane", "app", 1)
	if err != nil || len(page.Entries) != 7 || page.Entries[0].Action != models.ActivityDirDeleted || page.Entries[0].ActorName != "bob" {
		t.Errorf("activity: %+v %v", page, err)
	}

	if err := svc.DeleteProject(ctx, bob.ID, "jane", "app", "app"); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("writer deletes project: %v", err)
	}
	if err := svc.DeleteProject(ctx, jane.ID, "jane", "app", "app"); err != nil {
		t.Fatal(err)
	}
}

// Concurrent uploads of the same path must leave exactly one file whose
// history has one consecutive version per upload: no update is lost, and
// the current contents are those of the last version.
func TestConcurrentUploadsOfOnePath(t *testing.T) {
	svc, db, dir := newPostgresProjectService(t)
	ctx := context.Background()
	jane := pgUser(t, db, "jane")
	svc.CreateProject(ctx, jane.ID, service.ProjectInput{Owner: "jane", Name: "app", Visibility: "private"})
	svc.CreateRepo(ctx, jane.ID, "jane", "app", service.RepoInput{Name: "web", Visibility: "private"})

	const n = 6
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("same.txt", fmt.Sprintf("version %d", i)))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("upload: %v", err)
		}
	}
	tree, err := svc.Tree(ctx, jane.ID, "jane", "app", "web", "")
	if err != nil || len(tree.Files) != 1 {
		t.Fatalf("files after concurrent uploads: %+v %v", tree, err)
	}
	if got := storedFiles(t, dir); got != n {
		t.Errorf("stored files = %d, want %d", got, n)
	}
	hist, err := svc.History(ctx, jane.ID, "jane", "app", "web", "same.txt")
	if err != nil || len(hist.Versions) != n || hist.File.Version != n {
		t.Fatalf("history after concurrent uploads: %+v %v", hist, err)
	}
	seen := map[string]bool{}
	for i, v := range hist.Versions {
		if v.Version != n-i {
			t.Errorf("versions out of sequence: position %d is v%d", i, v.Version)
		}
		page, err := svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "same.txt", v.Version)
		if err != nil {
			t.Fatal(err)
		}
		seen[page.Content] = true
	}
	if len(seen) != n {
		t.Errorf("versions hold %d distinct uploads, want %d", len(seen), n)
	}
	blob, _ := svc.Blob(ctx, jane.ID, "jane", "app", "web", "same.txt")
	latest, _ := svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "same.txt", n)
	if !strings.HasPrefix(blob.Content, "version ") || blob.Content != latest.Content {
		t.Errorf("current content %q, latest version %q", blob.Content, latest.Content)
	}
}
