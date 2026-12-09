package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/nexusknox/devvault/internal/auth"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// ErrCannotRevokeCurrent is returned when a user tries to revoke the session
// they are using; logging out is the way to do that.
var ErrCannotRevokeCurrent = errors.New("cannot revoke the current session")

// AccountService implements self-service account settings.
type AccountService struct {
	users    UserStore
	sessions SessionStore
	hasher   *auth.PasswordHasher
	now      func() time.Time
	logger   *slog.Logger
}

func NewAccountService(users UserStore, sessions SessionStore, hasher *auth.PasswordHasher,
	logger *slog.Logger, opts ...Option) *AccountService {
	o := applyOptions(opts)
	return &AccountService{users: users, sessions: sessions, hasher: hasher, now: o.now, logger: logger}
}

// ProfileInput holds editable profile fields.
type ProfileInput struct {
	FullName string
	Bio      string
}

// UpdateProfile validates and saves profile changes for userID.
func (s *AccountService) UpdateProfile(ctx context.Context, userID int64, in ProfileInput) error {
	in.FullName = strings.TrimSpace(in.FullName)
	in.Bio = strings.TrimSpace(strings.ReplaceAll(in.Bio, "\r\n", "\n"))

	v := validation.New()
	v.Check(validation.LengthBetween(in.FullName, 0, 100), "full_name", "Name must be at most 100 characters.")
	v.Check(validation.LengthBetween(in.Bio, 0, 500), "bio", "Bio must be at most 500 characters.")
	if !v.Valid() {
		return &ValidationError{Fields: v.Errors}
	}
	return s.users.UpdateProfile(ctx, userID, in.FullName, in.Bio)
}

// PasswordInput is the change-password form.
type PasswordInput struct {
	Current string
	New     string
	Confirm string
}

// ChangePassword verifies the current password, stores the new one and
// signs out every other session of the user. currentSessionID is kept so
// the user stays signed in on the device they used.
func (s *AccountService) ChangePassword(ctx context.Context, userID, currentSessionID int64, in PasswordInput) error {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if !s.hasher.Verify(u.PasswordHash, in.Current) {
		return fieldError("current_password", "Current password is incorrect.")
	}

	v := validation.New()
	if p := validation.PasswordProblem(in.New); p != "" {
		v.Add("new_password", p)
	}
	v.Check(in.New != in.Current, "new_password", "New password must be different from the current one.")
	v.Check(in.New == in.Confirm, "confirm_password", "Passwords do not match.")
	if !v.Valid() {
		return &ValidationError{Fields: v.Errors}
	}

	hash, err := s.hasher.Hash(in.New)
	if err != nil {
		return err
	}
	if err := s.users.UpdatePassword(ctx, userID, hash, s.now()); err != nil {
		return err
	}
	n, err := s.sessions.DeleteOthers(ctx, userID, currentSessionID)
	if err != nil {
		return err
	}
	s.logger.InfoContext(ctx, "password changed", "user_id", userID, "sessions_revoked", n)
	return nil
}

// Sessions returns the user's active sessions.
func (s *AccountService) Sessions(ctx context.Context, userID int64) ([]models.Session, error) {
	return s.sessions.ListByUser(ctx, userID, s.now())
}

// RevokeSession signs out one of the user's other sessions. Sessions owned
// by other users are reported as not found.
func (s *AccountService) RevokeSession(ctx context.Context, userID, sessionID, currentSessionID int64) error {
	if sessionID == currentSessionID {
		return ErrCannotRevokeCurrent
	}
	return s.sessions.DeleteForUser(ctx, sessionID, userID)
}

// RevokeOtherSessions signs out every session except the current one.
func (s *AccountService) RevokeOtherSessions(ctx context.Context, userID, currentSessionID int64) (int64, error) {
	return s.sessions.DeleteOthers(ctx, userID, currentSessionID)
}
