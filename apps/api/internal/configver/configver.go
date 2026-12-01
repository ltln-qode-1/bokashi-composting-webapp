// Package configver is the pure config version state machine: allowed
// transitions, who may perform each, body-hash-bound approvals, go-live that
// archives N-1, and rollback as a new version N+1. It does no I/O; the
// persistence layer loads a config key's versions, calls these functions and
// stores the result.
package configver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

type State string

const (
	Draft     State = "draft"
	Review    State = "review"
	Scheduled State = "scheduled"
	Live      State = "live"
	Archived  State = "archived"
)

type Role string

const (
	Editor   Role = "editor"
	Approver Role = "approver"
	System   Role = "system"
)

var (
	ErrTransitionNotAllowed = errors.New("configver: transition not allowed")
	ErrRoleNotAllowed       = errors.New("configver: role may not perform this transition")
	ErrNotEditable          = errors.New("configver: only draft and review versions can be edited")
	ErrNoApproval           = errors.New("configver: no approval bound to the current body")
	ErrSelfApproval         = errors.New("configver: author may not approve their own version")
	ErrPublishAtRequired    = errors.New("configver: publishAt is required to schedule")
	ErrNotDue               = errors.New("configver: publishAt has not been reached")
	ErrBadRollbackSource    = errors.New("configver: rollback source must be live or archived")
	ErrVersionNotFound      = errors.New("configver: version not found")
)

// Approval binds an approver to the exact body they reviewed.
type Approval struct {
	ApproverID string
	BodyHash   string
	At         time.Time
}

// Version is one immutable-history entry of a config key. Number is
// monotonically increasing per key and never reused.
type Version struct {
	Number         int
	State          State
	Body           []byte
	BodyHash       string
	AuthorID       string
	Approval       *Approval
	PublishAt      *time.Time
	LiveFrom       *time.Time
	LiveUntil      *time.Time
	RolledBackFrom *int
}

// allowed maps each transition to the roles that may perform it.
var allowed = map[State]map[State][]Role{
	Draft:     {Review: {Editor, Approver}, Archived: {Editor, Approver}},
	Review:    {Draft: {Editor, Approver}, Scheduled: {Approver}},
	Scheduled: {Draft: {Approver}, Live: {System}},
	Live:      {Archived: {System}},
	Archived:  {},
}

