package repository_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/testutil"
)

func newUser(username string) *models.User {
	return &models.User{
		Username: username, Email: strings.ToLower(username) + "@example.com", PasswordHash: "$2a$04$x",
		Role: models.RoleUser, Status: models.UserActive,
	}
}

func TestUserRepository(t *testing.T) {
	db := testutil.TestDB(t)
	repo := repository.NewUserRepository(db)
	ctx := context.Background()

	u := newUser("Jane-Dev")
	if err := repo.Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.CreatedAt.IsZero() || u.PasswordChangedAt.IsZero() {
		t.Fatalf("ID/timestamps not populated: %+v", u)
	}

	dupEmail := newUser("other")
	dupEmail.Email = u.Email
	if err := repo.Create(ctx, dupEmail); !errors.Is(err, models.ErrDuplicateEmail) {
		t.Errorf("duplicate email: %v", err)
	}
	dupName := newUser("JANE-DEV")
	dupName.Email = "x@example.com"
	if err := repo.Create(ctx, dupName); !errors.Is(err, models.ErrDuplicateUsername) {
		t.Errorf("duplicate username (case-insensitive): %v", err)
	}

	for name, bad := range map[string]*models.User{
		"upper-case email": {Username: "abc", Email: "ABC@example.com", PasswordHash: "h", Role: models.RoleUser, Status: models.UserActive},
		"invalid username": {Username: "a--b", Email: "ab@example.com", PasswordHash: "h", Role: models.RoleUser, Status: models.UserActive},
		"unknown role":     {Username: "abcd", Email: "abcd@example.com", PasswordHash: "h", Role: "owner", Status: models.UserActive},
	} {
		if err := repo.Create(ctx, bad); err == nil {
			t.Errorf("%s should be rejected by the schema", name)
		}
	}

	got, err := repo.GetByUsername(ctx, "jane-dev")
	if err != nil || got.ID != u.ID || got.Username != "Jane-Dev" {
		t.Fatalf("GetByUsername: %+v %v", got, err)
	}
	if got, err := repo.GetByEmail(ctx, "jane-dev@example.com"); err != nil || got.ID != u.ID {
		t.Fatalf("GetByEmail: %v", err)
	}
	if _, err := repo.GetByID(ctx, 999999); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("missing user: %v", err)
	}

	before := got.UpdatedAt
	time.Sleep(10 * time.Millisecond)
	if err := repo.UpdateProfile(ctx, u.ID, "Jane Q", "Gopher"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := repo.UpdatePassword(ctx, u.ID, "$2a$04$new", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateLastLogin(ctx, u.ID, now); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetByID(ctx, u.ID)
	if got.FullName != "Jane Q" || got.Bio != "Gopher" || got.PasswordHash != "$2a$04$new" ||
		!got.PasswordChangedAt.Equal(now) || got.LastLoginAt == nil || !got.LastLoginAt.Equal(now) {
		t.Errorf("updates not persisted: %+v", got)
	}
	if !got.UpdatedAt.After(before) {
		t.Error("updated_at trigger did not fire")
	}
	if err := repo.UpdateProfile(ctx, 999999, "x", ""); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("updating missing user: %v", err)
	}

	repo.Create(ctx, newUser("second"))
	if n, err := repo.Count(ctx); err != nil || n != 2 {
		t.Errorf("Count = %d, %v", n, err)
	}
	list, err := repo.List(ctx, 1, 0)
	if err != nil || len(list) != 1 || list[0].Username != "second" {
		t.Errorf("List page 1 = %+v, %v", list, err)
	}
	list, _ = repo.List(ctx, 1, 1)
	if len(list) != 1 || list[0].Username != "Jane-Dev" {
		t.Errorf("List page 2 = %+v", list)
	}
}

func TestSessionRepository(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	sessions := repository.NewSessionRepository(db)
	ctx := context.Background()

	jane, bob := newUser("jane"), newUser("bob")
	users.Create(ctx, jane)
	users.Create(ctx, bob)

	now := time.Now()
	mk := func(userID int64, ttl time.Duration) (*models.Session, []byte) {
		_, hash, _ := auth.NewToken()
		s := &models.Session{TokenHash: hash, UserID: userID, ExpiresAt: now.Add(ttl), LastSeenAt: now, UserAgent: "test"}
		if err := sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s, hash
	}
	s1, h1 := mk(jane.ID, time.Hour)
	s2, _ := mk(jane.ID, time.Hour)
	_, hOld := mk(jane.ID, time.Minute)
	sBob, _ := mk(bob.ID, time.Hour)

	got, err := sessions.GetByTokenHash(ctx, h1)
	if err != nil || got.ID != s1.ID || got.UserAgent != "test" {
		t.Fatalf("GetByTokenHash: %+v %v", got, err)
	}

	later := now.Add(10 * time.Minute)
	if err := sessions.Touch(ctx, s2.ID, later); err != nil {
		t.Fatal(err)
	}
	list, err := sessions.ListByUser(ctx, jane.ID, now.Add(2*time.Minute))
	if err != nil || len(list) != 2 || list[0].ID != s2.ID {
		t.Fatalf("ListByUser should return 2 live sessions, most recent first: %+v %v", list, err)
	}

	if err := sessions.DeleteForUser(ctx, sBob.ID, jane.ID); !errors.Is(err, models.ErrNotFound) {
		t.Errorf("deleting another user's session: %v", err)
	}
	if n, err := sessions.DeleteExpired(ctx, now.Add(2*time.Minute)); err != nil || n != 1 {
		t.Errorf("DeleteExpired = %d, %v", n, err)
	}
	if _, err := sessions.GetByTokenHash(ctx, hOld); !errors.Is(err, models.ErrNotFound) {
		t.Error("expired session should be gone")
	}
	if n, err := sessions.DeleteOthers(ctx, jane.ID, s1.ID); err != nil || n != 1 {
		t.Errorf("DeleteOthers = %d, %v", n, err)
	}
	if _, err := sessions.GetByTokenHash(ctx, h1); err != nil {
		t.Error("kept session was deleted")
	}
	if err := sessions.DeleteForUser(ctx, s1.ID, jane.ID); err != nil {
		t.Errorf("DeleteForUser own session: %v", err)
	}
	if _, err := sessions.GetByTokenHash(ctx, h1); !errors.Is(err, models.ErrNotFound) {
		t.Error("session still present after DeleteForUser")
	}
	if list, _ := sessions.ListByUser(ctx, bob.ID, now); len(list) != 1 {
		t.Error("bob's session must be untouched")
	}
}

func TestSessionsCascadeOnUserDelete(t *testing.T) {
	db := testutil.TestDB(t)
	users := repository.NewUserRepository(db)
	sessions := repository.NewSessionRepository(db)
	ctx := context.Background()

	u := newUser("gone")
	users.Create(ctx, u)
	_, hash, _ := auth.NewToken()
	sessions.Create(ctx, &models.Session{TokenHash: hash, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour), LastSeenAt: time.Now()})

	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.GetByTokenHash(ctx, hash); !errors.Is(err, models.ErrNotFound) {
		t.Error("session should be deleted with its user")
	}
}
