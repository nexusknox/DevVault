package service_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/nexusknox/devvault/internal/diff"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
)

const pngData = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"

func TestUploadsRecordVersions(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob := f.user(t, "jane"), f.user(t, "bob")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	if err := f.svc.AddMember(ctx, jane.ID, "jane", "app", service.MemberInput{Username: "bob", Role: models.ProjectRoleWrite}); err != nil {
		t.Fatal(err)
	}
	up := func(u *models.User, message, content string) *service.UploadResult {
		t.Helper()
		res, err := f.svc.Upload(ctx, u.ID, "jane", "app", "web", "", message, uploads("a.txt", content))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if res := up(jane, "", "one\n"); len(res.Created) != 1 {
		t.Fatalf("first upload: %+v", res)
	}
	f.clock.Advance(1)
	if res := up(bob, "  Fix\nthe   typo ", "two\n"); len(res.Updated) != 1 {
		t.Fatalf("second upload: %+v", res)
	}
	keys := len(f.files.Keys())
	if res := up(bob, "", "two\n"); len(res.Unchanged) != 1 || len(res.Updated) != 0 {
		t.Errorf("identical upload: %+v", res)
	}
	if got := len(f.files.Keys()); got != keys {
		t.Errorf("identical upload stored contents: %d keys, want %d", got, keys)
	}
	if keys != 2 {
		t.Errorf("stored contents after two versions: %d", keys)
	}

	h, err := f.svc.History(ctx, jane.ID, "jane", "app", "web", "A.TXT")
	if err != nil || len(h.Versions) != 2 || h.File.Version != 2 {
		t.Fatalf("history: %+v %v", h, err)
	}
	v2, v1 := h.Versions[0], h.Versions[1]
	if v2.Version != 2 || v2.AuthorName != "bob" || v2.Message != "Fix the typo" || v2.Size != 4 || v2.RestoredFrom != nil {
		t.Errorf("v2: %+v", v2)
	}
	if v1.Version != 1 || v1.AuthorName != "jane" || v1.Message != "Add a.txt" || v1.StorageKey == v2.StorageKey {
		t.Errorf("v1: %+v", v1)
	}
	if !h.CanRestore() {
		t.Error("the owner should be able to restore")
	}

	page, err := f.svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "a.txt", 1)
	if err != nil || page.Content != "one\n" || page.Version.Version != 1 || page.File.Version != 2 {
		t.Errorf("version 1: %+v %v", page, err)
	}
	r, file, v, err := f.svc.OpenVersion(ctx, jane.ID, "jane", "app", "web", "a.txt", 1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "one\n" || file.Name != "a.txt" || v.Version != 1 {
		t.Errorf("download of version 1: %q", b)
	}
	for _, n := range []int{0, -1, 3} {
		if _, err := f.svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "a.txt", n); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("version %d: %v", n, err)
		}
	}

	long := strings.Repeat("x", models.MaxVersionMessage+1)
	if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", long, uploads("a.txt", "three")); fieldErrors(t, err)["message"] == "" {
		t.Errorf("long message: %v", err)
	}
}

func TestCompareVersions(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPublic)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPublic)
	for _, c := range []string{"a\nb\nc\n", "a\nB\nc\n<script>\n", pngData, "a\nb\nc\n"} {
		if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("f.txt", c)); err != nil {
			t.Fatal(err)
		}
	}
	cmp := func(from, to int) *service.ComparePage {
		t.Helper()
		// Anonymous visitors can compare versions of public files.
		page, err := f.svc.Compare(ctx, 0, "jane", "app", "web", "f.txt", from, to)
		if err != nil {
			t.Fatalf("compare %d..%d: %v", from, to, err)
		}
		return page
	}

	page := cmp(1, 2)
	if page.Diff == nil || page.Diff.Added != 2 || page.Diff.Removed != 1 || len(page.Hunks) != 1 || page.FromVersion() != 1 {
		t.Fatalf("v1..v2: %+v", page)
	}
	var added []string
	for _, l := range page.Diff.Lines {
		if l.Op == diff.Insert {
			added = append(added, l.Text)
		}
	}
	if strings.Join(added, ",") != "B,<script>" {
		t.Errorf("added lines: %q", added)
	}
	if page := cmp(0, 1); page.Diff == nil || page.Diff.Added != 3 || page.From != nil {
		t.Errorf("against an empty file: %+v", page)
	}
	if page := cmp(-1, 2); page.From.Version != 1 || page.To.Version != 2 {
		t.Errorf("defaults to the previous version: %+v", page)
	}
	if page := cmp(-1, 0); page.To.Version != 4 || page.From.Version != 3 || !page.Binary || page.Diff != nil {
		t.Errorf("binary change: %+v", page)
	}
	if page := cmp(2, 3); !page.Binary {
		t.Errorf("text to binary: %+v", page)
	}
	if page := cmp(1, 4); !page.Identical || page.Diff != nil {
		t.Errorf("identical contents: %+v", page)
	}
	if page := cmp(2, 1); page.Diff == nil || page.Diff.Removed != 2 {
		t.Errorf("newer to older: %+v", page)
	}
	for _, c := range [][2]int{{1, 9}, {9, 1}, {-2, 1}, {1, -1}} {
		if _, err := f.svc.Compare(ctx, 0, "jane", "app", "web", "f.txt", c[0], c[1]); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("compare %v: %v", c, err)
		}
	}
	if _, err := f.svc.Compare(ctx, 0, "jane", "app", "web", "../f.txt", 1, 2); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("compare with a traversal path: %v", err)
	}
}

