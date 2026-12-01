package ruleworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/awards"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

const (
	// JobBudget bounds one job; rules not reached move to a continuation job.
	JobBudget = 500 * time.Millisecond
	// MaxAttempts is how often a failing job is tried before it is parked as failed.
	MaxAttempts = 6

	// shardLockBase is the first advisory lock id of the shard consumers.
	shardLockBase int64 = 0x52554c455730

	defaultPoll   = time.Second
	maxBackoff    = time.Minute
	sweepInterval = time.Minute
	sweepWindow   = time.Hour
	sweepLockKey  = shardLockBase + Shards
)

type dbQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Worker runs the shard consumers.
type Worker struct {
	Pool *pgxpool.Pool
	Log  *slog.Logger
	Poll time.Duration
	Now  func() time.Time
	// RuleBudget is the per-rule evaluation limit; gamification.DefaultBudget when zero.
	RuleBudget time.Duration
	// Budget is the per-job limit; JobBudget when zero.
	Budget time.Duration
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Worker) log() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

// Backoff is the retry delay after the given number of failed attempts.
func Backoff(attempts int) time.Duration {
	d := time.Second << min(attempts, 10)
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

// Run starts one consumer per shard plus the intake sweep and blocks until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for s := 0; s < Shards; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.runShard(ctx, s)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.runSweep(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.RunReplays(ctx)
	}()
	wg.Wait()
}

// runShard holds the shard's advisory lock on a dedicated connection, so only
// one instance consumes a shard, and drains its jobs one at a time.
func (w *Worker) runShard(ctx context.Context, shard int) {
	poll := w.Poll
	if poll <= 0 {
		poll = defaultPoll
	}
	for ctx.Err() == nil {
		w.consumeShard(ctx, shard, poll)
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
}

func (w *Worker) consumeShard(ctx context.Context, shard int, poll time.Duration) {
	conn, err := w.Pool.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, shardLockBase+int64(shard)).Scan(&locked); err != nil || !locked {
		return
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, shardLockBase+int64(shard)) }()
	for ctx.Err() == nil {
		worked, err := w.RunNext(ctx, shard)
		if err != nil {
			w.log().ErrorContext(ctx, "rule worker", "shard", shard, "err", err)
			return
		}
		if !worked {
			select {
			case <-ctx.Done():
				return
			case <-time.After(poll):
			}
		}
	}
}

