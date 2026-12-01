package contentjobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentguard"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentpublish"
)

const (
	// MaxRetries is how many times a failing job is retried after its first run.
	MaxRetries = 2

	// Audit reasons of a scheduled run.
	ReasonIdentityMissing = "scheduler_identity_missing"
	ReasonSuperseded      = "superseded"
	ReasonNoop            = "noop_already_in_state"

	statusDone   = "done"
	statusFailed = "failed"
)

// Job is one due row of content_schedule.
type Job struct {
	ID        int64
	Slug      string
	ContentID string
	VersionNo int // 0 for an unpublish
	Action    string
	RunAt     time.Time
	CreatedBy string
	Attempts  int
}

// Key is the idempotency key content:{id}:v{version}:{action}:{scheduledAt}.
func (j Job) Key() string {
	return fmt.Sprintf("content:%s:v%d:%s:%s", j.ContentID, j.VersionNo, j.Action, j.RunAt.UTC().Format(time.RFC3339))
}

// JobStore is the Postgres side of the handler.
type JobStore interface {
	// Due lists pending jobs with run_at <= now, oldest first.
	Due(ctx context.Context, now time.Time) ([]Job, error)
	// Begin stores the job's key, counts the attempt, and reports whether the
	// job is still pending (false when it was cancelled meanwhile).
	Begin(ctx context.Context, j Job, key string) (bool, error)
	// Published returns the live version of the document, 0 when none.
	Published(ctx context.Context, slug, id string) (int, error)
	// Finish ends the job with status and writes entry in the same transaction.
	Finish(ctx context.Context, j Job, status, lastError string, entry audit.Entry) error
	// Retry records a failed attempt and leaves the job pending.
	Retry(ctx context.Context, j Job, lastError string) error
}

// Roles resolves the content role of an account at run time. ok is false when
// the account does not exist or is not usable.
type Roles interface {
	Role(ctx context.Context, userID string) (role contentguard.Role, ok bool, err error)
}

// PublishContent is the publishContent job handler. It runs each due schedule
// as the user who scheduled it: the role is checked against PublishRoles at
// run time and the publish goes through contentpublish.Service, so the approval
// gate, validation, ledger and audit rows of a manual publish apply unchanged.
type PublishContent struct {
	Jobs    JobStore
	Roles   Roles
	Service contentpublish.Service
	Log     *slog.Logger
}

func (p *PublishContent) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// RunDue runs every due job and returns how many were acted on. A failing job
// never stops the others.
func (p *PublishContent) RunDue(ctx context.Context, now time.Time) (int, error) {
	jobs, err := p.Jobs.Due(ctx, now)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, j := range jobs {
		ran, err := p.runOne(ctx, j)
		if err != nil {
			p.logger().ErrorContext(ctx, "publishContent job", "schedule_id", j.ID, "attempt", j.Attempts+1, "err", err)
			errs = append(errs, err)
		}
		if ran {
			n++
		}
	}
	return n, errors.Join(errs...)
}

func (p *PublishContent) entry(j Job, key, actor, outcome, reason string) audit.Entry {
	return audit.Entry{
		ActorID: actor, Action: ScheduledActionPrefix + "_" + j.Action, ResourceType: j.Slug, ResourceID: j.ContentID,
		Outcome: outcome, Reason: reason,
		Detail: map[string]any{"scheduleId": j.ID, "idempotencyKey": key, "versionNo": j.VersionNo, "attempt": j.Attempts + 1},
	}
}

// runOne returns whether the job reached an outcome. An error means a retryable
// failure; once the retries are spent the job ends failed with an error row.
func (p *PublishContent) runOne(ctx context.Context, j Job) (bool, error) {
	key := j.Key()
	pending, err := p.Jobs.Begin(ctx, j, key)
	if err != nil || !pending {
		return false, err
	}
	err = p.execute(ctx, j, key)
	if err == nil {
		return true, nil
	}
	if j.Attempts < MaxRetries {
		if rerr := p.Jobs.Retry(ctx, j, err.Error()); rerr != nil {
			return false, errors.Join(err, rerr)
		}
		return false, err
	}
	e := p.entry(j, key, j.CreatedBy, audit.OutcomeError, "retries_exhausted")
	e.Detail["error"] = err.Error()
	if ferr := p.Jobs.Finish(ctx, j, statusFailed, err.Error(), e); ferr != nil {
		return false, errors.Join(err, ferr)
	}
	return true, nil
}

