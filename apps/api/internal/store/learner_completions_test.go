package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestLearnerCompletionsPostgres needs a migrated database (make migrate) and
// is skipped when DATABASE_URL is unset.
func TestLearnerCompletionsPostgres(t *testing.T) {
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

	user := "lc-test-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM learner_completions WHERE user_id = $1", user)
	})

	const insert = `INSERT INTO learner_completions (user_id, kind, tutorial_id, step_id, completed_at, source_event_id)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`
	now := time.Now()
	exec := func(kind, tut, step string) (int64, error) {
		tag, err := pool.Exec(ctx, insert, user, kind, tut, step, now, uuid.New())
		return tag.RowsAffected(), err
	}

	if n, err := exec("tutorial_completed", "tut_abcd1234", ""); err != nil || n != 1 {
		t.Fatalf("tutorial row: n=%d err=%v", n, err)
	}
	if n, err := exec("step_completed", "tut_abcd1234", "stp_abcd1234"); err != nil || n != 1 {
		t.Fatalf("step row: n=%d err=%v", n, err)
	}
	if n, err := exec("tutorial_completed", "tut_abcd1234", ""); err != nil || n != 0 {
		t.Fatalf("repeat completion should be a no-op: n=%d err=%v", n, err)
	}
	if _, err := exec("tutorial_completed", "tut_abcd1234", "stp_abcd1234"); err == nil {
		t.Fatal("tutorial row with a step_id should be rejected")
	}
	if _, err := exec("tutorial_completed", "bad", ""); err == nil {
		t.Fatal("malformed tutorial_id should be rejected")
	}

	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM learner_completions WHERE user_id = $1", user).Scan(&count); err != nil || count != 2 {
		t.Fatalf("count = %d err=%v", count, err)
	}
}
