// Package consentjobs applies the side effects of a consent change or an
// objection. Jobs live in consent_side_effect_job, are claimed under a Postgres
// advisory lock and carry no consent payload: the worker reads the user's
// current state, so replaying a job (same dedup key) is harmless.
package consentjobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

const (
	defaultInterval = 30 * time.Second
	defaultBatch    = 100
)

// AudienceCleaner is the seam for removing a user's derived audience rows
// (segment membership, slates) once promotion is no longer allowed. No such
// tables exist yet, so the default does nothing; the implementation that
// owns them plugs in here. It must be idempotent.
type AudienceCleaner interface {
	DeleteAudienceRows(ctx context.Context, userID string) error
}

// NoopAudienceCleaner is the default AudienceCleaner.
type NoopAudienceCleaner struct{}

// DeleteAudienceRows does nothing.
func (NoopAudienceCleaner) DeleteAudienceRows(context.Context, string) error { return nil }

// StateQueries is the slice of *store.Queries a job reads and writes.
type StateQueries interface {
	consent.GateReader
	GetMarketingObjection(ctx context.Context, userID string) (store.GetMarketingObjectionRow, error)
	CancelPromotionalReminders(ctx context.Context, userID string) (int64, error)
}

// Result reports what one application of a job did.
type Result struct {
	// Promotable is whether the user currently allows promotional pushes.
	Promotable bool
	// Cancelled is how many pending reminders were cancelled.
	Cancelled int64
}

// Promotable reports whether userID may be sent promotional pushes right now:
// marketing_push is granted and there is no standing objection. A lifted
// objection never grants consent, so it only matters together with the grant.
func Promotable(ctx context.Context, q StateQueries, userID string) (bool, error) {
	if _, err := q.GetMarketingObjection(ctx, userID); err == nil {
		return false, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return consent.Allowed(ctx, q, userID, "marketing_push")
}

// Apply reads the current state of userID, cancels the pending promotional
// reminders when promotion is not allowed, and always runs the audience
// cleaner: it gates itself on the consent it owns (segment rows depend on the
// analytics purpose, not on marketing_push). A cleaner failure fails the job so
// the worker retries it. It is idempotent.
func Apply(ctx context.Context, q StateQueries, cleaner AudienceCleaner, userID string) (Result, error) {
	ok, err := Promotable(ctx, q, userID)
	if err != nil {
		return Result{}, err
	}
	var n int64
	if !ok {
		if n, err = q.CancelPromotionalReminders(ctx, userID); err != nil {
			return Result{}, err
		}
	}
	if err := cleaner.DeleteAudienceRows(ctx, userID); err != nil {
		return Result{}, err
	}
	return Result{Promotable: ok, Cancelled: n}, nil
}

// Worker drains consent_side_effect_job.
type Worker struct {
	Pool     *pgxpool.Pool
	Queries  *store.Queries
	Cleaner  AudienceCleaner
	Log      *slog.Logger
	Interval time.Duration
	Batch    int32
}

// RunOnce claims pending jobs under the advisory lock and applies each one in
// a single transaction. It returns how many jobs it completed; zero when
// another instance holds the lock.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	batch := w.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	cleaner := w.Cleaner
	if cleaner == nil {
		cleaner = NoopAudienceCleaner{}
	}
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := w.Queries.WithTx(tx)

	locked, err := q.TryLockConsentJobs(ctx)
	if err != nil || !locked {
		return 0, err
	}
	jobs, err := q.ListPendingConsentJobs(ctx, batch)
	if err != nil {
		return 0, err
	}
	for _, j := range jobs {
		if _, err := Apply(ctx, q, cleaner, j.UserID); err != nil {
			return 0, err
		}
		if err := q.CompleteConsentJob(ctx, j.DedupKey); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(jobs), nil
}

// Run calls RunOnce every Interval until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	log := w.Log
	if log == nil {
		log = slog.Default()
	}
	every := w.Interval
	if every <= 0 {
		every = defaultInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		n, err := w.RunOnce(ctx)
		switch {
		case errors.Is(err, context.Canceled):
			return
		case err != nil:
			log.Error("consent side-effects job", "err", err)
		case n > 0:
			log.Info("consent side-effects job", "completed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
