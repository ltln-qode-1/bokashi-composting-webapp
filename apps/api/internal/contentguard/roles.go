// Package contentguard is the role guard for /api/content-admin/*: six roles,
// deny by default. It holds the role sets, the per-collection access rules,
// the publish guard and the requireRole middleware. A 403 is written through
// audit.DeniedOnForbidden so every refusal leaves one denied audit row.
package contentguard

// Role is a content-admin role. Anything not listed here has no access.
type Role string

const (
	RoleLearner           Role = "learner"
	RoleAnalyst           Role = "analyst"
	RoleEditor            Role = "editor"
	RolePublisher         Role = "publisher"
	RoleGamificationAdmin Role = "gamification_admin"
	RoleSuperAdmin        Role = "super_admin"
)

// AllRoles are the six known roles.
var AllRoles = []Role{RoleLearner, RoleAnalyst, RoleEditor, RolePublisher, RoleGamificationAdmin, RoleSuperAdmin}

// AuthorRoles may create and edit content.
var AuthorRoles = []Role{RoleEditor, RolePublisher, RoleGamificationAdmin, RoleSuperAdmin}

// PublishRoles may set a document's status to published.
var PublishRoles = []Role{RolePublisher, RoleGamificationAdmin, RoleSuperAdmin}

func in(set []Role, r Role) bool {
	for _, s := range set {
		if s == r {
			return true
		}
	}
	return false
}

// IsAuthor reports whether r is in AuthorRoles. Unknown roles are not.
func IsAuthor(r Role) bool { return in(AuthorRoles, r) }

// CanPublish reports whether r is in PublishRoles. Unknown roles are not.
func CanPublish(r Role) bool { return in(PublishRoles, r) }
