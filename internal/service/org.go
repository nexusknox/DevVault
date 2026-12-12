package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // register decoders used to verify uploaded logos
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/mail"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// Organization errors. Handlers translate these into responses.
var (
	// ErrForbidden means the user is a member but their role does not
	// allow the action. Non-members get models.ErrNotFound instead, so the
	// existence of an organization is not revealed to outsiders.
	ErrForbidden = errors.New("forbidden")
	// ErrLastOwner is returned when an action would leave an organization
	// without an owner.
	ErrLastOwner = errors.New("an organization must keep at least one owner")
	// ErrAlreadyMember is returned when accepting an invitation to an
	// organization the user already belongs to.
	ErrAlreadyMember = errors.New("already a member")
	// ErrInvitationExpired is returned for invitations past their expiry.
	ErrInvitationExpired = errors.New("invitation expired")
	// ErrInvitationClosed is returned for invitations that were already
	// accepted, declined or cancelled.
	ErrInvitationClosed = errors.New("invitation is no longer pending")
)

// OrgStore is the organization, membership and invitation persistence the
// OrgService needs.
type OrgStore interface {
	CreateOrganization(ctx context.Context, o *models.Organization) error
	GetOrganizationBySlug(ctx context.Context, slug string) (*models.Organization, error)
	GetOrganizationByID(ctx context.Context, id int64) (*models.Organization, error)
	LockOrganization(ctx context.Context, id int64) error
	UpdateOrganization(ctx context.Context, o *models.Organization) error
	SetOrganizationLogo(ctx context.Context, id int64, key, contentType string) error
	DeleteOrganization(ctx context.Context, id int64) error

	AddMember(ctx context.Context, m *models.OrgMember) error
	GetMember(ctx context.Context, orgID, userID int64) (*models.OrgMember, error)
	ListMembers(ctx context.Context, orgID int64) ([]models.OrgMember, error)
	CountOwners(ctx context.Context, orgID int64) (int, error)
	UpdateMemberRole(ctx context.Context, orgID, userID int64, role models.OrgRole) error
	RemoveMember(ctx context.Context, orgID, userID int64) error
	ListMembershipsForUser(ctx context.Context, userID int64) ([]models.Membership, error)

	CreateInvitation(ctx context.Context, inv *models.Invitation) error
	GetInvitation(ctx context.Context, id int64) (*models.Invitation, error)
	GetInvitationForUpdate(ctx context.Context, id int64) (*models.Invitation, error)
	GetInvitationByTokenHash(ctx context.Context, hash []byte) (*models.Invitation, error)
	ListPendingInvitationsForOrg(ctx context.Context, orgID int64, now time.Time) ([]models.Invitation, error)
	ListPendingInvitationsForUser(ctx context.Context, userID int64, now time.Time) ([]models.Invitation, error)
	CloseInvitation(ctx context.Context, id int64, status models.InvitationStatus, at time.Time) error
	ExpireInvitations(ctx context.Context, now time.Time) (int64, error)
	ExpireInvitationFor(ctx context.Context, orgID, inviteeID int64, now time.Time) error
}

// OrgTxFunc runs fn inside a database transaction, passing a store bound
// to that transaction. The transaction commits when fn returns nil.
type OrgTxFunc func(ctx context.Context, fn func(OrgStore) error) error

// OrgUserStore is the user lookup the OrgService needs.
type OrgUserStore interface {
	GetByID(ctx context.Context, id int64) (*models.User, error)
	GetByEmail(ctx context.Context, email string) (*models.User, error)
	GetByUsername(ctx context.Context, username string) (*models.User, error)
}

// FileStore stores uploaded files such as organization logos.
type FileStore interface {
	Put(key string, r io.Reader) (int64, error)
	Open(key string) (io.ReadSeekCloser, error)
	Delete(key string) error
}

// OrgConfig configures the OrgService.
type OrgConfig struct {
	// BaseURL is the absolute URL of the application, used in emails.
	BaseURL string
	// InvitationTTL is how long invitations remain valid.
	InvitationTTL time.Duration
}

// OrgService implements organizations, membership management and
// invitations. Every method that acts on an organization resolves the
// acting user's role first and checks it against package authz.
type OrgService struct {
	store  OrgStore
	inTx   OrgTxFunc
	users  OrgUserStore
	files  FileStore
	mailer mail.Sender
	cfg    OrgConfig
	now    func() time.Time
	logger *slog.Logger
}

func NewOrgService(store OrgStore, inTx OrgTxFunc, users OrgUserStore, files FileStore, mailer mail.Sender,
	cfg OrgConfig, logger *slog.Logger, opts ...Option) *OrgService {
	o := applyOptions(opts)
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &OrgService{store: store, inTx: inTx, users: users, files: files, mailer: mailer,
		cfg: cfg, now: o.now, logger: logger}
}

