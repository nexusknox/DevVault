package testutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexusknox/devvault/internal/mail"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
	"github.com/nexusknox/devvault/internal/storage"
)

type memberKey struct{ org, user int64 }

// Orgs returns the organization store view. It shares users with Users(),
// so the user/organization namespace and member names behave like the
// database.
func (m *MemoryStore) Orgs() *MemoryOrgs { return &MemoryOrgs{m: m} }

// OrgTx returns a transaction runner for the in-memory store. Transactions
// are serialized but, unlike PostgreSQL, not rolled back on error.
func (m *MemoryStore) OrgTx() service.OrgTxFunc {
	return func(_ context.Context, fn func(service.OrgStore) error) error {
		m.txMu.Lock()
		defer m.txMu.Unlock()
		return fn(m.Orgs())
	}
}

// MemoryOrgs implements service.OrgStore in memory.
type MemoryOrgs struct{ m *MemoryStore }

func (s *MemoryOrgs) lock() func() {
	s.m.mu.Lock()
	return s.m.mu.Unlock
}

func (s *MemoryOrgs) CreateOrganization(_ context.Context, o *models.Organization) error {
	defer s.lock()()
	for _, e := range s.m.orgs {
		if strings.EqualFold(e.Slug, o.Slug) {
			return models.ErrDuplicateSlug
		}
	}
	for _, u := range s.m.users {
		if strings.EqualFold(u.Username, o.Slug) {
			return models.ErrDuplicateSlug
		}
	}
	o.ID = s.m.id()
	o.CreatedAt = time.Now()
	o.UpdatedAt = o.CreatedAt
	cp := *o
	s.m.orgs[o.ID] = &cp
	return nil
}

