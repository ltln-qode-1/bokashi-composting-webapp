package contentguard

import "errors"

// CodeForbiddenRole is the error code of every role refusal.
const CodeForbiddenRole = "forbidden_role"

// ErrForbiddenRole is returned when a role may not perform the action.
var ErrForbiddenRole = errors.New(CodeForbiddenRole)

// StatusPublished is the status value only PublishRoles may write.
const StatusPublished = "published"

// Collection is a guarded content collection.
type Collection string

const (
	CollectionTutorials Collection = "tutorials"
	CollectionFAQs      Collection = "faqs"
)

// Action is what a caller does to a collection.
type Action string

const (
	ActionRead   Action = "read"
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
)

// Access is the decision for one role, collection and action.
type Access struct {
	Allowed bool
	// PublishedOnly limits a read to published documents (REQ-2).
	PublishedOnly bool
}

// Rule decides role x collection x action, deny by default: an unknown role,
// collection or action is refused. Non-authors read published content only;
// authors read everything and may create, update and delete; only PublishRoles
// delete, because removing a document takes it off the live site.
func Rule(role Role, c Collection, a Action) Access {
	if c != CollectionTutorials && c != CollectionFAQs {
		return Access{}
	}
	switch a {
	case ActionRead:
		if IsAuthor(role) {
			return Access{Allowed: true}
		}
		if in(AllRoles, role) {
			return Access{Allowed: true, PublishedOnly: true}
		}
	case ActionCreate, ActionUpdate:
		return Access{Allowed: IsAuthor(role)}
	case ActionDelete:
		return Access{Allowed: CanPublish(role)}
	}
	return Access{}
}

// CheckWrite is the publish guard: a write that sets status published by a
// role below publisher fails with ErrForbiddenRole. Other statuses pass.
func CheckWrite(role Role, status string) error {
	if status == StatusPublished && !CanPublish(role) {
		return ErrForbiddenRole
	}
	return nil
}
