package consent

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// PgRepo is the Postgres Repo.
type PgRepo struct {
	pool *pgxpool.Pool
	q    *store.Queries
}

// NewPgRepo builds the Repo over pool; q must be built on the same pool.
func NewPgRepo(pool *pgxpool.Pool, q *store.Queries) *PgRepo {
	return &PgRepo{pool: pool, q: q}
}

// List returns the current decision of each recorded purpose.
func (r *PgRepo) List(ctx context.Context, userID string) ([]Entry, error) {
	return list(ctx, r.q, userID)
}

func list(ctx context.Context, q *store.Queries, userID string) ([]Entry, error) {
	rows, err := q.ListConsentCurrent(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		out = append(out, Entry{
			Purpose:       row.Purpose,
			Decision:      row.Decision,
			PolicyVersion: row.PolicyVersion,
			UpdatedAt:     row.UpdatedAt.Time,
		})
	}
	return out, nil
}

// Apply appends one consent_event per changed purpose and upserts
// consent_current for it, all in one transaction. The per-user advisory lock
// makes the read-then-write safe against a concurrent PUT.
func (r *PgRepo) Apply(ctx context.Context, userID, source, policy string, desired map[string]string) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := r.q.WithTx(tx)

	if err := q.LockConsentUser(ctx, userID); err != nil {
		return 0, err
	}
	current, err := list(ctx, q, userID)
	if err != nil {
		return 0, err
	}
	changes := Plan(current, desired, policy)
	dropSlates := false
	for _, c := range changes {
		if c.Purpose == PurposePersonalization && c.Decision != Granted {
			dropSlates = true
		}
		id := uuid.New()
		if err := q.InsertConsentEvent(ctx, store.InsertConsentEventParams{
			ConsentEventID: id,
			UserID:         userID,
			Purpose:        c.Purpose,
			Decision:       c.Decision,
			Source:         source,
			PolicyVersion:  policy,
		}); err != nil {
			return 0, err
		}
		if err := q.UpsertConsentCurrent(ctx, store.UpsertConsentCurrentParams{
			UserID:         userID,
			Purpose:        c.Purpose,
			Decision:       c.Decision,
			ConsentEventID: id,
			PolicyVersion:  policy,
		}); err != nil {
			return 0, err
		}
	}
	if dropSlates {
		if _, err := q.DeleteRecSlatesForUser(ctx, userID); err != nil {
			return 0, err
		}
	}
	if len(changes) > 0 {
		if err := q.EnqueueConsentJob(ctx, store.EnqueueConsentJobParams{
			DedupKey: "consent:" + uuid.NewString(),
			UserID:   userID,
		}); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(changes), nil
}

// GateReader is the slice of *store.Queries the consent gate uses.
type GateReader interface {
	GetConsentCurrentDecision(ctx context.Context, arg store.GetConsentCurrentDecisionParams) (string, error)
}

// Allowed is the shared consent gate: it reports whether userID currently has
// granted purpose, reading consent_current by primary key. No row, a rejection
// or a withdrawal all mean false. It is for code that needs consent (analytics,
// marketing); content routes do not call it and answer the same body either way.
func Allowed(ctx context.Context, g GateReader, userID, purpose string) (bool, error) {
	d, err := g.GetConsentCurrentDecision(ctx, store.GetConsentCurrentDecisionParams{UserID: userID, Purpose: purpose})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return d == Granted, nil
}