func (s *MemoryOrgs) findOrg(match func(*models.Organization) bool) (*models.Organization, error) {
	defer s.lock()()
	for _, o := range s.m.orgs {
		if match(o) {
			cp := *o
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryOrgs) GetOrganizationBySlug(_ context.Context, slug string) (*models.Organization, error) {
	return s.findOrg(func(o *models.Organization) bool { return strings.EqualFold(o.Slug, slug) })
}

func (s *MemoryOrgs) GetOrganizationByID(_ context.Context, id int64) (*models.Organization, error) {
	return s.findOrg(func(o *models.Organization) bool { return o.ID == id })
}

func (s *MemoryOrgs) LockOrganization(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.orgs[id]; !ok {
		return models.ErrNotFound
	}
	return nil
}

func (s *MemoryOrgs) updateOrg(id int64, fn func(*models.Organization)) error {
	defer s.lock()()
	o, ok := s.m.orgs[id]
	if !ok {
		return models.ErrNotFound
	}
	fn(o)
	o.UpdatedAt = time.Now()
	return nil
}

func (s *MemoryOrgs) UpdateOrganization(_ context.Context, o *models.Organization) error {
	return s.updateOrg(o.ID, func(e *models.Organization) {
		e.DisplayName, e.Description, e.Website = o.DisplayName, o.Description, o.Website
	})
}

func (s *MemoryOrgs) SetOrganizationLogo(_ context.Context, id int64, key, contentType string) error {
	if key == "" {
		contentType = ""
	}
	return s.updateOrg(id, func(e *models.Organization) { e.LogoKey, e.LogoContentType = key, contentType })
}

func (s *MemoryOrgs) DeleteOrganization(_ context.Context, id int64) error {
	defer s.lock()()
	if _, ok := s.m.orgs[id]; !ok {
		return models.ErrNotFound
	}
	for _, p := range s.m.projects {
		if p.OwnerOrgID != nil && *p.OwnerOrgID == id {
			return models.ErrOwnerHasProjects
		}
	}
	delete(s.m.orgs, id)
	for k := range s.m.members {
		if k.org == id {
			delete(s.m.members, k)
		}
	}
	for invID, inv := range s.m.invitations {
		if inv.OrganizationID == id {
			delete(s.m.invitations, invID)
		}
	}
	return nil
}

func (s *MemoryOrgs) AddMember(_ context.Context, mem *models.OrgMember) error {
	defer s.lock()()
	k := memberKey{mem.OrganizationID, mem.UserID}
	if _, ok := s.m.members[k]; ok {
		return models.ErrDuplicateMember
	}
	if _, ok := s.m.orgs[mem.OrganizationID]; !ok {
		return errors.New("foreign key violation: organization")
	}
	if _, ok := s.m.users[mem.UserID]; !ok {
		return errors.New("foreign key violation: user")
	}
	mem.CreatedAt = time.Now()
	mem.UpdatedAt = mem.CreatedAt
	cp := *mem
	s.m.members[k] = &cp
	return nil
}

// withUser fills in the user fields of a membership. Callers hold the lock.
func (s *MemoryOrgs) withUser(mem *models.OrgMember) models.OrgMember {
	cp := *mem
	if u, ok := s.m.users[mem.UserID]; ok {
		cp.Username, cp.FullName = u.Username, u.FullName
	}
	return cp
}

func (s *MemoryOrgs) GetMember(_ context.Context, orgID, userID int64) (*models.OrgMember, error) {
	defer s.lock()()
	mem, ok := s.m.members[memberKey{orgID, userID}]
	if !ok {
		return nil, models.ErrNotFound
	}
	cp := s.withUser(mem)
	return &cp, nil
}

func roleRank(r models.OrgRole) int {
	switch r {
	case models.OrgRoleOwner:
		return 0
	case models.OrgRoleAdmin:
		return 1
	}
	return 2
}

func (s *MemoryOrgs) ListMembers(_ context.Context, orgID int64) ([]models.OrgMember, error) {
	defer s.lock()()
	var out []models.OrgMember
	for k, mem := range s.m.members {
		if k.org == orgID {
			out = append(out, s.withUser(mem))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := roleRank(out[i].Role), roleRank(out[j].Role); ri != rj {
			return ri < rj
		}
		return strings.ToLower(out[i].Username) < strings.ToLower(out[j].Username)
	})
	return out, nil
}

func (s *MemoryOrgs) CountOwners(_ context.Context, orgID int64) (int, error) {
	defer s.lock()()
	n := 0
	for k, mem := range s.m.members {
		if k.org == orgID && mem.Role == models.OrgRoleOwner {
			n++
		}
	}
	return n, nil
}

func (s *MemoryOrgs) UpdateMemberRole(_ context.Context, orgID, userID int64, role models.OrgRole) error {
	defer s.lock()()
	mem, ok := s.m.members[memberKey{orgID, userID}]
	if !ok {
		return models.ErrNotFound
	}
	mem.Role = role
	mem.UpdatedAt = time.Now()
	return nil
}

func (s *MemoryOrgs) RemoveMember(_ context.Context, orgID, userID int64) error {
	defer s.lock()()
	k := memberKey{orgID, userID}
	if _, ok := s.m.members[k]; !ok {
		return models.ErrNotFound
	}
	delete(s.m.members, k)
	// Like the database, drop the user's roles in the organization's
	// projects.
	for pk := range s.m.projectMembers {
		if p := s.m.projects[pk.org]; pk.user == userID && p != nil && p.OwnerOrgID != nil && *p.OwnerOrgID == orgID {
			delete(s.m.projectMembers, pk)
		}
	}
	return nil
}

func (s *MemoryOrgs) ListMembershipsForUser(_ context.Context, userID int64) ([]models.Membership, error) {
	defer s.lock()()
	var out []models.Membership
	for k, mem := range s.m.members {
		if k.user != userID {
			continue
		}
		ms := models.Membership{Organization: *s.m.orgs[k.org], Role: mem.Role}
		for k2 := range s.m.members {
			if k2.org == k.org {
				ms.MemberCount++
			}
		}
		out = append(out, ms)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Organization.Slug) < strings.ToLower(out[j].Organization.Slug)
	})
	return out, nil
}

func (s *MemoryOrgs) CreateInvitation(_ context.Context, inv *models.Invitation) error {
	defer s.lock()()
	for _, e := range s.m.invitations {
		if e.OrganizationID == inv.OrganizationID && e.InviteeID == inv.InviteeID && e.Status == models.InvitationPending {
			return models.ErrDuplicateInvitation
		}
	}
	inv.ID = s.m.id()
	inv.Status = models.InvitationPending
	inv.UpdatedAt = inv.CreatedAt
	cp := *inv
	cp.TokenHash = append([]byte(nil), inv.TokenHash...)
	s.m.invitations[inv.ID] = &cp
	return nil
}

// withNames fills in the display fields of an invitation. Callers hold the lock.
func (s *MemoryOrgs) withNames(inv *models.Invitation) models.Invitation {
	cp := *inv
	if o, ok := s.m.orgs[inv.OrganizationID]; ok {
		cp.OrgSlug, cp.OrgDisplayName = o.Slug, o.DisplayName
	}
	if u, ok := s.m.users[inv.InviteeID]; ok {
		cp.InviteeUsername = u.Username
	}
	cp.InviterUsername = ""
	if inv.InviterID != nil {
		if u, ok := s.m.users[*inv.InviterID]; ok {
			cp.InviterUsername = u.Username
		}
	}
	return cp
}