// OrgAccess is an organization together with the acting user's role in it.
type OrgAccess struct {
	Org  *models.Organization
	Role models.OrgRole
}

// Can reports whether the user may perform permission p. Templates use it
// to decide what to display; the service enforces the same checks.
func (a *OrgAccess) Can(p authz.OrgPermission) bool { return authz.CanOrg(a.Role, p) }

// CanManage reports whether the user may change or remove member m.
func (a *OrgAccess) CanManage(m models.OrgMember) bool { return authz.CanManageMember(a.Role, m.Role) }

// GrantableRoles lists the roles the user may give to others.
func (a *OrgAccess) GrantableRoles() []models.OrgRole {
	var out []models.OrgRole
	for _, r := range models.OrgRoles {
		if authz.CanGrantRole(a.Role, r) {
			out = append(out, r)
		}
	}
	return out
}

// access resolves slug and the user's membership. Non-members, including
// platform administrators, get models.ErrNotFound.
func access(ctx context.Context, store OrgStore, userID int64, slug string) (*OrgAccess, error) {
	org, err := store.GetOrganizationBySlug(ctx, slug)
	if err != nil {
		return nil, err
	}
	m, err := store.GetMember(ctx, org.ID, userID)
	if err != nil {
		return nil, err
	}
	return &OrgAccess{Org: org, Role: m.Role}, nil
}

// lockedAccess is access inside a transaction: it locks the organization
// row before reading the user's role, so concurrent membership changes are
// serialized and checks see current data.
func lockedAccess(ctx context.Context, store OrgStore, userID int64, slug string, p authz.OrgPermission) (*OrgAccess, error) {
	org, err := store.GetOrganizationBySlug(ctx, slug)
	if err != nil {
		return nil, err
	}
	if err := store.LockOrganization(ctx, org.ID); err != nil {
		return nil, err
	}
	return require(access(ctx, store, userID, slug))(p)
}

// require turns an access lookup into a permission check.
func require(a *OrgAccess, err error) func(authz.OrgPermission) (*OrgAccess, error) {
	return func(p authz.OrgPermission) (*OrgAccess, error) {
		if err != nil {
			return nil, err
		}
		if !a.Can(p) {
			return nil, ErrForbidden
		}
		return a, nil
	}
}

// Get returns the organization if userID is a member.
func (s *OrgService) Get(ctx context.Context, userID int64, slug string) (*OrgAccess, error) {
	return access(ctx, s.store, userID, slug)
}

// Memberships lists the organizations userID belongs to.
func (s *OrgService) Memberships(ctx context.Context, userID int64) ([]models.Membership, error) {
	return s.store.ListMembershipsForUser(ctx, userID)
}

// OrgInput is the organization profile form. Slug is only used on create;
// organization names cannot be changed afterwards.
type OrgInput struct {
	Slug        string
	DisplayName string
	Description string
	Website     string
}

func (in *OrgInput) normalize() {
	in.Slug = strings.TrimSpace(in.Slug)
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Description = strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n"))
	in.Website = strings.TrimSpace(in.Website)
}

func (in *OrgInput) validateProfile(v *validation.Validator) {
	v.Check(validation.LengthBetween(in.DisplayName, 1, 100), "display_name", "Display name must be 1-100 characters.")
	v.Check(!strings.ContainsFunc(in.DisplayName, unicode.IsControl), "display_name", "Display name must not contain control characters.")
	v.Check(validation.LengthBetween(in.Description, 0, 500), "description", "Description must be at most 500 characters.")
	v.Check(in.Website == "" || validation.IsWebURL(in.Website), "website", "Website must be an http:// or https:// URL.")
}

// Create validates in and creates an organization owned by userID.
func (s *OrgService) Create(ctx context.Context, userID int64, in OrgInput) (*models.Organization, error) {
	in.normalize()
	if in.DisplayName == "" {
		in.DisplayName = in.Slug
	}
	v := validation.New()
	if p := validation.OrgSlugProblem(in.Slug); p != "" {
		v.Add("slug", p)
	}
	in.validateProfile(v)
	if !v.Valid() {
		return nil, &ValidationError{Fields: v.Errors}
	}

	org := &models.Organization{Slug: in.Slug, DisplayName: in.DisplayName, Description: in.Description,
		Website: in.Website, CreatedBy: &userID}
	err := s.inTx(ctx, func(tx OrgStore) error {
		if err := tx.CreateOrganization(ctx, org); err != nil {
			return err
		}
		return tx.AddMember(ctx, &models.OrgMember{OrganizationID: org.ID, UserID: userID, Role: models.OrgRoleOwner})
	})
	if errors.Is(err, models.ErrDuplicateSlug) {
		return nil, fieldError("slug", "This name is already taken.")
	}
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "organization created", "org_id", org.ID, "slug", org.Slug, "user_id", userID)
	return org, nil
}