// HashBody returns the hex SHA-256 that approvals are bound to.
func HashBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// CanTransition reports whether role may move a version from -> to.
func CanTransition(from, to State, role Role) error {
	roles, ok := allowed[from][to]
	if !ok {
		return fmt.Errorf("%w: %s -> %s", ErrTransitionNotAllowed, from, to)
	}
	for _, r := range roles {
		if r == role {
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s as %s", ErrRoleNotAllowed, from, to, role)
}

// NewDraft creates the next version of a key as a draft.
func NewDraft(existing []Version, body []byte, authorID string) Version {
	return Version{
		Number:   nextNumber(existing),
		State:    Draft,
		Body:     body,
		BodyHash: HashBody(body),
		AuthorID: authorID,
	}
}

// Edit replaces the body of a draft or review version. Because approvals are
// bound to the body hash, a changed body clears the approval; the version
// stays in its state.
func Edit(v Version, body []byte) (Version, error) {
	if v.State != Draft && v.State != Review {
		return v, ErrNotEditable
	}
	h := HashBody(body)
	if h != v.BodyHash {
		v.Approval = nil
	}
	v.Body = body
	v.BodyHash = h
	return v, nil
}

// Submit moves a draft to review.
func Submit(v Version, role Role) (Version, error) {
	if err := CanTransition(v.State, Review, role); err != nil {
		return v, err
	}
	v.State = Review
	v.Approval = nil
	return v, nil
}

// Approve records an approval on a review version, bound to bodyHash, the hash
// the approver actually saw. A stale hash is refused. Four-eyes: the author
// cannot approve their own version.
func Approve(v Version, approverID, bodyHash string, now time.Time) (Version, error) {
	if v.State != Review {
		return v, fmt.Errorf("%w: approve needs review, is %s", ErrTransitionNotAllowed, v.State)
	}
	if approverID == v.AuthorID {
		return v, ErrSelfApproval
	}
	if bodyHash != v.BodyHash {
		return v, fmt.Errorf("%w: approved hash does not match current body", ErrNoApproval)
	}
	v.Approval = &Approval{ApproverID: approverID, BodyHash: bodyHash, At: now}
	return v, nil
}

// Reject sends a review version back to draft, clearing its approval.
func Reject(v Version, role Role) (Version, error) {
	if err := CanTransition(v.State, Draft, role); err != nil || v.State != Review {
		if err == nil {
			err = ErrTransitionNotAllowed
		}
		return v, err
	}
	v.State = Draft
	v.Approval = nil
	return v, nil
}

// Schedule moves an approved review version to scheduled. The approval must
// be bound to the current body hash.
func Schedule(v Version, publishAt time.Time, role Role) (Version, error) {
	if err := CanTransition(v.State, Scheduled, role); err != nil {
		return v, err
	}
	if publishAt.IsZero() {
		return v, ErrPublishAtRequired
	}
	if !approved(v) {
		return v, ErrNoApproval
	}
	v.State = Scheduled
	v.PublishAt = &publishAt
	return v, nil
}

// Unschedule cancels a scheduled version back to draft, clearing approval.
func Unschedule(v Version, role Role) (Version, error) {
	if v.State != Scheduled {
		return v, fmt.Errorf("%w: unschedule needs scheduled, is %s", ErrTransitionNotAllowed, v.State)
	}
	if err := CanTransition(Scheduled, Draft, role); err != nil {
		return v, err
	}
	v.State = Draft
	v.Approval = nil
	v.PublishAt = nil
	return v, nil
}

// Discard archives a draft that will never be published.
func Discard(v Version, role Role, now time.Time) (Version, error) {
	if v.State != Draft {
		return v, fmt.Errorf("%w: discard needs draft, is %s", ErrTransitionNotAllowed, v.State)
	}
	if err := CanTransition(Draft, Archived, role); err != nil {
		return v, err
	}
	v.State = Archived
	v.LiveUntil = nil
	return v, nil
}

// GoLive is what the in-process scheduler calls for a due scheduled version.
// It returns the full updated version list: the target becomes live and the
// previous live version (N-1) is archived with LiveUntil set, so a key never
// has more than one live version.
func GoLive(versions []Version, number int, now time.Time) ([]Version, error) {
	idx := indexOf(versions, number)
	if idx < 0 {
		return nil, ErrVersionNotFound
	}
	t := versions[idx]
	if err := CanTransition(t.State, Live, System); err != nil {
		return nil, err
	}
	if t.PublishAt == nil || t.PublishAt.After(now) {
		return nil, ErrNotDue
	}
	if !approved(t) {
		return nil, ErrNoApproval
	}
	out := make([]Version, len(versions))
	copy(out, versions)
	for i := range out {
		if out[i].State == Live {
			if err := CanTransition(Live, Archived, System); err != nil {
				return nil, err
			}
			until := now
			out[i].State = Archived
			out[i].LiveUntil = &until
		}
	}
	from := now
	out[idx].State = Live
	out[idx].LiveFrom = &from
	return out, nil
}

// Due returns the numbers of scheduled versions whose publishAt has passed,
// oldest publishAt first.
func Due(versions []Version, now time.Time) []int {
	var due []Version
	for _, v := range versions {
		if v.State == Scheduled && v.PublishAt != nil && !v.PublishAt.After(now) {
			due = append(due, v)
		}
	}
	for i := 1; i < len(due); i++ {
		for j := i; j > 0 && due[j].PublishAt.Before(*due[j-1].PublishAt); j-- {
			due[j], due[j-1] = due[j-1], due[j]
		}
	}
	nums := make([]int, len(due))
	for i, v := range due {
		nums[i] = v.Number
	}
	return nums
}

// Rollback creates version N+1 whose payload equals the source version's. It
// never mutates the source or any history, and the new version starts in
// review with no approval: it must be approved and scheduled like any other.
func Rollback(versions []Version, source int, actorID string) (Version, error) {
	idx := indexOf(versions, source)
	if idx < 0 {
		return Version{}, ErrVersionNotFound
	}
	src := versions[idx]
	if src.State != Live && src.State != Archived {
		return Version{}, ErrBadRollbackSource
	}
	body := append([]byte(nil), src.Body...)
	from := src.Number
	return Version{
		Number:         nextNumber(versions),
		State:          Review,
		Body:           body,
		BodyHash:       HashBody(body),
		AuthorID:       actorID,
		RolledBackFrom: &from,
	}, nil
}

func approved(v Version) bool {
	return v.Approval != nil && v.Approval.BodyHash == v.BodyHash
}

func nextNumber(versions []Version) int {
	max := 0
	for _, v := range versions {
		if v.Number > max {
			max = v.Number
		}
	}
	return max + 1
}

func indexOf(versions []Version, number int) int {
	for i, v := range versions {
		if v.Number == number {
			return i
		}
	}
	return -1
}
