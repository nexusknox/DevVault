package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/service"
)

func TestUpdateProfile(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	ctx := context.Background()

	if err := f.account.UpdateProfile(ctx, u.ID, service.ProfileInput{FullName: "  Jane Q  ", Bio: "Go dev\r\nlikes tests"}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.users.GetByID(ctx, u.ID)
	if got.FullName != "Jane Q" || got.Bio != "Go dev\nlikes tests" {
		t.Errorf("profile not saved: %+v", got)
	}

	err := f.account.UpdateProfile(ctx, u.ID, service.ProfileInput{Bio: strings.Repeat("x", 501)})
	if fieldErrors(t, err)["bio"] == "" {
		t.Error("expected bio length error")
	}
}

func TestChangePasswordRevokesOtherSessions(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	ctx := context.Background()
	current := login(t, f)
	other := login(t, f)

	err := f.account.ChangePassword(ctx, u.ID, current.Session.ID, service.PasswordInput{
		Current: "secret123", New: "newsecret456", Confirm: "newsecret456",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := f.auth.Authenticate(ctx, current.Token); err != nil {
		t.Errorf("current session should survive: %v", err)
	}
	if _, _, err := f.auth.Authenticate(ctx, other.Token); !errors.Is(err, service.ErrSessionInvalid) {
		t.Errorf("other session should be revoked: %v", err)
	}
	if _, err := f.auth.Login(ctx, "janedev", "secret123", service.ClientInfo{}); !errors.Is(err, service.ErrInvalidCredentials) {
		t.Error("old password should no longer work")
	}
	if _, err := f.auth.Login(ctx, "janedev", "newsecret456", service.ClientInfo{}); err != nil {
		t.Errorf("new password should work: %v", err)
	}
}

func TestChangePasswordValidation(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	ctx := context.Background()
	cases := map[string]service.PasswordInput{
		"current_password": {Current: "wrong1234", New: "newsecret456", Confirm: "newsecret456"},
		"new_password":     {Current: "secret123", New: "short", Confirm: "short"},
		"confirm_password": {Current: "secret123", New: "newsecret456", Confirm: "different789"},
	}
	for field, in := range cases {
		err := f.account.ChangePassword(ctx, u.ID, 0, in)
		if fieldErrors(t, err)[field] == "" {
			t.Errorf("expected error on %s, got %v", field, err)
		}
	}
	same := service.PasswordInput{Current: "secret123", New: "secret123", Confirm: "secret123"}
	if fieldErrors(t, f.account.ChangePassword(ctx, u.ID, 0, same))["new_password"] == "" {
		t.Error("reusing the current password should be rejected")
	}
}

func TestSessionManagement(t *testing.T) {
	f := newFixture(t)
	u := register(t, f)
	ctx := context.Background()
	current := login(t, f)
	second := login(t, f)
	login(t, f)

	list, err := f.account.Sessions(ctx, u.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("Sessions = %d, %v", len(list), err)
	}

	if err := f.account.RevokeSession(ctx, u.ID, current.Session.ID, current.Session.ID); !errors.Is(err, service.ErrCannotRevokeCurrent) {
		t.Errorf("revoking current: %v", err)
	}
	if err := f.account.RevokeSession(ctx, u.ID, second.Session.ID, current.Session.ID); err != nil {
		t.Fatal(err)
	}
	if f.sessions.CountForUser(u.ID) != 2 {
		t.Error("session not revoked")
	}

	n, err := f.account.RevokeOtherSessions(ctx, u.ID, current.Session.ID)
	if err != nil || n != 1 || f.sessions.CountForUser(u.ID) != 1 {
		t.Errorf("RevokeOtherSessions = %d, %v", n, err)
	}
}

func TestCannotRevokeAnotherUsersSession(t *testing.T) {
	f := newFixture(t)
	jane := register(t, f)
	ctx := context.Background()
	janeSession := login(t, f)

	other := validInput()
	other.Username, other.Email = "mallory", "mallory@example.com"
	mallory, err := f.auth.Register(ctx, other)
	if err != nil {
		t.Fatal(err)
	}

	err = f.account.RevokeSession(ctx, mallory.ID, janeSession.Session.ID, 0)
	if !errors.Is(err, models.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
	if f.sessions.CountForUser(jane.ID) != 1 {
		t.Error("another user's session must not be revoked")
	}
}
