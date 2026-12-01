// Package audit writes the append-only audit_log. Content hooks and admin
// routes call WriteAudit; a 403 from a role guard is recorded as outcome
// denied by DeniedOnForbidden. Rows are never updated or deleted: the table's
// trigger and the runtime role's grants (INSERT and SELECT only) enforce it.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	OutcomeSuccess = "success"
	OutcomeError   = "error"
	OutcomeDenied  = "denied"

	// ReasonForbiddenRole is the reason of a denied row written for a 403.
	ReasonForbiddenRole = "forbidden_role"
)

// Execer is the subset of *pgxpool.Pool (or pgx.Tx) WriteAudit uses; pass a
// transaction to write the row atomically with the change it records.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Entry is one audit row. ActorID is the opaque account id, never an email.
type Entry struct {
	ActorID      string
	Action       string
	ResourceType string
	ResourceID   string
	Outcome      string
	Reason       string
	Detail       map[string]any
}

// Validate reports the first problem that would make the insert fail.
func (e Entry) Validate() error {
	switch e.Outcome {
	case OutcomeSuccess, OutcomeError, OutcomeDenied:
	default:
		return fmt.Errorf("audit: outcome %q is not success, error or denied", e.Outcome)
	}
	if n := utf8.RuneCountInString(e.Action); n < 1 || n > 100 {
		return errors.New("audit: action must be 1 to 100 characters")
	}
	if n := utf8.RuneCountInString(e.ResourceType); n < 1 || n > 100 {
		return errors.New("audit: resource type must be 1 to 100 characters")
	}
	return nil
}

const insertSQL = `INSERT INTO audit_log (actor_id, action, resource_type, resource_id, outcome, reason, detail)
VALUES (NULLIF($1, ''), $2, $3, NULLIF($4, ''), $5, NULLIF($6, ''), $7::jsonb)`

// WriteAudit appends one row to audit_log.
func WriteAudit(ctx context.Context, db Execer, e Entry) error {
	if err := e.Validate(); err != nil {
		return err
	}
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("audit: detail: %w", err)
	}
	_, err = db.Exec(ctx, insertSQL, e.ActorID, e.Action, e.ResourceType, e.ResourceID, e.Outcome, e.Reason, string(raw))
	return err
}

// Describe names the request a denied row records.
type Describe func(r *http.Request) Entry

// DeniedOnForbidden wraps a role guard: when the guard answers 403 it appends
// one row with outcome denied and reason forbidden_role. describe supplies
// the actor, action and resource; the outcome and reason are set here. A
// failed audit write is passed to onErr and never changes the response.
func DeniedOnForbidden(db Execer, describe Describe, onErr func(context.Context, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r)
			if sw.status != http.StatusForbidden || db == nil {
				return
			}
			e := describe(r)
			e.Outcome = OutcomeDenied
			e.Reason = ReasonForbiddenRole
			if err := WriteAudit(r.Context(), db, e); err != nil && onErr != nil {
				onErr(r.Context(), err)
			}
		})
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
