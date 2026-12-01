package contentpublish

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
)

var (
	ErrScheduleInPast   = errors.New("contentpublish: schedule in past")
	ErrScheduleConflict = errors.New("contentpublish: schedule conflict")
)

const (
	ActionPublish   = "publish"
	ActionUnpublish = "unpublish"
)

// ScheduleRequest asks for a publish or unpublish at an absolute time.
// ReplaceID, when set, names the pending schedule of the same action that this
// request replaces; without it an existing pending schedule is a conflict.
type ScheduleRequest struct {
	Action    string
	At        time.Time
	VersionNo int
	ReplaceID int64
}

// ScheduleResult is the body of a successful schedule or cancel.
type ScheduleResult struct {
	ID        int64     `json:"scheduleId"`
	Slug      string    `json:"slug"`
	ContentID string    `json:"id"`
	Action    string    `json:"action"`
	VersionNo *int      `json:"versionId,omitempty"`
	At        time.Time `json:"at"`
	Status    string    `json:"status"`
	Replaced  *int64    `json:"replacedScheduleId,omitempty"`
}

// Scheduler records and cancels pending schedules.
type Scheduler interface {
	Schedule(ctx context.Context, slug, id string, req ScheduleRequest, actorID string) (ScheduleResult, error)
	CancelSchedule(ctx context.Context, slug, id, action, actorID string) (ScheduleResult, error)
}

// PgScheduler implements Scheduler on Postgres. Now is time.Now when nil.
type PgScheduler struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

func (s PgScheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// PgScheduler reuses the publication service's document lock and version lookup.
func (s PgScheduler) Schedule(ctx context.Context, slug, id string, req ScheduleRequest, actorID string) (ScheduleResult, error) {
	if !req.At.After(s.now()) {
		return ScheduleResult{}, ErrScheduleInPast
	}
	k, tx, err := PgService{DB: s.DB}.begin(ctx, slug, id)
	if err != nil {
		return ScheduleResult{}, err
	}
	defer tx.Rollback(ctx)

	var versionNo *int
	if req.Action == ActionPublish {
		no, err := resolve(ctx, k, tx, id, req.VersionNo)
		if err != nil {
			return ScheduleResult{}, err
		}
		if err := k.validate(ctx, tx, id, no); err != nil {
			return ScheduleResult{}, mapErr(err)
		}
		versionNo = &no
	}

	res := ScheduleResult{Slug: slug, ContentID: id, Action: req.Action, VersionNo: versionNo, At: req.At.UTC(), Status: "pending"}
	if req.ReplaceID > 0 {
		tag, err := tx.Exec(ctx,
			`UPDATE content_schedule SET status = 'cancelled', cancelled_at = now()
			 WHERE id = $1 AND slug = $2 AND content_id = $3 AND action = $4 AND status = 'pending'`,
			req.ReplaceID, slug, id, req.Action)
		if err != nil {
			return ScheduleResult{}, err
		}
		if tag.RowsAffected() == 0 {
			return ScheduleResult{}, ErrNotFound
		}
		res.Replaced = &req.ReplaceID
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO content_schedule (slug, content_id, version_no, action, run_at, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		slug, id, versionNo, req.Action, res.At, actorID).Scan(&res.ID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ScheduleResult{}, ErrScheduleConflict
	}
	if err != nil {
		return ScheduleResult{}, err
	}
	detail := map[string]any{"scheduleId": res.ID, "action": req.Action, "at": res.At.Format(time.RFC3339)}
	if versionNo != nil {
		detail["versionNo"] = *versionNo
	}
	if res.Replaced != nil {
		detail["oldScheduleId"] = *res.Replaced
	}
	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: actorID, Action: "schedule_" + req.Action, ResourceType: slug, ResourceID: id,
		Outcome: audit.OutcomeSuccess, Detail: detail,
	}); err != nil {
		return ScheduleResult{}, err
	}
	return res, tx.Commit(ctx)
}

func (s PgScheduler) CancelSchedule(ctx context.Context, slug, id, action, actorID string) (ScheduleResult, error) {
	_, tx, err := PgService{DB: s.DB}.begin(ctx, slug, id)
	if err != nil {
		return ScheduleResult{}, err
	}
	defer tx.Rollback(ctx)
	res := ScheduleResult{Slug: slug, ContentID: id, Action: action, Status: "cancelled"}
	err = tx.QueryRow(ctx,
		`UPDATE content_schedule SET status = 'cancelled', cancelled_at = now()
		 WHERE slug = $1 AND content_id = $2 AND action = $3 AND status = 'pending'
		 RETURNING id, version_no, run_at`, slug, id, action).Scan(&res.ID, &res.VersionNo, &res.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScheduleResult{}, ErrNotFound
	}
	if err != nil {
		return ScheduleResult{}, err
	}
	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: actorID, Action: "cancel_schedule_" + action, ResourceType: slug, ResourceID: id,
		Outcome: audit.OutcomeSuccess, Detail: map[string]any{"scheduleId": res.ID},
	}); err != nil {
		return ScheduleResult{}, err
	}
	return res, tx.Commit(ctx)
}
