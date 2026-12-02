// Package reminderscan queues incomplete-step and inactivity reminders. Two
// in-process scans run on UTC clock boundaries (every 15 minutes and hourly),
// each under its own Postgres advisory lock so that only one app instance runs
// a given tick. Rows are written to pending_reminder with ON CONFLICT DO
// NOTHING on dedup_key, so a repeated scan changes nothing. Delivery, caps and
// quiet hours are the dispatcher's concern, not the scan's.
package reminderscan

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

const (
	// IncompleteStepInterval and InactivityInterval are the tick lengths; both
	// are aligned to UTC multiples of the interval.
	IncompleteStepInterval = 15 * time.Minute
	InactivityInterval     = time.Hour

	// Distinct advisory lock ids, one per scan.
	incompleteLockKey int64 = 0x52454d535445 // "REMSTE"
	inactivityLockKey int64 = 0x52454d494e41 // "REMINA"

	// lookbackDays bounds the event_store read of both scans.
	lookbackDays = 180
)

// Pool is the subset of *pgxpool.Pool the scans use.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Job runs both scans.
type Job struct {
	Pool Pool
	Log  *slog.Logger
	Now  func() time.Time
}

// Result is what one scan did.
type Result struct {
	// Skipped is true when another instance held the lock.
	Skipped bool
	// Created is how many pending rows were inserted.
	Created int
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now().UTC()
	}
	return time.Now().UTC()
}

// The rules CTE picks the latest version of each enabled rule of a category
// whose threshold column is set, with the delay of its first sequence step. A
// rule whose threshold is null is never scanned.
const rulesCTE = `rules AS (
	SELECT r.rule_id, v.version, r.category, s.delay_seconds,
		(v.definition->>$2)::float8 AS threshold
	FROM reminder_rule r
	JOIN LATERAL (SELECT version, definition FROM reminder_rule_version
		WHERE rule_id = r.rule_id ORDER BY version DESC LIMIT 1) v ON true
	JOIN reminder_sequence s ON s.rule_id = r.rule_id AND s.version = v.version AND s.seq_no = 1
	WHERE r.enabled AND r.category = $1 AND v.definition->>$2 IS NOT NULL
)`

// A step counts as started from the first view_3d_step event carrying its
// tutorialId and stepId. It is incomplete while learner_completions has no
// step_completed row for it, and due once the threshold has passed since the
// start. The dedup key names rule, user and step, so a step is queued once
// per rule however often the scan runs.
const incompleteStepSQL = `WITH ` + rulesCTE + `,
started AS (
	SELECT user_id, properties->>'tutorialId' AS tutorial_id, properties->>'stepId' AS step_id,
		min(event_ts) AS started_at
	FROM event_store
	WHERE event_name = 'view_3d_step' AND user_id IS NOT NULL
	  AND event_ts >= $3::timestamptz - make_interval(days => $4) AND event_ts <= $3
	  AND coalesce(properties->>'tutorialId', '') <> '' AND coalesce(properties->>'stepId', '') <> ''
	GROUP BY 1, 2, 3
)
INSERT INTO pending_reminder
	(user_id, rule_id, rule_version, seq_no, tutorial_id, step_id, category, dedup_key, due_at)
SELECT st.user_id, ru.rule_id, ru.version, 1, st.tutorial_id, st.step_id, ru.category,
	format('incomplete_step:%s:%s:%s:%s', ru.rule_id, st.user_id, st.tutorial_id, st.step_id),
	$3::timestamptz + make_interval(secs => ru.delay_seconds)
FROM started st
CROSS JOIN rules ru
WHERE st.started_at <= $3::timestamptz - make_interval(secs => ru.threshold * 3600)
  AND NOT EXISTS (SELECT 1 FROM learner_completions lc
	WHERE lc.user_id = st.user_id AND lc.kind = 'step_completed'
	  AND lc.tutorial_id = st.tutorial_id AND lc.step_id = st.step_id)
ON CONFLICT (dedup_key) DO NOTHING`