func TestCompareRefusesLargeFiles(t *testing.T) {
	f := newProjectFixtureWith(t, service.ProjectConfig{MaxFileSize: 4 << 20, MaxFilesPerUpload: 3})
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	upload := func(name, content string) {
		if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads(name, content)); err != nil {
			t.Fatal(err)
		}
	}
	upload("big.txt", "small\n")
	upload("big.txt", strings.Repeat("x", service.MaxDiffBytes+1))
	if page, err := f.svc.Compare(ctx, jane.ID, "jane", "app", "web", "big.txt", 1, 2); err != nil || !page.TooLarge || page.Diff != nil {
		t.Errorf("too many bytes: %+v %v", page, err)
	}
	upload("long.txt", "a\n")
	upload("long.txt", strings.Repeat("a\n", service.MaxDiffLines+1))
	if page, err := f.svc.Compare(ctx, jane.ID, "jane", "app", "web", "long.txt", 1, 2); err != nil || !page.TooLarge || page.Diff != nil {
		t.Errorf("too many lines: %+v %v", page, err)
	}
	upload("long.txt", strings.Repeat("a\n", service.MaxDiffLines))
	if page, err := f.svc.Compare(ctx, jane.ID, "jane", "app", "web", "long.txt", 1, 3); err != nil || page.TooLarge || page.Diff.Added != service.MaxDiffLines-1 {
		t.Errorf("at the line limit: %+v %v", page, err)
	}
}

