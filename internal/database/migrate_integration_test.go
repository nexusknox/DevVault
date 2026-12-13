package database_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/nexusknox/devvault/internal/database"
	"github.com/nexusknox/devvault/internal/testutil"
	"github.com/nexusknox/devvault/migrations"
)

func TestMigrationsRoundTrip(t *testing.T) {
	db := testutil.TestDB(t) // already migrated up
	ctx := context.Background()
	m, err := database.NewMigrator(db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}

	applied, err := m.Up(ctx)
	if err != nil || len(applied) != 0 {
		t.Fatalf("second Up applied %d migrations (%v), want 0", len(applied), err)
	}

	// Roll everything back, then forward again.
	for {
		mig, err := m.Down(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if mig == nil {
			break
		}
	}
	var exists bool
	db.QueryRowContext(ctx, `SELECT to_regclass('public.users') IS NOT NULL`).Scan(&exists)
	if exists {
		t.Error("users table should be dropped after rolling back")
	}

	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range status {
		if s.AppliedAt == nil {
			t.Errorf("migration %d not applied", s.Version)
		}
	}
}

func TestMigrationChecksumMismatch(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `UPDATE schema_migrations SET checksum = 'tampered' WHERE version = 1`); err != nil {
		t.Fatal(err)
	}
	m, _ := database.NewMigrator(db, migrations.FS)
	if _, err := m.Up(ctx); err == nil {
		t.Error("expected error for modified migration")
	}
}

func TestOrganizationsMigrationRollsBackCleanly(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	m, _ := database.NewMigrator(db, migrations.FS)

	if _, err := db.ExecContext(ctx, `INSERT INTO users (username, email, password_hash) VALUES ('keep', 'keep@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	// Roll back until migration 0002 and everything after it is undone.
	for {
		var applied int
		db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version >= 2`).Scan(&applied)
		if applied == 0 {
			break
		}
		if _, err := m.Down(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var orgs, trigger bool
	db.QueryRowContext(ctx, `SELECT to_regclass('public.organizations') IS NOT NULL`).Scan(&orgs)
	db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'users_namespace')`).Scan(&trigger)
	if orgs || trigger {
		t.Errorf("organizations table (%v) or users_namespace trigger (%v) left behind", orgs, trigger)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	if n != 1 {
		t.Error("rolling back organizations must keep users")
	}
	// Users can still be created without the namespace trigger.
	if _, err := db.ExecContext(ctx, `INSERT INTO users (username, email, password_hash) VALUES ('more', 'more@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestProjectsMigrationRollsBackCleanly(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	m, _ := database.NewMigrator(db, migrations.FS)

	if _, err := db.ExecContext(ctx, `INSERT INTO users (username, email, password_hash) VALUES ('keep', 'keep@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO organizations (slug, display_name) VALUES ('acme', 'Acme')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO projects (owner_user_id, name) SELECT id, 'app' FROM users`); err != nil {
		t.Fatal(err)
	}
	for {
		var applied int
		db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version >= 3`).Scan(&applied)
		if applied == 0 {
			break
		}
		if _, err := m.Down(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"projects", "project_members", "project_activity", "repositories", "repository_directories", "repository_files"} {
		var exists bool
		db.QueryRowContext(ctx, `SELECT to_regclass('public.'||$1) IS NOT NULL`, table).Scan(&exists)
		if exists {
			t.Errorf("table %s left behind", table)
		}
	}
	var users, orgs int
	db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users)
	db.QueryRowContext(ctx, `SELECT count(*) FROM organizations`).Scan(&orgs)
	if users != 1 || orgs != 1 {
		t.Errorf("rolling back projects must keep users (%d) and organizations (%d)", users, orgs)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}

// rollBackTo undoes migrations until none at or after version are applied.
func rollBackTo(t *testing.T, ctx context.Context, db *sql.DB, m *database.Migrator, version int) {
	t.Helper()
	for {
		var applied int
		db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version >= $1`, version).Scan(&applied)
		if applied == 0 {
			return
		}
		if _, err := m.Down(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// Files uploaded before Phase 4 must get a version 1 that matches their
// current contents, attributed to their last uploader.
func TestFileVersionsMigrationBackfillsExistingFiles(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	m, _ := database.NewMigrator(db, migrations.FS)
	rollBackTo(t, ctx, db, m, 4)

	sum := strings.Repeat("a", 64)
	_, err := db.ExecContext(ctx, `
		INSERT INTO users (username, email, password_hash) VALUES ('jane', 'jane@example.com', 'x');
		INSERT INTO projects (owner_user_id, name) SELECT id, 'app' FROM users;
		INSERT INTO repositories (project_id, name) SELECT id, 'web' FROM projects;
		INSERT INTO repository_files (repository_id, name, path, storage_key, size_bytes, content_type, is_text, sha256, created_by, updated_by, updated_at)
		SELECT r.id, f.name, f.name, 'repos/1/' || f.name, f.size, 'text/plain; charset=utf-8', true, '`+sum+`', u.id, u.id, '2026-03-01T10:00:00Z'
		FROM repositories r, users u, (VALUES ('a.txt', 3), ('b.txt', 5)) AS f(name, size)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT f.path, f.version, v.version, v.storage_key = f.storage_key, v.size_bytes = f.size_bytes, v.sha256 = f.sha256,
		       v.author_id = f.updated_by, v.created_at = f.updated_at, v.message
		FROM repository_files f JOIN file_versions v ON v.file_id = f.id ORDER BY f.path`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var path, msg string
		var fileVersion, version int
		var sameKey, sameSize, sameSum, sameAuthor, sameTime bool
		if err := rows.Scan(&path, &fileVersion, &version, &sameKey, &sameSize, &sameSum, &sameAuthor, &sameTime, &msg); err != nil {
			t.Fatal(err)
		}
		if fileVersion != 1 || version != 1 || !sameKey || !sameSize || !sameSum || !sameAuthor || !sameTime || msg == "" {
			t.Errorf("%s: backfilled version does not match the file: v%d/v%d key=%v size=%v sum=%v author=%v time=%v %q",
				path, fileVersion, version, sameKey, sameSize, sameSum, sameAuthor, sameTime, msg)
		}
		n++
	}
	if n != 2 {
		t.Errorf("backfilled %d versions, want 2", n)
	}
}

func TestFileVersionsMigrationRollsBackCleanly(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	m, _ := database.NewMigrator(db, migrations.FS)
	rollBackTo(t, ctx, db, m, 4)

	var table, column bool
	db.QueryRowContext(ctx, `SELECT to_regclass('public.file_versions') IS NOT NULL`).Scan(&table)
	db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'repository_files' AND column_name = 'version')`).Scan(&column)
	if table || column {
		t.Errorf("file_versions table (%v) or repository_files.version (%v) left behind", table, column)
	}
	var files bool
	db.QueryRowContext(ctx, `SELECT to_regclass('public.repository_files') IS NOT NULL`).Scan(&files)
	if !files {
		t.Error("rolling back version history must keep repository_files")
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