// RunNext processes the oldest pending job of a shard. A job waiting out its
// backoff blocks the shard, which keeps a user's events in order. It reports
// whether a job was due.
func (w *Worker) RunNext(ctx context.Context, shard int) (bool, error) {
	var j Job
	var next time.Time
	err := w.Pool.QueryRow(ctx, `SELECT id, dedup_key, user_id, event_id, event_ts, rule_ids, attempts, next_attempt_at
		FROM gam_eval_jobs WHERE shard = $1 AND status = 'pending'
		ORDER BY event_ts, event_id, id LIMIT 1`, shard).
		Scan(&j.ID, &j.DedupKey, &j.UserID, &j.EventID, &j.EventTS, &j.RuleIDs, &j.Attempts, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if next.After(w.now()) {
		return false, nil
	}
	if err := w.Process(ctx, j); err != nil {
		w.log().WarnContext(ctx, "rule job failed", "job", j.ID, "attempt", j.Attempts+1, "err", err)
		status := "pending"
		if j.Attempts+1 >= MaxAttempts {
			status = "failed"
		}
		_, uerr := w.Pool.Exec(ctx, `UPDATE gam_eval_jobs SET attempts = attempts + 1, status = $2,
			next_attempt_at = $3, last_error = $4 WHERE id = $1`,
			j.ID, status, w.now().Add(Backoff(j.Attempts+1)), err.Error())
		return true, uerr
	}
	return true, nil
}

// Process evaluates one job: every live rule for the event, each in its own
// transaction. A retry after a partial run is safe: a rule that already
// applied the event takes the re-evaluation path, and awards are idempotent.
func (w *Worker) Process(ctx context.Context, j Job) error {
	start := w.now()
	budget := w.Budget
	if budget <= 0 {
		budget = JobBudget
	}
	rules, err := loadRules(ctx, w.Pool, j.RuleIDs)
	if err != nil {
		return err
	}
	var rest []uuid.UUID
	for i, r := range rules {
		if w.now().Sub(start) > budget {
			for _, left := range rules[i:] {
				rest = append(rest, left.ID)
			}
			break
		}
		if err := w.evalRule(ctx, j, r); err != nil {
			return fmt.Errorf("rule %s: %w", r.ID, err)
		}
	}
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if len(rest) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO gam_eval_jobs (dedup_key, user_id, event_id, event_ts, shard, rule_ids)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (dedup_key) DO NOTHING`,
			DedupKey(j.UserID, j.EventID.String())+":cont:"+rest[0].String(),
			j.UserID, j.EventID, j.EventTS, ShardOf(j.UserID), rest); err != nil {
			return err
		}
		w.log().InfoContext(ctx, "rule job over budget, remaining rules moved", "job", j.ID, "remaining", len(rest))
	}
	if _, err := tx.Exec(ctx, `UPDATE gam_eval_jobs SET status = 'done', last_error = NULL WHERE id = $1`, j.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// txBegin lets awards.Writer run inside the caller's transaction: Begin on a
// pgx transaction opens a savepoint, so the award rows and the state upsert
// commit or roll back together.
type txBegin struct{ tx pgx.Tx }

func (t txBegin) Begin(ctx context.Context) (pgx.Tx, error) { return t.tx.Begin(ctx) }

func (w *Worker) evalRule(ctx context.Context, j Job, pr publishedRule) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialise state changes of one (user, rule), also across instances.
	var raw []byte
	var through time.Time
	var stateVersion uuid.UUID
	have := true
	err = tx.QueryRow(ctx, `SELECT state, evaluated_through, rule_version_id FROM gam_rule_state
		WHERE user_id = $1 AND rule_id = $2 FOR UPDATE`, j.UserID, pr.ID).Scan(&raw, &through, &stateVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		have = false
	} else if err != nil {
		return err
	}

	opts, err := w.options(ctx, tx, j.UserID)
	if err != nil {
		return err
	}
	rule := pr.Rule
	var newState gamification.State
	var cands []gamification.Award

	// Re-evaluate when the event is not after what the state already covers
	// (a late event, or a retry of one already applied) or when the state was
	// built by another rule version.
	if have && j.EventTS.After(through) && stateVersion == pr.VersionID {
		var st gamification.State
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("state: %w", err)
		}
		evs, err := loadEvent(ctx, tx, j)
		if err != nil {
			return err
		}
		res, err := gamification.Step(rule, st, evs, opts)
		if err != nil {
			return err
		}
		if res.BudgetExceeded {
			return nil
		}
		newState, cands = res.State, res.Awards
		through = j.EventTS
	} else {
		from := ReplayFrom(rule, j.EventTS)
		evs, err := loadRuleEvents(ctx, tx, j.UserID, from)
		if err != nil {
			return err
		}
		var exceeded bool
		newState, cands, exceeded, err = Replay(rule, evs, opts)
		if err != nil {
			return err
		}
		if exceeded {
			return nil
		}
		if len(evs) > 0 && evs[len(evs)-1].OccurredAt.After(through) {
			through = evs[len(evs)-1].OccurredAt
		}
		if j.EventTS.After(through) {
			through = j.EventTS
		}
	}

	if err := w.save(ctx, tx, j, pr, newState, through, cands); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// save upserts the state and writes the awards inside tx; the award writer
// bumps totals only when it created a new row.
func (w *Worker) save(ctx context.Context, tx pgx.Tx, j Job, pr publishedRule, st gamification.State, through time.Time, cands []gamification.Award) error {
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO gam_rule_state (user_id, rule_id, rule_version_id, state, evaluated_through, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (user_id, rule_id) DO UPDATE SET rule_version_id = EXCLUDED.rule_version_id,
		  state = EXCLUDED.state, updated_at = now(),
		  evaluated_through = GREATEST(gam_rule_state.evaluated_through, EXCLUDED.evaluated_through)`,
		j.UserID, pr.ID, pr.VersionID, body, through); err != nil {
		return err
	}
	writer := awards.Writer{DB: txBegin{tx}}
	for _, c := range cands {
		src, _ := uuid.Parse(c.SourceEventID)
		if _, err := writer.Write(ctx, awards.Award{
			UserID:        j.UserID,
			RuleID:        pr.ID,
			RuleVersionID: pr.VersionID,
			Kind:          pr.Rule.Kind,
			AwardKey:      c.AwardKey,
			SourceEventID: src,
			Reward:        awards.Reward{Type: c.Reward.Type, BadgeID: c.Reward.BadgeID, Points: c.Reward.Points},
			AwardedAt:     c.OccurredAt,
			Days:          pr.Rule.Condition.Days,
		}); err != nil {
			return err
		}
	}
	return nil
}

