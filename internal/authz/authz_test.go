package authz

import (
	"testing"

	"github.com/nexusknox/devvault/internal/models"
)

func TestCan(t *testing.T) {
	user := &models.User{Role: models.RoleUser, Status: models.UserActive}
	admin := &models.User{Role: models.RoleAdmin, Status: models.UserActive}
	suspendedAdmin := &models.User{Role: models.RoleAdmin, Status: models.UserSuspended}
	unknownRole := &models.User{Role: "superuser", Status: models.UserActive}

	cases := []struct {
		name string
		u    *models.User
		p    Permission
		want bool
	}{
		{"user can use app", user, UseApp, true},
		{"user cannot access admin", user, AdminAccess, false},
		{"user cannot manage users", user, ManageUsers, false},
		{"admin can use app", admin, UseApp, true},
		{"admin can access admin", admin, AdminAccess, true},
		{"admin can manage users", admin, ManageUsers, true},
		{"suspended admin has nothing", suspendedAdmin, AdminAccess, false},
		{"anonymous has nothing", nil, UseApp, false},
		{"unknown role has nothing", unknownRole, UseApp, false},
		{"unknown permission denied", admin, Permission("nope"), false},
	}
	for _, c := range cases {
		if got := Can(c.u, c.p); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
