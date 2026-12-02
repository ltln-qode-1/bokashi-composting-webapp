package reminderscan_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminderscan"
)

// TestScansPostgres needs a migrated database and is skipped when DATABASE_URL
// is unset.
func TestScansPostgres(t *testing.T) {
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

	const (
		stepRule  = "rs-test-step"
		inactRule = "rs-test-inact"
		nullRule  = "rs-test-null"
		tut       = "tut_scantest01"
	)
	users := []string{"rs-u-stale", "rs-u-done", "rs-u-fresh", "rs-u-quiet"}
	cleanup := func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM pending_reminder WHERE rule_id LIKE 'rs-test-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM reminder_sequence WHERE rule_id LIKE 'rs-test-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM reminder_rule_version WHERE rule_id LIKE 'rs-test-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM reminder_rule WHERE rule_id LIKE 'rs-test-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM learner_completions WHERE user_id LIKE 'rs-u-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM event_store WHERE user_id LIKE 'rs-u-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	rules := []struct{ id, category, def string }{
		{stepRule, "incomplete_step", `{"thresholdHours": 24}`},
		{inactRule, "inactivity", `{"thresholdDays": 7}`},
		{nullRule, "inactivity", `{"thresholdDays": null}`},
	}
	for _, r := range rules {
		if _, err := pool.Exec(ctx, `INSERT INTO reminder_rule (rule_id, name, category, created_by) VALUES ($1, $1, $2, 'test')`, r.id, r.category); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO reminder_rule_version (rule_id, version, definition, created_by) VALUES ($1, 1, $2::jsonb, 'test')`, r.id, r.def); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO reminder_sequence (rule_id, version, seq_no, delay_seconds, channel, template_key) VALUES ($1, 1, 1, 0, 'push', 'k')`, r.id); err != nil {
			t.Fatal(err)
		}
	}

	view := func(user string, ago time.Duration) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id, properties)
			VALUES (gen_random_uuid(), $1, 'view_3d_step', $2, jsonb_build_object('tutorialId', $3::text, 'stepId', 'step-1'))`,
			now.Add(-ago), user, tut)
		if err != nil {
			t.Fatal(err)
		}
	}
	view("rs-u-stale", 30*time.Hour)
	view("rs-u-done", 30*time.Hour)
	view("rs-u-fresh", 2*time.Hour)
	view("rs-u-quiet", 10*24*time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO learner_completions (user_id, kind, tutorial_id, step_id, completed_at, source_event_id)
		VALUES ('rs-u-done', 'step_completed', $1, 'step-1', $2, gen_random_uuid())`, tut, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	job := &reminderscan.Job{Pool: pool, Now: func() time.Time { return now }}
	count := func(prefix string) int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_reminder WHERE dedup_key LIKE $1`, prefix+"%").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	res, err := job.RunIncompleteStep(ctx)
	if err != nil || res.Created != 2 {
		t.Fatalf("first step scan: created %d, err %v; want 2 (stale and quiet)", res.Created, err)
	}
	if res, err = job.RunIncompleteStep(ctx); err != nil || res.Created != 0 {
		t.Fatalf("second step scan: created %d, err %v; want 0", res.Created, err)
	}

	if res, err = job.RunInactivity(ctx); err != nil || res.Created != 1 {
		t.Fatalf("first inactivity scan: created %d, err %v; want 1 (quiet only)", res.Created, err)
	}
	if res, err = job.RunInactivity(ctx); err != nil || res.Created != 0 {
		t.Fatalf("second inactivity scan: created %d, err %v; want 0", res.Created, err)
	}
	if n := count("inactivity:" + nullRule); n != 0 {
		t.Fatalf("null-threshold rule queued %d rows", n)
	}

	// The learner returns, then goes silent again: a new episode.
	if _, err := pool.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id)
		VALUES (gen_random_uuid(), $1, 'page_view', 'rs-u-quiet')`, now.Add(-9*24*time.Hour+time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx, `UPDATE pending_reminder SET created_at = $1 WHERE dedup_key LIKE 'inactivity:%'`, now.Add(-10*24*time.Hour))
	if res, err = job.RunInactivity(ctx); err != nil || res.Created != 1 {
		t.Fatalf("new episode scan: created %d, err %v; want 1", res.Created, err)
	}
	if n := count("inactivity:" + inactRule + ":rs-u-quiet:2"); n != 1 {
		t.Fatalf("episode 2 rows = %d, want 1", n)
	}
}
