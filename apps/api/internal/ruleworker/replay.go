package ruleworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/awards"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

const (
	// ReplayPageSize is how many stored events one replay page reads.
	ReplayPageSize = 1000

	replayLockKey = shardLockBase + Shards + 1
)

// Cursor is a position in (event time, event id) order: the last event a
// replay has applied. The zero value is the start of the range.
type Cursor struct {
	At      time.Time
	EventID uuid.UUID
}

// ReplayEvent is one stored event with its owner.
type ReplayEvent struct {
	UserID string
	Event  gamification.Event
}

// EventSource reads stored events in (event time, event id) order.
type EventSource interface {
	// Page returns up to limit events of [from, to) after the cursor.
	Page(ctx context.Context, from, to time.Time, after Cursor, limit int) ([]ReplayEvent, error)
}

// DrivePages reads the range page by page from the cursor and hands every
// page to apply, which persists it. The cursor moves only after apply
// succeeded, so a failed page is read again on resume. It returns the number
// of pages applied.
func DrivePages(ctx context.Context, src EventSource, from, to time.Time, after Cursor, limit int,
	apply func(page []ReplayEvent, last Cursor) error) (int, error) {
	if after.At.IsZero() {
		after = Cursor{At: from}
	}
	pages := 0
	for ctx.Err() == nil {
		page, err := src.Page(ctx, from, to, after, limit)
		if err != nil {
			return pages, err
		}
		if len(page) == 0 {
			return pages, nil
		}
		tail := page[len(page)-1].Event
		last := Cursor{At: tail.OccurredAt, EventID: uuid.MustParse(tail.EventID)}
		if err := apply(page, last); err != nil {
			return pages, err
		}
		pages++
		after = last
		if len(page) < limit {
			return pages, nil
		}
	}
	return pages, ctx.Err()
}

// UserAward is a candidate award with its owner.
type UserAward struct {
	UserID string
	Award  gamification.Award
}

// ApplyPage runs the live evaluator, Step, over one page. states holds the
// replay state per user and is updated in place. A Step that runs out of its
// budget is an error rather than a skipped event, which would make the
// replay differ from live intake.
func ApplyPage(rule gamification.Rule, states map[string]gamification.State, page []ReplayEvent,
	optsFor func(userID string) gamification.Options) ([]UserAward, error) {
	var out []UserAward
	for _, e := range page {
		res, err := gamification.Step(rule, states[e.UserID], e.Event, optsFor(e.UserID))
		if err != nil {
			return nil, err
		}
		if res.BudgetExceeded {
			return nil, fmt.Errorf("event %s: step budget exceeded", e.Event.EventID)
		}
		states[e.UserID] = res.State
		for _, a := range res.Awards {
			out = append(out, UserAward{UserID: e.UserID, Award: a})
		}
	}
	return out, nil
}

// pgEventSource reads event_store.
type pgEventSource struct{ db dbQuerier }