// Update saves the organization's profile. Owners and administrators only.
func (s *OrgService) Update(ctx context.Context, userID int64, slug string, in OrgInput) error {
	a, err := require(access(ctx, s.store, userID, slug))(authz.OrgEdit)
	if err != nil {
		return err
	}
	in.normalize()
	v := validation.New()
	in.validateProfile(v)
	if !v.Valid() {
		return &ValidationError{Fields: v.Errors}
	}
	org := *a.Org
	org.DisplayName, org.Description, org.Website = in.DisplayName, in.Description, in.Website
	return s.store.UpdateOrganization(ctx, &org)
}

// Delete removes the organization, its memberships and invitations, and
// its logo. Owners only; confirm must repeat the organization name. An
// organization that still owns projects cannot be deleted.
func (s *OrgService) Delete(ctx context.Context, userID int64, slug, confirm string) error {
	var org *models.Organization
	err := s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgDelete)
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(confirm), a.Org.Slug) {
			return fieldError("confirm", "Type the organization name to confirm.")
		}
		org = a.Org
		return tx.DeleteOrganization(ctx, a.Org.ID)
	})
	if errors.Is(err, models.ErrOwnerHasProjects) {
		return fieldError("confirm", "This organization still owns projects. Delete them first.")
	}
	if err != nil {
		return err
	}
	s.deleteFile(ctx, org.LogoKey)
	s.logger.InfoContext(ctx, "organization deleted", "org_id", org.ID, "slug", org.Slug, "user_id", userID)
	return nil
}

func (s *OrgService) deleteFile(ctx context.Context, key string) {
	if key == "" {
		return
	}
	if err := s.files.Delete(key); err != nil {
		// The database no longer references the file; log and move on.
		s.logger.WarnContext(ctx, "could not delete stored file", "key", key, "err", err)
	}
}

// Logo limits.
const (
	MaxLogoBytes     = 1 << 20
	maxLogoDimension = 4096
)

var logoTypes = map[string]struct{ ext, format string }{
	"image/png":  {"png", "png"},
	"image/jpeg": {"jpg", "jpeg"},
	"image/gif":  {"gif", "gif"},
}

// SetLogo validates and stores an uploaded logo, replacing any previous
// one. Only PNG, JPEG and GIF images up to MaxLogoBytes are accepted; SVG
// is refused because it can carry scripts. The type is detected from the
// content, never from the file name or the client's Content-Type.
func (s *OrgService) SetLogo(ctx context.Context, userID int64, slug string, r io.Reader) error {
	a, err := require(access(ctx, s.store, userID, slug))(authz.OrgEdit)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxLogoBytes+1))
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fieldError("logo", "Choose an image to upload.")
	}
	if len(data) > MaxLogoBytes {
		return fieldError("logo", "The logo must be at most 1 MB.")
	}
	contentType := http.DetectContentType(data)
	kind, ok := logoTypes[contentType]
	if !ok {
		return fieldError("logo", "The logo must be a PNG, JPEG or GIF image.")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != kind.format {
		return fieldError("logo", "The file is not a valid image.")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxLogoDimension || cfg.Height > maxLogoDimension {
		return fieldError("logo", fmt.Sprintf("The logo must be at most %d×%d pixels.", maxLogoDimension, maxLogoDimension))
	}

	key := fmt.Sprintf("org-logos/%d-%s.%s", a.Org.ID, randomHex(8), kind.ext)
	if _, err := s.files.Put(key, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("store logo: %w", err)
	}
	old, err := s.replaceLogo(ctx, userID, slug, key, contentType)
	if err != nil {
		s.deleteFile(ctx, key)
		return err
	}
	s.deleteFile(ctx, old)
	return nil
}

// RemoveLogo deletes the organization's logo.
func (s *OrgService) RemoveLogo(ctx context.Context, userID int64, slug string) error {
	old, err := s.replaceLogo(ctx, userID, slug, "", "")
	if err != nil {
		return err
	}
	s.deleteFile(ctx, old)
	return nil
}

// replaceLogo points the organization at a new logo key (or none) and
// returns the previous key. The permission is re-checked under the
// organization lock so that concurrent uploads cannot orphan files.
func (s *OrgService) replaceLogo(ctx context.Context, userID int64, slug, key, contentType string) (string, error) {
	var old string
	err := s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgEdit)
		if err != nil {
			return err
		}
		old = a.Org.LogoKey
		return tx.SetOrganizationLogo(ctx, a.Org.ID, key, contentType)
	})
	return old, err
}

