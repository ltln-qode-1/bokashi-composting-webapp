package ingest

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/envelope"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/events"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/ruleworker"
)

const (
	// RateLimit is the number of requests one user may make per RateWindow.
	RateLimit = 120
	// RateWindow is the fixed rate-limit window.
	RateWindow = 60 * time.Second
)

// WriteOutcome is what the idempotent insert did with one event.
type WriteOutcome int

const (
	// Inserted means a new event_store row was written.
	Inserted WriteOutcome = iota
	// Duplicate means the same event_id and timestamp with the same payload was already stored.
	Duplicate
	// Conflict means the event_id is stored with a different timestamp or payload.
	Conflict
)

// EventWriter stores one validated event idempotently.
type EventWriter interface {
	Write(ctx context.Context, userID string, env envelope.Envelope) (WriteOutcome, error)
}

// Enqueuer hands a stored event to the rule worker intake. It reports whether
// a new job was created; handing over an event twice is a no-op.
type Enqueuer func(ctx context.Context, userID string, eventID uuid.UUID, ts time.Time) (bool, error)

// Limiter counts one request against key's current window.
type Limiter interface {
	Allow(ctx context.Context, key string, now time.Time) (ok bool, retryAfter time.Duration, err error)
}

// pgStore implements EventWriter and Limiter over one pool.
type pgStore struct{ pool *pgxpool.Pool }

func (s pgStore) Write(ctx context.Context, userID string, env envelope.Envelope) (WriteOutcome, error) {
	id, err := uuid.Parse(env.EventID)
	if err != nil {
		return Conflict, err
	}
	ts := env.OccurredAt.UTC().Truncate(time.Microsecond)
	feature := nullable(env.FeatureTarget)
	name := string(env.EventName)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Conflict, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialise writers of one event_id: the primary key includes event_ts, so
	// a second timestamp for the same id is not stopped by ON CONFLICT.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, env.EventID); err != nil {
		return Conflict, err
	}
	var gotTS time.Time
	var gotName string
	var gotUser, gotSession, gotFeature *string
	err = tx.QueryRow(ctx, `SELECT event_ts, event_name, user_id, session_id, feature_target
		FROM event_store WHERE event_id = $1 ORDER BY event_ts LIMIT 1`, id).
		Scan(&gotTS, &gotName, &gotUser, &gotSession, &gotFeature)
	switch {
	case err == nil:
		same := gotTS.UTC().Truncate(time.Microsecond).Equal(ts) && gotName == name &&
			eqPtr(gotUser, &userID) && eqPtr(gotSession, &env.SessionID) && eqPtr(gotFeature, feature)
		if same {
			return Duplicate, nil
		}
		return Conflict, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return Conflict, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id, session_id, feature_target)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (event_id, event_ts) DO NOTHING`,
		id, ts, name, userID, env.SessionID, feature); err != nil {
		return Conflict, err
	}
	// Same transaction as the insert: a completion is never stored without its
	// reminders being cancelled, and a rollback undoes both. The envelope
	// carries only the feature target, which names the step.
	if env.EventName == events.EventStepComplete {
		if _, err := reminders.ApplyCancelStep(ctx, tx, reminders.Completion{UserID: userID, StepID: env.FeatureTarget}); err != nil {
			return Conflict, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Conflict, err
	}
	return Inserted, nil
}

// Allow upserts the counter of key's current fixed window and compares it with RateLimit.
func (s pgStore) Allow(ctx context.Context, key string, now time.Time) (bool, time.Duration, error) {
	start := now.UTC().Truncate(RateWindow)
	var hits int
	err := s.pool.QueryRow(ctx, `INSERT INTO api_rate_limits (key, window_start, hits) VALUES ($1, $2, 1)
		ON CONFLICT (key, window_start) DO UPDATE SET hits = api_rate_limits.hits + 1
		RETURNING hits`, key, start).Scan(&hits)
	if err != nil {
		return false, 0, err
	}
	if hits == 1 {
		// Best effort: stale windows only cost space, never correctness.
		_, _ = s.pool.Exec(ctx, `DELETE FROM api_rate_limits WHERE key = $1 AND window_start < $2`, key, start)
	}
	if hits > RateLimit {
		return false, start.Add(RateWindow).Sub(now.UTC()), nil
	}
	return true, 0, nil
}

func pgEnqueue(pool *pgxpool.Pool) Enqueuer {
	return func(ctx context.Context, userID string, eventID uuid.UUID, ts time.Time) (bool, error) {
		return ruleworker.Enqueue(ctx, pool, userID, eventID, ts)
	}
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func eqPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