func (s pgEventSource) Page(ctx context.Context, from, to time.Time, after Cursor, limit int) ([]ReplayEvent, error) {
	rows, err := s.db.Query(ctx, `SELECT user_id, event_id, event_name, event_ts, properties FROM event_store
		WHERE user_id IS NOT NULL AND event_ts >= $1 AND event_ts < $2 AND (event_ts, event_id) > ($3, $4)
		ORDER BY event_ts, event_id LIMIT $5`, from, to, after.At, after.EventID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReplayEvent
	for rows.Next() {
		var user, name string
		var id uuid.UUID
		var ts time.Time
		var props []byte
		if err := rows.Scan(&user, &id, &name, &ts, &props); err != nil {
			return nil, err
		}
		out = append(out, ReplayEvent{UserID: user, Event: toEvent(id, name, ts, props)})
	}
	return out, rows.Err()
}

// RunReplays drains queued and running replay runs, oldest first, on a
// connection that holds the replay advisory lock so one instance does it.
func (w *Worker) RunReplays(ctx context.Context) {
	poll := w.Poll
	if poll <= 0 {
		poll = defaultPoll
	}
	for ctx.Err() == nil {
		w.consumeReplays(ctx, poll)
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
}

func (w *Worker) consumeReplays(ctx context.Context, poll time.Duration) {
	conn, err := w.Pool.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, replayLockKey).Scan(&locked); err != nil || !locked {
		return
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, replayLockKey) }()
	for ctx.Err() == nil {
		var id uuid.UUID
		err := w.Pool.QueryRow(ctx, `SELECT id FROM gam_replay_runs WHERE status IN ('queued','running')
			ORDER BY created_at, id LIMIT 1`).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			select {
			case <-ctx.Done():
			case <-time.After(poll):
			}
			continue
		}
		if err != nil {
			w.log().ErrorContext(ctx, "replay queue", "err", err)
			return
		}
		if err := w.RunReplay(ctx, id); err != nil && ctx.Err() == nil {
			w.log().ErrorContext(ctx, "replay failed", "run", id, "err", err)
			w.failReplay(ctx, id, err)
		}
	}
}

func (w *Worker) failReplay(ctx context.Context, id uuid.UUID, cause error) {
	_, err := w.Pool.Exec(ctx, `UPDATE gam_replay_runs SET status = 'failed', finished_at = now(),
		stats = jsonb_set(coalesce(stats, '{}'::jsonb), '{error}', to_jsonb($2::text)) WHERE id = $1`, id, cause.Error())
	if err != nil {
		w.log().ErrorContext(ctx, "mark replay failed", "run", id, "err", err)
	}
}

// RunReplay executes one run from its stored cursor and state. A run that is
// already done starts over from an empty state; its awards are all found
// again by key, so it inserts nothing. The rule version is the one pinned in
// the run, never the current one.
func (w *Worker) RunReplay(ctx context.Context, runID uuid.UUID) error {
	var versionID uuid.UUID
	var ruleID uuid.UUID
	var from, to time.Time
	var status string
	var raw, body []byte
	var version int
	err := w.Pool.QueryRow(ctx, `SELECT p.rule_version_id, v.rule_id, v.version, v.body, p.from_ts, p.to_ts, p.status,
		coalesce(p.stats, '{}'::jsonb) FROM gam_replay_runs p JOIN gam_rule_versions v ON v.id = p.rule_version_id
		WHERE p.id = $1`, runID).Scan(&versionID, &ruleID, &version, &body, &from, &to, &status, &raw)
	if err != nil {
		return err
	}
	var rule gamification.Rule
	if err := json.Unmarshal(body, &rule); err != nil {
		return fmt.Errorf("rule version %s body: %w", versionID, err)
	}
	rule.ID, rule.Version = ruleID.String(), version
	var stats gamification.ReplayStats
	if err := json.Unmarshal(raw, &stats); err != nil {
		return err
	}
	if status == gamification.ReplayDone {
		stats = gamification.ReplayStats{}
		if _, err := w.Pool.Exec(ctx, `DELETE FROM gam_replay_state WHERE replay_run_id = $1`, runID); err != nil {
			return err
		}
	}
	stats.Error = ""
	if stats.CursorOccurredAt == nil {
		if err := w.Pool.QueryRow(ctx, `SELECT count(*) FROM event_store WHERE user_id IS NOT NULL
			AND event_ts >= $1 AND event_ts < $2`, from, to).Scan(&stats.TotalEvents); err != nil {
			return err
		}
	}
	if err := w.saveStats(ctx, w.Pool, runID, gamification.ReplayRunning, stats, true); err != nil {
		return err
	}
	var after Cursor
	if stats.CursorOccurredAt != nil && stats.CursorEventID != nil {
		after = Cursor{At: *stats.CursorOccurredAt, EventID: *stats.CursorEventID}
	}
	_, err = DrivePages(ctx, pgEventSource{w.Pool}, from, to, after, ReplayPageSize,
		func(page []ReplayEvent, last Cursor) error {
			return w.replayPage(ctx, runID, versionID, ruleID, rule, &stats, page, last)
		})
	if err != nil {
		return err
	}
	return w.saveStats(ctx, w.Pool, runID, gamification.ReplayDone, stats, false)
}

