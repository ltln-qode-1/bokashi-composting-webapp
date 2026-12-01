package ruleworker_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/ruleworker"
)

// TestRedeliveryAwardsOncePostgres needs a migrated database and is skipped
// when DATABASE_URL is unset.
func TestRedeliveryAwardsOncePostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	user := "qa+rw-" + uuid.NewString()
	ruleID, versionID, eventID := uuid.New(), uuid.New(), uuid.New()
	ts := time.Now().UTC().Truncate(time.Millisecond)
	shard := ruleworker.ShardOf(user)
	body, _ := json.Marshal(map[string]any{
		"dsl": "1", "kind": "badge", "event": "step_complete",
		"condition":     map[string]any{"type": "count", "metric": "count", "min": 1},
		"reward":        map[string]any{"type": "badge", "badgeId": "bw-test"},
		"repeatability": "once",
	})
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM gam_awards WHERE rule_id = $1`,
			`DELETE FROM gam_rule_state WHERE rule_id = $1`,
		} {
			_, _ = pool.Exec(bg, q, ruleID)
		}
		_, _ = pool.Exec(bg, `DELETE FROM gam_eval_jobs WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `DELETE FROM gam_user_totals WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `DELETE FROM event_store WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `UPDATE gam_rules SET current_version_id = NULL WHERE id = $1`, ruleID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_rule_versions WHERE id = $1`, versionID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_rules WHERE id = $1`, ruleID)
	})
	mustExec(`INSERT INTO gam_rules (id, kind, key) VALUES ($1, 'badge', $2)`, ruleID, "rw-"+ruleID.String())
	mustExec(`INSERT INTO gam_rule_versions (id, rule_id, version, status, body, schema_version, published_at)
		VALUES ($1, $2, 1, 'published', $3, '1', now())`, versionID, ruleID, body)
	mustExec(`UPDATE gam_rules SET current_version_id = $1 WHERE id = $2`, versionID, ruleID)
	mustExec(`INSERT INTO event_store (event_id, event_ts, event_name, user_id) VALUES ($1, $2, 'step_complete', $3)`,
		eventID, ts, user)

	w := &ruleworker.Worker{Pool: pool}
	for i := 0; i < 2; i++ {
		created, err := ruleworker.Enqueue(ctx, pool, user, eventID, ts)
		if err != nil {
			t.Fatal(err)
		}
		if created != (i == 0) {
			t.Fatalf("delivery %d: created=%v", i, created)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := w.RunNext(ctx, shard); err != nil {
			t.Fatal(err)
		}
	}
	// Re-deliver after completion under a fresh job (as a retry would).
	mustExec(`UPDATE gam_eval_jobs SET status = 'pending' WHERE user_id = $1`, user)
	for i := 0; i < 2; i++ {
		if _, err := w.RunNext(ctx, shard); err != nil {
			t.Fatal(err)
		}
	}

	var awards, badges int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM gam_awards WHERE user_id = $1 AND rule_id = $2),
		COALESCE((SELECT badges_earned FROM gam_user_totals WHERE user_id = $1), 0)`, user, ruleID).Scan(&awards, &badges); err != nil {
		t.Fatal(err)
	}
	if awards != 1 || badges != 1 {
		t.Fatalf("awards=%d badges=%d, want 1 and 1", awards, badges)
	}
}
