package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// touchInterval limits how often a session's last_seen_at is written, so
// browsing does not cause a database write on every request.
const touchInterval = 5 * time.Minute

// AuthService implements registration, login, logout and session checks.
type AuthService struct {
	users      UserStore
	sessions   SessionStore
	hasher     *auth.PasswordHasher
	sessionTTL time.Duration
	now        func() time.Time
	logger     *slog.Logger
}

// Option customizes a service.
type Option func(*options)

type options struct {
	now func() time.Time
}

// WithClock overrides the time source (used by tests for expiry).
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

func applyOptions(opts []Option) options {
	o := options{now: time.Now}
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

// NewAuthService builds an AuthService.
func NewAuthService(users UserStore, sessions SessionStore, hasher *auth.PasswordHasher,
	sessionTTL time.Duration, logger *slog.Logger, opts ...Option) *AuthService {
	o := applyOptions(opts)
	return &AuthService{
		users:      users,
		sessions:   sessions,
		hasher:     hasher,
		sessionTTL: sessionTTL,
		now:        o.now,
		logger:     logger,
	}
}

// RegisterInput is the data submitted on the registration form.
type RegisterInput struct {
	Username        string
	Email           string
	FullName        string
	Password        string
	ConfirmPassword string
}

// Register validates input and creates a new active account with the
// ordinary user role.
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*models.User, error) {
	return s.create(ctx, in, models.RoleUser)
}

// CreateAdmin creates an administrator account. It is used by the CLI only.
func (s *AuthService) CreateAdmin(ctx context.Context, in RegisterInput) (*models.User, error) {
	in.ConfirmPassword = in.Password
	return s.create(ctx, in, models.RoleAdmin)
}

func (s *AuthService) create(ctx context.Context, in RegisterInput, role models.Role) (*models.User, error) {
	in.Username = strings.TrimSpace(in.Username)
	in.Email = validation.NormalizeEmail(in.Email)
	in.FullName = strings.TrimSpace(in.FullName)

	v := validation.New()
	if p := validation.UsernameProblem(in.Username); p != "" {
		v.Add("username", p)
	}
	v.Check(validation.IsEmail(in.Email), "email", "Enter a valid email address.")
	v.Check(validation.LengthBetween(in.FullName, 0, 100), "full_name", "Name must be at most 100 characters.")
	if p := validation.PasswordProblem(in.Password); p != "" {
		v.Add("password", p)
	}
	v.Check(in.Password == in.ConfirmPassword, "confirm_password", "Passwords do not match.")
	if !v.Valid() {
		return nil, &ValidationError{Fields: v.Errors}
	}

	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return nil, err
	}
	u := &models.User{
		Username:     in.Username,
		Email:        in.Email,
		FullName:     in.FullName,
		PasswordHash: hash,
		Role:         role,
		Status:       models.UserActive,
	}
	switch err := s.users.Create(ctx, u); {
	case errors.Is(err, models.ErrDuplicateEmail):
		return nil, fieldError("email", "An account with this email already exists.")
	case errors.Is(err, models.ErrDuplicateUsername):
		return nil, fieldError("username", "This username is already taken.")
	case err != nil:
		return nil, err
	}
	s.logger.InfoContext(ctx, "user registered", "user_id", u.ID, "role", u.Role)
	return u, nil
}

// ClientInfo describes the client creating a session.
type ClientInfo struct {
	IPAddress string
	UserAgent string
}

// LoginResult is returned on successful login. Token goes into the cookie.
type LoginResult struct {
	User      *models.User
	Session   *models.Session
	Token     string
	ExpiresAt time.Time
}