// replayPage applies one page in one transaction: replay state, awards and
// the cursor commit together, so a crash resumes at the last committed page.
func (w *Worker) replayPage(ctx context.Context, runID, versionID, ruleID uuid.UUID, rule gamification.Rule,
	stats *gamification.ReplayStats, page []ReplayEvent, last Cursor) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var users []string
	seen := map[string]bool{}
	for _, e := range page {
		if !seen[e.UserID] {
			seen[e.UserID] = true
			users = append(users, e.UserID)
		}
	}
	states := make(map[string]gamification.State, len(users))
	rows, err := tx.Query(ctx, `SELECT user_id, state FROM gam_replay_state
		WHERE replay_run_id = $1 AND rule_id = $2 AND user_id = ANY($3)`, runID, ruleID, users)
	if err != nil {
		return err
	}
	for rows.Next() {
		var user string
		var raw []byte
		var st gamification.State
		if err := rows.Scan(&user, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			rows.Close()
			return fmt.Errorf("replay state: %w", err)
		}
		states[user] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	optsByUser := map[string]gamification.Options{}
	for _, u := range users {
		o, err := w.options(ctx, tx, u)
		if err != nil {
			return err
		}
		optsByUser[u] = o
	}
	cands, err := ApplyPage(rule, states, page, func(u string) gamification.Options { return optsByUser[u] })
	if err != nil {
		return err
	}
	writer := awards.Writer{DB: txBegin{tx}}
	for _, c := range cands {
		src, _ := uuid.Parse(c.Award.SourceEventID)
		created, err := writer.Write(ctx, awards.Award{
			UserID:        c.UserID,
			RuleID:        ruleID,
			RuleVersionID: versionID,
			Kind:          rule.Kind,
			AwardKey:      c.Award.AwardKey,
			SourceEventID: src,
			Reward:        awards.Reward{Type: c.Award.Reward.Type, BadgeID: c.Award.Reward.BadgeID, Points: c.Award.Reward.Points},
			AwardedAt:     c.Award.OccurredAt,
			ReplayRunID:   runID,
			Days:          rule.Condition.Days,
		})
		if err != nil {
			return err
		}
		if created {
			stats.AwardsInserted++
		} else {
			stats.AwardsSkippedDuplicate++
		}
	}
	for _, u := range users {
		body, err := json.Marshal(states[u])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gam_replay_state (replay_run_id, user_id, rule_id, state, cursor_occurred_at, cursor_event_id, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (replay_run_id, user_id, rule_id) DO UPDATE SET state = EXCLUDED.state,
			  cursor_occurred_at = EXCLUDED.cursor_occurred_at, cursor_event_id = EXCLUDED.cursor_event_id, updated_at = now()`,
			runID, u, ruleID, body, last.At, last.EventID); err != nil {
			return err
		}
	}
	stats.EventsProcessed += int64(len(page))
	stats.Pages++
	stats.CursorOccurredAt, stats.CursorEventID = &last.At, &last.EventID
	if err := w.saveStats(ctx, tx, runID, gamification.ReplayRunning, *stats, false); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (w *Worker) saveStats(ctx context.Context, db dbQuerier, runID uuid.UUID, status string, stats gamification.ReplayStats, start bool) error {
	raw, err := json.Marshal(stats)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `UPDATE gam_replay_runs SET status = $2, stats = $3::jsonb,
		started_at = CASE WHEN $4 THEN coalesce(started_at, now()) ELSE started_at END,
		finished_at = CASE WHEN $2 = 'done' THEN now() ELSE NULL END WHERE id = $1`, runID, status, string(raw), start)
	return err
}
