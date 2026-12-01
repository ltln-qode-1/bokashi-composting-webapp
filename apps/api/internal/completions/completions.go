// Package completions is the completion projection consumer: it maps
// step_completed and tutorial_completed events from the events.rules queue
// into learner_completions and makes sure the learner has a zero-valued
// gam_user_totals row. It never reads or writes event_store, and it never
// touches the counters, which belong to the award writer.
package completions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// Event types handled by the projection.
const (
	StepCompleted     = "step_completed"
	TutorialCompleted = "tutorial_completed"
)

// Event is the slice of the queue envelope the projection needs. UserID is the
// opaque text id and is copied as is.
type Event struct {
	EventID    uuid.UUID
	Type       string
	UserID     string
	TutorialID string
	StepID     string
	OccurredAt time.Time
}

// Applier is the storage the consumer writes through.
type Applier interface {
	// Apply inserts the completion (ignoring a repeat) and ensures the totals
	// row, in one transaction. It reports whether a new completion row was written.
	Apply(ctx context.Context, p store.InsertLearnerCompletionParams) (bool, error)
}

// Consumer handles events from the events.rules queue.
type Consumer struct {
	Store Applier
}

// ErrIgnored is returned for events the projection does not map; the queue
// worker should acknowledge them.
var ErrIgnored = errors.New("completions: event type not projected")

// Handle projects one event. Redelivery and replay are safe: the unique key on
// learner_completions absorbs repeats.
func (c *Consumer) Handle(ctx context.Context, e Event) (bool, error) {
	if e.Type != StepCompleted && e.Type != TutorialCompleted {
		return false, ErrIgnored
	}
	if e.UserID == "" {
		return false, errors.New("completions: event has no user id")
	}
	step := e.StepID
	if e.Type == TutorialCompleted {
		step = ""
	} else if step == "" {
		return false, errors.New("completions: step_completed without step_id")
	}
	inserted, err := c.Store.Apply(ctx, store.InsertLearnerCompletionParams{
		UserID:        e.UserID,
		Kind:          e.Type,
		TutorialID:    e.TutorialID,
		StepID:        step,
		CompletedAt:   pgtype.Timestamptz{Time: e.OccurredAt, Valid: true},
		SourceEventID: e.EventID,
	})
	if err != nil {
		return false, fmt.Errorf("completions: apply %s: %w", e.EventID, err)
	}
	return inserted, nil
}

// PgStore is the Postgres Applier.
type PgStore struct {
	DB interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}
}

// Apply implements Applier.
func (s PgStore) Apply(ctx context.Context, p store.InsertLearnerCompletionParams) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := store.New(tx)
	n, err := q.InsertLearnerCompletion(ctx, p)
	if err != nil {
		return false, err
	}
	if err := q.EnsureGamUserTotals(ctx, p.UserID); err != nil {
		return false, err
	}
	return n == 1, tx.Commit(ctx)
}
