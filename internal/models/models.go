// Package models defines the domain types shared across the application.
package models

import (
	"errors"
	"time"
)

// Role is a user's platform-wide role. Organization and project roles are
// modelled separately.
type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == RoleUser || r == RoleAdmin }

// Label returns a human-readable role name.
func (r Role) Label() string {
	switch r {
	case RoleAdmin:
		return "Administrator"
	case RoleUser:
		return "User"
	}
	return string(r)
}

// UserStatus controls whether an account can sign in.
type UserStatus string

const (
	UserActive    UserStatus = "active"
	UserSuspended UserStatus = "suspended"
)

// User is a registered account.
type User struct {
	ID                int64
	Username          string
	Email             string
	FullName          string
	Bio               string
	PasswordHash      string
	Role              Role
	Status            UserStatus
	LastLoginAt       *time.Time
	PasswordChangedAt time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// IsActive reports whether the user may sign in.
func (u *User) IsActive() bool { return u.Status == UserActive }

// DisplayName returns the full name, falling back to the username.
func (u *User) DisplayName() string {
	if u.FullName != "" {
		return u.FullName
	}
	return u.Username
}

// Session is a server-side login session. The raw token lives only in the
// user's cookie; the database stores its SHA-256 hash.
type Session struct {
	ID         int64
	TokenHash  []byte
	UserID     int64
	IPAddress  string
	UserAgent  string
	ExpiresAt  time.Time
	LastSeenAt time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Common errors returned by repositories and services.
var (
	ErrNotFound          = errors.New("not found")
	ErrDuplicateEmail    = errors.New("email already registered")
	ErrDuplicateUsername = errors.New("username already taken")
)
