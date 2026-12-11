package handlers_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/models"
)

// createOrg signs up owner and creates the "acme" organization.
func (a *app) createOrg(t *testing.T, owner string) *http.Client {
	t.Helper()
	c := a.signUp(t, owner)
	r := a.post(t, c, "/orgs", url.Values{"slug": {"acme"}, "display_name": {"Acme Corp"}})
	expectRedirect(t, r, "/orgs/acme")
	return c
}

func (a *app) userID(t *testing.T, name string) int64 {
	t.Helper()
	u, err := a.users.GetByUsername(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

var inviteLinkRe = regexp.MustCompile(`value="http://devvault\.test(/invitations/[A-Za-z0-9_-]{43})"`)

// invite invites username and returns the invitation link path.
func (a *app) invite(t *testing.T, c *http.Client, username, role string) string {
	t.Helper()
	r := a.post(t, c, "/orgs/acme/invitations", url.Values{"invitee": {username}, "role": {role}})
	m := inviteLinkRe.FindStringSubmatch(r.body)
	if r.status != http.StatusOK || m == nil {
		t.Fatalf("invite %s: status %d, link found %v", username, r.status, m != nil)
	}
	return m[1]
}

var acceptFormRe = regexp.MustCompile(`action="(/invitations/\d+/accept)"`)

func (a *app) acceptPath(t *testing.T, c *http.Client, link string) string {
	t.Helper()
	page := a.get(t, c, link)
	m := acceptFormRe.FindStringSubmatch(page.body)
	if page.status != http.StatusOK || m == nil {
		t.Fatalf("invitation page %s: %d", link, page.status)
	}
	return m[1]
}

func TestCreateOrganization(t *testing.T) {
	a := newApp(t)
	c := a.createOrg(t, "jane")

	page := a.get(t, c, "/orgs/acme")
	if page.status != http.StatusOK || !strings.Contains(page.body, "Acme Corp") ||
		!strings.Contains(page.body, "Your organization has been created") || !strings.Contains(page.body, "Your role: Owner") {
		t.Errorf("overview: %d", page.status)
	}
	if list := a.get(t, c, "/orgs"); !strings.Contains(list.body, `href="/orgs/acme"`) {
		t.Error("organization missing from the list")
	}
	if dash := a.get(t, c, "/dashboard"); !strings.Contains(dash.body, `href="/orgs/acme"`) {
		t.Error("organization missing from the dashboard")
	}

	for slug, want := range map[string]string{"ACME": "already taken", "jane": "already taken", "settings": "reserved", "a_b": "3-39 characters"} {
		r := a.post(t, c, "/orgs", url.Values{"slug": {slug}})
		if r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, want) {
			t.Errorf("slug %q: %d", slug, r.status)
		}
	}
}

func TestOrganizationUnauthorizedAccess(t *testing.T) {
	a := newApp(t)
	a.createOrg(t, "owner")
	ownerID := a.userID(t, "owner")

	// Anonymous users are sent to log in.
	anon := newClient()
	for _, path := range []string{"/orgs", "/orgs/new", "/orgs/acme", "/orgs/acme/settings", "/orgs/acme/logo", "/invitations"} {
		if r := a.get(t, anon, path); r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login") {
			t.Errorf("anonymous GET %s: %d %q", path, r.status, r.location)
		}
	}
	if r := a.post(t, anon, "/orgs", url.Values{"slug": {"x-org"}}); r.location != "/login" {
		t.Errorf("anonymous create: %d", r.status)
	}

	// Signed-in outsiders cannot tell the organization exists.
	outsider := a.signUp(t, "outsider")
	for _, path := range []string{"/orgs/acme", "/orgs/acme/members", "/orgs/acme/settings", "/orgs/acme/logo"} {
		if r := a.get(t, outsider, path); r.status != http.StatusNotFound {
			t.Errorf("outsider GET %s: %d", path, r.status)
		}
	}
	posts := map[string]url.Values{
		"/orgs/acme/settings":                                {"display_name": {"Pwned"}},
		"/orgs/acme/invitations":                             {"invitee": {"outsider"}, "role": {"owner"}},
		"/orgs/acme/delete":                                  {"confirm": {"acme"}},
		"/orgs/acme/leave":                                   nil,
		"/orgs/acme/logo/delete":                             nil,
		fmt.Sprintf("/orgs/acme/members/%d/role", ownerID):   {"role": {"member"}},
		fmt.Sprintf("/orgs/acme/members/%d/remove", ownerID): nil,
	}
	for path, form := range posts {
		if r := a.post(t, outsider, path, form); r.status != http.StatusNotFound {
			t.Errorf("outsider POST %s: %d", path, r.status)
		}
	}
	org, _ := a.orgs.Get(context.Background(), ownerID, "acme")
	if org.Org.DisplayName != "Acme Corp" {
		t.Error("outsider changed the organization")
	}
}

