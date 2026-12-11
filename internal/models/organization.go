package models

import (
	"errors"
	"time"
)

// OrgRole is a user's role inside one organization.
type OrgRole string

const (
	OrgRoleOwner  OrgRole = "owner"
	OrgRoleAdmin  OrgRole = "admin"
	OrgRoleMember OrgRole = "member"
)

// OrgRoles lists the organization roles from most to least privileged.
var OrgRoles = []OrgRole{OrgRoleOwner, OrgRoleAdmin, OrgRoleMember}

// Valid reports whether r is a known organization role.
func (r OrgRole) Valid() bool { return r == OrgRoleOwner || r == OrgRoleAdmin || r == OrgRoleMember }

// Label returns a human-readable role name.
func (r OrgRole) Label() string {
	switch r {
	case OrgRoleOwner:
		return "Owner"
	case OrgRoleAdmin:
		return "Administrator"
	case OrgRoleMember:
		return "Member"
	}
	return string(r)
}

// Organization groups users who collaborate on projects.
type Organization struct {
	ID          int64
	Slug        string
	DisplayName string
	Description string
	Website     string
	// LogoKey is the file storage key of the logo, or "" when there is none.
	LogoKey         string
	LogoContentType string
	CreatedBy       *int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// HasLogo reports whether a logo has been uploaded.
func (o *Organization) HasLogo() bool { return o.LogoKey != "" }

// OrgMember is a user's membership of an organization, together with the
// user details needed to display it.
type OrgMember struct {
	OrganizationID int64
	UserID         int64
	Role           OrgRole
	CreatedAt      time.Time
	UpdatedAt      time.Time

	Username string
	FullName string
}

// DisplayName returns the member's full name, falling back to the username.
func (m *OrgMember) DisplayName() string {
	if m.FullName != "" {
		return m.FullName
	}
	return m.Username
}

// Membership is an organization seen from one member's point of view.
type Membership struct {
	Organization Organization
	Role         OrgRole
	MemberCount  int
}

// InvitationStatus tracks an invitation's lifecycle. Only pending
// invitations can be accepted, declined or cancelled.
type InvitationStatus string

const (
	InvitationPending   InvitationStatus = "pending"
	InvitationAccepted  InvitationStatus = "accepted"
	InvitationDeclined  InvitationStatus = "declined"
	InvitationCancelled InvitationStatus = "cancelled"
	InvitationExpired   InvitationStatus = "expired"
)

// Invitation asks a registered user to join an organization. The raw token
// is only ever sent to the invitee; the database stores its SHA-256 hash.
type Invitation struct {
	ID             int64
	OrganizationID int64
	InviteeID      int64
	InviterID      *int64
	Email          string
	Role           OrgRole
	TokenHash      []byte
	Status         InvitationStatus
	ExpiresAt      time.Time
	ClosedAt       *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time

	// Display fields filled in by queries that join related rows.
	OrgSlug         string
	OrgDisplayName  string
	InviteeUsername string
	InviterUsername string
}

// IsExpired reports whether the invitation can no longer be used at now.
func (i *Invitation) IsExpired(now time.Time) bool {
	return i.Status == InvitationExpired || (i.Status == InvitationPending && !now.Before(i.ExpiresAt))
}

// Errors returned by the organization repositories.
var (
	ErrDuplicateSlug       = errors.New("organization name already taken")
	ErrDuplicateMember     = errors.New("user is already a member")
	ErrDuplicateInvitation = errors.New("a pending invitation already exists")
)
