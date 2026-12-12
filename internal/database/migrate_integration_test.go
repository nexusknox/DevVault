package database_test

import (
	"context"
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