func TestMemberPermissionsOverHTTP(t *testing.T) {
	a := newApp(t)
	owner := a.createOrg(t, "owner")
	member := a.signUp(t, "member")
	a.post(t, member, a.acceptPath(t, member, a.invite(t, owner, "member", "member")), nil)
	ownerID := a.userID(t, "owner")

	if r := a.get(t, member, "/orgs/acme/members"); r.status != http.StatusOK || strings.Contains(r.body, "Send invitation") {
		t.Errorf("member sees members page without invite form: %d", r.status)
	}
	if r := a.get(t, member, "/orgs/acme/settings"); r.status != http.StatusForbidden {
		t.Errorf("member GET settings: %d", r.status)
	}
	for path, form := range map[string]url.Values{
		"/orgs/acme/settings":                                {"display_name": {"x"}},
		"/orgs/acme/invitations":                             {"invitee": {"owner"}, "role": {"member"}},
		"/orgs/acme/delete":                                  {"confirm": {"acme"}},
		fmt.Sprintf("/orgs/acme/members/%d/role", ownerID):   {"role": {"member"}},
		fmt.Sprintf("/orgs/acme/members/%d/remove", ownerID): nil,
	} {
		if r := a.post(t, member, path, form); r.status != http.StatusForbidden {
			t.Errorf("member POST %s: %d", path, r.status)
		}
	}

	// The owner promotes the member; the new admin can then invite.
	memberID := a.userID(t, "member")
	expectRedirect(t, a.post(t, owner, fmt.Sprintf("/orgs/acme/members/%d/role", memberID), url.Values{"role": {"admin"}}), "/orgs/acme/members")
	a.signUp(t, "carol")
	a.invite(t, member, "carol", "member")
	if r := a.post(t, member, "/orgs/acme/invitations", url.Values{"invitee": {"owner"}, "role": {"owner"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("admin invites owner: %d", r.status)
	}

	// The last owner cannot leave or be demoted.
	expectRedirect(t, a.post(t, owner, "/orgs/acme/leave", nil), "/orgs/acme")
	if r := a.get(t, owner, "/orgs/acme"); !strings.Contains(r.body, "at least one owner") {
		t.Error("last-owner message not shown")
	}
	a.post(t, owner, fmt.Sprintf("/orgs/acme/members/%d/role", ownerID), url.Values{"role": {"member"}})
	if m, _ := a.orgs.Get(context.Background(), ownerID, "acme"); m.Role != models.OrgRoleOwner {
		t.Error("last owner was demoted")
	}

	// The owner removes the admin.
	expectRedirect(t, a.post(t, owner, fmt.Sprintf("/orgs/acme/members/%d/remove", memberID), nil), "/orgs/acme/members")
	if r := a.get(t, member, "/orgs/acme"); r.status != http.StatusNotFound {
		t.Errorf("removed member still has access: %d", r.status)
	}
}

func TestInvitationFlowOverHTTP(t *testing.T) {
	a := newApp(t)
	owner := a.createOrg(t, "owner")
	bob := a.signUp(t, "bob")
	mallory := a.signUp(t, "mallory")

	link := a.invite(t, owner, "bob@example.com", "admin")
	if msgs := a.outbox.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "http://devvault.test"+link) {
		t.Fatalf("invitation email: %+v", msgs)
	}
	if r := a.get(t, owner, "/orgs/acme/members"); !strings.Contains(r.body, "@bob") || strings.Contains(r.body, link) {
		t.Error("pending invitation should be listed, without its link")
	}
	if r := a.get(t, bob, "/dashboard"); !strings.Contains(r.body, "1 pending organization invitation") {
		t.Error("dashboard should mention the invitation")
	}

	// Only the invitee can open or answer the invitation.
	if r := a.get(t, mallory, link); r.status != http.StatusNotFound {
		t.Errorf("wrong user opens link: %d", r.status)
	}
	accept := a.acceptPath(t, bob, link)
	if r := a.post(t, mallory, accept, nil); r.status != http.StatusNotFound {
		t.Errorf("wrong user accepts: %d", r.status)
	}
	if r := a.get(t, newClient(), link); r.status != http.StatusSeeOther || !strings.HasPrefix(r.location, "/login?next=%2Finvitations%2F") {
		t.Errorf("anonymous opens link: %d %q", r.status, r.location)
	}

	expectRedirect(t, a.post(t, bob, accept, nil), "/orgs/acme")
	if r := a.get(t, bob, "/orgs/acme"); r.status != http.StatusOK || !strings.Contains(r.body, "Your role: Administrator") {
		t.Errorf("bob after accepting: %d", r.status)
	}

	// Reusing the link does nothing.
	expectRedirect(t, a.post(t, bob, accept, nil), "/invitations")
	if r := a.get(t, bob, "/invitations"); !strings.Contains(r.body, "no longer pending") {
		t.Error("reuse message not shown")
	}
	if r := a.get(t, bob, link); !strings.Contains(r.body, "no longer pending") || acceptFormRe.MatchString(r.body) {
		t.Error("closed invitation must not offer accept")
	}
}

func TestDeclineCancelAndExpireOverHTTP(t *testing.T) {
	a := newApp(t)
	owner := a.createOrg(t, "owner")
	bob, carol := a.signUp(t, "bob"), a.signUp(t, "carol")

	declinePath := strings.Replace(a.acceptPath(t, bob, a.invite(t, owner, "bob", "member")), "/accept", "/decline", 1)
	expectRedirect(t, a.post(t, bob, declinePath, nil), "/invitations")
	if r := a.get(t, bob, "/orgs/acme"); r.status != http.StatusNotFound {
		t.Error("declined invitee became a member")
	}

	link := a.invite(t, owner, "carol", "member")
	accept := a.acceptPath(t, carol, link)
	cancel := regexp.MustCompile(`action="(/orgs/acme/invitations/\d+/cancel)"`).FindStringSubmatch(a.get(t, owner, "/orgs/acme/members").body)
	if cancel == nil {
		t.Fatal("cancel form missing")
	}
	expectRedirect(t, a.post(t, owner, cancel[1], nil), "/orgs/acme/members")
	expectRedirect(t, a.post(t, carol, accept, nil), "/invitations")
	if r := a.get(t, carol, "/orgs/acme"); r.status != http.StatusNotFound {
		t.Error("cancelled invitation granted access")
	}

	// Invitations expire after the configured TTL (30 minutes in tests).
	link = a.invite(t, owner, "carol", "member")
	accept = a.acceptPath(t, carol, link)
	a.clock.Advance(30 * time.Minute)
	if r := a.get(t, carol, link); !strings.Contains(r.body, "has expired") {
		t.Error("expired invitation page")
	}
	expectRedirect(t, a.post(t, carol, accept, nil), "/invitations")
	if r := a.get(t, carol, "/invitations"); !strings.Contains(r.body, "has expired") {
		t.Error("expiry message not shown")
	}
	if r := a.get(t, carol, "/orgs/acme"); r.status != http.StatusNotFound {
		t.Error("expired invitation granted access")
	}
}

func pngFile(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	return buf.Bytes()
}

func (a *app) upload(t *testing.T, c *http.Client, path string, data []byte, withToken bool) response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if withToken {
		mw.WriteField("csrf_token", a.csrfToken(t, c))
	}
	fw, _ := mw.CreateFormFile("logo", "logo.png")
	fw.Write(data)
	mw.Close()
	resp, err := c.Post(a.url+path, mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header.Get("Location"), resp.Header.Get("Set-Cookie"), string(b)}
}

