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

// TestReplayRerunInsertsNothingPostgres needs a migrated database and is
// skipped when DATABASE_URL is unset.
func TestReplayRerunInsertsNothingPostgres(t *testing.T) {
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

	tag := uuid.NewString()
	users := []string{"qa+rp-a-" + tag, "qa+rp-b-" + tag}
	ruleID, versionID, runID := uuid.New(), uuid.New(), uuid.New()
	from := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Millisecond)
	to := from.Add(24 * time.Hour)
	body, _ := json.Marshal(map[string]any{
		"dsl": "1", "kind": "badge", "event": "step_complete",
		"condition":     map[string]any{"type": "count", "metric": "count", "min": 2},
		"reward":        map[string]any{"type": "badge", "badgeId": "bw-replay"},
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
		_, _ = pool.Exec(bg, `DELETE FROM gam_awards WHERE rule_id = $1`, ruleID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_replay_state WHERE replay_run_id = $1`, runID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_replay_runs WHERE id = $1`, runID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_user_totals WHERE user_id = ANY($1)`, users)
		_, _ = pool.Exec(bg, `DELETE FROM event_store WHERE user_id = ANY($1)`, users)
		_, _ = pool.Exec(bg, `UPDATE gam_rules SET current_version_id = NULL WHERE id = $1`, ruleID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_rule_versions WHERE id = $1`, versionID)
		_, _ = pool.Exec(bg, `DELETE FROM gam_rules WHERE id = $1`, ruleID)
	})
	mustExec(`INSERT INTO gam_rules (id, kind, key) VALUES ($1, 'badge', $2)`, ruleID, "rp-"+ruleID.String())
	mustExec(`INSERT INTO gam_rule_versions (id, rule_id, version, status, body, schema_version, published_at)
		VALUES ($1, $2, 1, 'published', $3, '1', now())`, versionID, ruleID, body)
	mustExec(`UPDATE gam_rules SET current_version_id = $1 WHERE id = $2`, versionID, ruleID)
	for i, u := range users {
		for j := 0; j < 2; j++ {
			mustExec(`INSERT INTO event_store (event_id, event_ts, event_name, user_id) VALUES ($1, $2, 'step_complete', $3)`,
				uuid.New(), from.Add(time.Duration(i*2+j)*time.Minute), u)
		}
	}
	mustExec(`INSERT INTO gam_replay_runs (id, rule_version_id, from_ts, to_ts, status, stats)
		VALUES ($1, $2, $3, $4, 'queued', '{}')`, runID, versionID, from, to)

	w := &ruleworker.Worker{Pool: pool}
	stats := func() (status string, inserted, skipped, processed float64, awards int) {
		t.Helper()
		var s struct {
			Inserted  float64 `json:"awards_inserted"`
			Skipped   float64 `json:"awards_skipped_duplicate"`
			Processed float64 `json:"events_processed"`
		}
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT status, stats FROM gam_replay_runs WHERE id = $1`, runID).Scan(&status, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM gam_awards WHERE rule_id = $1 AND replay_run_id = $2`, ruleID, runID).Scan(&awards); err != nil {
			t.Fatal(err)
		}
		return status, s.Inserted, s.Skipped, s.Processed, awards
	}

	if err := w.RunReplay(ctx, runID); err != nil {
		t.Fatal(err)
	}
	status, inserted, skipped, processed, awards := stats()
	if status != "done" || inserted != 2 || skipped != 0 || processed != 4 || awards != 2 {
		t.Fatalf("first run: %s inserted=%v skipped=%v processed=%v awards=%d", status, inserted, skipped, processed, awards)
	}

	if err := w.RunReplay(ctx, runID); err != nil {
		t.Fatal(err)
	}
	status, inserted, skipped, _, awards = stats()
	if status != "done" || inserted != 0 || skipped != 2 || awards != 2 {
		t.Fatalf("re-run: %s inserted=%v skipped=%v awards=%d, want done 0 2 2", status, inserted, skipped, awards)
	}
}