func TestRestoreVersion(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane, bob, carol, dave := f.user(t, "jane"), f.user(t, "bob"), f.user(t, "carol"), f.user(t, "dave")
	p := f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	f.svc.AddMember(ctx, jane.ID, "jane", "app", service.MemberInput{Username: "bob", Role: models.ProjectRoleWrite})
	f.svc.AddMember(ctx, jane.ID, "jane", "app", service.MemberInput{Username: "carol", Role: models.ProjectRoleRead})
	for _, c := range []string{"one\n", "two\n", "three\n"} {
		if _, err := f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("a.txt", c)); err != nil {
			t.Fatal(err)
		}
	}
	keys := len(f.files.Keys())
	restore := func(u *models.User, version int, msg string) (*models.FileVersion, error) {
		return f.svc.RestoreVersion(ctx, u.ID, "jane", "app", "web", "a.txt", version, msg)
	}

	// Readers cannot restore; outsiders cannot even see the file.
	if _, err := restore(carol, 1, ""); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("reader restores: %v", err)
	}
	if _, err := restore(dave, 1, ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider restores: %v", err)
	}
	if _, err := f.svc.History(ctx, dave.ID, "jane", "app", "web", "a.txt"); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider sees history: %v", err)
	}
	if _, err := f.svc.Compare(ctx, dave.ID, "jane", "app", "web", "a.txt", 1, 2); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("outsider compares: %v", err)
	}
	if _, err := f.svc.RestoreVersion(ctx, 0, "jane", "app", "web", "a.txt", 1, ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("anonymous restore of a private file: %v", err)
	}
	if h, err := f.svc.History(ctx, carol.ID, "jane", "app", "web", "a.txt"); err != nil || h.CanRestore() {
		t.Errorf("reader history: %v, can restore %v", err, h != nil && h.CanRestore())
	}

	// The current version, and missing versions or files, cannot be restored.
	if _, err := restore(bob, 3, ""); fieldErrors(t, err)["version"] == "" {
		t.Errorf("restore the current version: %v", err)
	}
	for _, n := range []int{0, 4} {
		if _, err := restore(bob, n, ""); !errors.Is(err, models.ErrNotFound) {
			t.Errorf("restore version %d: %v", n, err)
		}
	}
	if _, err := f.svc.RestoreVersion(ctx, bob.ID, "jane", "app", "web", "missing.txt", 1, ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("restore a missing file: %v", err)
	}
	if _, err := restore(bob, 1, strings.Repeat("x", models.MaxVersionMessage+1)); fieldErrors(t, err)["message"] == "" {
		t.Errorf("long message: %v", err)
	}

	v, err := restore(bob, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != 4 || v.RestoredFrom == nil || *v.RestoredFrom != 1 || v.Message != "Restore version 1" || *v.AuthorID != bob.ID {
		t.Errorf("restored version: %+v", v)
	}
	blob, _ := f.svc.Blob(ctx, jane.ID, "jane", "app", "web", "a.txt")
	if blob.Content != "one\n" || blob.File.Version != 4 || blob.File.UpdatedByName != "bob" {
		t.Errorf("current file after restore: %q %+v", blob.Content, blob.File)
	}
	h, _ := f.svc.History(ctx, jane.ID, "jane", "app", "web", "a.txt")
	if len(h.Versions) != 4 || h.Versions[3].Version != 1 || h.Versions[1].Version != 3 {
		t.Errorf("history after restore: %+v", h.Versions)
	}
	if got := len(f.files.Keys()); got != keys {
		t.Errorf("restore stored new contents: %d keys, want %d", got, keys)
	}
	if acts := f.projects.Activity(p.ID); acts[0].Action != models.ActivityFileRestored || acts[0].Target != "web/a.txt" {
		t.Errorf("restore activity: %+v", acts[0])
	}
	// Version 1's contents are current again, so restoring it is a no-op.
	if _, err := restore(jane, 1, ""); fieldErrors(t, err)["version"] == "" {
		t.Errorf("restore identical contents: %v", err)
	}
	if v, err := restore(jane, 2, "Back to two"); err != nil || v.Message != "Back to two" || v.Version != 5 {
		t.Errorf("restore with a message: %+v %v", v, err)
	}

	// Archived repositories are read-only.
	if err := f.svc.SetRepoArchived(ctx, jane.ID, "jane", "app", "web", true); err != nil {
		t.Fatal(err)
	}
	if _, err := restore(jane, 3, ""); !errors.Is(err, service.ErrArchived) {
		t.Errorf("restore in an archived repository: %v", err)
	}
	if h, _ := f.svc.History(ctx, jane.ID, "jane", "app", "web", "a.txt"); h.CanRestore() {
		t.Error("archived repository offers restore")
	}
	f.svc.SetRepoArchived(ctx, jane.ID, "jane", "app", "web", false)

	// Deleting the file deletes every version's contents.
	if _, err := f.svc.DeletePath(ctx, jane.ID, "jane", "app", "web", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if keys := f.files.Keys(); len(keys) != 0 {
		t.Errorf("contents left after deleting the file: %v", keys)
	}
	if _, err := f.svc.VersionBlob(ctx, jane.ID, "jane", "app", "web", "a.txt", 1); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("version of a deleted file: %v", err)
	}
}

func TestDeletingDirectoriesAndRepositoriesRemovesAllVersions(t *testing.T) {
	f := newProjectFixture(t)
	ctx := context.Background()
	jane := f.user(t, "jane")
	f.project(t, jane, "jane", "app", models.VisibilityPrivate)
	f.repo(t, jane, "jane", "app", "web", models.VisibilityPrivate)
	f.svc.CreateDirectory(ctx, jane.ID, "jane", "app", "web", "", "src")
	for _, c := range []string{"1", "2", "3"} {
		f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "src", "", uploads("a.txt", c))
		f.svc.Upload(ctx, jane.ID, "jane", "app", "web", "", "", uploads("b.txt", c))
	}
	if n := len(f.files.Keys()); n != 6 {
		t.Fatalf("stored contents = %d, want 6", n)
	}
	if _, err := f.svc.DeletePath(ctx, jane.ID, "jane", "app", "web", "src"); err != nil {
		t.Fatal(err)
	}
	if n := len(f.files.Keys()); n != 3 {
		t.Errorf("stored contents after deleting src = %d, want 3", n)
	}
	if err := f.svc.DeleteRepo(ctx, jane.ID, "jane", "app", "web", "web"); err != nil {
		t.Fatal(err)
	}
	if keys := f.files.Keys(); len(keys) != 0 {
		t.Errorf("contents left after deleting the repository: %v", keys)
	}
}
