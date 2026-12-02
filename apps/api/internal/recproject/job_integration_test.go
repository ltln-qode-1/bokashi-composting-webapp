package recproject

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestProjectionPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset. It runs the real statements and checks that a shown
// slate item yields one impression, a click one click outcome, a completion
// one completed outcome, and that a second run changes nothing.
func TestProjectionPostgres(t *testing.T) {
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

	user := "rp-test-" + uuid.NewString()
	const tutorial = "tut_projtest1"
	now := time.Now().UTC()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM rec_slate WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM event_store WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM rec_click_hold WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM learner_completions WHERE user_id = $1", user)
	})
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	slate, imp, orphan := uuid.NewString(), uuid.NewString(), uuid.NewString()
	mustExec(`INSERT INTO rec_slate (slate_id, user_id, surface, basis, generated_at, expires_at)
		VALUES ($1, $2, 'home', 'personalised', $3, $4)`, slate, user, now.Add(-time.Hour), now.Add(time.Hour))
	mustExec(`INSERT INTO rec_slate_item (impression_id, slate_id, user_id, content_type, content_id, content_version, slot_rank, reason_code)
		VALUES ($1, $2, $3, 'tutorial', $4, 1, 1, 'continue_tutorial')`, imp, slate, user, tutorial)

	const eventSQL = `INSERT INTO event_store (event_id, event_ts, event_name, user_id, properties)
		VALUES ($1, $2, $3, $4, jsonb_build_object('recId', $5::text))`
	mustExec(eventSQL, uuid.NewString(), now.Add(-3*time.Minute), "recommendation_shown", user, imp)
	mustExec(eventSQL, uuid.NewString(), now.Add(-2*time.Minute), "recommendation_clicked", user, imp)
	mustExec(eventSQL, uuid.NewString(), now.Add(-2*time.Minute), "recommendation_clicked", user, orphan)
	mustExec(`INSERT INTO learner_completions (user_id, kind, tutorial_id, completed_at, source_event_id)
		VALUES ($1, 'tutorial_completed', $2, $3, $4)`, user, tutorial, now.Add(-time.Minute), uuid.NewString())

	job := &Job{Pool: pool, Now: func() time.Time { return now }}
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM rec_impressions WHERE user_id = $1`, user); n != 1 {
		t.Errorf("impressions = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM rec_outcomes WHERE user_id = $1 AND outcome = 'clicked' AND impression_id = $2`, user, imp); n != 1 {
		t.Errorf("click outcomes = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM rec_outcomes WHERE user_id = $1 AND outcome = 'completed' AND impression_id = $2`, user, imp); n != 1 {
		t.Errorf("completed outcomes = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM rec_click_hold WHERE user_id = $1 AND impression_id = $2`, user, orphan); n != 1 {
		t.Errorf("held clicks = %d, want 1", n)
	}

	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM rec_impressions WHERE user_id = $1`, user); n != 1 {
		t.Errorf("impressions after rerun = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM rec_outcomes WHERE user_id = $1`, user); n != 2 {
		t.Errorf("outcomes after rerun = %d, want 2", n)
	}
}