func loadEvent(ctx context.Context, db dbQuerier, j Job) (gamification.Event, error) {
	var name string
	var props []byte
	err := db.QueryRow(ctx, `SELECT event_name, properties FROM event_store WHERE event_id = $1 AND event_ts = $2`,
		j.EventID, j.EventTS).Scan(&name, &props)
	if err != nil {
		return gamification.Event{}, fmt.Errorf("event %s: %w", j.EventID, err)
	}
	return toEvent(j.EventID, name, j.EventTS, props), nil
}

// loadRuleEvents returns all of the user's events from the replay start on; a
// sequence or composite can read several event names, and Step ignores the
// ones a rule does not look at.
func loadRuleEvents(ctx context.Context, db dbQuerier, userID string, from time.Time) ([]gamification.Event, error) {
	rows, err := db.Query(ctx, `SELECT event_id, event_name, event_ts, properties FROM event_store
		WHERE user_id = $1 AND event_ts >= $2 ORDER BY event_ts, event_id`, userID, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gamification.Event
	for rows.Next() {
		var id uuid.UUID
		var name string
		var ts time.Time
		var props []byte
		if err := rows.Scan(&id, &name, &ts, &props); err != nil {
			return nil, err
		}
		out = append(out, toEvent(id, name, ts, props))
	}
	return out, rows.Err()
}

func (w *Worker) options(ctx context.Context, db dbQuerier, userID string) (gamification.Options, error) {
	opts := gamification.Options{Budget: w.RuleBudget, Now: w.Now, Logger: w.Log}
	var tz string
	err := db.QueryRow(ctx, `SELECT timezone FROM account_timezone_change
		WHERE account_id = $1 AND effective_from <= current_date ORDER BY effective_from DESC LIMIT 1`, userID).Scan(&tz)
	if err == nil {
		opts.Timezone = tz
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return opts, err
	}
	rows, err := db.Query(ctx, `SELECT starts_at, ends_at FROM gam_platform_outages`)
	if err != nil {
		return opts, err
	}
	defer rows.Close()
	for rows.Next() {
		var o gamification.Outage
		if err := rows.Scan(&o.Start, &o.End); err != nil {
			return opts, err
		}
		opts.Outages = append(opts.Outages, o)
	}
	return opts, rows.Err()
}

func (w *Worker) runSweep(ctx context.Context) {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	for {
		if _, err := w.Sweep(ctx); err != nil {
			w.log().ErrorContext(ctx, "rule intake sweep", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep enqueues jobs for recent event_store rows that have none. The dedup
// key makes it safe to run repeatedly and from several instances; the
// advisory lock only keeps them from doing the same scan at once.
func (w *Worker) Sweep(ctx context.Context) (int64, error) {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, sweepLockKey).Scan(&locked); err != nil || !locked {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT user_id, event_id, event_ts FROM event_store e
		WHERE user_id IS NOT NULL AND event_ts >= $1
		  AND NOT EXISTS (SELECT 1 FROM gam_eval_jobs g WHERE g.dedup_key = 'eval:' || e.user_id || ':' || e.event_id::text)`,
		w.now().Add(-sweepWindow))
	if err != nil {
		return 0, err
	}
	type ev struct {
		user string
		id   uuid.UUID
		ts   time.Time
	}
	var found []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.user, &e.id, &e.ts); err != nil {
			rows.Close()
			return 0, err
		}
		found = append(found, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var n int64
	for _, e := range found {
		created, err := Enqueue(ctx, tx, e.user, e.id, e.ts)
		if err != nil {
			return 0, err
		}
		if created {
			n++
		}
	}
	return n, tx.Commit(ctx)
}
