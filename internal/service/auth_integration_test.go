package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/repository"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

// TestAuthLifecycleWithPostgres runs registration, login, password change,
// expiry and logout against the real repositories.
func TestAuthLifecycleWithPostgres(t *testing.T) {
	db := testutil.TestDB(t)
	ctx := context.Background()
	hasher, _ := auth.NewPasswordHasher(bcrypt.MinCost)
	clock := testutil.NewClock(time.Now())
	logger := testutil.DiscardLogger()
	users, sessions := repository.NewUserRepository(db), repository.NewSessionRepository(db)
	authSvc := service.NewAuthService(users, sessions, hasher, time.Hour, logger, service.WithClock(clock.Now))
	account := service.NewAccountService(users, sessions, hasher, logger, service.WithClock(clock.Now))

	u, err := authSvc.Register(ctx, service.RegisterInput{
		Username: "Pat", Email: "Pat@Example.com", Password: "secret123", ConfirmPassword: "secret123",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = authSvc.Register(ctx, service.RegisterInput{
		Username: "pat", Email: "other@example.com", Password: "secret123", ConfirmPassword: "secret123",
	})
	var ve *service.ValidationError
	if !errors.As(err, &ve) || ve.Fields["username"] == "" {
		t.Fatalf("duplicate username: %v", err)
	}

	if _, err := authSvc.Login(ctx, "pat", "wrong1234", service.ClientInfo{}); !errors.Is(err, service.ErrInvalidCredentials) {
		t.Errorf("bad password: %v", err)
	}
	a, err := authSvc.Login(ctx, "PAT", "secret123", service.ClientInfo{IPAddress: "127.0.0.1", UserAgent: "go-test"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := authSvc.Login(ctx, "pat@example.com", "secret123", service.ClientInfo{})
	if err != nil {
		t.Fatal(err)
	}

	if err := account.ChangePassword(ctx, u.ID, a.Session.ID, service.PasswordInput{
		Current: "secret123", New: "newsecret456", Confirm: "newsecret456",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := authSvc.Authenticate(ctx, b.Token); !errors.Is(err, service.ErrSessionInvalid) {
		t.Errorf("other session should be revoked: %v", err)
	}
	if _, _, err := authSvc.Authenticate(ctx, a.Token); err != nil {
		t.Errorf("current session should survive: %v", err)
	}

	clock.Advance(time.Hour)
	if _, _, err := authSvc.Authenticate(ctx, a.Token); !errors.Is(err, service.ErrSessionExpired) {
		t.Errorf("expected expiry, got %v", err)
	}

	c, err := authSvc.Login(ctx, "pat", "newsecret456", service.ClientInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if err := authSvc.Logout(ctx, c.Token); err != nil {
		t.Fatal(err)
	}
	if _, _, err := authSvc.Authenticate(ctx, c.Token); !errors.Is(err, service.ErrSessionInvalid) {
		t.Errorf("after logout: %v", err)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Errorf("%d sessions remain, want 0", n)
	}
}