// Logo opens the organization's logo for a member. It returns
// models.ErrNotFound when there is none.
func (s *OrgService) Logo(ctx context.Context, userID int64, slug string) (io.ReadSeekCloser, *models.Organization, error) {
	a, err := require(access(ctx, s.store, userID, slug))(authz.OrgView)
	if err != nil {
		return nil, nil, err
	}
	if !a.Org.HasLogo() {
		return nil, nil, models.ErrNotFound
	}
	f, err := s.files.Open(a.Org.LogoKey)
	if err != nil {
		return nil, nil, fmt.Errorf("open logo: %w", err)
	}
	return f, a.Org, nil
}

// MembersPage is the member management view of an organization.
type MembersPage struct {
	Access      *OrgAccess
	Members     []models.OrgMember
	Invitations []models.Invitation // pending; only for users who may invite
}

// Members lists the organization's members, and its pending invitations
// when userID may manage them.
func (s *OrgService) Members(ctx context.Context, userID int64, slug string) (*MembersPage, error) {
	a, err := require(access(ctx, s.store, userID, slug))(authz.OrgView)
	if err != nil {
		return nil, err
	}
	members, err := s.store.ListMembers(ctx, a.Org.ID)
	if err != nil {
		return nil, err
	}
	page := &MembersPage{Access: a, Members: members}
	if a.Can(authz.OrgInvite) {
		if page.Invitations, err = s.store.ListPendingInvitationsForOrg(ctx, a.Org.ID, s.now()); err != nil {
			return nil, err
		}
	}
	return page, nil
}

// ChangeRole gives member targetID a new role. Owners can change anyone;
// administrators can promote or demote ordinary members up to
// administrator. The last owner cannot be demoted.
func (s *OrgService) ChangeRole(ctx context.Context, userID int64, slug string, targetID int64, role models.OrgRole) error {
	if !role.Valid() {
		return fieldError("role", "Choose a valid role.")
	}
	return s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgManageMembers)
		if err != nil {
			return err
		}
		target, err := tx.GetMember(ctx, a.Org.ID, targetID)
		if err != nil {
			return err
		}
		if !authz.CanManageMember(a.Role, target.Role) || !authz.CanGrantRole(a.Role, role) {
			return ErrForbidden
		}
		if target.Role == role {
			return nil
		}
		if target.Role == models.OrgRoleOwner {
			if err := ensureAnotherOwner(ctx, tx, a.Org.ID); err != nil {
				return err
			}
		}
		if err := tx.UpdateMemberRole(ctx, a.Org.ID, targetID, role); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "organization role changed", "org_id", a.Org.ID, "user_id", targetID,
			"from", target.Role, "to", role, "by", userID)
		return nil
	})
}

func ensureAnotherOwner(ctx context.Context, tx OrgStore, orgID int64) error {
	n, err := tx.CountOwners(ctx, orgID)
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastOwner
	}
	return nil
}

// RemoveMember removes targetID from the organization. Removing yourself
// is the same as leaving.
func (s *OrgService) RemoveMember(ctx context.Context, userID int64, slug string, targetID int64) error {
	if targetID == userID {
		return s.Leave(ctx, userID, slug)
	}
	return s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgManageMembers)
		if err != nil {
			return err
		}
		target, err := tx.GetMember(ctx, a.Org.ID, targetID)
		if err != nil {
			return err
		}
		if !authz.CanManageMember(a.Role, target.Role) {
			return ErrForbidden
		}
		if target.Role == models.OrgRoleOwner {
			if err := ensureAnotherOwner(ctx, tx, a.Org.ID); err != nil {
				return err
			}
		}
		if err := tx.RemoveMember(ctx, a.Org.ID, targetID); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "organization member removed", "org_id", a.Org.ID, "user_id", targetID, "by", userID)
		return nil
	})
}

// Leave removes userID from the organization. The last owner cannot leave;
// they must appoint another owner or delete the organization.
func (s *OrgService) Leave(ctx context.Context, userID int64, slug string) error {
	return s.inTx(ctx, func(tx OrgStore) error {
		a, err := lockedAccess(ctx, tx, userID, slug, authz.OrgView)
		if err != nil {
			return err
		}
		if a.Role == models.OrgRoleOwner {
			if err := ensureAnotherOwner(ctx, tx, a.Org.ID); err != nil {
				return err
			}
		}
		return tx.RemoveMember(ctx, a.Org.ID, userID)
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return hex.EncodeToString(b)
}
