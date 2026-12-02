package reminders

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
)

// Cancel reasons written when a completion ends a pending reminder.
const (
	CancelStepCompleted     = "step_completed"
	CancelTutorialCompleted = "tutorial_completed"
)

// Execer is the part of a pgx transaction ApplyCancel needs. Passing the
// caller's tx is what makes the cancel atomic with the completion event insert.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Completion names what a learner finished. StepID is empty for a tutorial
// completion. TutorialID may be empty for a step completion, in which case the
// step id alone selects the rows.
type Completion struct {
	UserID     string
	TutorialID string
	StepID     string
}

// Only pending and deferred rows are touched. A row in sending has already been
// claimed by the dispatcher and may be on the wire, so it is left alone: a
// completion that lands in that window still gets the reminder (REM-33-03, a
// known limitation). The rows are matched by user_id, so other users' reminders
// are never affected (REM-33-04).
const (
	cancelStepSQL = `UPDATE pending_reminder
		SET status = 'cancelled', cancel_reason = $4, updated_at = now()
		WHERE user_id = $1 AND step_id = $2 AND ($3 = '' OR tutorial_id = $3)
		  AND status IN ('pending','deferred')`
	cancelTutorialSQL = `UPDATE pending_reminder
		SET status = 'cancelled', cancel_reason = $3, updated_at = now()
		WHERE user_id = $1 AND tutorial_id = $2
		  AND status IN ('pending','deferred')`
)

// ApplyCancelStep cancels the user's pending and deferred reminders for a
// completed step (REM-33-01) and returns how many rows changed. Call it with
// the transaction that inserts the step_complete event.
func ApplyCancelStep(ctx context.Context, tx Execer, c Completion) (int64, error) {
	if c.UserID == "" || c.StepID == "" {
		return 0, errors.New("reminders: step completion needs user and step id")
	}
	tag, err := tx.Exec(ctx, cancelStepSQL, c.UserID, c.StepID, c.TutorialID, CancelStepCompleted)
	if err != nil {
		return 0, fmt.Errorf("reminders: cancel on step completion: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ApplyCancelTutorial cancels the user's pending and deferred reminders for a
// completed tutorial (REM-33-02), including its step-level rows.
func ApplyCancelTutorial(ctx context.Context, tx Execer, c Completion) (int64, error) {
	if c.UserID == "" || c.TutorialID == "" {
		return 0, errors.New("reminders: tutorial completion needs user and tutorial id")
	}
	tag, err := tx.Exec(ctx, cancelTutorialSQL, c.UserID, c.TutorialID, CancelTutorialCompleted)
	if err != nil {
		return 0, fmt.Errorf("reminders: cancel on tutorial completion: %w", err)
	}
	return tag.RowsAffected(), nil
}