// Login verifies credentials and creates a new session. identifier may be
// an email address or a username.
func (s *AuthService) Login(ctx context.Context, identifier, password string, client ClientInfo) (*LoginResult, error) {
	u, err := s.lookup(ctx, identifier)
	if errors.Is(err, models.ErrNotFound) {
		s.hasher.SimulateVerify(password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if !s.hasher.Verify(u.PasswordHash, password) {
		s.logger.InfoContext(ctx, "failed login", "user_id", u.ID)
		return nil, ErrInvalidCredentials
	}
	// Reveal suspension only after a correct password, so it cannot be used
	// to probe which accounts exist.
	if !u.IsActive() {
		return nil, ErrAccountSuspended
	}

	sess, token, err := s.newSession(ctx, u.ID, client)
	if err != nil {
		return nil, err
	}
	if err := s.users.UpdateLastLogin(ctx, u.ID, s.now()); err != nil {
		s.logger.WarnContext(ctx, "could not record last login", "user_id", u.ID, "err", err)
	}
	s.logger.InfoContext(ctx, "user logged in", "user_id", u.ID)
	return &LoginResult{User: u, Session: sess, Token: token, ExpiresAt: sess.ExpiresAt}, nil
}

func (s *AuthService) lookup(ctx context.Context, identifier string) (*models.User, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, models.ErrNotFound
	}
	if strings.Contains(identifier, "@") {
		return s.users.GetByEmail(ctx, validation.NormalizeEmail(identifier))
	}
	return s.users.GetByUsername(ctx, identifier)
}

func (s *AuthService) newSession(ctx context.Context, userID int64, client ClientInfo) (*models.Session, string, error) {
	token, hash, err := auth.NewToken()
	if err != nil {
		return nil, "", fmt.Errorf("generate session token: %w", err)
	}
	now := s.now()
	sess := &models.Session{
		TokenHash:  hash,
		UserID:     userID,
		IPAddress:  truncate(client.IPAddress, 64),
		UserAgent:  truncate(client.UserAgent, 512),
		ExpiresAt:  now.Add(s.sessionTTL),
		LastSeenAt: now,
	}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return nil, "", err
	}
	return sess, token, nil
}

// Authenticate resolves a session token to its user. Expired sessions and
// sessions of suspended users are deleted and rejected.
func (s *AuthService) Authenticate(ctx context.Context, token string) (*models.User, *models.Session, error) {
	hash, err := auth.ParseToken(token)
	if err != nil {
		return nil, nil, ErrSessionInvalid
	}
	sess, err := s.sessions.GetByTokenHash(ctx, hash)
	if errors.Is(err, models.ErrNotFound) {
		return nil, nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	if !now.Before(sess.ExpiresAt) {
		s.deleteSession(ctx, hash)
		return nil, nil, ErrSessionExpired
	}

	u, err := s.users.GetByID(ctx, sess.UserID)
	if errors.Is(err, models.ErrNotFound) {
		s.deleteSession(ctx, hash)
		return nil, nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, nil, err
	}
	if !u.IsActive() {
		s.deleteSession(ctx, hash)
		return nil, nil, ErrAccountSuspended
	}

	if now.Sub(sess.LastSeenAt) >= touchInterval {
		if err := s.sessions.Touch(ctx, sess.ID, now); err != nil {
			s.logger.WarnContext(ctx, "could not update session activity", "err", err)
		} else {
			sess.LastSeenAt = now
		}
	}
	return u, sess, nil
}

// Logout deletes the session for token. Unknown or malformed tokens are ignored.
func (s *AuthService) Logout(ctx context.Context, token string) error {
	hash, err := auth.ParseToken(token)
	if err != nil {
		return nil
	}
	return s.sessions.DeleteByTokenHash(ctx, hash)
}

// CleanupExpiredSessions removes all expired sessions.
func (s *AuthService) CleanupExpiredSessions(ctx context.Context) (int64, error) {
	return s.sessions.DeleteExpired(ctx, s.now())
}

func (s *AuthService) deleteSession(ctx context.Context, hash []byte) {
	if err := s.sessions.DeleteByTokenHash(ctx, hash); err != nil {
		s.logger.WarnContext(ctx, "could not delete session", "err", err)
	}
}
