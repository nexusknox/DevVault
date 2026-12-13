package repository_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/testutil"
)

func TestFileVersions(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	users := repository.NewUserRepository(db)
	projects := repository.NewProjectRepository(db)

	jane, bob := createUser(t, users, "jane"), createUser(t, users, "bob")
	p := &models.Project{OwnerUserID: &jane.ID, Name: "app", Visibility: models.VisibilityPrivate}
	if err := projects.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{ProjectID: p.ID, Name: "web", Visibility: models.VisibilityPrivate}
	if err := projects.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	dir := &models.RepoDirectory{RepositoryID: repo.ID, Name: "src", Path: "src"}
	if err := projects.CreateDirectory(ctx, dir); err != nil {
		t.Fatal(err)
	}

	sum1, sum2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
	f := &models.RepoFile{RepositoryID: repo.ID, DirectoryID: &dir.ID, Name: "a.go", Path: "src/a.go", StorageKey: "repos/k1",
		Size: 3, ContentType: "text/plain; charset=utf-8", IsText: true, SHA256: sum1, CreatedBy: &jane.ID}
	if err := projects.CreateFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	if f.Version != 1 {
		t.Errorf("new file version = %d", f.Version)
	}
	v1 := &models.FileVersion{FileID: f.ID, Version: 1, StorageKey: "repos/k1", Size: 3, ContentType: f.ContentType,
		IsText: true, SHA256: sum1, Message: "Add a.go", AuthorID: &jane.ID}
	if err := projects.CreateFileVersion(ctx, v1); err != nil || v1.ID == 0 || v1.CreatedAt.IsZero() {
		t.Fatalf("create v1: %+v %v", v1, err)
	}
	dup := *v1
	if err := projects.CreateFileVersion(ctx, &dup); !errors.Is(err, models.ErrDuplicateVersion) {
		t.Errorf("duplicate version number: %v", err)
	}
	for name, bad := range map[string]models.FileVersion{
		"version 0":        {FileID: f.ID, Version: 0, StorageKey: "k", ContentType: "x", SHA256: sum1},
		"bad checksum":     {FileID: f.ID, Version: 9, StorageKey: "k", ContentType: "x", SHA256: "nothex"},
		"long message":     {FileID: f.ID, Version: 9, StorageKey: "k", ContentType: "x", SHA256: sum1, Message: strings.Repeat("m", 501)},
		"restore forwards": {FileID: f.ID, Version: 9, StorageKey: "k", ContentType: "x", SHA256: sum1, RestoredFrom: ptr(9)},
		"unknown file":     {FileID: 999999, Version: 1, StorageKey: "k", ContentType: "x", SHA256: sum1},
	} {
		if err := projects.CreateFileVersion(ctx, &bad); err == nil {
			t.Errorf("%s accepted by the schema", name)
		}
	}

	// Version 2 replaces the contents; version 3 restores version 1 and
	// shares its storage key.
	v2 := &models.FileVersion{FileID: f.ID, Version: 2, StorageKey: "repos/k2", Size: 4, ContentType: "image/png",
		SHA256: sum2, Message: "Replace", AuthorID: &bob.ID}
	v3 := &models.FileVersion{FileID: f.ID, Version: 3, StorageKey: "repos/k1", Size: 3, ContentType: f.ContentType,
		IsText: true, SHA256: sum1, Message: "Restore", RestoredFrom: ptr(1), AuthorID: &bob.ID}
	for _, v := range []*models.FileVersion{v2, v3} {
		if err := projects.CreateFileVersion(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	f.Version, f.UpdatedBy = 3, &bob.ID
	if err := projects.UpdateFileContent(ctx, f); err != nil {
		t.Fatal(err)
	}
	if got, _ := projects.GetFile(ctx, repo.ID, "src/a.go"); got.Version != 3 || got.UpdatedByName != "bob" {
		t.Errorf("file after restore: %+v", got)
	}

	list, err := projects.ListFileVersions(ctx, f.ID)
	if err != nil || len(list) != 3 || list[0].Version != 3 || list[2].Version != 1 {
		t.Fatalf("ListFileVersions: %+v %v", list, err)
	}
	if list[0].RestoredFrom == nil || *list[0].RestoredFrom != 1 || list[0].AuthorName != "bob" || list[2].AuthorName != "jane" {
		t.Errorf("newest version: %+v", list[0])
	}
	got, err := projects.GetFileVersion(ctx, f.ID, 2)
	if err != nil || got.StorageKey != "repos/k2" || got.IsText || got.ContentType != "image/png" || got.Message != "Replace" || got.RestoredFrom != nil {
		t.Errorf("GetFileVersion: %+v %v", got, err)
	}
	if _, err := projects.GetFileVersion(ctx, f.ID, 4); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("missing version: %v", err)
	}

	// Every key of every version counts as referenced and is listed for
	// deletion with its file, directory, repository and project.
	ref, err := projects.ReferencedStorageKeys(ctx, []string{"repos/k1", "repos/k2", "repos/gone"})
	if err != nil || !ref["repos/k1"] || !ref["repos/k2"] || ref["repos/gone"] {
		t.Errorf("ReferencedStorageKeys: %v %v", ref, err)
	}
	want := []string{"repos/k1", "repos/k2"}
	for name, list := range map[string]func() ([]string, error){
		"file":       func() ([]string, error) { return projects.StorageKeysForFile(ctx, f.ID) },
		"directory":  func() ([]string, error) { return projects.StorageKeysUnder(ctx, repo.ID, "src") },
		"repository": func() ([]string, error) { return projects.StorageKeysForRepository(ctx, repo.ID) },
		"project":    func() ([]string, error) { return projects.StorageKeysForProject(ctx, p.ID) },
	} {
		keys, err := list()
		sort.Strings(keys)
		if err != nil || strings.Join(keys, ",") != strings.Join(want, ",") {
			t.Errorf("%s keys: %v %v", name, keys, err)
		}
	}

	// Deleting a user keeps the history but forgets the author.
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := projects.GetFileVersion(ctx, f.ID, 2); got.AuthorID != nil || got.AuthorName != "" {
		t.Errorf("version of a deleted author: %+v", got)
	}

	// Deleting the file deletes its history.
	if err := projects.DeleteFile(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := projects.ListFileVersions(ctx, f.ID); len(list) != 0 {
		t.Errorf("versions of a deleted file: %+v", list)
	}
	if ref, _ := projects.ReferencedStorageKeys(ctx, want); len(ref) != 0 {
		t.Errorf("keys still referenced after deleting the file: %v", ref)
	}
}

func ptr(n int) *int { return &n }
