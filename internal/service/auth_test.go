package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/testutil"
)

type fixture struct {
	auth     *service.AuthService
	account  *service.AccountService
	users    *testutil.MemoryUsers
	sessions *testutil.MemorySessions
	clock    *testutil.Clock
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	hasher, err := auth.NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	store := testutil.NewMemoryStore()
	clock := testutil.NewClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	logger := testutil.DiscardLogger()
	users, sessions := store.Users(), store.Sessions()
	return fixture{
		auth:     service.NewAuthService(users, sessions, hasher, time.Hour, logger, service.WithClock(clock.Now)),
		account:  service.NewAccountService(users, sessions, hasher, logger, service.WithClock(clock.Now)),
		users:    users,
		sessions: sessions,
		clock:    clock,
	}
}

func validInput() service.RegisterInput {
	return service.RegisterInput{
		Username:        "JaneDev",
		Email:           "Jane@Example.com",
		FullName:        "Jane Doe",
		Password:        "secret123",
		ConfirmPassword: "secret123",
	}
}

func fieldErrors(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve *service.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	return ve.Fields
}

func register(t *testing.T, f fixture) *models.User {
	t.Helper()
	u, err := f.auth.Register(context.Background(), validInput())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func login(t *testing.T, f fixture) *service.LoginResult {
	t.Helper()
	res, err := f.auth.Login(context.Background(), "jane@example.com", "secret123", service.ClientInfo{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRegisterCreatesUserWithHashedPassword(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	if u.ID == 0 || u.Username != "JaneDev" || u.Email != "jane@example.com" || u.Role != models.RoleUser || !u.IsActive() {
		t.Errorf("unexpected user: %+v", u)
	}
	if u.PasswordHash == "secret123" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("secret123")) != nil {
		t.Errorf("password not hashed correctly: %q", u.PasswordHash)
	}
}

func TestRegisterDuplicateEmail(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	in := validInput()
	in.Username = "someone-else"
	in.Email = "  JANE@example.COM "
	_, err := f.auth.Register(context.Background(), in)
	if fieldErrors(t, err)["email"] == "" {
		t.Error("expected email error for duplicate")
	}
}

func TestRegisterDuplicateUsernameIgnoresCase(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	in := validInput()
	in.Email = "other@example.com"
	in.Username = "janedev"
	_, err := f.auth.Register(context.Background(), in)
	if fieldErrors(t, err)["username"] == "" {
		t.Error("expected username error for duplicate")
	}
}

func TestRegisterValidation(t *testing.T) {
	f := newFixture(t)
	cases := map[string]func(*service.RegisterInput){
		"username":         func(in *service.RegisterInput) { in.Username = "-x" },
		"email":            func(in *service.RegisterInput) { in.Email = "nope" },
		"full_name":        func(in *service.RegisterInput) { in.FullName = strings.Repeat("a", 101) },
		"password":         func(in *service.RegisterInput) { in.Password, in.ConfirmPassword = "short", "short" },
		"confirm_password": func(in *service.RegisterInput) { in.ConfirmPassword = "different1" },
	}
	for field, mutate := range cases {
		t.Run(field, func(t *testing.T) {
			in := validInput()
			mutate(&in)
			_, err := f.auth.Register(context.Background(), in)
			if fieldErrors(t, err)[field] == "" {
				t.Errorf("expected error on %s", field)
			}
		})
	}
	reserved := validInput()
	reserved.Username = "admin"
	if _, err := f.auth.Register(context.Background(), reserved); fieldErrors(t, err)["username"] == "" {
		t.Error("reserved username accepted")
	}
}

func TestLoginWithEmailOrUsername(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	for _, id := range []string{"jane@example.com", " JANE@EXAMPLE.COM ", "JaneDev", "janedev"} {
		res, err := f.auth.Login(context.Background(), id, "secret123", service.ClientInfo{IPAddress: "1.2.3.4"})
		if err != nil {
			t.Fatalf("login as %q: %v", id, err)
		}
		if res.User.ID != u.ID || res.Token == "" || !res.ExpiresAt.Equal(f.clock.Now().Add(time.Hour)) {
			t.Errorf("login as %q: unexpected result %+v", id, res)
		}
	}
}

func TestLoginWithIncorrectCredentials(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ctx := context.Background()
	for _, c := range []struct{ id, pw string }{
		{"jane@example.com", "wrongpass1"},
		{"janedev", "wrongpass1"},
		{"nobody@example.com", "secret123"},
		{"nobody", "secret123"},
		{"", "secret123"},
	} {
		if _, err := f.auth.Login(ctx, c.id, c.pw, service.ClientInfo{}); !errors.Is(err, service.ErrInvalidCredentials) {
			t.Errorf("Login(%q) = %v", c.id, err)
		}
	}
	if f.sessions.Count() != 0 {
		t.Error("no session should be created on failed login")
	}
}

func TestLoginSuspendedUser(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	f.users.SetStatus(u.ID, models.UserSuspended)
	if _, err := f.auth.Login(context.Background(), "janedev", "secret123", service.ClientInfo{}); !errors.Is(err, service.ErrAccountSuspended) {
		t.Errorf("got %v", err)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ctx := context.Background()
	res := login(t, f)
	if err := f.auth.Logout(ctx, res.Token); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.auth.Authenticate(ctx, res.Token); !errors.Is(err, service.ErrSessionInvalid) {
		t.Errorf("expected invalid session after logout, got %v", err)
	}
	if err := f.auth.Logout(ctx, "garbage"); err != nil {
		t.Errorf("logout with malformed token should be a no-op, got %v", err)
	}
}

func TestSessionExpiration(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ctx := context.Background()
	res := login(t, f)

	f.clock.Advance(59 * time.Minute)
	if _, _, err := f.auth.Authenticate(ctx, res.Token); err != nil {
		t.Fatalf("session should still be valid: %v", err)
	}
	f.clock.Advance(time.Minute)
	if _, _, err := f.auth.Authenticate(ctx, res.Token); !errors.Is(err, service.ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired, got %v", err)
	}
	if f.sessions.Count() != 0 {
		t.Error("expired session should be deleted")
	}
}

func TestAuthenticateTouchesSessionPeriodically(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ctx := context.Background()
	res := login(t, f)
	start := res.Session.LastSeenAt

	f.clock.Advance(time.Minute)
	_, sess, _ := f.auth.Authenticate(ctx, res.Token)
	if !sess.LastSeenAt.Equal(start) {
		t.Error("last_seen_at should not be written within the touch interval")
	}
	f.clock.Advance(5 * time.Minute)
	_, sess, _ = f.auth.Authenticate(ctx, res.Token)
	if !sess.LastSeenAt.Equal(f.clock.Now()) {
		t.Errorf("last_seen_at = %v, want %v", sess.LastSeenAt, f.clock.Now())
	}
}

func TestAuthenticateRejectsSuspendedUser(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	res := login(t, f)
	f.users.SetStatus(u.ID, models.UserSuspended)
	if _, _, err := f.auth.Authenticate(context.Background(), res.Token); !errors.Is(err, service.ErrAccountSuspended) {
		t.Errorf("got %v", err)
	}
	if f.sessions.Count() != 0 {
		t.Error("suspended user's session should be deleted")
	}
}

func TestAuthenticateRejectsBadTokens(t *testing.T) {
	f := newFixture(t)
	unknown, _, _ := auth.NewToken()
	for _, tok := range []string{"", "not-a-token", unknown} {
		if _, _, err := f.auth.Authenticate(context.Background(), tok); !errors.Is(err, service.ErrSessionInvalid) {
			t.Errorf("Authenticate(%q) = %v", tok, err)
		}
	}
}

func TestCleanupExpiredSessions(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ctx := context.Background()
	login(t, f)
	f.clock.Advance(30 * time.Minute)
	login(t, f)
	f.clock.Advance(31 * time.Minute)

	n, err := f.auth.CleanupExpiredSessions(ctx)
	if err != nil || n != 1 || f.sessions.Count() != 1 {
		t.Fatalf("cleanup removed %d (err %v), remaining %d", n, err, f.sessions.Count())
	}
}

func TestCreateAdmin(t *testing.T) {
	f := newFixture(t)
	u, err := f.auth.CreateAdmin(context.Background(), service.RegisterInput{
		Username: "site-admin", Email: "admin@example.com", Password: "adminpass1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != models.RoleAdmin {
		t.Errorf("role = %s", u.Role)
	}
}

func TestLoginStoresSanitizedClientInfo(t *testing.T) {
	f := newFixture(t)
	register(t, f)
	ua := strings.Repeat("é", 400) + "\xff"
	res, err := f.auth.Login(context.Background(), "janedev", "secret123", service.ClientInfo{UserAgent: ua})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Session.UserAgent; len(got) > 512 || !strings.HasPrefix(got, "é") || strings.ContainsRune(got, '�') {
		t.Errorf("user agent not sanitized: len=%d", len(got))
	}
}