func TestOrganizationLogoAndSettings(t *testing.T) {
	a := newApp(t)
	owner := a.createOrg(t, "owner")
	member := a.signUp(t, "member")
	a.post(t, member, a.acceptPath(t, member, a.invite(t, owner, "member", "member")), nil)

	expectRedirect(t, a.post(t, owner, "/orgs/acme/settings", url.Values{
		"display_name": {"Acme Laboratories"}, "description": {"<script>x</script>"}, "website": {"https://acme.example"},
	}), "/orgs/acme/settings")
	page := a.get(t, member, "/orgs/acme")
	if !strings.Contains(page.body, "Acme Laboratories") || strings.Contains(page.body, "<script>x</script>") {
		t.Error("profile update not shown or not escaped")
	}
	if r := a.post(t, owner, "/orgs/acme/settings", url.Values{"display_name": {"x"}, "website": {"javascript:alert(1)"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("bad website: %d", r.status)
	}

	if r := a.upload(t, owner, "/orgs/acme/logo", pngFile(t), false); r.status != http.StatusForbidden {
		t.Errorf("upload without CSRF token: %d", r.status)
	}
	if r := a.upload(t, owner, "/orgs/acme/logo", []byte(`<svg onload="alert(1)"/>`), true); r.status != http.StatusUnprocessableEntity {
		t.Errorf("SVG upload: %d", r.status)
	}
	if r := a.upload(t, member, "/orgs/acme/logo", pngFile(t), true); r.status != http.StatusForbidden {
		t.Errorf("member upload: %d", r.status)
	}
	expectRedirect(t, a.upload(t, owner, "/orgs/acme/logo", pngFile(t), true), "/orgs/acme/settings")

	resp, err := member.Get(a.url + "/orgs/acme/logo")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") || !bytes.Equal(b, pngFile(t)) {
		t.Errorf("logo: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	if r := a.post(t, owner, "/orgs/acme/delete", url.Values{"confirm": {"nope"}}); r.status != http.StatusUnprocessableEntity {
		t.Errorf("delete without confirmation: %d", r.status)
	}
	expectRedirect(t, a.post(t, owner, "/orgs/acme/delete", url.Values{"confirm": {"acme"}}), "/orgs")
	if r := a.get(t, member, "/orgs/acme"); r.status != http.StatusNotFound {
		t.Error("deleted organization still visible")
	}
	if keys := a.files.Keys(); len(keys) != 0 {
		t.Errorf("logo files left after delete: %v", keys)
	}
}