// execute performs one attempt. Outcomes that retrying cannot change are
// recorded and return nil; only infrastructure errors are returned.
func (p *PublishContent) execute(ctx context.Context, j Job, key string) error {
	if _, perr := uuid.Parse(j.CreatedBy); perr != nil {
		return p.Jobs.Finish(ctx, j, statusFailed, ReasonIdentityMissing, p.entry(j, key, "", audit.OutcomeDenied, ReasonIdentityMissing))
	}
	role, ok, err := p.Roles.Role(ctx, j.CreatedBy)
	if err != nil {
		return err
	}
	if !ok {
		return p.Jobs.Finish(ctx, j, statusFailed, ReasonIdentityMissing, p.entry(j, key, "", audit.OutcomeDenied, ReasonIdentityMissing))
	}
	if !contentguard.CanPublish(role) {
		return p.Jobs.Finish(ctx, j, statusFailed, audit.ReasonForbiddenRole, p.entry(j, key, j.CreatedBy, audit.OutcomeDenied, audit.ReasonForbiddenRole))
	}
	live, err := p.Jobs.Published(ctx, j.Slug, j.ContentID)
	if err != nil {
		return err
	}
	switch {
	case j.Action == contentpublish.ActionPublish && live > j.VersionNo:
		return p.Jobs.Finish(ctx, j, statusDone, ReasonSuperseded, p.entry(j, key, j.CreatedBy, audit.OutcomeSuccess, ReasonSuperseded))
	case j.Action == contentpublish.ActionPublish && live == j.VersionNo, j.Action == contentpublish.ActionUnpublish && live == 0:
		return p.Jobs.Finish(ctx, j, statusDone, ReasonNoop, p.entry(j, key, j.CreatedBy, audit.OutcomeSuccess, ReasonNoop))
	}
	if j.Action == contentpublish.ActionPublish {
		_, err = p.Service.Publish(ctx, j.Slug, j.ContentID, j.VersionNo, j.CreatedBy)
	} else {
		_, err = p.Service.Unpublish(ctx, j.Slug, j.ContentID, j.CreatedBy)
	}
	switch {
	case err == nil:
		return p.Jobs.Finish(ctx, j, statusDone, "", p.entry(j, key, j.CreatedBy, audit.OutcomeSuccess, ""))
	case isPermanent(err):
		e := p.entry(j, key, j.CreatedBy, audit.OutcomeError, "publish_refused")
		e.Detail["error"] = err.Error()
		return p.Jobs.Finish(ctx, j, statusFailed, err.Error(), e)
	}
	return err
}

// isPermanent reports an error a retry cannot fix: the content itself refuses.
func isPermanent(err error) bool {
	for _, t := range []error{
		contentpublish.ErrNotFound, contentpublish.ErrApprovalRequired, contentpublish.ErrInvalid,
		contentpublish.ErrConflict, contentpublish.ErrWrongState,
	} {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}

// PgJobStore implements JobStore and Roles on Postgres.
type PgJobStore struct {
	DB *pgxpool.Pool
}

var publishedSQL = map[string]string{
	contentpublish.SlugTutorials: `SELECT COALESCE(published_version_no, 0) FROM tutorials WHERE id = $1`,
	contentpublish.SlugFAQs:      `SELECT COALESCE(published_version_no, 0) FROM faqs WHERE id = $1`,
}

func (s PgJobStore) Due(ctx context.Context, now time.Time) ([]Job, error) {
	rows, err := s.DB.Query(ctx,
		`SELECT id, slug, content_id, COALESCE(version_no, 0), action, run_at, created_by, attempts
		 FROM content_schedule WHERE status = 'pending' AND run_at <= $1 ORDER BY run_at, id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.Slug, &j.ContentID, &j.VersionNo, &j.Action, &j.RunAt, &j.CreatedBy, &j.Attempts); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s PgJobStore) Begin(ctx context.Context, j Job, key string) (bool, error) {
	tag, err := s.DB.Exec(ctx,
		`UPDATE content_schedule SET idempotency_key = $2, attempts = attempts + 1 WHERE id = $1 AND status = 'pending'`, j.ID, key)
	return tag.RowsAffected() == 1, err
}

func (s PgJobStore) Published(ctx context.Context, slug, id string) (int, error) {
	q, ok := publishedSQL[slug]
	if !ok {
		return 0, contentpublish.ErrNotFound
	}
	var no int
	err := s.DB.QueryRow(ctx, q, id).Scan(&no)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, contentpublish.ErrNotFound
	}
	return no, err
}

func (s PgJobStore) Finish(ctx context.Context, j Job, status, lastError string, entry audit.Entry) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`UPDATE content_schedule SET status = $2, last_error = NULLIF($3, ''), finished_at = now() WHERE id = $1`,
		j.ID, status, lastError); err != nil {
		return err
	}
	if err := audit.WriteAudit(ctx, tx, entry); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgJobStore) Retry(ctx context.Context, j Job, lastError string) error {
	_, err := s.DB.Exec(ctx, `UPDATE content_schedule SET last_error = $2 WHERE id = $1`, j.ID, lastError)
	return err
}

// Role mirrors contentguard.SessionRole for an account looked up by id: an
// admin is super_admin and everyone else a learner, until roles are stored.
func (s PgJobStore) Role(ctx context.Context, userID string) (contentguard.Role, bool, error) {
	var admin bool
	err := s.DB.QueryRow(ctx, `SELECT is_admin FROM users WHERE id = $1 AND status = 'active'`, userID).Scan(&admin)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if admin {
		return contentguard.RoleSuperAdmin, true, nil
	}
	return contentguard.RoleLearner, true, nil
}
