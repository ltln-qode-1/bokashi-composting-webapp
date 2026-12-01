package ruleworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

// Job is one row of gam_eval_jobs.
type Job struct {
	ID       int64
	UserID   string
	EventID  uuid.UUID
	EventTS  time.Time
	RuleIDs  []uuid.UUID
	Attempts int
	DedupKey string
}

// Enqueue records an event for evaluation. The dedup key makes re-delivery of
// the same event a no-op; it reports whether a new job was created.
func Enqueue(ctx context.Context, db interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, userID string, eventID uuid.UUID, eventTS time.Time) (bool, error) {
	var id int64
	err := db.QueryRow(ctx, `INSERT INTO gam_eval_jobs (dedup_key, user_id, event_id, event_ts, shard)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (dedup_key) DO NOTHING RETURNING id`,
		DedupKey(userID, eventID.String()), userID, eventID, eventTS, ShardOf(userID)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// publishedRule is a live rule: published current version, not deleted.
type publishedRule struct {
	ID        uuid.UUID
	VersionID uuid.UUID
	Rule      gamification.Rule
}

func loadRules(ctx context.Context, db dbQuerier, only []uuid.UUID) ([]publishedRule, error) {
	rows, err := db.Query(ctx, `SELECT r.id, v.id, v.version, v.body
		FROM gam_rules r JOIN gam_rule_versions v ON v.id = r.current_version_id
		WHERE r.deleted_at IS NULL AND v.status = 'published'
		  AND ($1::uuid[] IS NULL OR r.id = ANY($1))
		ORDER BY r.id`, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []publishedRule
	for rows.Next() {
		var p publishedRule
		var version int
		var body []byte
		if err := rows.Scan(&p.ID, &p.VersionID, &version, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &p.Rule); err != nil {
			return nil, fmt.Errorf("rule %s body: %w", p.ID, err)
		}
		p.Rule.ID = p.ID.String()
		p.Rule.Version = version
		out = append(out, p)
	}
	return out, rows.Err()
}

// toEvent maps an event_store row to the evaluator input. event_ts becomes
// OccurredAt; tags and categories are read from properties, and the whole
// properties object is the field set.
func toEvent(id uuid.UUID, name string, ts time.Time, props []byte) gamification.Event {
	ev := gamification.Event{EventID: id.String(), Event: name, OccurredAt: ts}
	var m map[string]any
	if json.Unmarshal(props, &m) == nil {
		ev.Fields = m
		ev.Tags = stringList(m["tags"])
		ev.Categories = stringList(m["categories"])
	}
	return ev
}

func stringList(v any) []string {
	arr, _ := v.([]any)
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