// A learner is inactive once their latest event is older than the threshold.
// One episode is one stretch of inactivity: a row created after the learner's
// last activity means the episode is already queued, and episode_no, the
// last part of the dedup key, is the count of earlier inactivity rows of the
// learner and rule plus one.
const inactivitySQL = `WITH ` + rulesCTE + `,
last AS (
	SELECT user_id, max(event_ts) AS last_ts
	FROM event_store
	WHERE user_id IS NOT NULL
	  AND event_ts >= $3::timestamptz - make_interval(days => $4) AND event_ts <= $3
	GROUP BY user_id
),
due AS (
	SELECT l.user_id, ru.*,
		(SELECT count(*) FROM pending_reminder p
			WHERE p.user_id = l.user_id AND p.rule_id = ru.rule_id) AS prior
	FROM last l
	CROSS JOIN rules ru
	WHERE l.last_ts <= $3::timestamptz - make_interval(days => ru.threshold::int)
	  AND NOT EXISTS (SELECT 1 FROM pending_reminder p
		WHERE p.user_id = l.user_id AND p.rule_id = ru.rule_id AND p.created_at > l.last_ts)
)
INSERT INTO pending_reminder
	(user_id, rule_id, rule_version, seq_no, category, dedup_key, due_at)
SELECT d.user_id, d.rule_id, d.version, 1, d.category,
	format('inactivity:%s:%s:%s', d.rule_id, d.user_id, d.prior + 1),
	$3::timestamptz + make_interval(secs => d.delay_seconds)
FROM due d
ON CONFLICT (dedup_key) DO NOTHING`

// RunIncompleteStep queues reminders for steps started and left incomplete
// past a rule's thresholdHours.
func (j *Job) RunIncompleteStep(ctx context.Context) (Result, error) {
	return j.scan(ctx, incompleteLockKey, incompleteStepSQL, reminders.CategoryIncompleteStep, "thresholdHours")
}

// RunInactivity queues reminders for learners silent past a rule's
// thresholdDays.
func (j *Job) RunInactivity(ctx context.Context) (Result, error) {
	return j.scan(ctx, inactivityLockKey, inactivitySQL, reminders.CategoryInactivity, "thresholdDays")
}

func (j *Job) scan(ctx context.Context, lockKey int64, sql, category, field string) (Result, error) {
	var res Result
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil {
		return res, err
	}
	if !locked {
		res.Skipped = true
		return res, nil
	}
	tag, err := tx.Exec(ctx, sql, category, field, j.now(), lookbackDays)
	if err != nil {
		return res, err
	}
	res.Created = int(tag.RowsAffected())
	return res, tx.Commit(ctx)
}

// NextTick is the first multiple of every, counted from the UTC epoch,
// strictly after now.
func NextTick(now time.Time, every time.Duration) time.Time {
	return now.UTC().Truncate(every).Add(every)
}

// Run starts both scan loops and returns when ctx ends.
func (j *Job) Run(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		j.loop(ctx, "scan-incomplete-step", IncompleteStepInterval, j.RunIncompleteStep)
		close(done)
	}()
	j.loop(ctx, "scan-inactivity", InactivityInterval, j.RunInactivity)
	<-done
}

// loop waits for each tick and runs fn until ctx ends. A failed run is logged
// and not retried; the next tick scans again.
func (j *Job) loop(ctx context.Context, name string, every time.Duration, fn func(context.Context) (Result, error)) {
	log := j.Log
	if log == nil {
		log = slog.Default()
	}
	for {
		wait := time.NewTimer(time.Until(NextTick(j.now(), every)))
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		}
		res, err := fn(ctx)
		if err != nil {
			log.ErrorContext(ctx, name, "err", err)
			continue
		}
		log.InfoContext(ctx, name, "skipped", res.Skipped, "created", res.Created)
	}
}
