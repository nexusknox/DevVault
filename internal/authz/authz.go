// Package authz defines who may do what. Handlers and middleware ask this
// package instead of comparing roles directly, so the policy lives in one
// place and can grow (organization and project roles) without scattering
// role checks across the code base.
package authz

import "github.com/nexusknox/devvault/internal/models"

// Permission is a platform-level capability.
type Permission string

const (
	// UseApp covers ordinary signed-in functionality: the dashboard,
	// account settings and (from later phases) projects and repositories.
	UseApp Permission = "app.use"
	// AdminAccess allows viewing the administration area.
	AdminAccess Permission = "admin.access"
	// ManageUsers allows managing other users' accounts.
	ManageUsers Permission = "admin.users.manage"
)

var rolePermissions = map[models.Role]map[Permission]bool{
	models.RoleUser: {
		UseApp: true,
	},
	models.RoleAdmin: {
		UseApp:      true,
		AdminAccess: true,
		ManageUsers: true,
	},
}

// Can reports whether u holds permission p. Anonymous and suspended users
// hold no permissions.
func Can(u *models.User, p Permission) bool {
	if u == nil || !u.IsActive() {
		return false
	}
	return rolePermissions[u.Role][p]
}