func (s *MemoryOrgs) findInvitation(match func(*models.Invitation) bool) (*models.Invitation, error) {
	defer s.lock()()
	for _, inv := range s.m.invitations {
		if match(inv) {
			cp := s.withNames(inv)
			return &cp, nil
		}
	}
	return nil, models.ErrNotFound
}

func (s *MemoryOrgs) GetInvitation(_ context.Context, id int64) (*models.Invitation, error) {
	return s.findInvitation(func(i *models.Invitation) bool { return i.ID == id })
}

func (s *MemoryOrgs) GetInvitationForUpdate(ctx context.Context, id int64) (*models.Invitation, error) {
	return s.GetInvitation(ctx, id)
}

func (s *MemoryOrgs) GetInvitationByTokenHash(_ context.Context, hash []byte) (*models.Invitation, error) {
	return s.findInvitation(func(i *models.Invitation) bool { return bytes.Equal(i.TokenHash, hash) })
}

func (s *MemoryOrgs) listInvitations(match func(*models.Invitation) bool) []models.Invitation {
	defer s.lock()()
	var out []models.Invitation
	for _, inv := range s.m.invitations {
		if match(inv) {
			out = append(out, s.withNames(inv))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *MemoryOrgs) ListPendingInvitationsForOrg(_ context.Context, orgID int64, now time.Time) ([]models.Invitation, error) {
	return s.listInvitations(func(i *models.Invitation) bool {
		return i.OrganizationID == orgID && i.Status == models.InvitationPending && i.ExpiresAt.After(now)
	}), nil
}

func (s *MemoryOrgs) ListPendingInvitationsForUser(_ context.Context, userID int64, now time.Time) ([]models.Invitation, error) {
	return s.listInvitations(func(i *models.Invitation) bool {
		return i.InviteeID == userID && i.Status == models.InvitationPending && i.ExpiresAt.After(now)
	}), nil
}

func (s *MemoryOrgs) CloseInvitation(_ context.Context, id int64, status models.InvitationStatus, at time.Time) error {
	defer s.lock()()
	inv, ok := s.m.invitations[id]
	if !ok || inv.Status != models.InvitationPending {
		return models.ErrNotFound
	}
	inv.Status, inv.ClosedAt, inv.UpdatedAt = status, &at, at
	return nil
}

func (s *MemoryOrgs) expire(now time.Time, match func(*models.Invitation) bool) int64 {
	defer s.lock()()
	var n int64
	for _, inv := range s.m.invitations {
		if inv.Status == models.InvitationPending && !inv.ExpiresAt.After(now) && match(inv) {
			at := now
			inv.Status, inv.ClosedAt = models.InvitationExpired, &at
			n++
		}
	}
	return n
}

func (s *MemoryOrgs) ExpireInvitations(_ context.Context, now time.Time) (int64, error) {
	return s.expire(now, func(*models.Invitation) bool { return true }), nil
}

func (s *MemoryOrgs) ExpireInvitationFor(_ context.Context, orgID, inviteeID int64, now time.Time) error {
	s.expire(now, func(i *models.Invitation) bool { return i.OrganizationID == orgID && i.InviteeID == inviteeID })
	return nil
}

// MemoryFiles implements service.FileStore in memory.
type MemoryFiles struct {
	mu    sync.Mutex
	files map[string][]byte
}

func NewMemoryFiles() *MemoryFiles { return &MemoryFiles{files: map[string][]byte{}} }

func (f *MemoryFiles) Put(key string, r io.Reader) (int64, error) {
	if !storage.ValidKey(key) {
		return 0, storage.ErrInvalidKey
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[key] = b
	return int64(len(b)), nil
}

type nopReadSeekCloser struct{ *bytes.Reader }

func (nopReadSeekCloser) Close() error { return nil }

func (f *MemoryFiles) Open(key string) (io.ReadSeekCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return nopReadSeekCloser{bytes.NewReader(b)}, nil
}

func (f *MemoryFiles) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, key)
	return nil
}

// Keys returns the stored keys in sorted order.
func (f *MemoryFiles) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.files))
	for k := range f.files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Outbox records sent emails. Set Err to simulate delivery failures.
type Outbox struct {
	mu       sync.Mutex
	Err      error
	messages []mail.Message
}

func (o *Outbox) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.Err != nil {
		return o.Err
	}
	o.messages = append(o.messages, m)
	return nil
}

// Messages returns the emails sent so far.
func (o *Outbox) Messages() []mail.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]mail.Message(nil), o.messages...)
}
